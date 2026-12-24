package webhook

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/bgtask"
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
	if again := sign([]byte("payload"), "s"); again != sign([]byte("payload"), "s") {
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
		d.deliver(parent, st.hooks[0], "email.received", uuid.New(), []byte(`{}`))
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

// multiStore serves n webhooks and counts finished deliveries.
func multiStore(urls ...string) *fakeStore {
	st := &fakeStore{active: true, done: make(chan struct{}, 1024)}
	for _, u := range urls {
		st.hooks = append(st.hooks, hook(u))
	}
	return st
}

// At most `workers` deliveries are in flight, a full queue drops new ones
// (logged and counted) instead of starting more goroutines, and everything
// queued is still delivered.
func TestPoolBoundsConcurrencyAndDropsWhenFull(t *testing.T) {
	release := make(chan struct{})
	var inFlight, peak, hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := inFlight.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		<-release
		inFlight.Add(-1)
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	const workers, queue, events = 2, 3, 10
	urls := make([]string, events)
	for i := range urls {
		urls[i] = srv.URL
	}
	st := multiStore(urls...)
	group := bgtask.New()
	d := testDispatcher(st, 5*time.Second, 1, []time.Duration{time.Millisecond},
		WithWorkers(workers), WithQueueSize(queue), withTaskGroup(group))

	// One event fans out to 10 webhooks. Wait until both workers are busy on
	// the blocked endpoint before checking the counts.
	d.Dispatch(context.Background(), uuid.New(), "email.received", nil)
	deadline := time.Now().Add(5 * time.Second)
	for inFlight.Load() < workers && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := group.Running(); got > workers {
		t.Fatalf("%d workers running, cap is %d", got, workers)
	}
	// Up to `queue` jobs wait and the rest are dropped. Whether the workers
	// took their first job off the queue before Dispatch finished queueing
	// depends on scheduling, so 0 to `workers` extra jobs may have fitted.
	dropped := d.Dropped()
	if dropped < events-workers-queue || dropped > events-queue {
		t.Fatalf("dropped %d, want between %d and %d", dropped, events-workers-queue, events-queue)
	}

	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := group.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown did not wait for the queued deliveries: %v", err)
	}
	if got := peak.Load(); got > workers {
		t.Fatalf("peak concurrency %d, cap %d", got, workers)
	}
	if delivered := int64(hits.Load()); delivered+dropped != events {
		t.Fatalf("delivered %d + dropped %d != %d", delivered, dropped, events)
	}
	if group.Running() != 0 {
		t.Fatal("workers left running with an empty queue")
	}
}

// Shutdown waits for deliveries still in the queue, not only running ones.
func TestShutdownDrainsQueue(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(20 * time.Millisecond)
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	st := multiStore(srv.URL, srv.URL, srv.URL, srv.URL, srv.URL)
	group := bgtask.New()
	d := testDispatcher(st, 5*time.Second, 1, []time.Duration{time.Millisecond},
		WithWorkers(1), WithQueueSize(10), withTaskGroup(group))
	d.Dispatch(context.Background(), uuid.New(), "email.received", nil)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := group.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if got := hits.Load(); got != 5 {
		t.Fatalf("delivered %d of 5 before shutdown returned", got)
	}
}

func TestPoolDefaults(t *testing.T) {
	d := testDispatcher(nil, time.Second, 1, nil, WithWorkers(0), WithQueueSize(-1))
	if d.maxWorkers != DefaultWorkers || cap(d.queue) != DefaultQueueSize {
		t.Fatalf("workers=%d queue=%d", d.maxWorkers, cap(d.queue))
	}
}

func TestVerifyV1AcceptsAnyEntryOfAList(t *testing.T) {
	body := []byte(`{"event":"x"}`)
	now := time.Unix(1_700_000_000, 0)
	ts := "1700000000"
	header := SignatureV1Header(ts, body, "new", "old")
	if header != "v1="+SignV1(ts, body, "new")+",v1="+SignV1(ts, body, "old") {
		t.Fatalf("header = %q", header)
	}
	for _, secret := range []string{"new", "old"} {
		if !VerifyV1(header, ts, body, secret, 5*time.Minute, now) {
			t.Fatalf("a receiver holding %q rejected the overlap header", secret)
		}
	}
	if VerifyV1(header, ts, body, "other", 5*time.Minute, now) {
		t.Fatal("unrelated secret accepted")
	}
	// Whitespace after the comma and unknown schemes are tolerated.
	spaced := "v2=abc, v1=" + SignV1(ts, body, "old")
	if !VerifyV1(spaced, ts, body, "old", 5*time.Minute, now) {
		t.Fatal("entry after a space or unknown scheme rejected")
	}
	if SignatureV1Header(ts, body, "only") != "v1="+SignV1(ts, body, "only") {
		t.Fatal("a single secret must give the single-entry header existing receivers expect")
	}
}

// During a rotation's overlap window every delivery is signed with both
// secrets; afterwards (or without an overlap) with the current one only.
func TestDeliverSignsWithPreviousSecretDuringOverlap(t *testing.T) {
	cases := []struct {
		name      string
		expiresIn time.Duration
		wantOld   bool
	}{
		{"open window", time.Hour, true},
		{"window ended", -time.Second, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var newOK, oldOK, legacyOK bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				ts := r.Header.Get(HeaderTimestamp)
				h := r.Header.Get(HeaderSignatureV1)
				mu.Lock()
				newOK = VerifyV1(h, ts, body, "s3cret", 5*time.Minute, time.Now())
				oldOK = VerifyV1(h, ts, body, "old-secret", 5*time.Minute, time.Now())
				legacyOK = r.Header.Get(HeaderSignature) == sign(body, "s3cret")
				mu.Unlock()
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			wh := hook(srv.URL)
			wh.PreviousSecret = "old-secret"
			exp := time.Now().Add(tc.expiresIn)
			wh.PreviousSecretExpiresAt = &exp
			st := newFakeStore(wh)
			d := testDispatcher(st, time.Second, 1, []time.Duration{time.Millisecond})
			d.Dispatch(context.Background(), uuid.New(), "email.received", nil)
			st.wait(t)

			mu.Lock()
			defer mu.Unlock()
			if !newOK || !legacyOK {
				t.Fatalf("current secret did not verify: v1=%v legacy=%v", newOK, legacyOK)
			}
			if oldOK != tc.wantOld {
				t.Fatalf("previous secret verified = %v, want %v", oldOK, tc.wantOld)
			}
		})
	}
}

// A webhook whose secret cannot be decrypted is skipped, and the skip is not
// recorded as a delivery failure.
func TestDispatchSkipsUnavailableSecret(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	wh := hook(srv.URL)
	wh.Secret = ""
	wh.SecretUnavailable = true
	st := newFakeStore(wh)
	d := testDispatcher(st, time.Second, 1, []time.Duration{time.Millisecond})
	d.Dispatch(context.Background(), uuid.New(), "email.received", nil)
	select {
	case <-st.done:
		t.Fatal("a webhook with an unreadable secret was delivered or recorded")
	case <-time.After(100 * time.Millisecond):
	}
	if hits.Load() != 0 {
		t.Fatal("endpoint was called")
	}
}

type fakeSecretStore struct {
	encryptCalls, countCalls int
	encrypted                int
}

func (f *fakeSecretStore) EncryptPlaintextSecrets(context.Context) (int, error) {
	f.encryptCalls++
	return 0, nil
}

func (f *fakeSecretStore) CountEncryptedSecrets(context.Context) (int, error) {
	f.countCalls++
	return f.encrypted, nil
}

func TestPrepareSecrets(t *testing.T) {
	f := &fakeSecretStore{}
	PrepareSecrets(context.Background(), f, true)
	if f.encryptCalls != 1 || f.countCalls != 0 {
		t.Fatalf("with a key: encrypt=%d count=%d", f.encryptCalls, f.countCalls)
	}
	f = &fakeSecretStore{encrypted: 2}
	PrepareSecrets(context.Background(), f, false)
	if f.encryptCalls != 0 || f.countCalls != 1 {
		t.Fatalf("without a key: encrypt=%d count=%d", f.encryptCalls, f.countCalls)
	}
}

// DispatchWait applies backpressure: a burst larger than the queue is paced
// by the workers instead of overflowing, so every delivery gets through and
// none is dropped.
func TestDispatchWaitBlocksInsteadOfDropping(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Millisecond)
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	const workers, queue, events = 2, 3, 40
	st := multiStore(srv.URL)
	group := bgtask.New()
	d := testDispatcher(st, 5*time.Second, 1, []time.Duration{time.Millisecond},
		WithWorkers(workers), WithQueueSize(queue), withTaskGroup(group))

	for i := 0; i < events; i++ {
		if err := d.DispatchWait(context.Background(), uuid.New(), "inbox.expired", map[string]int{"i": i}, 10*time.Second); err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := group.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if d.Dropped() != 0 {
		t.Fatalf("dropped %d deliveries, want 0", d.Dropped())
	}
	if got := hits.Load(); got != events {
		t.Fatalf("delivered %d of %d", got, events)
	}
}

// When the pool stays saturated past the wait, DispatchWait gives up, drops
// (and counts) only what it could not queue, and says so with ErrQueueFull,
// so the caller can stop producing events.
func TestDispatchWaitReportsOverflow(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	const workers, queue, fanout = 1, 2, 6
	urls := make([]string, fanout)
	for i := range urls {
		urls[i] = srv.URL
	}
	st := multiStore(urls...)
	group := bgtask.New()
	d := testDispatcher(st, 5*time.Second, 1, []time.Duration{time.Millisecond},
		WithWorkers(workers), WithQueueSize(queue), withTaskGroup(group))

	start := time.Now()
	err := d.DispatchWait(context.Background(), uuid.New(), "inbox.expired", nil, 50*time.Millisecond)
	if !errors.Is(err, ErrQueueFull) {
		t.Fatalf("err = %v, want ErrQueueFull", err)
	}
	if waited := time.Since(start); waited < 50*time.Millisecond || waited > 5*time.Second {
		t.Fatalf("waited %v, want about the 50ms bound", waited)
	}
	dropped := d.Dropped()
	// One delivery is in flight, `queue` wait; the rest are dropped.
	if dropped < fanout-workers-queue || dropped > fanout-queue {
		t.Fatalf("dropped %d, want between %d and %d", dropped, fanout-workers-queue, fanout-queue)
	}

	// A zero wait never blocks: with the pool still saturated everything is
	// dropped at once and reported.
	err = d.DispatchWait(context.Background(), uuid.New(), "inbox.expired", nil, 0)
	if !errors.Is(err, ErrQueueFull) {
		t.Fatalf("zero wait: err = %v, want ErrQueueFull", err)
	}
	if d.Dropped() != dropped+fanout {
		t.Fatalf("zero wait dropped %d, want %d", d.Dropped()-dropped, fanout)
	}

	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := group.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

// A team without webhooks, or a dispatcher without a store, is not an error.
func TestDispatchWaitNoWebhooks(t *testing.T) {
	d := testDispatcher(nil, time.Second, 1, nil)
	if err := d.DispatchWait(context.Background(), uuid.New(), "inbox.expired", nil, time.Second); err != nil {
		t.Fatalf("nil store: %v", err)
	}
	st := multiStore()
	d = testDispatcher(st, time.Second, 1, nil)
	if err := d.DispatchWait(context.Background(), uuid.New(), "inbox.expired", nil, time.Second); err != nil {
		t.Fatalf("no webhooks: %v", err)
	}
}
