package worker

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

// deletionQueue is the storage_deletion_queue surface; *postgres.StorageDeletionRepo
// implements it.
type deletionQueue interface {
	Claim(ctx context.Context, limit int, lease time.Duration) ([]postgres.StorageDeletionItem, error)
	Complete(ctx context.Context, keys []string) error
	Fail(ctx context.Context, key, lastError string, retryAt time.Time) error
	Enqueue(ctx context.Context, keys []string) (int, error)
	FilterOrphans(ctx context.Context, keys []string) ([]string, error)
}

// objectRemover removes one object; *storage.Manager implements it.
type objectRemover interface {
	RemoveObject(ctx context.Context, bucket, key string, opts minio.RemoveObjectOptions) error
}

// objectLister pages through stored objects; *storage.Manager implements it.
type objectLister interface {
	ListObjects(ctx context.Context, bucket, prefix, startAfter string, limit int) ([]storage.ObjectInfo, error)
}

// StorageDeletionConfig tunes the deletion-queue drain.
type StorageDeletionConfig struct {
	BatchSize     int           // keys claimed per round (default 100)
	MaxPerRun     int           // keys processed per run before yielding (default 5000)
	Lease         time.Duration // how long a claimed key is hidden from other drainers (default 5m)
	ObjectTimeout time.Duration // bound on a single RemoveObject (default 30s)
	BaseBackoff   time.Duration // first retry delay (default 1m), doubled per attempt
	MaxBackoff    time.Duration // retry delay cap (default 6h)
}

func (c *StorageDeletionConfig) normalize() {
	if c.BatchSize <= 0 {
		c.BatchSize = 100
	}
	if c.MaxPerRun <= 0 {
		c.MaxPerRun = 5000
	}
	if c.Lease <= 0 {
		c.Lease = 5 * time.Minute
	}
	if c.ObjectTimeout <= 0 {
		c.ObjectTimeout = 30 * time.Second
	}
	if c.BaseBackoff <= 0 {
		c.BaseBackoff = time.Minute
	}
	if c.MaxBackoff <= 0 {
		c.MaxBackoff = 6 * time.Hour
	}
}

// deletionBackoff returns the delay before the next attempt after `attempts`
// previous failures: base * 2^attempts, capped.
func deletionBackoff(attempts int, base, maxDelay time.Duration) time.Duration {
	d := base
	for i := 0; i < attempts && d < maxDelay; i++ {
		d *= 2
	}
	if d > maxDelay {
		d = maxDelay
	}
	return d
}

// StorageDeletionJob drains storage_deletion_queue: it claims due keys in
// batches, removes each object from the current storage backend (MinIO or
// local filesystem, whichever the Manager holds), deletes the queue rows of
// objects that are gone (an already-missing object counts as gone), and
// reschedules failures with exponential backoff and the error recorded.
//
// bucket is read on every run so a storage hot-reload is followed.
func StorageDeletionJob(queue deletionQueue, remover objectRemover, bucket func() string, cfg StorageDeletionConfig) func(ctx context.Context) error {
	cfg.normalize()
	return func(ctx context.Context) error {
		b := bucket()
		if b == "" {
			return nil
		}
		processed, removed, failed := 0, 0, 0
		for processed < cfg.MaxPerRun {
			if err := ctx.Err(); err != nil {
				return err
			}
			items, err := queue.Claim(ctx, cfg.BatchSize, cfg.Lease)
			if err != nil {
				return err
			}
			if len(items) == 0 {
				break
			}
			var done []string
			for _, it := range items {
				octx, cancel := context.WithTimeout(ctx, cfg.ObjectTimeout)
				err := remover.RemoveObject(octx, b, it.StorageKey, minio.RemoveObjectOptions{})
				cancel()
				if err == nil || storage.IsNotFound(err) {
					done = append(done, it.StorageKey)
					continue
				}
				failed++
				retryAt := time.Now().Add(deletionBackoff(it.Attempts, cfg.BaseBackoff, cfg.MaxBackoff))
				if ferr := queue.Fail(ctx, it.StorageKey, err.Error(), retryAt); ferr != nil {
					slog.Error("storage deletion: failed to reschedule", "key", it.StorageKey, "error", ferr)
				}
				lvl := slog.LevelWarn
				if it.Attempts+1 >= 10 {
					lvl = slog.LevelError
				}
				slog.Log(ctx, lvl, "storage deletion: remove failed, will retry",
					"key", it.StorageKey, "attempts", it.Attempts+1, "retry_at", retryAt, "error", err)
			}
			if err := queue.Complete(ctx, done); err != nil {
				// The objects are gone; the rows will be claimed again after
				// the lease and the idempotent remove will succeed.
				slog.Error("storage deletion: failed to dequeue removed keys", "count", len(done), "error", err)
			} else {
				removed += len(done)
			}
			processed += len(items)
			if len(items) < cfg.BatchSize {
				break
			}
		}
		if removed > 0 || failed > 0 {
			slog.Info("storage deletion: queue drained", "removed", removed, "failed", failed)
		}
		return nil
	}
}

// OrphanSweepConfig tunes the orphan sweeper.
type OrphanSweepConfig struct {
	Prefix    string        // object prefix to scan (default "attachments/")
	MinAge    time.Duration // only objects older than this are considered (default 24h)
	PageSize  int           // objects listed per page (default 500)
	MaxPerRun int           // objects examined per run (default 5000)
}

func (c *OrphanSweepConfig) normalize() {
	if c.Prefix == "" {
		c.Prefix = "attachments/"
	}
	if c.MinAge <= 0 {
		c.MinAge = 24 * time.Hour
	}
	if c.PageSize <= 0 {
		c.PageSize = 500
	}
	if c.MaxPerRun <= 0 {
		c.MaxPerRun = 5000
	}
}

// OrphanSweepJob finds objects in storage with no attachment row — leaked
// before the deletion queue existed, or left behind by a crash between
// upload and insert — and enqueues them for deletion. It examines at most
// MaxPerRun objects per run, resuming from where the previous run stopped
// and wrapping around after a complete pass, so a very large bucket is
// covered incrementally. Objects younger than MinAge are skipped: an
// attachment's object is uploaded moments before its row is inserted.
func OrphanSweepJob(lister objectLister, queue deletionQueue, bucket func() string, cfg OrphanSweepConfig) func(ctx context.Context) error {
	cfg.normalize()
	cursor := "" // only touched by the job goroutine; Manager runs a job serially
	lastBucket := ""
	return func(ctx context.Context) error {
		b := bucket()
		if b == "" {
			return nil
		}
		if b != lastBucket {
			cursor, lastBucket = "", b
		}
		examined, enqueued := 0, 0
		cutoff := time.Now().Add(-cfg.MinAge)
		for examined < cfg.MaxPerRun {
			if err := ctx.Err(); err != nil {
				return err
			}
			page, err := lister.ListObjects(ctx, b, cfg.Prefix, cursor, cfg.PageSize)
			if err != nil {
				return err
			}
			var candidates []string
			for _, o := range page {
				if o.LastModified.Before(cutoff) && strings.HasPrefix(o.Key, cfg.Prefix) {
					candidates = append(candidates, o.Key)
				}
			}
			if len(candidates) > 0 {
				orphans, err := queue.FilterOrphans(ctx, candidates)
				if err != nil {
					return err
				}
				n, err := queue.Enqueue(ctx, orphans)
				if err != nil {
					return err
				}
				enqueued += n
			}
			examined += len(page)
			if len(page) < cfg.PageSize {
				cursor = "" // full pass complete; start over next run
				break
			}
			cursor = page[len(page)-1].Key
		}
		if enqueued > 0 {
			slog.Info("storage orphan sweep: orphaned objects queued for deletion", "count", enqueued, "examined", examined)
		}
		return nil
	}
}
