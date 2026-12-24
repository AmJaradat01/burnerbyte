package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	ChannelInbox = "bb:inbox"
	ChannelNotif = "bb:notif"
)

// MaxPublishBytes is the largest event the publisher will put on Redis.
// Events are metadata only and normally a few hundred bytes; anything this
// large indicates a caller publishing a full object, which would risk the
// subscriber output-buffer limit and disconnect every API instance.
const MaxPublishBytes = 64 * 1024

type InboxEvent struct {
	InboxID      uuid.UUID `json:"inbox_id"`
	UserID       uuid.UUID `json:"user_id"`
	OrgID        uuid.UUID `json:"org_id"`
	SizeBytes    int64     `json:"size_bytes"`
	SenderDomain string    `json:"sender_domain"`
	DomainName   string    `json:"domain_name"`
	TeamID       uuid.UUID `json:"team_id"`
	Hour         int       `json:"hour"`
	Message      Message   `json:"message"`
	// StreamOnly marks an event for the inbox's live streams alone (a
	// change made through the API, such as a bulk delete, that open views
	// of the inbox should reflect). It is not a user notification and
	// counts toward no statistics.
	StreamOnly bool `json:"stream_only,omitempty"`
	// Stored marks an event whose notification and analytics counts were
	// stored with the data it announces (smtpd stores an email's in the
	// email's transaction). Subscribers only forward it to live clients; an
	// event without it (from an older smtpd) is still recorded by them.
	Stored bool `json:"stored,omitempty"`
}

// ErrEventTooLarge is returned by Publish for an event over MaxPublishBytes.
var ErrEventTooLarge = errors.New("realtime event too large to publish")

// EmailsChangedType is the realtime event published to an inbox's streams
// after emails in it were marked read or unread or deleted through the API.
const EmailsChangedType = "emails.changed"

// EmailsChangedData is the payload of an "emails.changed" event.
type EmailsChangedData struct {
	InboxID  uuid.UUID   `json:"inbox_id"`
	Action   string      `json:"action"`
	EmailIDs []uuid.UUID `json:"email_ids"`
}

// Publisher — used by smtpd to publish events to Redis.
type Publisher struct {
	rdb *redis.Client
}

func NewPublisher(rdb *redis.Client) *Publisher {
	return &Publisher{rdb: rdb}
}

func (p *Publisher) PublishInboxEvent(ctx context.Context, inboxID, userID, orgID uuid.UUID, sizeBytes int64, senderDomain, domainName string, teamID uuid.UUID, hour int, msg Message) {
	evt := InboxEvent{
		InboxID: inboxID, UserID: userID, OrgID: orgID, SizeBytes: sizeBytes,
		SenderDomain: senderDomain, DomainName: domainName, TeamID: teamID, Hour: hour,
		Message: msg,
	}
	if err := p.Publish(ctx, evt); err != nil && !errors.Is(err, ErrEventTooLarge) {
		slog.Error("redis: failed to publish inbox event", "error", err)
	}
}

// Publish puts evt on the inbox channel and returns the error, for a caller
// that retries (the outbox). An event that cannot be encoded or is over
// MaxPublishBytes is logged and reported as ErrEventTooLarge (or the
// encoding error): retrying cannot publish it.
func (p *Publisher) Publish(ctx context.Context, evt InboxEvent) error {
	data, err := json.Marshal(evt)
	if err != nil {
		slog.Error("redis: failed to marshal inbox event", "type", evt.Message.Type, "error", err)
		return fmt.Errorf("encode inbox event: %w", err)
	}
	if len(data) > MaxPublishBytes {
		slog.Error("redis: inbox event too large, not published", "type", evt.Message.Type, "inbox_id", evt.InboxID, "bytes", len(data))
		return ErrEventTooLarge
	}
	if err := p.rdb.Publish(ctx, ChannelInbox, data).Err(); err != nil {
		return fmt.Errorf("publish inbox event: %w", err)
	}
	return nil
}

// PublishInboxChange sends msg to the live streams of inboxID on every API
// instance. Unlike PublishInboxEvent it creates no notification and updates
// no counters.
func (p *Publisher) PublishInboxChange(ctx context.Context, inboxID uuid.UUID, msg Message) {
	data, err := json.Marshal(InboxEvent{InboxID: inboxID, Message: msg, StreamOnly: true})
	if err != nil {
		slog.Error("redis: failed to marshal inbox change", "type", msg.Type, "error", err)
		return
	}
	if len(data) > MaxPublishBytes {
		slog.Error("redis: inbox change too large, not published", "type", msg.Type, "inbox_id", inboxID, "bytes", len(data))
		return
	}
	if err := p.rdb.Publish(ctx, ChannelInbox, data).Err(); err != nil {
		slog.Error("redis: failed to publish inbox change", "error", err)
	}
}

// NotificationPersister is the interface the bridge needs to persist notifications.
type NotificationPersister interface {
	Create(ctx context.Context, userID uuid.UUID, typ, title, message string, inboxID *uuid.UUID) error
}

// CounterPersister is the interface the bridge needs to increment analytics counters.
type CounterPersister interface {
	IncrementEmail(ctx context.Context, orgID uuid.UUID, sizeBytes int64) error
	UpsertDailyStat(ctx context.Context, orgID uuid.UUID, emailsReceived, inboxesCreated int, storageBytes int64) error
	UpsertHourlyStat(ctx context.Context, orgID uuid.UUID, hour int) error
	UpsertDomainStat(ctx context.Context, orgID uuid.UUID, domainName string) error
	UpsertSenderDomainStat(ctx context.Context, orgID uuid.UUID, senderDomain string) error
	UpsertDailyTeamStat(ctx context.Context, teamID uuid.UUID, emailsReceived, inboxesCreated int, storageBytes int64) error
	IncrementTeamEmail(ctx context.Context, teamID uuid.UUID, sizeBytes int64) error
	AddActivity(ctx context.Context, at time.Time, orgID, teamID uuid.UUID, emailsReceived, inboxesCreated int, storageBytes int64) error
}

// notificationFor builds the stored notification for an inbox event: its
// title, its message and the inbox it is about (nil when the event names
// none), so a saved notification can link to the inbox like a live one.
func notificationFor(evt InboxEvent) (title, body string, inboxID *uuid.UUID) {
	m, _ := evt.Message.Data.(map[string]interface{})
	switch evt.Message.Type {
	case "email.received":
		from, _ := m["from_address"].(string)
		subj, _ := m["subject"].(string)
		title, body = EmailNotification(from, subj)
	case "inbox.expired":
		title = "Inbox Expired"
		if s, ok := m["full_address"].(string); ok {
			body = s
		} else {
			body = "An inbox has expired"
		}
	default:
		title = evt.Message.Type
		body, _ = m["full_address"].(string)
	}
	if evt.InboxID != uuid.Nil {
		id := evt.InboxID
		inboxID = &id
	}
	return title, body, inboxID
}

// EmailNotification is the stored notification's title and message for a
// received email.
func EmailNotification(from, subject string) (title, body string) {
	if subject == "" {
		subject = "(no subject)"
	}
	if from != "" {
		return "New email received", "From: " + from + " — " + subject
	}
	return "New email received", subject
}

// Subscribe — used by API server to receive events and forward to hubs.
func Subscribe(ctx context.Context, rdb *redis.Client, hub *Hub, notifHub *NotifHub, notifRepo NotificationPersister, counterRepo CounterPersister) {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}
			sub := rdb.Subscribe(ctx, ChannelInbox)
			ch := sub.Channel()
			for msg := range ch {
				var evt InboxEvent
				if err := json.Unmarshal([]byte(msg.Payload), &evt); err != nil {
					slog.Error("redis: failed to unmarshal inbox event", "error", err)
					continue
				}
				if hub != nil {
					hub.Broadcast(evt.InboxID, evt.Message)
				}
				if evt.StreamOnly {
					continue
				}
				if notifHub != nil {
					notifHub.Notify(evt.UserID, evt.Message)
				}
				if evt.Stored {
					// Its notification and counts were stored with the
					// email; every replica receives the event, and
					// recording them here would count it once per replica.
					continue
				}
				if notifRepo != nil {
					title, body, inboxID := notificationFor(evt)
					if err := notifRepo.Create(ctx, evt.UserID, evt.Message.Type, title, body, inboxID); err != nil {
						slog.Error("failed to persist notification", "error", err)
					}
				}
				if counterRepo != nil && evt.Message.Type == "email.received" && evt.OrgID != uuid.Nil {
					if err := counterRepo.IncrementEmail(ctx, evt.OrgID, evt.SizeBytes); err != nil {
						slog.Error("failed to increment email counter", "error", err)
					}
					if err := counterRepo.UpsertDailyStat(ctx, evt.OrgID, 1, 0, evt.SizeBytes); err != nil {
						slog.Error("failed to upsert daily stat", "error", err)
					}
					// The org's (and team's) quarter-hour bucket for the
					// analytics range view; TeamID is Nil for org-only inboxes.
					if err := counterRepo.AddActivity(ctx, time.Now(), evt.OrgID, evt.TeamID, 1, 0, evt.SizeBytes); err != nil {
						slog.Error("failed to add activity bucket", "error", err)
					}
					if evt.Hour >= 0 {
						if err := counterRepo.UpsertHourlyStat(ctx, evt.OrgID, evt.Hour); err != nil {
							slog.Error("failed to upsert hourly stat", "error", err)
						}
					}
					if evt.DomainName != "" {
						if err := counterRepo.UpsertDomainStat(ctx, evt.OrgID, evt.DomainName); err != nil {
							slog.Error("failed to upsert domain stat", "error", err)
						}
					}
					if evt.SenderDomain != "" {
						if err := counterRepo.UpsertSenderDomainStat(ctx, evt.OrgID, evt.SenderDomain); err != nil {
							slog.Error("failed to upsert sender domain stat", "error", err)
						}
					}
					if evt.TeamID != uuid.Nil {
						if err := counterRepo.IncrementTeamEmail(ctx, evt.TeamID, evt.SizeBytes); err != nil {
							slog.Error("failed to increment team email counter", "error", err)
						}
						if err := counterRepo.UpsertDailyTeamStat(ctx, evt.TeamID, 1, 0, evt.SizeBytes); err != nil {
							slog.Error("failed to upsert daily team stat", "error", err)
						}
					}
				}
			}
			// Channel closed — Redis disconnected
			_ = sub.Close()
			slog.Warn("redis subscription lost, reconnecting in 5s")
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}()
}
