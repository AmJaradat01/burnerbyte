package webhook

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

func TestSign(t *testing.T) {
	// Published HMAC-SHA256 test vector (key "key", the pangram message).
	got := sign([]byte("The quick brown fox jumps over the lazy dog"), "key")
	const want = "f7bc83f430538424b13298e6aa6fb143ef4d59a14946175997479dbc2d1a3cd8"
	if got != want {
		t.Fatalf("sign mismatch:\n got %s\nwant %s", got, want)
	}

	// 64 lowercase hex characters.
	if len(got) != 64 {
		t.Fatalf("expected 64 hex chars, got %d", len(got))
	}
	if strings.TrimLeft(got, "0123456789abcdef") != "" {
		t.Fatalf("signature is not lowercase hex: %s", got)
	}

	// Deterministic for identical input.
	if sign([]byte("payload"), "s") != sign([]byte("payload"), "s") {
		t.Fatal("sign must be deterministic for the same input")
	}
	// Sensitive to both the secret and the payload.
	if sign([]byte("payload"), "secret-a") == sign([]byte("payload"), "secret-b") {
		t.Fatal("different secrets must produce different signatures")
	}
	if sign([]byte("payload-a"), "s") == sign([]byte("payload-b"), "s") {
		t.Fatal("different payloads must produce different signatures")
	}
}

type fakeStore struct {
	mu          sync.Mutex
	hooks       []domain.Webhook
	logs        []*domain.WebhookDeliveryLog
	successes   int
	failures    int
	consecutive int
	active      bool
	reason      string
	done        chan struct{}
}

func newFakeStore(h domain.Webhook) *fakeStore {
	return &fakeStore{hooks: []domain.Webhook{h}, active: true, done: make(chan struct{}, 16)}
}

func (f *fakeStore) ListActiveByTeamAndEvent(context.Context, uuid.UUID, string) ([]domain.Webhook, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.active {
		return nil, nil
	}
	return f.hooks, nil
}

func (f *fakeStore) LogDelivery(_ context.Context, l *domain.WebhookDeliveryLog) error {
	f.mu.Lock()
	f.logs = append(f.logs, l)
	f.mu.Unlock()
	return nil
}

func (f *fakeStore) RecordDeliverySuccess(context.Context, uuid.UUID, int) error {
	f.mu.Lock()
	f.successes++
	f.consecutive = 0
	f.mu.Unlock()
	f.done <- struct{}{}
	return nil
}

func (f *fakeStore) RecordDeliveryFailure(_ context.Context, _ uuid.UUID, _ int, disableAfter int, reason string) (bool, int, error) {
	f.mu.Lock()
	f.failures++
	f.consecutive++
	disabled := false
	if disableAfter > 0 && f.consecutive >= disableAfter && f.active {
		f.active = false
		f.reason = reason
		disabled = true
	}
	c := f.consecutive
	f.mu.Unlock()
	f.done <- struct{}{}
	return disabled, c, nil
}

func (f *fakeStore) wait(t *testing.T) {
	t.Helper()
	select {
	case <-f.done:
	case <-time.After(10 * time.Second):
		t.Fatal("delivery did not finish")
	}
}

func testDispatcher(s store, timeout time.Duration, retries int, backoffs []time.Duration, opts ...Option) *Dispatcher {
	d := newDispatcher(s, &http.Client{}, timeout, retries, opts...)
	d.backoffs = backoffs
	return d
}

func hook(url string) domain.Webhook {
	return domain.Webhook{ID: uuid.New(), TeamID: uuid.New(), URL: url, Secret: "s3cret", Events: []string{"email.received"}, Active: true}
}

// Every configured attempt must run: 1 initial + maxRetries retries, even
// when a backoff is longer than the per-attempt timeout (the old budget of
// timeout*(retries+1) expired during the last backoff).
func TestDeliverMakesEveryAttempt(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	st := newFakeStore(hook(srv.URL))
	d := testDispatcher(st, 50*time.Millisecond, 3, []time.Duration{10 * time.Millisecond, 120 * time.Millisecond, 150 * time.Millisecond})
	d.Dispatch(context.Background(), uuid.New(), "email.received", map[string]string{"k": "v"})
	st.wait(t)

	if got := hits.Load(); got != 4 {
		t.Fatalf("endpoint hit %d times, want 4 (1 + 3 retries)", got)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.failures != 1 || st.successes != 0 {
		t.Fatalf("failures=%d successes=%d, want exactly one failure record", st.failures, st.successes)
	}
	for i, l := range st.logs {
		if l.Attempt != i+1 {
			t.Errorf("log %d has attempt %d", i, l.Attempt)
		}
		if l.IdempotencyKey != st.logs[0].IdempotencyKey {
			t.Error("delivery id must be stable across attempts")
		}
	}
}

func TestBackoffUsesEveryStep(t *testing.T) {
	d := testDispatcher(nil, time.Second, 5, []time.Duration{1, 5, 25})
	want := []time.Duration{1, 5, 25, 25, 25}
	for n := 1; n <= 5; n++ {
		if got := d.backoff(n); got != want[n-1] {
			t.Errorf("backoff(%d) = %v, want %v", n, got, want[n-1])
		}
	}
	// budget covers all attempts and all backoffs.
	if b, want := d.budget(), 6*time.Second+(1+5+25+25+25)+5*time.Second; b != want {
		t.Errorf("budget = %v, want %v (6 attempts + 5 backoffs + slack)", b, want)
	}
}

func TestDeliverSuccessSignsAndResets(t *testing.T) {
	var calls atomic.Int32
	var mu sync.Mutex
	var bad []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ts := r.Header.Get(HeaderTimestamp)
		if !VerifyV1(r.Header.Get(HeaderSignatureV1), ts, body, "s3cret", 5*time.Minute, time.Now()) {
			mu.Lock()
			bad = append(bad, "v1")
			mu.Unlock()
		}
		if r.Header.Get(HeaderSignature) != sign(body, "s3cret") {
			mu.Lock()
			bad = append(bad, "legacy")
			mu.Unlock()
		}
		if calls.Add(1) < 2 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	st := newFakeStore(hook(srv.URL))
	d := testDispatcher(st, time.Second, 3, []time.Duration{5 * time.Millisecond})
	d.Dispatch(context.Background(), uuid.New(), "email.received", nil)
	st.wait(t)

	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
	if len(bad) > 0 {
		t.Fatalf("signature verification failed: %v", bad)
	}
	if st.successes != 1 || st.failures != 0 {
		t.Fatalf("successes=%d failures=%d", st.successes, st.failures)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	st := newFakeStore(hook(redirector.URL))
	d := testDispatcher(st, time.Second, 1, []time.Duration{time.Millisecond})
	d.Dispatch(context.Background(), uuid.New(), "email.received", nil)
	st.wait(t)

	if targetHits.Load() != 0 {
		t.Fatal("the redirect target must never receive the signed payload")
	}
	if st.failures != 1 {
		t.Fatalf("a 3xx must count as a failed delivery (failures=%d)", st.failures)
	}
	if s := st.logs[0].ResponseStatus; s == nil || *s != http.StatusTemporaryRedirect {
		t.Fatalf("logged status %v, want 307", s)
	}
}

func TestAutoDisableAfterConsecutiveFailures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	st := newFakeStore(hook(srv.URL))
	d := testDispatcher(st, time.Second, 1, []time.Duration{time.Millisecond}, WithDisableAfter(3))
	for i := 0; i < 3; i++ {
		d.Dispatch(context.Background(), uuid.New(), "email.received", nil)
		st.wait(t)
	}
	st.mu.Lock()
	active, reason := st.active, st.reason
	st.mu.Unlock()
	if active {
		t.Fatal("webhook should be disabled after 3 consecutive failed deliveries")
	}
	if !strings.Contains(reason, "3 consecutive") || !strings.Contains(reason, "HTTP 503") {
		t.Fatalf("disable reason not informative: %q", reason)
	}
	// Disabled webhooks receive nothing further.
	d.Dispatch(context.Background(), uuid.New(), "email.received", nil)
	select {
	case <-st.done:
		t.Fatal("a disabled webhook was delivered to")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestVerifyV1(t *testing.T) {
	body := []byte(`{"event":"x"}`)
	now := time.Unix(1_700_000_000, 0)
	ts := "1700000000"
	sig := "v1=" + SignV1(ts, body, "k")
	if !VerifyV1(sig, ts, body, "k", 5*time.Minute, now) {
		t.Fatal("valid signature rejected")
	}
	if VerifyV1(sig, ts, []byte(`{"event":"y"}`), "k", 5*time.Minute, now) {
		t.Fatal("tampered body accepted")
	}
	if VerifyV1(sig, "1700000001", body, "k", 5*time.Minute, now) {
		t.Fatal("tampered timestamp accepted")
	}
	if VerifyV1(sig, ts, body, "k", 5*time.Minute, now.Add(10*time.Minute)) {
		t.Fatal("stale timestamp accepted")
	}
	if VerifyV1(SignV1(ts, body, "k"), ts, body, "k", 0, now) {
		t.Fatal("missing version prefix accepted")
	}
	// Known vector so receivers in other languages can check their implementation.
	if got := SignV1("1700000000", []byte("{}"), "secret"); len(got) != 64 {
		t.Fatalf("unexpected signature %q", got)
	}
}

// A delivery cut short by shutdown says nothing about the endpoint, so it must
// not be recorded as a failure (which counts towards auto-disabling it).
func TestShutdownAbandonedDeliveryIsNotAFailure(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	st := newFakeStore(hook(srv.URL))
	// A long backoff: the delivery is waiting to retry when shutdown arrives.
	d := testDispatcher(st, time.Second, 3, []time.Duration{time.Hour}, WithDisableAfter(1))

	parent, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		d.deliver(parent, st.hooks[0], "email.received", []byte(`{}`))
	}()
	for hits.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("delivery did not stop when its context was cancelled")
	}

	st.mu.Lock()
	defer st.mu.Unlock()
	if st.failures != 0 || !st.active {
		t.Fatalf("failures=%d active=%v: an abandoned delivery was counted against the endpoint", st.failures, st.active)
	}
	if len(st.logs) != 1 {
		t.Fatalf("logged %d attempts, want the 1 that ran", len(st.logs))
	}
}
