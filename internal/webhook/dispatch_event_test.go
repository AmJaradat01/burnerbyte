package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/bgtask"
)

type seenRequest struct {
	eventID, deliveryID string
	body                []byte
}

func recordingServer(t *testing.T, status int) (*httptest.Server, func() []seenRequest) {
	t.Helper()
	var mu sync.Mutex
	var seen []seenRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, seenRequest{r.Header.Get(HeaderEventID), r.Header.Get(HeaderDeliveryID), body})
		mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []seenRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]seenRequest(nil), seen...)
	}
}

func waitResult(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("DispatchEvent result never arrived")
		return nil
	}
}

// Dispatching the same outbox event twice (a redelivery after a crash) sends
// an identical body with the same event id and delivery id, so receivers can
// de-duplicate; the result channel reports each run's completion.
func TestDispatchEventRedeliveryIsIdentical(t *testing.T) {
	srv, seen := recordingServer(t, http.StatusOK)
	st := multiStore(srv.URL, srv.URL)
	d := testDispatcher(st, 5*time.Second, 1, []time.Duration{time.Millisecond}, withTaskGroup(bgtask.New()))
	eventID := uuid.New()
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	data := map[string]any{"email_id": uuid.New()}

	for run := 0; run < 2; run++ {
		ch, err := d.DispatchEvent(context.Background(), uuid.New(), eventID, "email.received", at, data)
		if err != nil {
			t.Fatal(err)
		}
		if err := waitResult(t, ch); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
	}
	got := seen()
	if len(got) != 4 {
		t.Fatalf("%d requests, want 2 webhooks x 2 runs", len(got))
	}
	byDelivery := map[string][]seenRequest{}
	for _, r := range got {
		if r.eventID != eventID.String() {
			t.Fatalf("%s = %q, want the event id %s", HeaderEventID, r.eventID, eventID)
		}
		byDelivery[r.deliveryID] = append(byDelivery[r.deliveryID], r)
		var p EventPayload
		if err := json.Unmarshal(r.body, &p); err != nil {
			t.Fatal(err)
		}
		if p.ID != eventID || !p.Timestamp.Equal(at) {
			t.Fatalf("body id %s timestamp %s, want %s and %s", p.ID, p.Timestamp, eventID, at)
		}
	}
	if len(byDelivery) != 2 {
		t.Fatalf("delivery ids %v: want one per webhook, stable across runs", byDelivery)
	}
	for id, reqs := range byDelivery {
		if len(reqs) != 2 || string(reqs[0].body) != string(reqs[1].body) {
			t.Fatalf("delivery %s: the redelivery differs from the first copy", id)
		}
	}
	for _, h := range st.hooks {
		if _, ok := byDelivery[DeliveryID(eventID, h.ID)]; !ok {
			t.Fatalf("no delivery with id %s", DeliveryID(eventID, h.ID))
		}
	}
}

// An endpoint that fails every attempt still completes the event: the
// failure is the webhook's (logged, counted towards auto-disable), not a
// reason to re-send the event to every webhook of the team.
func TestDispatchEventExhaustedAttemptsComplete(t *testing.T) {
	srv, _ := recordingServer(t, http.StatusInternalServerError)
	st := multiStore(srv.URL)
	d := testDispatcher(st, 5*time.Second, 1, []time.Duration{time.Millisecond}, withTaskGroup(bgtask.New()))
	ch, err := d.DispatchEvent(context.Background(), uuid.New(), uuid.New(), "email.received", time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := waitResult(t, ch); err != nil {
		t.Fatalf("exhausted delivery reported %v, want completion", err)
	}
}

// No webhooks: nothing queued, nil channel, no error.
func TestDispatchEventNoWebhooks(t *testing.T) {
	st := multiStore()
	d := testDispatcher(st, time.Second, 1, nil)
	ch, err := d.DispatchEvent(context.Background(), uuid.New(), uuid.New(), "email.received", time.Now(), nil)
	if ch != nil || err != nil {
		t.Fatalf("got %v, %v; want nil, nil", ch, err)
	}
}

// A full queue is reported as an error, so the outbox retries the event.
func TestDispatchEventQueueFull(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	defer close(release)
	st := multiStore(srv.URL, srv.URL, srv.URL, srv.URL)
	d := testDispatcher(st, 5*time.Second, 1, []time.Duration{time.Millisecond},
		WithWorkers(1), WithQueueSize(1), withTaskGroup(bgtask.New()))
	_, err := d.DispatchEvent(context.Background(), uuid.New(), uuid.New(), "email.received", time.Now(), nil)
	if !errors.Is(err, ErrQueueFull) {
		t.Fatalf("err = %v, want ErrQueueFull", err)
	}
}

// A delivery cut short by shutdown did not finish: the result is an error.
func TestDispatchEventShutdownReportsUnfinished(t *testing.T) {
	srv, _ := recordingServer(t, http.StatusInternalServerError)
	st := multiStore(srv.URL)
	group := bgtask.New()
	d := testDispatcher(st, 5*time.Second, 3, []time.Duration{time.Hour}, withTaskGroup(group))
	ch, err := d.DispatchEvent(context.Background(), uuid.New(), uuid.New(), "email.received", time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_ = group.Shutdown(ctx) // gives up waiting and cancels the delivery's context
	if err := waitResult(t, ch); err == nil {
		t.Fatal("a delivery abandoned at shutdown reported completion")
	}
}
