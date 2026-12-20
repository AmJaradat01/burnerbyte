package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/database"
)

// purgeBatchSize bounds each retention DELETE so a large backlog is removed
// in short transactions instead of one long lock-holding statement.
const purgeBatchSize = 5000

// purgeOlderThan deletes rows of table whose created_at is before cutoff, in
// batches, and returns how many it removed.
func purgeOlderThan(ctx context.Context, db database.DBTX, table string, cutoff time.Time) (int64, error) {
	var total int64
	for {
		tag, err := db.Exec(ctx,
			`DELETE FROM `+table+` WHERE id IN (
			   SELECT id FROM `+table+` WHERE created_at < $1 LIMIT $2)`, cutoff, purgeBatchSize)
		if err != nil {
			return total, fmt.Errorf("purge %s: %w", table, err)
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < purgeBatchSize {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}

// PurgeOlderThan deletes audit log entries created before cutoff.
func (r *AuditRepo) PurgeOlderThan(ctx context.Context, cutoff time.Time) (int64, error) {
	return purgeOlderThan(ctx, r.db, "audit_logs", cutoff)
}

// PurgeDeliveryLogsOlderThan deletes webhook delivery logs created before cutoff.
func (r *WebhookRepo) PurgeDeliveryLogsOlderThan(ctx context.Context, cutoff time.Time) (int64, error) {
	return purgeOlderThan(ctx, r.db, "webhook_delivery_logs", cutoff)
}
