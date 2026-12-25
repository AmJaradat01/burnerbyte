package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/realtime"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/webhook"
)

// AttachmentCleaner deletes attachments for an email.
//
// Deprecated: storage objects are now removed through storage_deletion_queue
// (see StorageDeletionJob); CleanupJob no longer calls it.
type AttachmentCleaner interface {
	DeleteByEmail(ctx context.Context, emailID uuid.UUID) error
}

// WebhookDispatcher dispatches a webhook event to a team's subscribers,
// waiting up to maxWait for room in the delivery queue. *webhook.Dispatcher
// implements it; an error wrapping webhook.ErrQueueFull means deliveries were
// dropped because the queue stayed full.
type WebhookDispatcher interface {
	DispatchWait(ctx context.Context, teamID uuid.UUID, event string, data any, maxWait time.Duration) error
}

// ExpiredInboxDeleter removes expired inboxes in batches and returns the rows
// it removed. *postgres.InboxRepo implements it.
type ExpiredInboxDeleter interface {
	DeleteExpiredBatch(ctx context.Context, limit int) ([]domain.Inbox, error)
}

// Inbox expiry pacing. Each batch is deleted in one short transaction that
// never waits for a lock (see postgres.InboxRepo.DeleteExpiredBatch) and its
// events emitted before the next is taken, so a mass expiry (a forced domain delete,
// a demo flood) never holds more than one batch of events at a time. The
// webhook dispatch for one batch may wait up to expiryDispatchBudget in total
// for room in the delivery queue; when the queue stays full the worker stops
// deleting and leaves the remaining expired inboxes for its next run, where
// they are still found, rather than dropping their events.
const (
	expiryBatchSize      = 500
	expiryDispatchBudget = 2 * time.Minute
)

// ExpiryAuditRecorder records a system-initiated audit entry (nil actor).
type ExpiryAuditRecorder interface {
	RecordWithName(ctx context.Context, orgID uuid.UUID, actorID *uuid.UUID, action, resourceType string, resourceID uuid.UUID, resourceName string, metadata any)
}

// InboxEventPublisher publishes a realtime inbox event. Going through the
// realtime bridge drives both the live notification push and the persisted
// notification row, the same way email.received does.
type InboxEventPublisher interface {
	PublishInboxEvent(ctx context.Context, inboxID, userID, orgID uuid.UUID, sizeBytes int64, senderDomain, domainName string, teamID uuid.UUID, hour int, msg realtime.Message)
}

func CleanupJob(inboxRepo ExpiredInboxDeleter, emailRepo *postgres.EmailRepo, attachmentCleaner AttachmentCleaner, sessionRepo *postgres.SessionRepo, resetRepo *postgres.PasswordResetRepo, apikeyRepo *postgres.APIKeyRepo, dispatcher WebhookDispatcher, auditRec ExpiryAuditRecorder, publisher InboxEventPublisher) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		// Delete expired emails. Their attachment rows go with them through
		// ON DELETE CASCADE, and the AFTER DELETE trigger on attachments
		// queues every storage key in storage_deletion_queue for the
		// storage_deletion job — the same path every other cascade (inbox,
		// domain, team, org deletion) takes. Calling DeleteByEmail here was
		// a no-op: by then the cascade had already removed the rows it
		// looks for, which is how the objects leaked.
		_ = attachmentCleaner // retained for signature compatibility
		//
		// Every step runs even if an earlier one fails, and the errors are
		// returned together, so the manager reports a step stopped by the
		// worker statement timeout as such (each step deletes in batches
		// and commits as it goes, so the next run carries on from there).
		var errs []error
		n, err := emailRepo.DeleteExpired(ctx)
		if n > 0 {
			slog.Info("cleanup: expired emails deleted (attachment objects queued for deletion)", "count", n)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("expired emails: %w", err))
		}

		// Delete expired inboxes in batches and announce exactly the rows
		// each batch removed.
		if n, err := expireInboxes(ctx, inboxRepo, expiryBatchSize, expiryDispatchBudget, dispatcher, auditRec, publisher); err != nil {
			errs = append(errs, fmt.Errorf("expired inboxes (%d deleted before the error): %w", n, err))
		} else if n > 0 {
			slog.Info("cleanup: expired inboxes deleted, inbox.expired emitted", "count", n)
		}

		// Clean expired sessions
		if sessionRepo != nil {
			if n, err := sessionRepo.DeleteExpired(ctx); err != nil {
				errs = append(errs, fmt.Errorf("expired sessions: %w", err))
			} else if n > 0 {
				slog.Info("cleanup: expired sessions deleted", "count", n)
			}
		}

		// Clean expired password reset tokens
		if resetRepo != nil {
			if n, err := resetRepo.DeleteExpired(ctx); err != nil {
				errs = append(errs, fmt.Errorf("expired password resets: %w", err))
			} else if n > 0 {
				slog.Info("cleanup: expired password resets deleted", "count", n)
			}
		}

		// Clean expired API keys
		if apikeyRepo != nil {
			if n, err := apikeyRepo.DeleteExpiredKeys(ctx); err != nil {
				errs = append(errs, fmt.Errorf("expired API keys: %w", err))
			} else if n > 0 {
				slog.Info("cleanup: expired API keys deleted", "count", n)
			}
		}

		return errors.Join(errs...)
	}
}

// expireInboxes deletes expired inboxes batch by batch until none are left,
// ctx is done, or the webhook queue stays full, emitting inbox.expired for
// every deleted row. It returns how many inboxes it deleted. A full webhook
// queue is not an error: the run stops early and logs it, and the next run
// carries on where this one left off.
func expireInboxes(ctx context.Context, repo ExpiredInboxDeleter, batchSize int, dispatchBudget time.Duration, dispatcher WebhookDispatcher, auditRec ExpiryAuditRecorder, publisher InboxEventPublisher) (int, error) {
	total := 0
	for ctx.Err() == nil {
		batch, err := repo.DeleteExpiredBatch(ctx, batchSize)
		if err != nil {
			return total, err
		}
		total += len(batch)
		if saturated := emitInboxExpired(ctx, batch, dispatchBudget, dispatcher, auditRec, publisher); saturated {
			slog.Warn("cleanup: webhook delivery queue is full; leaving the remaining expired inboxes for the next run",
				"deleted_this_run", total)
			return total, nil
		}
		if len(batch) < batchSize {
			return total, nil
		}
	}
	return total, nil
}

// emitInboxExpired announces inbox expiry on every channel: a webhook to the
// owning team (only when the team is known), a system-initiated audit entry,
// and a realtime event that drives the notification bell. Webhook dispatch
// waits for room in the delivery queue, sharing dispatchBudget across the
// batch; once the budget is spent the remaining events are offered without
// waiting, and any delivery that could not be queued is logged by the
// dispatcher and counted here. It reports whether the queue was saturated,
// so the caller stops producing more events.
func emitInboxExpired(ctx context.Context, expired []domain.Inbox, dispatchBudget time.Duration, dispatcher WebhookDispatcher, auditRec ExpiryAuditRecorder, publisher InboxEventPublisher) bool {
	deadline := time.Now().Add(dispatchBudget)
	saturated := false
	dropped := 0
	for _, ib := range expired {
		if dispatcher != nil && ib.TeamID != uuid.Nil {
			err := dispatcher.DispatchWait(ctx, ib.TeamID, "inbox.expired", map[string]any{
				"inbox_id": ib.ID, "address": ib.FullAddress, "expired_at": ib.ExpiresAt,
			}, time.Until(deadline))
			if errors.Is(err, webhook.ErrQueueFull) {
				saturated = true
				dropped++
			} else if err != nil {
				slog.Error("cleanup: inbox.expired webhook dispatch failed", "inbox_id", ib.ID, "team_id", ib.TeamID, "error", err)
			}
		}
		if auditRec != nil {
			auditRec.RecordWithName(ctx, ib.OrgID, nil, "inbox.expired", "inbox", ib.ID, ib.FullAddress, map[string]any{
				"address": ib.FullAddress, "expired_at": ib.ExpiresAt,
			})
		}
		// The notification goes to the inbox's creator; an inbox whose
		// creator's account was deleted (created_by cleared) has nobody to
		// notify, and a notification row for the nil user would only fail.
		if publisher != nil && ib.CreatedBy != uuid.Nil {
			publisher.PublishInboxEvent(ctx, ib.ID, ib.CreatedBy, ib.OrgID, 0, "", "", ib.TeamID, -1, realtime.Message{
				Type: "inbox.expired",
				Data: map[string]any{"full_address": ib.FullAddress, "inbox_id": ib.ID},
			})
		}
	}
	if dropped > 0 {
		slog.Warn("cleanup: inbox.expired webhook deliveries dropped because the delivery queue stayed full",
			"inboxes_affected", dropped, "batch", len(expired))
	}
	return saturated
}
