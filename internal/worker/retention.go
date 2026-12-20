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
}

type auditPurger interface {
	PurgeOlderThan(ctx context.Context, cutoff time.Time) (int64, error)
}

type deliveryLogPurger interface {
	PurgeDeliveryLogsOlderThan(ctx context.Context, cutoff time.Time) (int64, error)
}

type staleDomainReleaser interface {
	ReleaseStaleUnverified(ctx context.Context, cutoff time.Time) ([]postgres.ReleasedDomain, error)
}

// releaseRecorder records the release of a domain claim in its former org's
// audit log. *audit.Recorder satisfies it.
type releaseRecorder interface {
	RecordWithName(ctx context.Context, orgID uuid.UUID, actorID *uuid.UUID, action, resourceType string, resourceID uuid.UUID, resourceName string, metadata any)
}

// RetentionJob purges audit logs and webhook delivery logs past their
// retention windows and releases domain names that were added but never
// verified or used within the squatting window. Each step runs even if an
// earlier one fails; the errors are joined.
func RetentionJob(audit auditPurger, deliveries deliveryLogPurger, domains staleDomainReleaser, rec releaseRecorder, settings func() RetentionSettings) func(ctx context.Context) error {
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
