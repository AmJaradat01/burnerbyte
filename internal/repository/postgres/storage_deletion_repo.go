package postgres

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/database"
)

// StorageDeletionItem is one queued object: a key on a provider.
type StorageDeletionItem struct {
	ProviderID uuid.UUID
	StorageKey string
	Attempts   int
}

// StorageDeletionRepo manages storage_deletion_queue, which an AFTER DELETE
// trigger on attachments fills with the provider and key of every removed
// attachment.
type StorageDeletionRepo struct {
	db database.DBTX
}

func NewStorageDeletionRepo(db database.DBTX) *StorageDeletionRepo {
	return &StorageDeletionRepo{db: db}
}

// Claim leases up to limit due items: their next_attempt_at is pushed out by
// lease so a concurrent drainer (another API replica) skips them, and SKIP
// LOCKED keeps two claims from blocking each other. If the claimant dies the
// items simply become due again when the lease expires.
//
// The items are picked in a MATERIALIZED CTE, evaluated exactly once, and
// then updated by key. As a sub-select of the UPDATE (`WHERE ... IN (SELECT
// ... LIMIT n FOR UPDATE SKIP LOCKED)`) the limit is not guaranteed:
// PostgreSQL may run the sub-select again, and each rescan skips the items
// already leased and picks new ones, so one claim could take the whole
// queue.
func (r *StorageDeletionRepo) Claim(ctx context.Context, limit int, lease time.Duration) ([]StorageDeletionItem, error) {
	rows, err := r.db.Query(ctx,
		`WITH picked AS MATERIALIZED (
		        SELECT provider_id, storage_key FROM storage_deletion_queue
		         WHERE next_attempt_at <= NOW()
		         ORDER BY next_attempt_at
		         LIMIT $1
		         FOR UPDATE SKIP LOCKED)
		 UPDATE storage_deletion_queue q
		    SET next_attempt_at = NOW() + make_interval(secs => $2)
		   FROM picked
		  WHERE q.provider_id = picked.provider_id AND q.storage_key = picked.storage_key
		RETURNING q.provider_id, q.storage_key, q.attempts`, limit, lease.Seconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StorageDeletionItem
	for rows.Next() {
		var it StorageDeletionItem
		if err := rows.Scan(&it.ProviderID, &it.StorageKey, &it.Attempts); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// Complete removes keys of provider whose objects are gone.
func (r *StorageDeletionRepo) Complete(ctx context.Context, provider uuid.UUID, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	_, err := r.db.Exec(ctx,
		`DELETE FROM storage_deletion_queue WHERE provider_id = $1 AND storage_key = ANY($2)`, provider, keys)
	return err
}

// Fail records a failed removal and schedules the next attempt.
func (r *StorageDeletionRepo) Fail(ctx context.Context, provider uuid.UUID, key, lastError string, retryAt time.Time) error {
	if len(lastError) > 1000 {
		lastError = lastError[:1000]
	}
	_, err := r.db.Exec(ctx,
		`UPDATE storage_deletion_queue
		    SET attempts = attempts + 1, last_error = $3, next_attempt_at = $4
		  WHERE provider_id = $1 AND storage_key = $2`, provider, key, lastError, retryAt)
	return err
}

// Enqueue adds keys of provider explicitly (used by the orphan sweeper).
func (r *StorageDeletionRepo) Enqueue(ctx context.Context, provider uuid.UUID, keys []string) (int, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	tag, err := r.db.Exec(ctx,
		`INSERT INTO storage_deletion_queue (provider_id, storage_key)
		 SELECT $1, k FROM (SELECT DISTINCT unnest($2::text[]) AS k) keys
		 ON CONFLICT (provider_id, storage_key) DO NOTHING`, provider, keys)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// FilterOrphans returns the keys on provider that no attachment row
// references there and that are not already queued. A copy a file move is
// writing (its item pending or copying, on the job's target) and a source
// copy a move kept are not orphans either; the check is one statement, so
// it sees a move's copy either before its file switches to it (the item)
// or after (the attachment row).
func (r *StorageDeletionRepo) FilterOrphans(ctx context.Context, provider uuid.UUID, keys []string) ([]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	rows, err := r.db.Query(ctx,
		`SELECT k FROM unnest($2::text[]) AS k
		  WHERE NOT EXISTS (SELECT 1 FROM attachments a WHERE a.storage_key = k AND a.provider_id = $1)
		    AND NOT EXISTS (SELECT 1 FROM storage_deletion_queue q WHERE q.provider_id = $1 AND q.storage_key = k)
		    AND NOT EXISTS (SELECT 1 FROM storage_migration_items it JOIN storage_migration_jobs j ON j.id = it.job_id
		                     WHERE it.target_key = k AND it.state IN ('pending', 'copying') AND it.target_key IS NOT NULL
		                       AND j.target_provider_id = $1)
		    AND NOT EXISTS (SELECT 1 FROM storage_migration_items it
		                     WHERE it.source_provider_id = $1 AND it.source_key = k AND it.source_state = 'kept')`,
		provider, keys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// Pending returns the number of queued keys (for logging/metrics).
func (r *StorageDeletionRepo) Pending(ctx context.Context) (int, error) {
	var n int
	err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM storage_deletion_queue`).Scan(&n)
	return n, err
}
