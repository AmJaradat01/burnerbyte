package realtime

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/testutil/redistest"
)

type recordingPersister struct {
	mu       sync.Mutex
	notified []uuid.UUID // user ids
	counted  []uuid.UUID // org ids
}

func (r *recordingPersister) Create(_ context.Context, userID uuid.UUID, _, _, _ string, _ *uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.notified = append(r.notified, userID)
	return nil
}

func (r *recordingPersister) IncrementEmail(_ context.Context, orgID uuid.UUID, _ int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.counted = append(r.counted, orgID)
	return nil
}
func (r *recordingPersister) UpsertDailyStat(context.Context, uuid.UUID, int, int, int64) error {
	return nil
}
func (r *recordingPersister) UpsertHourlyStat(context.Context, uuid.UUID, int) error { return nil }
func (r *recordingPersister) UpsertDomainStat(context.Context, uuid.UUID, string) error {
	return nil
}
func (r *recordingPersister) UpsertSenderDomainStat(context.Context, uuid.UUID, string) error {
	return nil
}
func (r *recordingPersister) UpsertDailyTeamStat(context.Context, uuid.UUID, int, int, int64) error {
	return nil
}
func (r *recordingPersister) IncrementTeamEmail(context.Context, uuid.UUID, int64) error {
	return nil
}
func (r *recordingPersister) AddActivity(context.Context, time.Time, uuid.UUID, uuid.UUID, int, int, int64) error {
	return nil
}

func (r *recordingPersister) users() []uuid.UUID {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]uuid.UUID(nil), r.notified...)
}

// An event marked Stored (smtpd stored its notification and counts with the
// email) is only forwarded: the api's subscriber, which runs on every
// replica, must not record it again. An unmarked event, from an older
// smtpd, is still recorded.
func TestSubscribeDoesNotRecordStoredEvents(t *testing.T) {
	rdb := redistest.Client(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := &recordingPersister{}
	Subscribe(ctx, rdb, nil, nil, rec, rec)
	pub := NewPublisher(rdb)

	event := func(user uuid.UUID, stored bool) InboxEvent {
		return InboxEvent{InboxID: uuid.New(), UserID: user, OrgID: uuid.New(), SizeBytes: 1, Hour: 3, Stored: stored,
			Message: Message{Type: "email.received", Data: EmailReceivedData{ID: uuid.New(), Subject: "s"}}}
	}
	waitFor := func(user uuid.UUID) []uuid.UUID {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			u := rec.users()
			for _, id := range u {
				if id == user {
					return u
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("subscriber never recorded the event for %s", user)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	// Wait until the subscription is live: a probe gets through.
	probe := uuid.New()
	deadline := time.Now().Add(5 * time.Second)
	for len(rec.users()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("subscription never received the probe")
		}
		if err := pub.Publish(ctx, event(probe, false)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	stored, legacy := uuid.New(), uuid.New()
	if err := pub.Publish(ctx, event(stored, true)); err != nil {
		t.Fatal(err)
	}
	if err := pub.Publish(ctx, event(legacy, false)); err != nil {
		t.Fatal(err)
	}
	// Events arrive in order: once the later, unmarked one is recorded,
	// the stored one has been handled.
	users := waitFor(legacy)
	for _, u := range users {
		if u == stored {
			t.Fatal("a stored event's notification was recorded again by the subscriber")
		}
	}
	rec.mu.Lock()
	counted := len(rec.counted)
	rec.mu.Unlock()
	if counted != len(users) {
		t.Fatalf("counted %d events, recorded %d notifications: a stored event was counted", counted, len(users))
	}
}

// Publish reports Redis failures, so the outbox can retry them.
func TestPublishReportsFailure(t *testing.T) {
	rdb := redistest.Client(t)
	pub := NewPublisher(rdb)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := pub.Publish(ctx, InboxEvent{InboxID: uuid.New(), Message: Message{Type: "x"}}); err == nil {
		t.Fatal("Publish on a cancelled context reported success")
	}
	big := InboxEvent{Message: Message{Type: "x", Data: string(make([]byte, MaxPublishBytes+1))}}
	if err := pub.Publish(context.Background(), big); err != ErrEventTooLarge {
		t.Fatalf("oversized event: %v, want ErrEventTooLarge", err)
	}
}
