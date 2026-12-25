package smtp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/outbox"
	"github.com/amjaradat01/burnerbyte/internal/realtime"
)

// EventEmailReceived is the outbox event of a stored email, and the name of
// its webhook, audit and realtime events.
const EventEmailReceived = "email.received"

// The effects of an email.received outbox event, in the order they run.
// The email's notification, analytics counts and audit entry are not among
// them: they are database writes, stored in the email's own statement.
const (
	EffectWebhook  = "webhook"
	EffectRealtime = "realtime"
	// EffectAudit is retired: 1.30.0 wrote the audit entry as an effect
	// after the commit. Rows it stored that still name it are completed by
	// the same handler; new rows do not name it.
	EffectAudit = "audit"
)

// emailEventNamespace scopes the event IDs derived from email IDs.
var emailEventNamespace = uuid.MustParse("0d6f1c8e-6a52-4f0e-9a51-3c2b7e94d1a0")

// EmailEventID is the ID of the email.received event of the email emailID:
// the outbox row's, the webhook event's (the body's "id" and the
// X-BurnerByte-Event-ID header) and the audit entry's.
func EmailEventID(emailID uuid.UUID) uuid.UUID {
	return uuid.NewSHA1(emailEventNamespace, emailID[:])
}

// emailReceived is the outbox payload of an email.received event: what its
// effects need, captured when the email is stored, so they do not depend on
// the inbox or assignment still existing when they run.
type emailReceived struct {
	EmailID      uuid.UUID `json:"email_id"`
	InboxID      uuid.UUID `json:"inbox_id"`
	InboxAddress string    `json:"inbox_address"`
	OrgID        uuid.UUID `json:"org_id"`
	UserID       uuid.UUID `json:"user_id"`
	TeamID       uuid.UUID `json:"team_id"`
	From         string    `json:"from"`
	Subject      string    `json:"subject"`
	SizeBytes    int64     `json:"size_bytes"`
	SenderDomain string    `json:"sender_domain"`
	DomainName   string    `json:"domain_name"`
	Hour         int       `json:"hour"`
	// OccurredAt is when the email was received: the webhook's timestamp,
	// the same on every delivery (the row's created_at moves when an
	// administrator retries a dead-lettered event).
	OccurredAt time.Time                  `json:"occurred_at"`
	Realtime   realtime.EmailReceivedData `json:"realtime"`
}

// EventDispatcher queues webhook deliveries of an event with a fixed ID;
// *webhook.Dispatcher implements it.
type EventDispatcher interface {
	DispatchEvent(ctx context.Context, teamID, eventID uuid.UUID, event string, occurredAt time.Time, data any) (<-chan error, error)
}

// EventPublisher puts a realtime event on Redis; *realtime.Publisher
// implements it.
type EventPublisher interface {
	Publish(ctx context.Context, evt realtime.InboxEvent) error
}

func decodeEmailReceived(ev *outbox.Event) (*emailReceived, error) {
	var p emailReceived
	if err := json.Unmarshal(ev.Payload, &p); err != nil {
		return nil, fmt.Errorf("decode %s event %s: %w", ev.Event, ev.ID, err)
	}
	return &p, nil
}

// emailAuditMetadata is the metadata of a received email's audit entry. The
// subject is dropped by the recorder (audit logs keep no content).
func emailAuditMetadata(from, subject string, inboxID uuid.UUID, inboxAddress string) map[string]any {
	return map[string]any{
		"from": from, "subject": subject, "inbox_id": inboxID.String(), "inbox_address": inboxAddress,
	}
}

// registerEmailEffects installs the handler's effects of email.received on
// p: the webhook event and the realtime event, in that order, and the
// retired audit effect for rows stored by 1.30.0.
func (h *Handler) registerEmailEffects(p *outbox.Processor) {
	p.Handle(EventEmailReceived, EffectWebhook, func(ctx context.Context, ev *outbox.Event) (<-chan error, error) {
		if h.webhookDispatcher == nil {
			return nil, nil
		}
		e, err := decodeEmailReceived(ev)
		if err != nil {
			return nil, err
		}
		if e.TeamID == uuid.Nil {
			return nil, nil
		}
		occurred := e.OccurredAt
		if occurred.IsZero() {
			occurred = ev.CreatedAt
		}
		return h.webhookDispatcher.DispatchEvent(ctx, e.TeamID, ev.ID, EventEmailReceived, occurred, map[string]any{
			"email_id": e.EmailID, "inbox_id": e.InboxID, "from": e.From, "subject": e.Subject,
		})
	})
	p.Handle(EventEmailReceived, EffectRealtime, func(ctx context.Context, ev *outbox.Event) (<-chan error, error) {
		e, err := decodeEmailReceived(ev)
		if err != nil {
			return nil, err
		}
		// Metadata only: clients fetch the full email by id. Clients may see
		// the event twice (a redelivery) and ignore an email id they have
		// already announced.
		msg := realtime.Message{Type: EventEmailReceived, Data: e.Realtime}
		if h.publisher != nil {
			err := h.publisher.Publish(ctx, realtime.InboxEvent{
				InboxID: e.InboxID, UserID: e.UserID, OrgID: e.OrgID, SizeBytes: e.SizeBytes,
				SenderDomain: e.SenderDomain, DomainName: e.DomainName, TeamID: e.TeamID, Hour: e.Hour,
				Message: msg, Stored: true,
			})
			if errors.Is(err, realtime.ErrEventTooLarge) {
				return nil, nil // cannot succeed on a retry; logged by Publish
			}
			return nil, err
		}
		if h.hub != nil {
			h.hub.Broadcast(e.InboxID, msg)
		}
		if h.notifHub != nil {
			h.notifHub.Notify(e.UserID, msg)
		}
		return nil, nil
	})
	// Registered last: a 1.30.0 row naming it ran it between the webhook
	// and the realtime event; the order of independent effects does not
	// matter, and the entry is stored once under the event id either way.
	p.HandleRetired(EventEmailReceived, EffectAudit, func(ctx context.Context, ev *outbox.Event) (<-chan error, error) {
		if h.auditRecorder == nil {
			return nil, nil
		}
		e, err := decodeEmailReceived(ev)
		if err != nil {
			return nil, err
		}
		return nil, h.auditRecorder.RecordEvent(ctx, ev.ID, e.OrgID, userPtr(e.UserID), EventEmailReceived, "email", e.EmailID, e.InboxAddress,
			emailAuditMetadata(e.From, e.Subject, e.InboxID, e.InboxAddress))
	})
}

func userPtr(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}
