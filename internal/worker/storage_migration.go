package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/database"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

// migrationStore is the persistence the file mover needs;
// *postgres.StorageMigrationRepo implements it.
type migrationStore interface {
	ActiveJobIDs(ctx context.Context) ([]uuid.UUID, error)
	GetJob(ctx context.Context, id uuid.UUID) (*postgres.MigrationJob, error)
	StartJob(ctx context.Context, id uuid.UUID) (*postgres.MigrationJob, bool, error)
	ClaimItems(ctx context.Context, jobID uuid.UUID, max int, lease time.Duration) ([]postgres.ClaimedItem, error)
	Heartbeat(ctx context.Context, it postgres.ClaimedItem, lease time.Duration) error
	Locate(ctx context.Context, attachmentID uuid.UUID) (*postgres.AttachmentLocation, error)
	PrepareTarget(ctx context.Context, it *postgres.ClaimedItem, loc *postgres.AttachmentLocation) error
	ResetTargetKey(ctx context.Context, it postgres.ClaimedItem) error
	SwitchProvider(ctx context.Context, it postgres.ClaimedItem, checksum string, policy postgres.SourcePolicy) (postgres.SwitchOutcome, error)
	SkipItem(ctx context.Context, it postgres.ClaimedItem, reason string) error
	FailAttempt(ctx context.Context, it postgres.ClaimedItem, msg string, retryAt time.Time, final bool) error
	ExpireLeasesOver(ctx context.Context, jobID uuid.UUID, maxAttempts int) (int64, error)
	Finish(ctx context.Context, jobID uuid.UUID) (postgres.FinishResult, error)
	FailJob(ctx context.Context, jobID uuid.UUID, msg string) (*postgres.MigrationJob, error)
	JobState(ctx context.Context, jobID uuid.UUID) (string, error)
}

// providerLookup returns a connected provider by id; *storage.Manager
// implements it.
type providerLookup interface {
	Provider(id uuid.UUID) (storage.Provider, error)
}

// MigrationNotifier is told when a worker starts or finishes a job (the
// service audits it and emails the owner).
type MigrationNotifier interface {
	MigrationStarted(ctx context.Context, job *postgres.MigrationJob)
	MigrationFinished(ctx context.Context, job *postgres.MigrationJob)
}

// StorageMigrationConfig tunes the file mover.
type StorageMigrationConfig struct {
	// PollInterval is how often the worker looks for work (default 2s).
	PollInterval time.Duration
	// Lease is how long a claimed item is hidden from other workers; it is
	// renewed while the copy runs (default 2m). A worker that dies loses
	// its items after this.
	Lease time.Duration
	// MaxAttempts is how often a file is tried before it is reported
	// failed (default 5).
	MaxAttempts int
	// BaseBackoff is the first retry delay, doubled per attempt up to
	// MaxBackoff (defaults 15s and 10m).
	BaseBackoff time.Duration
	MaxBackoff  time.Duration
	// SafetyWindow is the least time a moved file's source copy is kept
	// before it is deleted, so downloads that started on it (a stream, or
	// a signed link issued just before the switch) still finish. Default
	// 20m; set it above the signed-link lifetime.
	SafetyWindow time.Duration
	// MaxConcurrency caps the copies this process runs at once, whatever
	// the jobs ask for (default 32). A job's own concurrency is enforced
	// across all processes by the claim.
	MaxConcurrency int
	// ObjectTimeout bounds one copy and verification (default 6h).
	ObjectTimeout time.Duration
	// Jobs, when set, limits the worker to the jobs it accepts (tests).
	Jobs func(uuid.UUID) bool
	// afterCopy runs after a copy is written, before it is verified
	// (tests inject crashes and corruption here).
	afterCopy func(ctx context.Context, it postgres.ClaimedItem) error
}

func (c *StorageMigrationConfig) normalize() {
	if c.PollInterval <= 0 {
		c.PollInterval = 2 * time.Second
	}
	if c.Lease <= 0 {
		c.Lease = 2 * time.Minute
	}
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = 5
	}
	if c.BaseBackoff <= 0 {
		c.BaseBackoff = 15 * time.Second
	}
	if c.MaxBackoff <= 0 {
		c.MaxBackoff = 10 * time.Minute
	}
	if c.SafetyWindow <= 0 {
		c.SafetyWindow = 20 * time.Minute
	}
	if c.MaxConcurrency <= 0 {
		c.MaxConcurrency = 32
	}
	if c.ObjectTimeout <= 0 {
		c.ObjectTimeout = 6 * time.Hour
	}
}

// storageMoverJob names the file mover in logs.
const storageMoverJob = "storage_mover"

// StorageMigrationRunner moves stored files between providers. Every API
// process runs one; they share the work through the database: items are
// claimed with SKIP LOCKED under a lease, so replicas never copy the same
// file at once and a job resumes after any of them stops.
//
// Each file is copied as a stream from its provider to the target while
// its SHA-256 is computed, read back from the target and hashed again, and
// only when sizes and hashes agree is the attachment pointed at the copy,
// in a transaction that checks the attachment still names the source the
// copy was made from. Until then every download reads the source; after
// it, new downloads read the target and the source copy stays for at least
// SafetyWindow before the deletion queue removes it.
type StorageMigrationRunner struct {
	store     migrationStore
	providers providerLookup
	notify    MigrationNotifier
	cfg       StorageMigrationConfig

	mu       sync.Mutex
	inflight map[int64]*inflightItem
	wg       sync.WaitGroup
}

type inflightItem struct {
	job    uuid.UUID
	cancel context.CancelFunc
}

// NewStorageMigrationRunner builds the mover. notify may be nil.
func NewStorageMigrationRunner(store migrationStore, providers providerLookup, notify MigrationNotifier, cfg StorageMigrationConfig) *StorageMigrationRunner {
	cfg.normalize()
	return &StorageMigrationRunner{store: store, providers: providers, notify: notify, cfg: cfg, inflight: map[int64]*inflightItem{}}
}

// Run works until ctx ends, then cancels the copies in progress and waits
// for them. A cancelled copy is retried later by any worker.
//
// Its statements are attributed to the job "storage_mover"
// (database.WithJob). A round stopped by the worker statement timeout is
// logged at warning level and simply runs again: each step is one
// transaction (starting a job, claiming items, finishing a job), rolled
// back when cancelled, so a queued job stays queued, no item is leased by
// a claim that did not commit, and an item whose copy was under way keeps
// its lease only until it ends.
func (r *StorageMigrationRunner) Run(ctx context.Context) {
	ctx = database.WithJob(ctx, storageMoverJob)
	t := time.NewTicker(r.cfg.PollInterval)
	defer t.Stop()
	for {
		if err := r.Tick(ctx); err != nil && ctx.Err() == nil {
			slog.Log(ctx, errorLevel(err), "storage move: worker round failed", "name", storageMoverJob, "error", err)
		}
		select {
		case <-ctx.Done():
			r.Wait()
			return
		case <-t.C:
		}
	}
}

// Wait waits for the copies this worker started.
func (r *StorageMigrationRunner) Wait() { r.wg.Wait() }

func (r *StorageMigrationRunner) inflightFor(job uuid.UUID) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, it := range r.inflight {
		if it.job == job {
			n++
		}
	}
	return n
}

func (r *StorageMigrationRunner) cancelJob(job uuid.UUID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, it := range r.inflight {
		if it.job == job {
			it.cancel()
		}
	}
}

// Tick runs one round: it starts queued jobs, claims due items of running
// jobs up to the free capacity and starts copying them, abandons the
// copies of cancelled jobs, and finishes jobs that have nothing left.
func (r *StorageMigrationRunner) Tick(ctx context.Context) error {
	ids, err := r.store.ActiveJobIDs(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if r.cfg.Jobs != nil && !r.cfg.Jobs(id) {
			continue
		}
		if err := r.tickJob(ctx, id); err != nil && ctx.Err() == nil {
			slog.Log(ctx, errorLevel(err), "storage move: job round failed", "name", storageMoverJob, "job_id", id, "error", err)
		}
	}
	return nil
}

func (r *StorageMigrationRunner) tickJob(ctx context.Context, id uuid.UUID) error {
	job, err := r.store.GetJob(ctx, id)
	if err != nil {
		return err
	}
	switch job.State {
	case postgres.JobQueued:
		j, started, err := r.store.StartJob(ctx, id)
		if err != nil {
			return err
		}
		if started && r.notify != nil {
			r.notify.MigrationStarted(ctx, j)
		}
		if j.State != postgres.JobRunning {
			return nil
		}
		job = j
		fallthrough
	case postgres.JobRunning:
		if job.TargetProviderID == nil {
			j, err := r.store.FailJob(ctx, id, "the target provider was removed")
			if err == nil && r.notify != nil {
				nctx, cancel := notifyContext(ctx)
				defer cancel()
				r.notify.MigrationFinished(nctx, j)
			}
			return err
		}
		if _, err := r.providers.Provider(*job.TargetProviderID); err != nil {
			// Being reconfigured or unreachable: wait for it rather than
			// failing every file.
			slog.Warn("storage move: target provider unavailable; waiting", "job_id", id, "error", err)
			return nil
		}
		if _, err := r.store.ExpireLeasesOver(ctx, id, r.cfg.MaxAttempts); err != nil {
			return err
		}
		r.mu.Lock()
		free := r.cfg.MaxConcurrency - len(r.inflight)
		r.mu.Unlock()
		var items []postgres.ClaimedItem
		if free > 0 {
			if items, err = r.store.ClaimItems(ctx, id, free, r.cfg.Lease); err != nil {
				return err
			}
		}
		for _, it := range items {
			r.start(ctx, job, it)
		}
		if len(items) == 0 && r.inflightFor(id) == 0 {
			return r.finish(ctx, id)
		}
	case postgres.JobCancelling:
		r.cancelJob(id)
		if r.inflightFor(id) == 0 {
			return r.finish(ctx, id)
		}
	}
	return nil
}

func (r *StorageMigrationRunner) finish(ctx context.Context, id uuid.UUID) error {
	res, err := r.store.Finish(ctx, id)
	if err != nil {
		return err
	}
	if res.Caughtup > 0 {
		slog.Info("storage move: files that arrived meanwhile were added", "job_id", id, "count", res.Caughtup)
	}
	if res.Finished {
		slog.Info("storage move finished", "job_id", id, "state", res.Job.State, "moved", res.Job.MovedItems,
			"failed", res.Job.FailedItems, "skipped", res.Job.SkippedItems, "cancelled", res.Job.CancelledItems)
		if r.notify != nil {
			nctx, cancel := notifyContext(ctx)
			defer cancel()
			r.notify.MigrationFinished(nctx, res.Job)
		}
	}
	return nil
}

// notifyContext is the context for reporting a job's end. The end is
// already committed, so the owner is told even when this worker is
// stopping at that moment; otherwise the audit entry and the email that
// read the database would be lost with the cancelled context.
func notifyContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
}

func (r *StorageMigrationRunner) start(parent context.Context, job *postgres.MigrationJob, it postgres.ClaimedItem) {
	ctx, cancel := context.WithTimeout(parent, r.cfg.ObjectTimeout)
	r.mu.Lock()
	r.inflight[it.ID] = &inflightItem{job: it.JobID, cancel: cancel}
	r.mu.Unlock()
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer func() {
			cancel()
			r.mu.Lock()
			delete(r.inflight, it.ID)
			r.mu.Unlock()
		}()
		defer func() {
			if p := recover(); p != nil {
				slog.Error("storage move: panic copying a file", "item_id", it.ID, "panic", p)
			}
		}()
		r.process(ctx, job, it)
	}()
}

// errPermanent marks a failure retrying cannot fix.
type errPermanent struct{ msg string }

func (e *errPermanent) Error() string { return e.msg }

func permanent(format string, args ...any) error {
	return &errPermanent{msg: fmt.Sprintf(format, args...)}
}

// errLeaseLost aborts an item another worker has taken over.
var errLeaseLost = postgres.ErrLeaseLost

func (r *StorageMigrationRunner) process(ctx context.Context, job *postgres.MigrationJob, it postgres.ClaimedItem) {
	// Renew the lease while the copy runs; losing it stops the copy.
	hbCtx, stopHB := context.WithCancel(ctx)
	defer stopHB()
	copyCtx, abort := context.WithCancelCause(ctx)
	defer abort(nil)
	go func() {
		t := time.NewTicker(r.cfg.Lease / 3)
		defer t.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-t.C:
				if err := r.store.Heartbeat(hbCtx, it, r.cfg.Lease); errors.Is(err, postgres.ErrLeaseLost) {
					abort(errLeaseLost)
					return
				}
			}
		}
	}()

	wrote, err := r.move(copyCtx, job, &it)
	stopHB()
	if err == nil {
		return
	}
	if errors.Is(context.Cause(copyCtx), errLeaseLost) || errors.Is(err, postgres.ErrLeaseLost) {
		// Another worker owns the item now and may be writing the same
		// key: leave the target alone.
		slog.Warn("storage move: item taken over by another worker", "item_id", it.ID)
		return
	}
	// Further database work must outlive a cancelled copy.
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if wrote {
		r.removeCopy(bg, it)
	}
	if errors.Is(err, postgres.ErrTargetKeyConflict) {
		_ = r.store.ResetTargetKey(bg, it)
	}
	var perm *errPermanent
	final := errors.As(err, &perm) || it.Attempts >= r.cfg.MaxAttempts
	retryAt := time.Now().Add(deletionBackoff(it.Attempts-1, r.cfg.BaseBackoff, r.cfg.MaxBackoff))
	msg := err.Error()
	if errors.Is(ctx.Err(), context.Canceled) && !errors.As(err, &perm) {
		// The job was cancelled, or this worker is stopping: not the
		// file's fault, so the attempt is not counted as final.
		final = false
		retryAt = time.Now()
		msg = "interrupted: " + msg
	}
	if ferr := r.store.FailAttempt(bg, it, msg, retryAt, final); ferr != nil && !errors.Is(ferr, postgres.ErrLeaseLost) {
		// The item keeps its lease until it ends; then it is claimed again.
		slog.Log(bg, errorLevel(ferr), "storage move: failed to record a failed attempt", "item_id", it.ID, "error", ferr)
	}
	lvl := slog.LevelWarn
	if final {
		lvl = slog.LevelError
	}
	slog.Log(bg, lvl, "storage move: file not moved", "job_id", it.JobID, "item_id", it.ID, "attachment_id", it.AttachmentID,
		"attempt", it.Attempts, "final", final, "error", msg)
}

// removeCopy deletes a copy that was written but will not be used. If the
// delete fails the copy is left for the orphan sweep, which removes objects
// no file refers to.
func (r *StorageMigrationRunner) removeCopy(ctx context.Context, it postgres.ClaimedItem) {
	dst, err := r.providers.Provider(it.TargetProviderID)
	if err == nil {
		err = dst.Delete(ctx, it.TargetKey)
	}
	if err != nil {
		slog.Warn("storage move: could not remove an unused copy; the orphan sweep will", "provider_id", it.TargetProviderID,
			"key", it.TargetKey, "error", err)
	}
}

// move copies, verifies and switches one file. wrote reports whether a copy
// may exist on the target.
func (r *StorageMigrationRunner) move(ctx context.Context, job *postgres.MigrationJob, it *postgres.ClaimedItem) (wrote bool, err error) {
	loc, err := r.store.Locate(ctx, it.AttachmentID)
	if errors.Is(err, postgres.ErrNotFound) {
		return false, r.store.SkipItem(ctx, *it, "the file was deleted before it was moved")
	}
	if err != nil {
		return false, err
	}
	if loc.ProviderID == it.TargetProviderID {
		return false, r.store.SkipItem(ctx, *it, "the file is already on the target provider")
	}
	if err := r.store.PrepareTarget(ctx, it, loc); err != nil {
		return false, err
	}
	src, err := r.providers.Provider(it.SourceProviderID)
	if err != nil {
		return false, fmt.Errorf("source provider: %w", err)
	}
	dst, err := r.providers.Provider(it.TargetProviderID)
	if err != nil {
		return false, fmt.Errorf("target provider: %w", err)
	}

	rc, info, err := src.Get(ctx, it.SourceKey)
	if err != nil {
		if storage.IsNotFound(err) {
			if _, lerr := r.store.Locate(ctx, it.AttachmentID); errors.Is(lerr, postgres.ErrNotFound) {
				return false, r.store.SkipItem(ctx, *it, "the file was deleted during the move")
			}
			return false, permanent("the stored object is missing on the source provider")
		}
		return false, fmt.Errorf("read source: %w", err)
	}
	if info.Size >= 0 && info.Size != loc.SizeBytes {
		_ = rc.Close()
		return false, permanent("the source object is %d bytes but the file is recorded as %d bytes", info.Size, loc.SizeBytes)
	}
	h := sha256.New()
	counted := &countingReader{r: rc}
	body := io.Reader(io.TeeReader(counted, h))
	if rate := perItemRate(job); rate > 0 {
		body = newThrottledReader(ctx, body, rate)
	}
	wrote = true
	perr := dst.Put(ctx, it.TargetKey, body, loc.SizeBytes, loc.ContentType)
	_ = rc.Close()
	if perr != nil {
		return wrote, fmt.Errorf("write target: %w", perr)
	}
	if counted.n != loc.SizeBytes {
		return wrote, fmt.Errorf("copied %d bytes, expected %d", counted.n, loc.SizeBytes)
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if r.cfg.afterCopy != nil {
		if err := r.cfg.afterCopy(ctx, *it); err != nil {
			return wrote, err
		}
	}

	// Verify: read the copy back from the target and hash it again.
	vrc, vinfo, err := dst.Get(ctx, it.TargetKey)
	if err != nil {
		return wrote, fmt.Errorf("verify: read copy: %w", err)
	}
	vh := sha256.New()
	vn, err := io.Copy(vh, vrc)
	_ = vrc.Close()
	if err != nil {
		return wrote, fmt.Errorf("verify: read copy: %w", err)
	}
	if vn != loc.SizeBytes || (vinfo.Size >= 0 && vinfo.Size != loc.SizeBytes) {
		return wrote, fmt.Errorf("verify: the copy is %d bytes, expected %d", vn, loc.SizeBytes)
	}
	if got := hex.EncodeToString(vh.Sum(nil)); got != sum {
		return wrote, fmt.Errorf("verify: checksum mismatch (copied %s, target has %s)", sum, got)
	}

	policy := postgres.SourcePolicy{Keep: job.SourceDeletion == postgres.SourceKeep}
	switch job.SourceDeletion {
	case postgres.SourceDeleteDelayed:
		days := 1
		if job.SourceDeletionDays != nil {
			days = *job.SourceDeletionDays
		}
		policy.DeleteAt = time.Now().Add(time.Duration(days) * 24 * time.Hour)
	default:
		policy.DeleteAt = time.Now().Add(r.cfg.SafetyWindow)
	}
	outcome, err := r.store.SwitchProvider(ctx, *it, sum, policy)
	if err != nil {
		// Never remove the copy here: the switch may have committed with
		// only its answer lost. A copy left unused is protected while the
		// item is queued and found by the orphan sweep once it is not.
		return false, err
	}
	switch outcome {
	case postgres.SwitchSkipped:
		slog.Info("storage move: file deleted during the move; copy queued for deletion", "item_id", it.ID)
	case postgres.SwitchCancelled:
		slog.Info("storage move: cancelled during the copy; copy queued for deletion", "item_id", it.ID)
	}
	return false, nil
}

// perItemRate splits a job's bandwidth among its concurrent copies, so the
// job as a whole stays under it across every worker process.
func perItemRate(job *postgres.MigrationJob) int64 {
	if job.BandwidthBytesPerSec <= 0 {
		return 0
	}
	c := int64(job.Concurrency)
	if c < 1 {
		c = 1
	}
	rate := job.BandwidthBytesPerSec / c
	if rate < 1024 {
		rate = 1024
	}
	return rate
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// throttledReader limits reads to rate bytes per second on average, in
// chunks of at most 32 KiB so the flow stays smooth.
type throttledReader struct {
	ctx   context.Context
	r     io.Reader
	rate  int64
	start time.Time
	n     int64
}

func newThrottledReader(ctx context.Context, r io.Reader, rate int64) *throttledReader {
	return &throttledReader{ctx: ctx, r: r, rate: rate, start: time.Now()}
}

func (t *throttledReader) Read(p []byte) (int, error) {
	if len(p) > 32<<10 {
		p = p[:32<<10]
	}
	n, err := t.r.Read(p)
	t.n += int64(n)
	due := t.start.Add(time.Duration(float64(t.n) / float64(t.rate) * float64(time.Second)))
	if wait := time.Until(due); wait > 0 {
		timer := time.NewTimer(wait)
		select {
		case <-t.ctx.Done():
			timer.Stop()
			return n, t.ctx.Err()
		case <-timer.C:
		}
	}
	return n, err
}
