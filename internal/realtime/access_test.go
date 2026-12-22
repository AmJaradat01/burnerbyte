package realtime

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/auth"
)

func TestSocketSubject_Matches(t *testing.T) {
	s := SocketSubject{UserID: uuid.New(), Family: uuid.New(), InboxID: uuid.New(), TeamID: uuid.New(), OrgID: uuid.New()}
	yes := []auth.AccessChange{
		{UserID: s.UserID}, {Family: s.Family}, {InboxID: s.InboxID},
		{TeamID: s.TeamID}, {OrgID: s.OrgID}, {All: true},
		{UserID: uuid.New(), TeamID: s.TeamID},
	}
	for _, c := range yes {
		if !s.Matches(c) {
			t.Errorf("%+v should select %+v", c, s)
		}
	}
	no := []auth.AccessChange{{UserID: uuid.New()}, {APIKeyID: uuid.New()}, {}}
	for _, c := range no {
		if s.Matches(c) {
			t.Errorf("%+v must not select %+v", c, s)
		}
	}
	// A socket with no API key is not selected by the nil key id.
	if (SocketSubject{UserID: uuid.New()}).Matches(auth.AccessChange{APIKeyID: uuid.Nil, Family: uuid.Nil}) {
		t.Error("nil fields must never match")
	}
}

func waitKick(t *testing.T, ch <-chan struct{}, want bool) {
	t.Helper()
	select {
	case <-ch:
		if !want {
			t.Fatal("unexpected wake-up")
		}
	case <-time.After(3 * time.Second):
		if want {
			t.Fatal("no wake-up")
		}
	}
}

func TestAccessRegistry_WakesOnlySelectedSockets(t *testing.T) {
	r := NewAccessRegistry()
	a, b := uuid.New(), uuid.New()
	kickA, stopA := r.Watch(SocketSubject{UserID: a})
	kickB, stopB := r.Watch(SocketSubject{UserID: b})
	defer stopB()

	r.Notify(auth.AccessChange{UserID: a})
	r.Notify(auth.AccessChange{UserID: a}) // coalesces, never blocks
	waitKick(t, kickA, true)
	select {
	case <-kickB:
		t.Fatal("another user's socket was woken")
	default:
	}

	r.Notify(auth.AccessChange{All: true})
	waitKick(t, kickA, true)
	waitKick(t, kickB, true)

	stopA()
	stopA()
	if r.Len() != 1 {
		t.Fatalf("Len = %d after stop", r.Len())
	}
}

// A change published on one instance reaches the sockets of another.
func TestAccessPublisher_ReachesOtherInstances(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	regA, regB := NewAccessRegistry(), NewAccessRegistry()
	pubA, pubB := NewAccessPublisher(rdb, regA), NewAccessPublisher(rdb, regB)
	pubA.Subscribe(ctx)
	pubB.Subscribe(ctx)
	time.Sleep(100 * time.Millisecond) // let the subscriptions register

	key := uuid.New()
	kickA, stopA := regA.Watch(SocketSubject{APIKeyID: key})
	defer stopA()
	kickB, stopB := regB.Watch(SocketSubject{APIKeyID: key})
	defer stopB()

	pubA.AccessChanged(ctx, auth.AccessChange{APIKeyID: key})
	waitKick(t, kickA, true) // applied locally at once
	waitKick(t, kickB, true) // and on the other instance through Redis
}
