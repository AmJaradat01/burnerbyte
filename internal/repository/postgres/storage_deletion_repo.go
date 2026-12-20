package postgres

import (
	"context"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/database"
)

// StorageDeletionItem is one queued object key.
type StorageDeletionItem struct {
	StorageKey string
	Attempts   int
}

// StorageDeletionRepo manages storage_deletion_queue, which an AFTER DELETE
// trigger on attachments fills with the keys of every removed attachment.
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
func (r *StorageDeletionRepo) Claim(ctx context.Context, limit int, lease time.Duration) ([]StorageDeletionItem, error) {
	rows, err := r.db.Query(ctx,
		`UPDATE storage_deletion_queue q
		    SET next_attempt_at = NOW() + make_interval(secs => $2)
		  WHERE q.storage_key IN (
		        SELECT storage_key FROM storage_deletion_queue
		         WHERE next_attempt_at <= NOW()
		         ORDER BY next_attempt_at
		         LIMIT $1
		         FOR UPDATE SKIP LOCKED)
		RETURNING q.storage_key, q.attempts`, limit, lease.Seconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StorageDeletionItem
	for rows.Next() {
		var it StorageDeletionItem
		if err := rows.Scan(&it.StorageKey, &it.Attempts); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// Complete removes keys whose objects are gone.
func (r *StorageDeletionRepo) Complete(ctx context.Context, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	_, err := r.db.Exec(ctx, `DELETE FROM storage_deletion_queue WHERE storage_key = ANY($1)`, keys)
	return err
}

// Fail records a failed removal and schedules the next attempt.
func (r *StorageDeletionRepo) Fail(ctx context.Context, key, lastError string, retryAt time.Time) error {
	if len(lastError) > 1000 {
		lastError = lastError[:1000]
	}
	_, err := r.db.Exec(ctx,
		`UPDATE storage_deletion_queue
		    SET attempts = attempts + 1, last_error = $2, next_attempt_at = $3
		  WHERE storage_key = $1`, key, lastError, retryAt)
	return err
}

// Enqueue adds keys explicitly (used by the orphan sweeper).
func (r *StorageDeletionRepo) Enqueue(ctx context.Context, keys []string) (int, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	tag, err := r.db.Exec(ctx,
		`INSERT INTO storage_deletion_queue (storage_key)
		 SELECT DISTINCT k FROM unnest($1::text[]) AS k
		 ON CONFLICT (storage_key) DO NOTHING`, keys)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// FilterOrphans returns the keys that no attachment row references and that
// are not already queued.
func (r *StorageDeletionRepo) FilterOrphans(ctx context.Context, keys []string) ([]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	rows, err := r.db.Query(ctx,
		`SELECT k FROM unnest($1::text[]) AS k
		  WHERE NOT EXISTS (SELECT 1 FROM attachments a WHERE a.storage_key = k)
		    AND NOT EXISTS (SELECT 1 FROM storage_deletion_queue q WHERE q.storage_key = k)`, keys)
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
