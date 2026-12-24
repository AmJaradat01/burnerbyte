package outbox

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/bgtask"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// settleCall is one settlement of a row, or (done) its marking as done
// once every effect succeeded.
type settleCall struct {
	id   uuid.UUID
	s    postgres.OutboxSettlement
	done bool
}

type fakeStore struct {
	mu      sync.Mutex
	claim   []Event
	settled []settleCall
	signal  chan struct{}
}

func newFakeStore() *fakeStore { return &fakeStore{signal: make(chan struct{}, 16)} }

func (f *fakeStore) Claim(_ context.Context, _ time.Time, _ time.Duration, limit int) ([]Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := min(limit, len(f.claim))
	out := f.claim[:n]
	f.claim = f.claim[n:]
	return out, nil
}

func (f *fakeStore) Settle(_ context.Context, id uuid.UUID, s postgres.OutboxSettlement) error {
	f.mu.Lock()
	f.settled = append(f.settled, settleCall{id: id, s: s})
	f.mu.Unlock()
	f.signal <- struct{}{}
	return nil
}

func (f *fakeStore) Complete(_ context.Context, ids []uuid.UUID, now time.Time) error {
	f.mu.Lock()
	for _, id := range ids {
		f.settled = append(f.settled, settleCall{id: id, s: postgres.OutboxSettlement{Now: now}, done: true})
	}
	f.mu.Unlock()
	for range ids {
		f.signal <- struct{}{}
	}
	return nil
}

func (f *fakeStore) calls() []settleCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]settleCall(nil), f.settled...)
}

func (f *fakeStore) waitSettled(t *testing.T, n int) []settleCall {
	t.Helper()
	for len(f.calls()) < n {
		select {
		case <-f.signal:
		case <-time.After(5 * time.Second):
			t.Fatalf("%d settlements, want %d", len(f.calls()), n)
		}
	}
	return f.calls()
}

func syncEffect(log *[]string, mu *sync.Mutex, name string, err error) Effect {
	return func(context.Context, *Event) (<-chan error, error) {
		mu.Lock()
		*log = append(*log, name)
		mu.Unlock()
		return nil, err
	}
}

func newTestProcessor(st Store) (*Processor, *time.Time) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	p := New(st, Config{Lease: time.Minute, MaxAge: time.Hour})
	p.SetClock(func() time.Time { return now })
	p.tasks = bgtask.New()
	return p, &now
}

func event(p *Processor, name string) *Event {
	ev, err := p.NewEvent(uuid.New(), name, uuid.New(), nil, map[string]string{"k": "v"})
	if err != nil {
		panic(err)
	}
	return ev
}

func TestRunPerformsEffectsInOrderAndCompletes(t *testing.T) {
	st := newFakeStore()
	p, now := newTestProcessor(st)
	var mu sync.Mutex
	var ran []string
	for _, n := range []string{"a", "b", "c"} {
		p.Handle("e", n, syncEffect(&ran, &mu, n, nil))
	}
	ev := event(p, "e")
	if got := ev.Pending; len(got) != 3 || got[0] != "a" || got[2] != "c" {
		t.Fatalf("new event pending %v", got)
	}
	if !ev.NextAttemptAt.Equal(now.Add(time.Minute)) || ev.Attempts != 1 {
		t.Fatalf("a new event is leased to its creator: next %s attempts %d", ev.NextAttemptAt, ev.Attempts)
	}
	ev.Pending = []string{"c", "a", "b"} // stored order does not matter
	if err := p.Run(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	if len(ran) != 3 || ran[0] != "a" || ran[1] != "b" || ran[2] != "c" {
		t.Fatalf("ran %v, want registration order", ran)
	}
	// A row whose effects all succeeded is marked done in the background,
	// batched with others.
	calls := st.waitSettled(t, 1)
	if len(calls) != 1 || !calls[0].done || calls[0].id != ev.ID {
		t.Fatalf("settlements %+v", calls)
	}
}

func TestRunFailureReschedulesWithBackoff(t *testing.T) {
	st := newFakeStore()
	p, now := newTestProcessor(st)
	var mu sync.Mutex
	var ran []string
	p.Handle("e", "ok", syncEffect(&ran, &mu, "ok", nil))
	p.Handle("e", "bad", syncEffect(&ran, &mu, "bad", errors.New("redis down")))
	p.Handle("e", "panics", func(context.Context, *Event) (<-chan error, error) { panic("boom") })
	ev := event(p, "e")
	ev.Pending = append(ev.Pending, "unregistered")
	ev.Attempts = 3
	if err := p.Run(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	c := st.calls()
	if len(c) != 1 {
		t.Fatalf("settlements %+v", c)
	}
	s := c[0].s
	if len(s.Completed) != 1 || s.Completed[0] != "ok" {
		t.Fatalf("completed %v", s.Completed)
	}
	if !s.Reschedule || !s.NextAttempt.Equal(now.Add(Backoff(3))) {
		t.Fatalf("reschedule %v at %s, want now + %s", s.Reschedule, s.NextAttempt, Backoff(3))
	}
	for _, want := range []string{"bad: redis down", "panics: panic: boom", "unregistered: no handler"} {
		if !strings.Contains(s.Error, want) {
			t.Fatalf("error %q lacks %q", s.Error, want)
		}
	}
	if !s.DeadBefore.Equal(now.Add(-time.Hour)) {
		t.Fatalf("dead before %s", s.DeadBefore)
	}
}

// An asynchronous effect: the synchronous ones are recorded at once without
// giving up the lease; the row settles when the background effect reports.
func TestRunAsyncEffectSettlesWhenItFinishes(t *testing.T) {
	st := newFakeStore()
	p, _ := newTestProcessor(st)
	result := make(chan error, 1)
	p.Handle("e", "hook", func(context.Context, *Event) (<-chan error, error) { return result, nil })
	var mu sync.Mutex
	var ran []string
	p.Handle("e", "audit", syncEffect(&ran, &mu, "audit", nil))
	ev := event(p, "e")
	if err := p.Run(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	c := st.waitSettled(t, 1)
	if len(c[0].s.Completed) != 1 || c[0].s.Completed[0] != "audit" || c[0].s.Reschedule {
		t.Fatalf("first settlement %+v: want audit done, lease kept", c[0].s)
	}
	result <- nil
	c = st.waitSettled(t, 2)
	if !c[1].done || c[1].id != ev.ID {
		t.Fatalf("second settlement %+v: want the row marked done", c[1])
	}

	// A background failure reschedules.
	result2 := make(chan error, 1)
	p.Handle("f", "hook", func(context.Context, *Event) (<-chan error, error) { return result2, nil })
	ev2 := event(p, "f")
	if err := p.Run(context.Background(), ev2); err != nil {
		t.Fatal(err)
	}
	result2 <- errors.New("shutdown cut it short")
	c = st.waitSettled(t, 3)
	if !c[2].s.Reschedule || len(c[2].s.Completed) != 0 {
		t.Fatalf("failed background effect: %+v", c[2].s)
	}
}

// Shutting down while a background effect runs records nothing: the row
// keeps its lease and is claimed again later.
func TestRunAsyncShutdownLeavesRowLeased(t *testing.T) {
	st := newFakeStore()
	p, _ := newTestProcessor(st)
	never := make(chan error)
	p.Handle("e", "hook", func(context.Context, *Event) (<-chan error, error) { return never, nil })
	if err := p.Run(context.Background(), event(p, "e")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_ = p.tasks.Shutdown(ctx)
	if n := len(st.calls()); n != 0 {
		t.Fatalf("%d settlements after shutdown, want none", n)
	}
}

func TestHooksStopTheRunWithoutRecording(t *testing.T) {
	st := newFakeStore()
	p, _ := newTestProcessor(st)
	var mu sync.Mutex
	var ran []string
	p.Handle("e", "a", syncEffect(&ran, &mu, "a", nil))
	p.Handle("e", "b", syncEffect(&ran, &mu, "b", nil))
	crash := errors.New("crash")
	p.SetHooks(Hooks{AfterEffect: func(_ *Event, effect string) error {
		if effect == "a" {
			return crash
		}
		return nil
	}})
	if err := p.Run(context.Background(), event(p, "e")); !errors.Is(err, crash) {
		t.Fatalf("Run: %v", err)
	}
	if len(ran) != 1 || len(st.calls()) != 0 {
		t.Fatalf("ran %v, settled %d: the run must stop after a, recording nothing", ran, len(st.calls()))
	}
	p.SetHooks(Hooks{BeforeSettle: func(*Event) error { return crash }})
	if err := p.Run(context.Background(), event(p, "e")); !errors.Is(err, crash) {
		t.Fatalf("Run: %v", err)
	}
	if len(ran) != 3 || len(st.calls()) != 0 {
		t.Fatalf("ran %v, settled %d", ran, len(st.calls()))
	}
}

func TestDrainRunsClaimedEvents(t *testing.T) {
	st := newFakeStore()
	p, _ := newTestProcessor(st)
	p.cfg.BatchSize = 2
	var mu sync.Mutex
	var ran []string
	p.Handle("e", "a", syncEffect(&ran, &mu, "a", nil))
	for i := 0; i < 3; i++ {
		st.claim = append(st.claim, *event(p, "e"))
	}
	n, err := p.Drain(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("drain: %d, %v", n, err)
	}
	n, _ = p.Drain(context.Background())
	if n != 1 || len(ran) != 3 {
		t.Fatalf("second drain %d, ran %d", n, len(ran))
	}
	for _, c := range st.waitSettled(t, 3) {
		if !c.done {
			t.Fatalf("settlement %+v: want every row marked done", c)
		}
	}
}

func TestStartStopsWithContext(t *testing.T) {
	st := newFakeStore()
	p, _ := newTestProcessor(st)
	p.cfg.Interval = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Start(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return after its context ended")
	}
}

func TestBackoff(t *testing.T) {
	want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second}
	for i, w := range want {
		if got := Backoff(i + 1); got != w {
			t.Fatalf("Backoff(%d) = %s, want %s", i+1, got, w)
		}
	}
	if Backoff(0) != BaseBackoff || Backoff(50) != MaxBackoff {
		t.Fatal("backoff bounds")
	}
}

func TestNilStoreRunsWithoutRecording(t *testing.T) {
	p := New(nil, Config{})
	var mu sync.Mutex
	var ran []string
	p.Handle("e", "a", syncEffect(&ran, &mu, "a", nil))
	if err := p.Run(context.Background(), event(p, "e")); err != nil || len(ran) != 1 {
		t.Fatalf("run without a store: %v, ran %v", err, ran)
	}
	if n, err := p.Drain(context.Background()); n != 0 || err != nil {
		t.Fatalf("drain without a store: %d, %v", n, err)
	}
}
