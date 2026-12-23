package realtime

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type recordingNotifs struct {
	mu sync.Mutex
	n  int
}

func (r *recordingNotifs) Create(context.Context, uuid.UUID, string, string, string, *uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n++
	return nil
}

func (r *recordingNotifs) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n
}

// A stream-only change reaches the inbox's sockets on every instance but is
// neither a user notification nor a stored one.
func TestPublishInboxChange_StreamOnly(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	hub, notifHub, notifs := NewHub(), NewNotifHub(), &recordingNotifs{}
	Subscribe(ctx, rdb, hub, notifHub, notifs, nil)
	time.Sleep(100 * time.Millisecond)

	inbox, user := uuid.New(), uuid.New()
	client := &Client{InboxID: inbox, UserID: user, Send: make(chan []byte, 4)}
	if !hub.Register(client) {
		t.Fatal("register")
	}
	emailID := uuid.New()
	NewPublisher(rdb).PublishInboxChange(ctx, inbox, Message{Type: EmailsChangedType,
		Data: EmailsChangedData{InboxID: inbox, Action: "delete", EmailIDs: []uuid.UUID{emailID}}})

	select {
	case raw := <-client.Send:
		var got struct {
			Type string            `json:"type"`
			Data EmailsChangedData `json:"data"`
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got.Type != EmailsChangedType || got.Data.Action != "delete" || len(got.Data.EmailIDs) != 1 || got.Data.EmailIDs[0] != emailID {
			t.Fatalf("event: %s", raw)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the inbox socket did not receive the change")
	}
	time.Sleep(100 * time.Millisecond)
	if notifs.count() != 0 {
		t.Fatalf("a stream-only change created %d notifications", notifs.count())
	}
}
