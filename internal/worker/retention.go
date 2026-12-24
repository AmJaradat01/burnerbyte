package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// RetentionSettings are the retention windows; a zero window disables that
// purge.
type RetentionSettings struct {
	AuditLogs         time.Duration
	WebhookDeliveries time.Duration
	UnverifiedDomains time.Duration
	// ActivityBuckets is the retention of the analytics activity rollups.
	ActivityBuckets time.Duration
	// OutboxEvents is how long completed event-outbox rows are kept.
	OutboxEvents time.Duration
}

type auditPurger interface {
	PurgeOlderThan(ctx context.Context, cutoff time.Time) (int64, error)
}

type deliveryLogPurger interface {
	PurgeDeliveryLogsOlderThan(ctx context.Context, cutoff time.Time) (int64, error)
}

type activityPurger interface {
	PurgeActivityOlderThan(ctx context.Context, cutoff time.Time) (int64, error)
}

type outboxPurger interface {
	PurgeCompletedBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

type staleDomainReleaser interface {
	ReleaseStaleUnverified(ctx context.Context, cutoff time.Time) ([]postgres.ReleasedDomain, error)
}

// releaseRecorder records the release of a domain claim in its former org's
// audit log. *audit.Recorder satisfies it.
type releaseRecorder interface {
	RecordWithName(ctx context.Context, orgID uuid.UUID, actorID *uuid.UUID, action, resourceType string, resourceID uuid.UUID, resourceName string, metadata any)
}

// RetentionOption adds an optional purge to RetentionJob.
type RetentionOption func(*retentionOptions)

type retentionOptions struct {
	activity activityPurger
	outbox   outboxPurger
}

// WithActivityPurge purges analytics activity buckets older than
// RetentionSettings.ActivityBuckets.
func WithActivityPurge(p activityPurger) RetentionOption {
	return func(o *retentionOptions) { o.activity = p }
}

// WithOutboxPurge deletes event-outbox rows completed more than
// RetentionSettings.OutboxEvents ago. Pending and dead-lettered rows are
// kept.
func WithOutboxPurge(p outboxPurger) RetentionOption {
	return func(o *retentionOptions) { o.outbox = p }
}

// RetentionJob purges audit logs and webhook delivery logs past their
// retention windows and releases domain names that were added but never
// verified or used within the squatting window. Each step runs even if an
// earlier one fails; the errors are joined.
func RetentionJob(audit auditPurger, deliveries deliveryLogPurger, domains staleDomainReleaser, rec releaseRecorder, settings func() RetentionSettings, opts ...RetentionOption) func(ctx context.Context) error {
	var o retentionOptions
	for _, opt := range opts {
		opt(&o)
	}
	return func(ctx context.Context) error {
		cfg := settings()
		now := time.Now()
		var errs []error

		if cfg.AuditLogs > 0 && audit != nil {
			n, err := audit.PurgeOlderThan(ctx, now.Add(-cfg.AuditLogs))
			if err != nil {
				errs = append(errs, fmt.Errorf("audit logs: %w", err))
			} else if n > 0 {
				slog.Info("retention: purged audit logs", "count", n, "older_than", cfg.AuditLogs.String())
			}
		}

		if cfg.WebhookDeliveries > 0 && deliveries != nil {
			n, err := deliveries.PurgeDeliveryLogsOlderThan(ctx, now.Add(-cfg.WebhookDeliveries))
			if err != nil {
				errs = append(errs, fmt.Errorf("webhook delivery logs: %w", err))
			} else if n > 0 {
				slog.Info("retention: purged webhook delivery logs", "count", n, "older_than", cfg.WebhookDeliveries.String())
			}
		}

		if cfg.ActivityBuckets > 0 && o.activity != nil {
			n, err := o.activity.PurgeActivityOlderThan(ctx, now.Add(-cfg.ActivityBuckets))
			if err != nil {
				errs = append(errs, fmt.Errorf("analytics activity buckets: %w", err))
			} else if n > 0 {
				slog.Info("retention: purged analytics activity buckets", "count", n, "older_than", cfg.ActivityBuckets.String())
			}
		}

		if cfg.OutboxEvents > 0 && o.outbox != nil {
			n, err := o.outbox.PurgeCompletedBefore(ctx, now.Add(-cfg.OutboxEvents))
			if err != nil {
				errs = append(errs, fmt.Errorf("completed outbox events: %w", err))
			} else if n > 0 {
				slog.Info("retention: purged completed outbox events", "count", n, "older_than", cfg.OutboxEvents.String())
			}
		}

		if cfg.UnverifiedDomains > 0 && domains != nil {
			released, err := domains.ReleaseStaleUnverified(ctx, now.Add(-cfg.UnverifiedDomains))
			if err != nil {
				errs = append(errs, fmt.Errorf("unverified domains: %w", err))
			}
			for _, d := range released {
				slog.Info("retention: released unverified domain claim", "domain", d.DomainName, "org_id", d.OrgID)
				if rec != nil {
					rec.RecordWithName(ctx, d.OrgID, nil, "domain.released", "domain", d.ID, d.DomainName,
						map[string]any{"domain_name": d.DomainName, "reason": "ownership not verified within " + cfg.UnverifiedDomains.String()})
				}
			}
		}

		return errors.Join(errs...)
	}
}
