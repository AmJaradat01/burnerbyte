package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/database"
)

// purgeOlderThan deletes rows of table whose created_at is before cutoff, in
// batches that skip rows other transactions hold (see deleteSkipLocked), and
// returns how many it removed. Audit entries are updated by account and
// organization deletion (actor cleared, names kept), which then never waits
// on the purge or deadlocks with it.
func purgeOlderThan(ctx context.Context, db database.DBTX, table string, cutoff time.Time) (int64, error) {
	n, err := deleteSkipLocked(ctx, db, table, `created_at < $1`, cutoff)
	if err != nil {
		return n, fmt.Errorf("purge %s: %w", table, err)
	}
	return n, nil
}

// PurgeOlderThan deletes audit log entries created before cutoff.
func (r *AuditRepo) PurgeOlderThan(ctx context.Context, cutoff time.Time) (int64, error) {
	return purgeOlderThan(ctx, r.db, "audit_logs", cutoff)
}

// PurgeDeliveryLogsOlderThan deletes webhook delivery logs created before cutoff.
func (r *WebhookRepo) PurgeDeliveryLogsOlderThan(ctx context.Context, cutoff time.Time) (int64, error) {
	return purgeOlderThan(ctx, r.db, "webhook_delivery_logs", cutoff)
}
