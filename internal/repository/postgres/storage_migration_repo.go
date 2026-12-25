package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/database"
)

// Job modes.
const (
	MigrationModeMove         = "move"
	MigrationModeNewFilesOnly = "new_files_only"
)

// Job states.
const (
	JobQueued              = "queued"
	JobRunning             = "running"
	JobPaused              = "paused"
	JobCancelling          = "cancelling"
	JobCancelled           = "cancelled"
	JobCompleted           = "completed"
	JobCompletedWithErrors = "completed_with_errors"
	JobFailed              = "failed"
)

// JobActive reports whether a job in state s still holds the single active
// slot.
func JobActive(s string) bool {
	return s == JobQueued || s == JobRunning || s == JobPaused || s == JobCancelling
}

// Item states.
const (
	ItemPending   = "pending"
	ItemCopying   = "copying"
	ItemMoved     = "moved"
	ItemSkipped   = "skipped"
	ItemFailed    = "failed"
	ItemCancelled = "cancelled"
)

// Source deletion policies.
const (
	SourceDeleteImmediate = "immediate"
	SourceDeleteDelayed   = "delayed"
	SourceKeep            = "keep"
)

// Selection kinds.
const (
	SelectionIDs    = "ids"
	SelectionFilter = "filter"
	SelectionNone   = "none"
)

// MaxCatchupPasses bounds how often an include_new_files job resolves its
// filter again for files that arrived while it ran.
const MaxCatchupPasses = 5

var (
	// ErrMigrationActive refuses a second job while one is active.
	ErrMigrationActive = errors.New("a file move is already in progress; wait for it to finish or cancel it first")
	// ErrMigrationState refuses an action the job's state does not allow.
	ErrMigrationState = errors.New("this move cannot do that in its current state")
	// ErrLeaseLost means another worker took the item over (its lease
	// expired), so this worker must drop it.
	ErrLeaseLost = errors.New("storage move item lease lost")
	// ErrTargetKeyConflict means the target key is queued for deletion on
	// the target, so the copy must be written under another key.
	ErrTargetKeyConflict = errors.New("target key is queued for deletion")
)

// MigrationSelection is what a job moves: explicit ids or a filter
// snapshot.
type MigrationSelection struct {
	IDs    []uuid.UUID      `json:"ids,omitempty"`
	Filter *InventoryFilter `json:"filter,omitempty"`
}

// MigrationJob is one row of storage_migration_jobs.
type MigrationJob struct {
	ID                   uuid.UUID          `json:"id"`
	Mode                 string             `json:"mode"`
	State                string             `json:"state"`
	TargetProviderID     *uuid.UUID         `json:"target_provider_id"`
	TargetProviderName   string             `json:"target_provider_name"`
	SelectionKind        string             `json:"selection_kind"`
	Selection            MigrationSelection `json:"selection"`
	IncludeNewFiles      bool               `json:"include_new_files"`
	ActivatedTarget      bool               `json:"activated_target"`
	SnapshotAt           *time.Time         `json:"snapshot_at,omitempty"`
	CatchupPasses        int                `json:"catchup_passes"`
	SourceDeletion       string             `json:"source_deletion"`
	SourceDeletionDays   *int               `json:"source_deletion_days,omitempty"`
	Concurrency          int                `json:"concurrency"`
	BandwidthBytesPerSec int64              `json:"bandwidth_bytes_per_sec"`
	TotalItems           int64              `json:"total_items"`
	TotalBytes           int64              `json:"total_bytes"`
	MovedItems           int64              `json:"moved_items"`
	MovedBytes           int64              `json:"moved_bytes"`
	FailedItems          int64              `json:"failed_items"`
	SkippedItems         int64              `json:"skipped_items"`
	CancelledItems       int64              `json:"cancelled_items"`
	Error                string             `json:"error,omitempty"`
	CreatedBy            *uuid.UUID         `json:"created_by,omitempty"`
	CreatedAt            time.Time          `json:"created_at"`
	StartedAt            *time.Time         `json:"started_at,omitempty"`
	FinishedAt           *time.Time         `json:"finished_at,omitempty"`
	UpdatedAt            time.Time          `json:"updated_at"`
	Version              int64              `json:"version"`
}

const jobColumns = `id, mode, state, target_provider_id, target_provider_name, selection_kind, selection, include_new_files,
	activated_target, snapshot_at, catchup_passes, source_deletion, source_deletion_days, concurrency, bandwidth_bytes_per_sec,
	total_items, total_bytes, moved_items, moved_bytes, failed_items, skipped_items, cancelled_items, COALESCE(error, ''),
	created_by, created_at, started_at, finished_at, updated_at, version`

func scanJob(row pgx.Row) (*MigrationJob, error) {
	var j MigrationJob
	var sel []byte
	err := row.Scan(&j.ID, &j.Mode, &j.State, &j.TargetProviderID, &j.TargetProviderName, &j.SelectionKind, &sel, &j.IncludeNewFiles,
		&j.ActivatedTarget, &j.SnapshotAt, &j.CatchupPasses, &j.SourceDeletion, &j.SourceDeletionDays, &j.Concurrency, &j.BandwidthBytesPerSec,
		&j.TotalItems, &j.TotalBytes, &j.MovedItems, &j.MovedBytes, &j.FailedItems, &j.SkippedItems, &j.CancelledItems, &j.Error,
		&j.CreatedBy, &j.CreatedAt, &j.StartedAt, &j.FinishedAt, &j.UpdatedAt, &j.Version)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if len(sel) > 0 {
		if err := json.Unmarshal(sel, &j.Selection); err != nil {
			return nil, fmt.Errorf("storage move %s selection: %w", j.ID, err)
		}
	}
	return &j, nil
}

// StorageMigrationRepo stores file-move jobs and their items.
type StorageMigrationRepo struct {
	db database.DBTX
}

func NewStorageMigrationRepo(db database.DBTX) *StorageMigrationRepo {
	return &StorageMigrationRepo{db: db}
}

func (r *StorageMigrationRepo) tx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	db, ok := r.db.(TxStarter)
	if !ok {
		return errors.New("storage moves: transactions unavailable")
	}
	return InTx(ctx, db, fn)
}

// CreateJob inserts a job. A move job is queued (the worker resolves its
// selection and starts it); a new-files-only job is recorded completed.
// The target provider's row is locked for share so a concurrent removal of
// it waits, and the single-active-job index refuses a second active job.
func (r *StorageMigrationRepo) CreateJob(ctx context.Context, j *MigrationJob) error {
	sel, err := json.Marshal(j.Selection)
	if err != nil {
		return err
	}
	return r.tx(ctx, func(tx pgx.Tx) error {
		var name string
		if err := tx.QueryRow(ctx, `SELECT name FROM storage_providers WHERE id = $1 FOR SHARE`, j.TargetProviderID).Scan(&name); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		j.TargetProviderName = name
		row := tx.QueryRow(ctx, `INSERT INTO storage_migration_jobs
		    (mode, state, target_provider_id, target_provider_name, selection_kind, selection, include_new_files, activated_target,
		     source_deletion, source_deletion_days, concurrency, bandwidth_bytes_per_sec, created_by,
		     started_at, finished_at, snapshot_at)
		  VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13,
		     CASE WHEN $2 = 'completed' THEN NOW() END, CASE WHEN $2 = 'completed' THEN NOW() END, CASE WHEN $2 = 'completed' THEN NOW() END)
		  RETURNING `+jobColumns,
			j.Mode, j.State, j.TargetProviderID, name, j.SelectionKind, sel, j.IncludeNewFiles, j.ActivatedTarget,
			j.SourceDeletion, j.SourceDeletionDays, j.Concurrency, j.BandwidthBytesPerSec, j.CreatedBy)
		out, err := scanJob(row)
		if err != nil {
			if isUniqueViolation(err) {
				return ErrMigrationActive
			}
			return err
		}
		*j = *out
		return nil
	})
}

// GetJob returns one job.
func (r *StorageMigrationRepo) GetJob(ctx context.Context, id uuid.UUID) (*MigrationJob, error) {
	return scanJob(r.db.QueryRow(ctx, `SELECT `+jobColumns+` FROM storage_migration_jobs WHERE id = $1`, id))
}

// ActiveJob returns the active job, or ErrNotFound.
func (r *StorageMigrationRepo) ActiveJob(ctx context.Context) (*MigrationJob, error) {
	return scanJob(r.db.QueryRow(ctx, `SELECT `+jobColumns+` FROM storage_migration_jobs
	  WHERE state IN ('queued', 'running', 'paused', 'cancelling') LIMIT 1`))
}

// ListJobs returns jobs newest first, before the job `before` (uuid.Nil for
// the first page), and whether more remain.
func (r *StorageMigrationRepo) ListJobs(ctx context.Context, before uuid.UUID, limit int) ([]*MigrationJob, bool, error) {
	var rows pgx.Rows
	var err error
	if before == uuid.Nil {
		rows, err = r.db.Query(ctx, `SELECT `+jobColumns+` FROM storage_migration_jobs ORDER BY created_at DESC, id DESC LIMIT $1`, limit+1)
	} else {
		rows, err = r.db.Query(ctx, `SELECT `+jobColumns+` FROM storage_migration_jobs
		  WHERE (created_at, id) < (SELECT created_at, id FROM storage_migration_jobs WHERE id = $1)
		  ORDER BY created_at DESC, id DESC LIMIT $2`, before, limit+1)
	}
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []*MigrationJob{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, j)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, nil
}

// lockJob locks the job row; every transaction that changes a job or its
// items takes this lock first, so they never deadlock on each other.
func lockJob(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*MigrationJob, error) {
	return scanJob(tx.QueryRow(ctx, `SELECT `+jobColumns+` FROM storage_migration_jobs WHERE id = $1 FOR UPDATE`, id))
}

func bumpJob(ctx context.Context, tx pgx.Tx, id uuid.UUID, set string, args ...any) error {
	q := `UPDATE storage_migration_jobs SET ` + set + `, updated_at = NOW(), version = version + 1 WHERE id = $1`
	_, err := tx.Exec(ctx, q, append([]any{id}, args...)...)
	return err
}

// resolveBatch is how many files one statement of resolveSelection adds.
// On PostgreSQL 16 with 400,000 stored files a statement of 20,000 took at
// most 0.7 seconds; one statement for the whole selection took 4.6 seconds
// for 300,000 files and grew with the selection, so a large enough move
// could never start within database.worker_statement_timeout. A variable so
// tests can make it small.
var resolveBatch = 20000

// resolveSelection inserts the job's items for the files its selection
// names that are not already on the target and not already items of the
// job, created no later than upTo, and adds them to the job's totals.
//
// The files are walked in (created_at, id) order, resolveBatch per
// statement, so every statement stays short however many files the job
// selects. All of them run in the caller's transaction: the job's items
// and totals still appear together or not at all, and a cancelled
// statement leaves the job as it was (queued, for StartJob) to be resolved
// again on the worker's next round.
func resolveSelection(ctx context.Context, tx pgx.Tx, j *MigrationJob, upTo time.Time) (int64, error) {
	var total, totalBytes int64
	var afterAt time.Time
	var afterID uuid.UUID
	for first := true; ; first = false {
		b := &sqlBuilder{}
		jobArg := b.arg(j.ID)
		b.add("a.provider_id <> " + b.arg(*j.TargetProviderID))
		b.add("a.created_at <= " + b.arg(upTo))
		from := inventoryFrom
		switch j.SelectionKind {
		case SelectionIDs:
			b.add("a.id = ANY(" + b.arg(j.Selection.IDs) + ")")
			from = `
  FROM attachments a`
		case SelectionFilter:
			if j.Selection.Filter != nil {
				j.Selection.Filter.apply(b)
			}
		default:
			return 0, nil
		}
		if !first {
			b.add("(a.created_at, a.id) > (" + b.arg(afterAt) + "::timestamptz, " + b.arg(afterID) + "::uuid)")
		}
		limitArg := b.arg(resolveBatch)
		// Planned for each batch's own bound (an unnamed statement): the
		// cached generic plan PostgreSQL switches to after a few runs
		// guesses a third of the files lie past the bound and joins them all
		// before sorting, about 3.7 seconds a batch instead of 0.2.
		args := append([]any{pgx.QueryExecModeDescribeExec}, b.args...)
		var selected, n, bytes int64
		var lastAt *time.Time
		var lastID *uuid.UUID
		err := tx.QueryRow(ctx, `WITH sel AS MATERIALIZED (
		    SELECT a.id, a.filename, a.size_bytes, a.provider_id, a.storage_key, a.created_at`+from+b.clause()+`
		    ORDER BY a.created_at, a.id
		    LIMIT `+limitArg+`),
		  ins AS (
		    INSERT INTO storage_migration_items (job_id, attachment_id, filename, size_bytes, source_provider_id, source_key)
		    SELECT `+jobArg+`, sel.id, sel.filename, sel.size_bytes, sel.provider_id, sel.storage_key FROM sel
		    ORDER BY sel.created_at, sel.id
		    ON CONFLICT (job_id, attachment_id) DO NOTHING
		    RETURNING size_bytes),
		  last AS (SELECT sel.created_at, sel.id FROM sel ORDER BY sel.created_at DESC, sel.id DESC LIMIT 1)
		  SELECT (SELECT count(*) FROM sel), (SELECT count(*) FROM ins), (SELECT COALESCE(sum(size_bytes), 0)::bigint FROM ins),
		         (SELECT created_at FROM last), (SELECT id FROM last)`, args...).Scan(&selected, &n, &bytes, &lastAt, &lastID)
		if err != nil {
			return 0, err
		}
		total += n
		totalBytes += bytes
		if selected < int64(resolveBatch) || lastAt == nil || lastID == nil {
			break
		}
		afterAt, afterID = *lastAt, *lastID
	}
	if total > 0 {
		if err := bumpJob(ctx, tx, j.ID, `total_items = total_items + $2, total_bytes = total_bytes + $3`, total, totalBytes); err != nil {
			return 0, err
		}
	}
	return total, nil
}

// StartJob resolves a queued job's selection into items and sets it
// running (or completed, when nothing matched). Only one caller wins; the
// others find it no longer queued and do nothing. started reports whether
// this call started it.
func (r *StorageMigrationRepo) StartJob(ctx context.Context, id uuid.UUID) (job *MigrationJob, started bool, err error) {
	err = r.tx(ctx, func(tx pgx.Tx) error {
		j, err := lockJob(ctx, tx, id)
		if err != nil {
			return err
		}
		if j.State != JobQueued {
			job = j
			return nil
		}
		if j.TargetProviderID == nil {
			if err := bumpJob(ctx, tx, id, `state = 'failed', error = 'the target provider was removed', finished_at = NOW()`); err != nil {
				return err
			}
		} else {
			var now time.Time
			if err := tx.QueryRow(ctx, `SELECT NOW()`).Scan(&now); err != nil {
				return err
			}
			if _, err := resolveSelection(ctx, tx, j, now); err != nil {
				return err
			}
			if err := bumpJob(ctx, tx, id, `state = 'running', started_at = NOW(), snapshot_at = $2`, now); err != nil {
				return err
			}
		}
		started = true
		job, err = lockJob(ctx, tx, id)
		return err
	})
	return job, started, err
}

// ClaimedItem is an item a worker leased.
type ClaimedItem struct {
	ID               int64
	JobID            uuid.UUID
	AttachmentID     uuid.UUID
	SourceProviderID uuid.UUID
	SourceKey        string
	TargetKey        string
	SizeBytes        int64
	Attempts         int
	Token            uuid.UUID
	TargetProviderID uuid.UUID
}

// ClaimItems leases up to max due items of a running job, never more than
// the job's concurrency counting items other workers hold. Items whose
// lease expired (their worker died) are claimed again. Each claim counts an
// attempt.
func (r *StorageMigrationRepo) ClaimItems(ctx context.Context, jobID uuid.UUID, max int, lease time.Duration) ([]ClaimedItem, error) {
	var out []ClaimedItem
	err := r.tx(ctx, func(tx pgx.Tx) error {
		out = nil
		j, err := lockJob(ctx, tx, jobID)
		if err != nil {
			return err
		}
		if j.State != JobRunning || j.TargetProviderID == nil {
			return nil
		}
		var inflight int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM storage_migration_items
		  WHERE job_id = $1 AND state = 'copying' AND claimed_until > NOW()`, jobID).Scan(&inflight); err != nil {
			return err
		}
		n := j.Concurrency - inflight
		if n > max {
			n = max
		}
		if n <= 0 {
			return nil
		}
		// Pick the items first, then update exactly those. As a sub-select
		// of the UPDATE (`WHERE id IN (SELECT ... LIMIT n FOR UPDATE SKIP
		// LOCKED)`) the limit is not guaranteed, since PostgreSQL may
		// evaluate the sub-select more than once: it was seen claiming every
		// due item of a job at once, past the job's concurrency and so its
		// bandwidth limit.
		idRows, err := tx.Query(ctx, `SELECT id FROM storage_migration_items
		   WHERE job_id = $1
		     AND ((state = 'pending' AND next_attempt_at <= NOW()) OR (state = 'copying' AND claimed_until <= NOW()))
		   ORDER BY next_attempt_at, id
		   LIMIT $2
		   FOR UPDATE SKIP LOCKED`, jobID, n)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(idRows, pgx.RowTo[int64])
		if err != nil || len(ids) == 0 {
			return err
		}
		rows, err := tx.Query(ctx, `UPDATE storage_migration_items it
		    SET state = 'copying', claim_token = gen_random_uuid(), claimed_until = NOW() + make_interval(secs => $2),
		        attempts = attempts + 1
		  WHERE it.id = ANY($1)
		  RETURNING it.id, it.attachment_id, it.source_provider_id, it.source_key, COALESCE(it.target_key, ''), it.size_bytes,
		            it.attempts, it.claim_token`, ids, lease.Seconds())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			it := ClaimedItem{JobID: jobID, TargetProviderID: *j.TargetProviderID}
			if err := rows.Scan(&it.ID, &it.AttachmentID, &it.SourceProviderID, &it.SourceKey, &it.TargetKey, &it.SizeBytes,
				&it.Attempts, &it.Token); err != nil {
				return err
			}
			out = append(out, it)
		}
		return rows.Err()
	})
	return out, err
}

// Heartbeat extends an item's lease while it is being copied. It returns
// ErrLeaseLost when another worker holds the item now.
func (r *StorageMigrationRepo) Heartbeat(ctx context.Context, it ClaimedItem, lease time.Duration) error {
	tag, err := r.db.Exec(ctx, `UPDATE storage_migration_items SET claimed_until = NOW() + make_interval(secs => $3)
	  WHERE id = $1 AND claim_token = $2 AND state = 'copying'`, it.ID, it.Token, lease.Seconds())
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrLeaseLost
	}
	return nil
}

// AttachmentLocation is where a file is stored now.
type AttachmentLocation struct {
	ProviderID  uuid.UUID
	StorageKey  string
	SizeBytes   int64
	ContentType string
	Filename    string
}

// Locate returns where an attachment is stored, or ErrNotFound when it was
// deleted.
func (r *StorageMigrationRepo) Locate(ctx context.Context, attachmentID uuid.UUID) (*AttachmentLocation, error) {
	var l AttachmentLocation
	err := r.db.QueryRow(ctx, `SELECT provider_id, storage_key, size_bytes, content_type, filename FROM attachments WHERE id = $1`, attachmentID).
		Scan(&l.ProviderID, &l.StorageKey, &l.SizeBytes, &l.ContentType, &l.Filename)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &l, nil
}

// PrepareTarget records the item's current source (the file's location
// now) and chooses its key on the target: the source key, unless the
// target has that key waiting to be deleted or kept from an earlier move,
// in which case a key unique to this item. The choice is kept across
// attempts.
func (r *StorageMigrationRepo) PrepareTarget(ctx context.Context, it *ClaimedItem, loc *AttachmentLocation) error {
	return r.tx(ctx, func(tx pgx.Tx) error {
		key := it.TargetKey
		if key == "" || it.SourceKey != loc.StorageKey {
			var taken bool
			if err := tx.QueryRow(ctx, `SELECT
			    EXISTS (SELECT 1 FROM storage_deletion_queue WHERE provider_id = $1 AND storage_key = $2)
			 OR EXISTS (SELECT 1 FROM storage_migration_items WHERE source_provider_id = $1 AND source_key = $2 AND source_state = 'kept')
			 OR EXISTS (SELECT 1 FROM attachments WHERE provider_id = $1 AND storage_key = $2)`,
				it.TargetProviderID, loc.StorageKey).Scan(&taken); err != nil {
				return err
			}
			key = loc.StorageKey
			if taken {
				key = UniqueMoveKey(loc.StorageKey, it.ID)
			}
		}
		tag, err := tx.Exec(ctx, `UPDATE storage_migration_items
		    SET source_provider_id = $3, source_key = $4, size_bytes = $5, target_key = $6
		  WHERE id = $1 AND claim_token = $2 AND state = 'copying'`,
			it.ID, it.Token, loc.ProviderID, loc.StorageKey, loc.SizeBytes, key)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrLeaseLost
		}
		it.SourceProviderID, it.SourceKey, it.SizeBytes, it.TargetKey = loc.ProviderID, loc.StorageKey, loc.SizeBytes, key
		return nil
	})
}

// UniqueMoveKey is the key a copy is written under when the target already
// has the file's key queued for deletion or kept: the same folder, with a
// subfolder named for the move item.
func UniqueMoveKey(key string, itemID int64) string {
	dir, file := path.Split(key)
	return dir + "m" + strconv.FormatInt(itemID, 10) + "/" + file
}

// ResetTargetKey drops the item's chosen target key, so the next attempt
// chooses again.
func (r *StorageMigrationRepo) ResetTargetKey(ctx context.Context, it ClaimedItem) error {
	_, err := r.db.Exec(ctx, `UPDATE storage_migration_items SET target_key = NULL WHERE id = $1 AND claim_token = $2`, it.ID, it.Token)
	return err
}

// SwitchOutcome is how a verified copy ended.
type SwitchOutcome int

const (
	// SwitchMoved: the file now points at the target.
	SwitchMoved SwitchOutcome = iota
	// SwitchSkipped: the file was deleted (or changed) during the copy; the
	// target copy is queued for deletion.
	SwitchSkipped
	// SwitchCancelled: the job was cancelled during the copy; the target
	// copy is queued for deletion and the file stays where it was.
	SwitchCancelled
)

// SourcePolicy is what happens to the source copy after a move.
type SourcePolicy struct {
	// Keep keeps it; otherwise it is queued for deletion at DeleteAt.
	Keep     bool
	DeleteAt time.Time
}

// SwitchProvider points the file at its verified copy on the target, in
// one transaction with the item's outcome and the job's counters: the
// attachment row changes only if it still names the source the copy was
// made from, so a file deleted or changed meanwhile is never pointed at a
// copy, and the copy is queued for deletion instead. The source copy is
// queued for deletion at policy.DeleteAt, or recorded as kept.
func (r *StorageMigrationRepo) SwitchProvider(ctx context.Context, it ClaimedItem, checksum string, policy SourcePolicy) (SwitchOutcome, error) {
	var outcome SwitchOutcome
	err := r.tx(ctx, func(tx pgx.Tx) error {
		j, err := lockJob(ctx, tx, it.JobID)
		if err != nil {
			return err
		}
		var state string
		var token *uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT state, claim_token FROM storage_migration_items WHERE id = $1 FOR UPDATE`, it.ID).Scan(&state, &token); err != nil {
			return err
		}
		if state != ItemCopying || token == nil || *token != it.Token {
			return ErrLeaseLost
		}
		queueTarget := func() error {
			_, err := tx.Exec(ctx, `INSERT INTO storage_deletion_queue (provider_id, storage_key) VALUES ($1, $2)
			  ON CONFLICT (provider_id, storage_key) DO UPDATE SET next_attempt_at = LEAST(storage_deletion_queue.next_attempt_at, NOW())`,
				it.TargetProviderID, it.TargetKey)
			return err
		}
		if j.State == JobCancelling || j.State == JobCancelled {
			outcome = SwitchCancelled
			if err := queueTarget(); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE storage_migration_items SET state = 'cancelled', finished_at = NOW(), claim_token = NULL,
			    claimed_until = NULL, last_error = 'cancelled during the copy; the file stayed where it was' WHERE id = $1`, it.ID); err != nil {
				return err
			}
			return bumpJob(ctx, tx, it.JobID, `cancelled_items = cancelled_items + 1`)
		}
		var conflict bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM storage_deletion_queue WHERE provider_id = $1 AND storage_key = $2)`,
			it.TargetProviderID, it.TargetKey).Scan(&conflict); err != nil {
			return err
		}
		if conflict {
			return ErrTargetKeyConflict
		}
		tag, err := tx.Exec(ctx, `UPDATE attachments SET provider_id = $2, storage_key = $3
		  WHERE id = $1 AND provider_id = $4 AND storage_key = $5`,
			it.AttachmentID, it.TargetProviderID, it.TargetKey, it.SourceProviderID, it.SourceKey)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			outcome = SwitchSkipped
			if err := queueTarget(); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE storage_migration_items SET state = 'skipped', finished_at = NOW(), claim_token = NULL,
			    claimed_until = NULL, last_error = 'the file was deleted during the move; its copy was removed' WHERE id = $1`, it.ID); err != nil {
				return err
			}
			return bumpJob(ctx, tx, it.JobID, `skipped_items = skipped_items + 1`)
		}
		outcome = SwitchMoved
		srcState, deleteAt := "kept", (*time.Time)(nil)
		if !policy.Keep {
			srcState, deleteAt = "scheduled", &policy.DeleteAt
			if _, err := tx.Exec(ctx, `INSERT INTO storage_deletion_queue (provider_id, storage_key, next_attempt_at) VALUES ($1, $2, $3)
			  ON CONFLICT (provider_id, storage_key) DO UPDATE SET next_attempt_at = LEAST(storage_deletion_queue.next_attempt_at, EXCLUDED.next_attempt_at)`,
				it.SourceProviderID, it.SourceKey, policy.DeleteAt); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE storage_migration_items
		    SET state = 'moved', finished_at = NOW(), claim_token = NULL, claimed_until = NULL, last_error = NULL,
		        checksum_sha256 = $2, source_state = $3, source_delete_at = $4
		  WHERE id = $1`, it.ID, checksum, srcState, deleteAt); err != nil {
			return err
		}
		return bumpJob(ctx, tx, it.JobID, `moved_items = moved_items + 1, moved_bytes = moved_bytes + $2`, it.SizeBytes)
	})
	return outcome, err
}

// SkipItem ends an item without copying: the file is gone, or already on
// the target.
func (r *StorageMigrationRepo) SkipItem(ctx context.Context, it ClaimedItem, reason string) error {
	return r.tx(ctx, func(tx pgx.Tx) error {
		if _, err := lockJob(ctx, tx, it.JobID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE storage_migration_items SET state = 'skipped', finished_at = NOW(), claim_token = NULL,
		    claimed_until = NULL, last_error = $3 WHERE id = $1 AND claim_token = $2 AND state = 'copying'`, it.ID, it.Token, reason)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrLeaseLost
		}
		return bumpJob(ctx, tx, it.JobID, `skipped_items = skipped_items + 1`)
	})
}

// FailAttempt records a failed attempt: the item is retried at retryAt, or
// marked failed when final. A cancelled job's item is cancelled instead.
// The caller has removed (or queued) any partial copy.
func (r *StorageMigrationRepo) FailAttempt(ctx context.Context, it ClaimedItem, msg string, retryAt time.Time, final bool) error {
	if len(msg) > 1000 {
		msg = msg[:1000]
	}
	return r.tx(ctx, func(tx pgx.Tx) error {
		j, err := lockJob(ctx, tx, it.JobID)
		if err != nil {
			return err
		}
		if j.State == JobCancelling || j.State == JobCancelled {
			tag, err := tx.Exec(ctx, `UPDATE storage_migration_items SET state = 'cancelled', finished_at = NOW(), claim_token = NULL,
			    claimed_until = NULL, last_error = $3 WHERE id = $1 AND claim_token = $2 AND state = 'copying'`, it.ID, it.Token, msg)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			return bumpJob(ctx, tx, it.JobID, `cancelled_items = cancelled_items + 1`)
		}
		if final {
			tag, err := tx.Exec(ctx, `UPDATE storage_migration_items SET state = 'failed', finished_at = NOW(), claim_token = NULL,
			    claimed_until = NULL, last_error = $3 WHERE id = $1 AND claim_token = $2 AND state = 'copying'`, it.ID, it.Token, msg)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return ErrLeaseLost
			}
			return bumpJob(ctx, tx, it.JobID, `failed_items = failed_items + 1`)
		}
		tag, err := tx.Exec(ctx, `UPDATE storage_migration_items SET state = 'pending', claim_token = NULL, claimed_until = NULL,
		    last_error = $3, next_attempt_at = $4 WHERE id = $1 AND claim_token = $2 AND state = 'copying'`, it.ID, it.Token, msg, retryAt)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrLeaseLost
		}
		return bumpJob(ctx, tx, it.JobID, `error = NULL`)
	})
}

// ExpireLeasesOver marks items whose lease expired after maxAttempts
// claims as failed: their worker died that many times.
func (r *StorageMigrationRepo) ExpireLeasesOver(ctx context.Context, jobID uuid.UUID, maxAttempts int) (int64, error) {
	var n int64
	err := r.tx(ctx, func(tx pgx.Tx) error {
		if _, err := lockJob(ctx, tx, jobID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE storage_migration_items SET state = 'failed', finished_at = NOW(), claim_token = NULL,
		    claimed_until = NULL, last_error = COALESCE(last_error, 'the worker copying this file stopped ' || attempts || ' times')
		  WHERE job_id = $1 AND state = 'copying' AND claimed_until <= NOW() AND attempts >= $2`, jobID, maxAttempts)
		if err != nil {
			return err
		}
		n = tag.RowsAffected()
		if n > 0 {
			return bumpJob(ctx, tx, jobID, `failed_items = failed_items + $2`, n)
		}
		return nil
	})
	return n, err
}

// FinishResult says what Finish did.
type FinishResult struct {
	Job      *MigrationJob
	Finished bool // the job reached a final state in this call
	Caughtup int64
}

// Finish ends a job whose items are all done: a cancelling job becomes
// cancelled; a running one completes (with errors when some failed),
// after first resolving its filter again when it includes new files and
// has catch-up passes left. Nothing happens while items are pending or
// being copied. One caller wins.
func (r *StorageMigrationRepo) Finish(ctx context.Context, jobID uuid.UUID) (FinishResult, error) {
	var res FinishResult
	err := r.tx(ctx, func(tx pgx.Tx) error {
		res = FinishResult{}
		j, err := lockJob(ctx, tx, jobID)
		if err != nil {
			return err
		}
		res.Job = j
		if j.State != JobRunning && j.State != JobCancelling {
			return nil
		}
		openStates := `state IN ('pending', 'copying')`
		if j.State == JobCancelling {
			// Items whose worker stopped while the job was cancelling are
			// not claimed again: they are cancelled, and any copy they
			// left on the target is queued for deletion.
			var n int64
			if err := tx.QueryRow(ctx, `WITH c AS (
			    UPDATE storage_migration_items SET state = 'cancelled', finished_at = NOW(), claim_token = NULL, claimed_until = NULL,
			           last_error = 'cancelled during the copy; the file stayed where it was'
			     WHERE job_id = $1 AND state = 'copying' AND claimed_until <= NOW()
			    RETURNING target_key),
			  q AS (
			    INSERT INTO storage_deletion_queue (provider_id, storage_key)
			    SELECT $2, target_key FROM c WHERE target_key IS NOT NULL AND $2::uuid IS NOT NULL
			    ON CONFLICT (provider_id, storage_key) DO NOTHING
			    RETURNING 1)
			  SELECT count(*) FROM c`, jobID, j.TargetProviderID).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				if err := bumpJob(ctx, tx, jobID, `cancelled_items = cancelled_items + $2`, n); err != nil {
					return err
				}
			}
			openStates = `state = 'copying'`
		}
		var open int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM storage_migration_items WHERE job_id = $1 AND `+openStates,
			jobID).Scan(&open); err != nil {
			return err
		}
		if open > 0 {
			return nil
		}
		next := JobCancelled
		if j.State == JobRunning {
			if j.IncludeNewFiles && j.SelectionKind == SelectionFilter && j.CatchupPasses < MaxCatchupPasses && j.TargetProviderID != nil {
				var now time.Time
				if err := tx.QueryRow(ctx, `SELECT NOW()`).Scan(&now); err != nil {
					return err
				}
				n, err := resolveSelection(ctx, tx, j, now)
				if err != nil {
					return err
				}
				if err := bumpJob(ctx, tx, jobID, `catchup_passes = catchup_passes + 1, snapshot_at = $2`, now); err != nil {
					return err
				}
				if n > 0 {
					res.Caughtup = n
					res.Job, err = lockJob(ctx, tx, jobID)
					return err
				}
			}
			next = JobCompleted
			if j.FailedItems > 0 {
				next = JobCompletedWithErrors
			}
		}
		if err := bumpJob(ctx, tx, jobID, `state = $2, finished_at = NOW()`, next); err != nil {
			return err
		}
		res.Finished = true
		res.Job, err = lockJob(ctx, tx, jobID)
		return err
	})
	return res, err
}

// FailJob ends a job that cannot go on (its target provider is gone).
func (r *StorageMigrationRepo) FailJob(ctx context.Context, jobID uuid.UUID, msg string) (*MigrationJob, error) {
	var out *MigrationJob
	err := r.tx(ctx, func(tx pgx.Tx) error {
		j, err := lockJob(ctx, tx, jobID)
		if err != nil {
			return err
		}
		if !JobActive(j.State) {
			out = j
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE storage_migration_items SET state = 'cancelled', finished_at = NOW(), claim_token = NULL,
		    claimed_until = NULL, last_error = $2 WHERE job_id = $1 AND state = 'pending'`, jobID, msg); err != nil {
			return err
		}
		if err := bumpJob(ctx, tx, jobID, `state = 'failed', error = $2, finished_at = NOW(),
		    cancelled_items = (SELECT count(*) FROM storage_migration_items WHERE job_id = $1 AND state = 'cancelled')`, msg); err != nil {
			return err
		}
		out, err = lockJob(ctx, tx, jobID)
		return err
	})
	return out, err
}

// Pause stops a queued or running job from claiming more items; items
// being copied finish.
func (r *StorageMigrationRepo) Pause(ctx context.Context, jobID uuid.UUID) (*MigrationJob, error) {
	return r.transition(ctx, jobID, []string{JobRunning, JobQueued}, func(tx pgx.Tx, j *MigrationJob) error {
		return bumpJob(ctx, tx, jobID, `state = 'paused'`)
	})
}

// Resume lets a paused job go on: running when it was started, queued
// otherwise.
func (r *StorageMigrationRepo) Resume(ctx context.Context, jobID uuid.UUID) (*MigrationJob, error) {
	return r.transition(ctx, jobID, []string{JobPaused}, func(tx pgx.Tx, j *MigrationJob) error {
		if j.StartedAt == nil {
			return bumpJob(ctx, tx, jobID, `state = 'queued'`)
		}
		return bumpJob(ctx, tx, jobID, `state = 'running'`)
	})
}

// Cancel stops a job: files not started yet are not moved, files already
// moved stay moved, and files being copied are abandoned (their copies are
// removed). The job is cancelling until the workers let go of those.
func (r *StorageMigrationRepo) Cancel(ctx context.Context, jobID uuid.UUID) (*MigrationJob, error) {
	return r.transition(ctx, jobID, []string{JobQueued, JobRunning, JobPaused}, func(tx pgx.Tx, j *MigrationJob) error {
		tag, err := tx.Exec(ctx, `UPDATE storage_migration_items SET state = 'cancelled', finished_at = NOW(),
		    last_error = 'cancelled before it was moved; the file stayed where it was'
		  WHERE job_id = $1 AND state = 'pending'`, jobID)
		if err != nil {
			return err
		}
		var copying int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM storage_migration_items WHERE job_id = $1 AND state = 'copying'`, jobID).Scan(&copying); err != nil {
			return err
		}
		next := JobCancelling
		finished := ""
		if copying == 0 {
			next, finished = JobCancelled, ", finished_at = NOW()"
		}
		return bumpJob(ctx, tx, jobID, `state = $2, cancelled_items = cancelled_items + $3`+finished, next, tag.RowsAffected())
	})
}

// RetryFailed puts a job's failed items back in the queue with their
// attempts reset, and sets the job running again (a finished job only when
// no other job is active).
func (r *StorageMigrationRepo) RetryFailed(ctx context.Context, jobID uuid.UUID) (*MigrationJob, int64, error) {
	var n int64
	j, err := r.transition(ctx, jobID, []string{JobRunning, JobPaused, JobCompletedWithErrors, JobFailed}, func(tx pgx.Tx, j *MigrationJob) error {
		if j.TargetProviderID == nil {
			return ErrMigrationState
		}
		tag, err := tx.Exec(ctx, `UPDATE storage_migration_items SET state = 'pending', attempts = 0, next_attempt_at = NOW(),
		    finished_at = NULL WHERE job_id = $1 AND state = 'failed'`, jobID)
		if err != nil {
			return err
		}
		n = tag.RowsAffected()
		if n == 0 {
			return ErrMigrationState
		}
		set := `failed_items = failed_items - $2, error = NULL`
		if !JobActive(j.State) {
			set += `, state = 'running', finished_at = NULL`
		}
		if err := bumpJob(ctx, tx, jobID, set, n); err != nil {
			if isUniqueViolation(err) {
				return ErrMigrationActive
			}
			return err
		}
		return nil
	})
	return j, n, err
}

// ReleaseKept queues the source copies a finished job kept for deletion
// now. It returns how many were queued.
func (r *StorageMigrationRepo) ReleaseKept(ctx context.Context, jobID uuid.UUID) (*MigrationJob, int64, error) {
	var n int64
	j, err := r.transition(ctx, jobID, []string{JobCompleted, JobCompletedWithErrors, JobCancelled, JobFailed, JobRunning, JobPaused},
		func(tx pgx.Tx, j *MigrationJob) error {
			err := tx.QueryRow(ctx, `WITH rel AS (
			    UPDATE storage_migration_items SET source_state = 'released', source_delete_at = NOW()
			     WHERE job_id = $1 AND source_state = 'kept'
			    RETURNING source_provider_id, source_key),
			  ins AS (
			    INSERT INTO storage_deletion_queue (provider_id, storage_key)
			    SELECT DISTINCT source_provider_id, source_key FROM rel
			    ON CONFLICT (provider_id, storage_key) DO UPDATE SET next_attempt_at = LEAST(storage_deletion_queue.next_attempt_at, NOW())
			    RETURNING 1)
			  SELECT count(*) FROM rel`, jobID).Scan(&n)
			if err != nil {
				return err
			}
			if n == 0 {
				return ErrMigrationState
			}
			return bumpJob(ctx, tx, jobID, `error = error`)
		})
	return j, n, err
}

func (r *StorageMigrationRepo) transition(ctx context.Context, jobID uuid.UUID, from []string, fn func(tx pgx.Tx, j *MigrationJob) error) (*MigrationJob, error) {
	var out *MigrationJob
	err := r.tx(ctx, func(tx pgx.Tx) error {
		j, err := lockJob(ctx, tx, jobID)
		if err != nil {
			return err
		}
		ok := false
		for _, s := range from {
			if j.State == s {
				ok = true
			}
		}
		if !ok {
			return ErrMigrationState
		}
		if err := fn(tx, j); err != nil {
			return err
		}
		out, err = lockJob(ctx, tx, jobID)
		return err
	})
	return out, err
}

// MigrationStats is a job's live numbers beyond its counters.
type MigrationStats struct {
	InFlight       int64 `json:"in_flight"`
	Pending        int64 `json:"pending"`
	RemainingBytes int64 `json:"remaining_bytes"`
	BytesLastMin   int64 `json:"bytes_last_minute"`
	KeptSources    int64 `json:"kept_sources"`
	ScheduledLater int64 `json:"scheduled_source_deletions"`
}

// Stats returns the items being copied, still pending, the bytes moved in
// the last minute (the rate) and the source copies kept or scheduled.
func (r *StorageMigrationRepo) Stats(ctx context.Context, jobID uuid.UUID) (*MigrationStats, error) {
	var s MigrationStats
	err := r.db.QueryRow(ctx, `SELECT
	    (SELECT count(*) FROM storage_migration_items WHERE job_id = $1 AND state = 'copying'),
	    (SELECT count(*) FROM storage_migration_items WHERE job_id = $1 AND state = 'pending'),
	    (SELECT COALESCE(sum(size_bytes), 0)::bigint FROM storage_migration_items WHERE job_id = $1 AND state IN ('pending', 'copying')),
	    (SELECT COALESCE(sum(size_bytes), 0)::bigint FROM storage_migration_items
	      WHERE job_id = $1 AND state = 'moved' AND finished_at > NOW() - interval '60 seconds'),
	    (SELECT count(*) FROM storage_migration_items WHERE job_id = $1 AND source_state = 'kept'),
	    (SELECT count(*) FROM storage_migration_items WHERE job_id = $1 AND source_state = 'scheduled' AND source_delete_at > NOW())`,
		jobID).Scan(&s.InFlight, &s.Pending, &s.RemainingBytes, &s.BytesLastMin, &s.KeptSources, &s.ScheduledLater)
	return &s, err
}

// MigrationItem is one item in a job's failure report.
type MigrationItem struct {
	ID               int64      `json:"id"`
	AttachmentID     uuid.UUID  `json:"attachment_id"`
	Filename         string     `json:"filename"`
	SizeBytes        int64      `json:"size_bytes"`
	SourceProviderID uuid.UUID  `json:"source_provider_id"`
	State            string     `json:"state"`
	Attempts         int        `json:"attempts"`
	Error            string     `json:"error"`
	Checksum         string     `json:"checksum_sha256,omitempty"`
	FinishedAt       *time.Time `json:"finished_at,omitempty"`
}

// Items lists a job's items in one state, after the item id `after`.
func (r *StorageMigrationRepo) Items(ctx context.Context, jobID uuid.UUID, state string, after int64, limit int) ([]MigrationItem, bool, error) {
	rows, err := r.db.Query(ctx, `SELECT id, attachment_id, filename, size_bytes, source_provider_id, state, attempts,
	    COALESCE(last_error, ''), COALESCE(checksum_sha256, ''), finished_at
	  FROM storage_migration_items WHERE job_id = $1 AND state = $2 AND id > $3 ORDER BY id LIMIT $4`, jobID, state, after, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []MigrationItem{}
	for rows.Next() {
		var it MigrationItem
		if err := rows.Scan(&it.ID, &it.AttachmentID, &it.Filename, &it.SizeBytes, &it.SourceProviderID, &it.State, &it.Attempts,
			&it.Error, &it.Checksum, &it.FinishedAt); err != nil {
			return nil, false, err
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, nil
}

// ActiveJobIDs lists the jobs a worker has to look at: queued, running and
// cancelling ones (a paused job needs nothing).
func (r *StorageMigrationRepo) ActiveJobIDs(ctx context.Context) ([]uuid.UUID, error) {
	rows, err := r.db.Query(ctx, `SELECT id FROM storage_migration_jobs WHERE state IN ('queued', 'running', 'cancelling') ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// JobState returns a job's state, for workers checking whether to go on.
func (r *StorageMigrationRepo) JobState(ctx context.Context, jobID uuid.UUID) (string, error) {
	var s string
	err := r.db.QueryRow(ctx, `SELECT state FROM storage_migration_jobs WHERE id = $1`, jobID).Scan(&s)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return s, err
}
