package realtime

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

// decoded round-trips an event through JSON, as the subscriber receives it.
func decoded(t *testing.T, evt InboxEvent) InboxEvent {
	t.Helper()
	raw, err := json.Marshal(evt)
	if err != nil {
		t.Fatal(err)
	}
	var out InboxEvent
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNotificationFor_KeepsInbox(t *testing.T) {
	inboxID := uuid.New()
	subj := "Hello"
	evt := decoded(t, InboxEvent{InboxID: inboxID, UserID: uuid.New(), Message: Message{
		Type: "email.received",
		Data: EmailReceivedData{ID: uuid.New(), InboxID: inboxID, FromAddress: "a@example.com", Subject: subj},
	}})
	title, body, got := notificationFor(evt)
	if title != "New email received" || body != "From: a@example.com — Hello" {
		t.Fatalf("title %q body %q", title, body)
	}
	if got == nil || *got != inboxID {
		t.Fatalf("inbox id = %v, want %s", got, inboxID)
	}

	expired := decoded(t, InboxEvent{InboxID: inboxID, Message: Message{
		Type: "inbox.expired", Data: map[string]any{"full_address": "x@example.com", "inbox_id": inboxID},
	}})
	title, body, got = notificationFor(expired)
	if title != "Inbox Expired" || body != "x@example.com" || got == nil || *got != inboxID {
		t.Fatalf("expired: %q %q %v", title, body, got)
	}
}

func TestNotificationFor_NoInbox(t *testing.T) {
	_, body, got := notificationFor(InboxEvent{Message: Message{Type: "email.received"}})
	if got != nil {
		t.Fatalf("an event without an inbox must store none, got %v", got)
	}
	if body != "(no subject)" {
		t.Fatalf("body = %q", body)
	}
}
