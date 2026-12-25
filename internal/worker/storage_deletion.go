package worker

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

// deletionQueue is the storage_deletion_queue surface; *postgres.StorageDeletionRepo
// implements it.
type deletionQueue interface {
	Claim(ctx context.Context, limit int, lease time.Duration) ([]postgres.StorageDeletionItem, error)
	Complete(ctx context.Context, provider uuid.UUID, keys []string) error
	Fail(ctx context.Context, provider uuid.UUID, key, lastError string, retryAt time.Time) error
	Enqueue(ctx context.Context, provider uuid.UUID, keys []string) (int, error)
	FilterOrphans(ctx context.Context, provider uuid.UUID, keys []string) ([]string, error)
}

// providerSet is the registry of connected storage providers;
// *storage.Manager implements it.
type providerSet interface {
	Provider(id uuid.UUID) (storage.Provider, error)
	IDs() []uuid.UUID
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

// StorageDeletionJob drains storage_deletion_queue: it claims due items in
// batches, removes each object from the provider that holds it, deletes the
// queue rows of objects that are gone (an already-missing object counts as
// gone), and reschedules failures with exponential backoff and the error
// recorded. An item whose provider is unavailable (being reconfigured, or
// unreachable) is rescheduled the same way.
func StorageDeletionJob(queue deletionQueue, providers providerSet, cfg StorageDeletionConfig) func(ctx context.Context) error {
	cfg.normalize()
	return func(ctx context.Context) error {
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
			byProvider := map[uuid.UUID][]postgres.StorageDeletionItem{}
			var order []uuid.UUID
			for _, it := range items {
				if _, ok := byProvider[it.ProviderID]; !ok {
					order = append(order, it.ProviderID)
				}
				byProvider[it.ProviderID] = append(byProvider[it.ProviderID], it)
			}
			for _, pid := range order {
				group := byProvider[pid]
				errs := map[string]error{}
				p, perr := providers.Provider(pid)
				if perr != nil {
					for _, it := range group {
						errs[it.StorageKey] = perr
					}
				} else {
					keys := make([]string, len(group))
					for i, it := range group {
						keys[i] = it.StorageKey
					}
					octx, cancel := context.WithTimeout(ctx, cfg.ObjectTimeout)
					for _, ke := range p.DeleteMany(octx, keys) {
						if !storage.IsNotFound(ke.Err) {
							errs[ke.Key] = ke.Err
						}
					}
					cancel()
				}
				var done []string
				for _, it := range group {
					err, bad := errs[it.StorageKey]
					if !bad {
						done = append(done, it.StorageKey)
						continue
					}
					failed++
					retryAt := time.Now().Add(deletionBackoff(it.Attempts, cfg.BaseBackoff, cfg.MaxBackoff))
					if ferr := queue.Fail(ctx, pid, it.StorageKey, err.Error(), retryAt); ferr != nil {
						// The key stays leased until its lease ends, then it
						// is claimed and removed again.
						slog.Log(ctx, errorLevel(ferr), "storage deletion: failed to reschedule", "provider_id", pid, "key", it.StorageKey, "error", ferr)
					}
					lvl := slog.LevelWarn
					if it.Attempts+1 >= 10 {
						lvl = slog.LevelError
					}
					slog.Log(ctx, lvl, "storage deletion: remove failed, will retry",
						"provider_id", pid, "key", it.StorageKey, "attempts", it.Attempts+1, "retry_at", retryAt, "error", err)
				}
				if err := queue.Complete(ctx, pid, done); err != nil {
					// The objects are gone; the rows will be claimed again after
					// the lease and the idempotent remove will succeed.
					slog.Log(ctx, errorLevel(err), "storage deletion: failed to dequeue removed keys", "provider_id", pid, "count", len(done), "error", err)
				} else {
					removed += len(done)
				}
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

// OrphanSweepJob finds objects with no attachment row — left behind by a
// crash between upload and insert, or by a delivery whose upload succeeded
// and whose insert failed — and enqueues them for deletion from the provider
// that holds them. Every provider is swept: each keeps its own listing
// position, and one run examines at most MaxPerRun objects in all, shared
// between the providers and resuming where the previous run stopped, so a
// very large bucket is covered incrementally. Objects younger than MinAge
// are skipped: an attachment's object is uploaded moments before its row is
// inserted.
func OrphanSweepJob(providers providerSet, queue deletionQueue, cfg OrphanSweepConfig) func(ctx context.Context) error {
	cfg.normalize()
	// Only touched by the job goroutine; Manager runs a job serially.
	cursors := map[uuid.UUID]string{}
	next := 0 // the provider the next run starts with
	return func(ctx context.Context) error {
		ids := providers.IDs()
		if len(ids) == 0 {
			return nil
		}
		for id := range cursors {
			if !slices.Contains(ids, id) {
				delete(cursors, id)
			}
		}
		budget := cfg.MaxPerRun
		per := budget / len(ids)
		if per < cfg.PageSize {
			per = cfg.PageSize
		}
		examined, enqueued := 0, 0
		cutoff := time.Now().Add(-cfg.MinAge)
		start := next % len(ids)
		next = start + 1
		for i := 0; i < len(ids) && examined < budget; i++ {
			pid := ids[(start+i)%len(ids)]
			p, err := providers.Provider(pid)
			if err != nil {
				slog.Warn("storage orphan sweep: provider unavailable, skipped", "provider_id", pid, "error", err)
				continue
			}
			seen := 0
			for seen < per && examined < budget {
				if err := ctx.Err(); err != nil {
					return err
				}
				page, token, err := p.List(ctx, cfg.Prefix, cursors[pid], cfg.PageSize)
				if err != nil {
					slog.Warn("storage orphan sweep: listing failed", "provider_id", pid, "error", err)
					break
				}
				var candidates []string
				for _, o := range page {
					if o.LastModified.Before(cutoff) && strings.HasPrefix(o.Key, cfg.Prefix) {
						candidates = append(candidates, o.Key)
					}
				}
				if len(candidates) > 0 {
					orphans, err := queue.FilterOrphans(ctx, pid, candidates)
					if err != nil {
						return err
					}
					n, err := queue.Enqueue(ctx, pid, orphans)
					if err != nil {
						return err
					}
					enqueued += n
				}
				seen += len(page)
				examined += len(page)
				cursors[pid] = token
				if token == "" {
					break // full pass of this provider complete; start over next time
				}
			}
		}
		if enqueued > 0 {
			slog.Info("storage orphan sweep: orphaned objects queued for deletion", "count", enqueued, "examined", examined)
		}
		return nil
	}
}
