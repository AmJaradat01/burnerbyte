package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

// Limits on what a stored-files request may ask for.
const (
	maxFilterIDs       = 200
	maxSelectionIDs    = 10000
	maxSearchLen       = 200
	maxAgeDays         = 36500
	DefaultFilesPage   = 50
	MaxFilesPage       = 200
	maxMoveConcurrency = 32
)

// ErrInvalidMigration is a request a file move cannot be built from; the
// message says why.
type ErrInvalidMigration struct{ Msg string }

func (e *ErrInvalidMigration) Error() string { return e.Msg }

func invalidMigration(format string, args ...any) error {
	return &ErrInvalidMigration{Msg: fmt.Sprintf(format, args...)}
}

// IsInvalidMigration reports whether err is an ErrInvalidMigration.
func IsInvalidMigration(err error) bool {
	var e *ErrInvalidMigration
	return errors.As(err, &e)
}

// StoredFileFilter selects stored files as the API takes it. Ages are
// relative to the moment the filter is resolved; created_from and
// created_to are absolute. Every set field must match.
type StoredFileFilter struct {
	OrgIDs        []uuid.UUID `json:"org_ids,omitempty"`
	InboxIDs      []uuid.UUID `json:"inbox_ids,omitempty"`
	ProviderIDs   []uuid.UUID `json:"provider_ids,omitempty"`
	TypeGroups    []string    `json:"type_groups,omitempty"`
	ContentType   string      `json:"content_type,omitempty"`
	OlderThanDays *int        `json:"older_than_days,omitempty"`
	NewerThanDays *int        `json:"newer_than_days,omitempty"`
	CreatedFrom   *time.Time  `json:"created_from,omitempty"`
	CreatedTo     *time.Time  `json:"created_to,omitempty"`
	MinSize       *int64      `json:"min_size,omitempty"`
	MaxSize       *int64      `json:"max_size,omitempty"`
	Search        string      `json:"search,omitempty"`
}

// Resolve validates the filter and turns relative ages into times as of
// now.
func (f StoredFileFilter) Resolve(now time.Time) (postgres.InventoryFilter, error) {
	out := postgres.InventoryFilter{OrgIDs: f.OrgIDs, InboxIDs: f.InboxIDs, ProviderIDs: f.ProviderIDs,
		ContentType: strings.TrimSpace(f.ContentType), MinSize: f.MinSize, MaxSize: f.MaxSize, Search: strings.TrimSpace(f.Search)}
	if len(f.OrgIDs) > maxFilterIDs || len(f.InboxIDs) > maxFilterIDs || len(f.ProviderIDs) > maxFilterIDs {
		return out, invalidMigration("at most %d organizations, inboxes or providers can be filtered on", maxFilterIDs)
	}
	for _, g := range f.TypeGroups {
		g = strings.TrimSpace(strings.ToLower(g))
		if !postgres.ValidTypeGroup(g) {
			return out, invalidMigration("unknown file type %q; use one of %s", g, strings.Join(postgres.TypeGroups, ", "))
		}
		out.TypeGroups = append(out.TypeGroups, g)
	}
	if len(out.ContentType) > 255 {
		return out, invalidMigration("content_type is too long")
	}
	if len(out.Search) > maxSearchLen {
		return out, invalidMigration("search is at most %d characters", maxSearchLen)
	}
	if (f.MinSize != nil && *f.MinSize < 0) || (f.MaxSize != nil && *f.MaxSize < 0) {
		return out, invalidMigration("sizes must not be negative")
	}
	if f.MinSize != nil && f.MaxSize != nil && *f.MinSize > *f.MaxSize {
		return out, invalidMigration("min_size is larger than max_size")
	}
	before, after := f.CreatedTo, f.CreatedFrom
	if f.OlderThanDays != nil {
		if *f.OlderThanDays < 0 || *f.OlderThanDays > maxAgeDays {
			return out, invalidMigration("older_than_days must be between 0 and %d", maxAgeDays)
		}
		t := now.Add(-time.Duration(*f.OlderThanDays) * 24 * time.Hour)
		if before == nil || t.Before(*before) {
			before = &t
		}
	}
	if f.NewerThanDays != nil {
		if *f.NewerThanDays < 0 || *f.NewerThanDays > maxAgeDays {
			return out, invalidMigration("newer_than_days must be between 0 and %d", maxAgeDays)
		}
		t := now.Add(-time.Duration(*f.NewerThanDays) * 24 * time.Hour)
		if after == nil || t.After(*after) {
			after = &t
		}
	}
	if before != nil && after != nil && !after.Before(*before) {
		return out, invalidMigration("the date range is empty")
	}
	out.CreatedBefore, out.CreatedAfter = before, after
	return out, nil
}

// StorageMigrationAuditor records audit entries for moves the worker
// finishes, with no request behind them. *audit.Recorder implements it.
type StorageMigrationAuditor interface {
	Record(ctx context.Context, orgID uuid.UUID, actorID *uuid.UUID, action, resourceType string, resourceID uuid.UUID, metadata any, ip string)
}

// StorageMigrationService lists stored files and runs file moves between
// providers. Anyone with platform.storage.view reads; starting and
// controlling moves is the owner's alone (platform.storage.migrate), with
// re-verification, a typed confirmation, an audit entry and an email for
// every action (the handler does those; this service enforces ownership
// again).
type StorageMigrationService struct {
	repo        *postgres.StorageMigrationRepo
	inventory   *postgres.StorageInventoryRepo
	admin       *StorageAdminService
	registry    StorageRegistry
	audit       StorageMigrationAuditor
	concurrency int
}

// NewStorageMigrationService wires the service. concurrency is the default
// number of files a move copies at once.
func NewStorageMigrationService(repo *postgres.StorageMigrationRepo, inventory *postgres.StorageInventoryRepo, admin *StorageAdminService,
	registry StorageRegistry, concurrency int) *StorageMigrationService {
	if concurrency <= 0 {
		concurrency = 4
	}
	if concurrency > maxMoveConcurrency {
		concurrency = maxMoveConcurrency
	}
	return &StorageMigrationService{repo: repo, inventory: inventory, admin: admin, registry: registry, concurrency: concurrency}
}

// SetAuditor installs the recorder for worker-side events.
func (s *StorageMigrationService) SetAuditor(a StorageMigrationAuditor) { s.audit = a }

// DefaultConcurrency is the concurrency a move gets when none is chosen.
func (s *StorageMigrationService) DefaultConcurrency() int { return s.concurrency }

// Files returns one page of stored files.
func (s *StorageMigrationService) Files(ctx context.Context, f StoredFileFilter, sort postgres.InventorySort, cursor string, limit int) (*postgres.InventoryPage, error) {
	inv, err := f.Resolve(time.Now())
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = DefaultFilesPage
	}
	if limit > MaxFilesPage {
		limit = MaxFilesPage
	}
	if sort != "" && !postgres.ValidInventorySort(sort) {
		return nil, invalidMigration("sort must be created_desc, created_asc, size_desc or size_asc")
	}
	page, err := s.inventory.List(ctx, inv, sort, cursor, limit)
	if errors.Is(err, postgres.ErrInvalidCursor) {
		return nil, invalidMigration("invalid cursor; start again from the first page")
	}
	return page, err
}

// FileTotals counts the files matching f, in all and per provider.
func (s *StorageMigrationService) FileTotals(ctx context.Context, f StoredFileFilter) (*postgres.InventoryTotals, error) {
	inv, err := f.Resolve(time.Now())
	if err != nil {
		return nil, err
	}
	return s.inventory.Totals(ctx, inv)
}

// FileOrgs lists the organizations for the filter.
func (s *StorageMigrationService) FileOrgs(ctx context.Context) ([]postgres.InventoryOrg, error) {
	return s.inventory.Orgs(ctx)
}

// FileInboxes finds inboxes for the filter.
func (s *StorageMigrationService) FileInboxes(ctx context.Context, q string, orgIDs []uuid.UUID) ([]postgres.InventoryInbox, error) {
	if len(q) > maxSearchLen {
		return nil, invalidMigration("search is at most %d characters", maxSearchLen)
	}
	return s.inventory.SearchInboxes(ctx, q, orgIDs, 20)
}

// MigrationSelectionInput is what a move takes: explicit file ids, or every
// file matching a filter when it starts.
type MigrationSelectionInput struct {
	IDs    []uuid.UUID       `json:"ids,omitempty"`
	Filter *StoredFileFilter `json:"filter,omitempty"`
}

// SourceDeletionInput says when a moved file's source copy is deleted:
// "immediate" (once the copy is verified, after a short safety window for
// downloads in progress), "delayed" (after days), or "keep".
type SourceDeletionInput struct {
	Mode string `json:"mode"`
	Days int    `json:"days,omitempty"`
}

// CreateMigrationInput starts a move. Mode "move" copies the selected files
// to the target (activate_target also makes the target the active provider,
// so new files go there too); mode "new_files_only" moves nothing and only
// makes the target active, so new files are written there while existing
// ones stay where they are.
type CreateMigrationInput struct {
	Mode                 string                   `json:"mode"`
	TargetProviderID     uuid.UUID                `json:"target_provider_id"`
	Selection            *MigrationSelectionInput `json:"selection,omitempty"`
	IncludeNewFiles      bool                     `json:"include_new_files"`
	ActivateTarget       bool                     `json:"activate_target"`
	SourceDeletion       *SourceDeletionInput     `json:"source_deletion,omitempty"`
	Concurrency          int                      `json:"concurrency,omitempty"`
	BandwidthBytesPerSec int64                    `json:"bandwidth_bytes_per_sec,omitempty"`
}

// CreateResult is a started move and the target's connection test.
type CreateResult struct {
	Job  *postgres.MigrationJob
	Test storage.ProbeResult
}

// Create starts a move, after a real connection test of the target passes.
func (s *StorageMigrationService) Create(ctx context.Context, actor uuid.UUID, in CreateMigrationInput) (*CreateResult, error) {
	if err := s.admin.RequireOwner(ctx, actor); err != nil {
		return nil, err
	}
	job, err := s.buildJob(in)
	if err != nil {
		return nil, err
	}
	if _, err := s.admin.Get(ctx, in.TargetProviderID); err != nil {
		return nil, err
	}
	if s.registry != nil {
		if _, err := s.registry.Provider(in.TargetProviderID); err != nil {
			return nil, invalidMigration("the target provider is not connected: %v", err)
		}
	}
	if job.Mode == postgres.MigrationModeMove {
		if _, err := s.repo.ActiveJob(ctx); err == nil {
			return nil, postgres.ErrMigrationActive
		} else if !errors.Is(err, postgres.ErrNotFound) {
			return nil, err
		}
	}
	var res storage.ProbeResult
	if in.Mode == postgres.MigrationModeNewFilesOnly || in.ActivateTarget {
		// Activation tests the provider and fails when the test does.
		_, res, err = s.admin.Activate(ctx, actor, in.TargetProviderID)
		if err != nil {
			return nil, err
		}
		job.ActivatedTarget = true
	} else {
		res, err = s.admin.TestSaved(ctx, in.TargetProviderID)
		if err != nil {
			return nil, err
		}
		if !res.OK {
			return nil, &ProbeFailedError{Result: res}
		}
	}
	job.CreatedBy = &actor
	if err := s.repo.CreateJob(ctx, job); err != nil {
		return nil, err
	}
	return &CreateResult{Job: job, Test: res}, nil
}

func (s *StorageMigrationService) buildJob(in CreateMigrationInput) (*postgres.MigrationJob, error) {
	if in.TargetProviderID == uuid.Nil {
		return nil, invalidMigration("target_provider_id is required")
	}
	target := in.TargetProviderID
	job := &postgres.MigrationJob{TargetProviderID: &target, Concurrency: s.concurrency}
	switch in.Mode {
	case postgres.MigrationModeNewFilesOnly:
		if in.Selection != nil && (len(in.Selection.IDs) > 0 || in.Selection.Filter != nil) {
			return nil, invalidMigration("new_files_only moves no files: leave the selection out")
		}
		job.Mode, job.State, job.SelectionKind = postgres.MigrationModeNewFilesOnly, postgres.JobCompleted, postgres.SelectionNone
		job.SourceDeletion = postgres.SourceKeep
		job.Concurrency = 1
		return job, nil
	case postgres.MigrationModeMove:
		job.Mode, job.State = postgres.MigrationModeMove, postgres.JobQueued
	default:
		return nil, invalidMigration("mode must be move or new_files_only")
	}
	if in.Selection == nil || (len(in.Selection.IDs) == 0) == (in.Selection.Filter == nil) {
		return nil, invalidMigration("selection must hold either ids or a filter")
	}
	if len(in.Selection.IDs) > 0 {
		if len(in.Selection.IDs) > maxSelectionIDs {
			return nil, invalidMigration("at most %d files can be selected by id; select all matching a filter instead", maxSelectionIDs)
		}
		if in.IncludeNewFiles {
			return nil, invalidMigration("include_new_files needs a filter selection")
		}
		job.SelectionKind = postgres.SelectionIDs
		job.Selection = postgres.MigrationSelection{IDs: dedupeIDs(in.Selection.IDs)}
	} else {
		f, err := in.Selection.Filter.Resolve(time.Now())
		if err != nil {
			return nil, err
		}
		job.SelectionKind = postgres.SelectionFilter
		job.Selection = postgres.MigrationSelection{Filter: &f}
		job.IncludeNewFiles = in.IncludeNewFiles
	}
	job.ActivatedTarget = in.ActivateTarget
	if in.SourceDeletion == nil {
		return nil, invalidMigration("source_deletion is required: immediate, delayed (with days) or keep")
	}
	switch in.SourceDeletion.Mode {
	case postgres.SourceDeleteImmediate, postgres.SourceKeep:
		if in.SourceDeletion.Days != 0 {
			return nil, invalidMigration("days is only used with source_deletion mode delayed")
		}
		job.SourceDeletion = in.SourceDeletion.Mode
	case postgres.SourceDeleteDelayed:
		if in.SourceDeletion.Days < 1 || in.SourceDeletion.Days > 365 {
			return nil, invalidMigration("days must be between 1 and 365")
		}
		d := in.SourceDeletion.Days
		job.SourceDeletion, job.SourceDeletionDays = postgres.SourceDeleteDelayed, &d
	default:
		return nil, invalidMigration("source_deletion mode must be immediate, delayed or keep")
	}
	if in.Concurrency != 0 {
		if in.Concurrency < 1 || in.Concurrency > maxMoveConcurrency {
			return nil, invalidMigration("concurrency must be between 1 and %d", maxMoveConcurrency)
		}
		job.Concurrency = in.Concurrency
	}
	if in.BandwidthBytesPerSec < 0 {
		return nil, invalidMigration("bandwidth_bytes_per_sec must not be negative")
	}
	if in.BandwidthBytesPerSec > 0 && in.BandwidthBytesPerSec < 64*1024 {
		return nil, invalidMigration("bandwidth_bytes_per_sec must be 0 (no limit) or at least 65536")
	}
	job.BandwidthBytesPerSec = in.BandwidthBytesPerSec
	return job, nil
}

func dedupeIDs(ids []uuid.UUID) []uuid.UUID {
	seen := make(map[uuid.UUID]bool, len(ids))
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if id != uuid.Nil && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// MigrationProgress is a job with its live numbers.
type MigrationProgress struct {
	Job                  *postgres.MigrationJob   `json:"job"`
	Stats                *postgres.MigrationStats `json:"stats"`
	RateBytesPerSec      int64                    `json:"rate_bytes_per_sec"`
	ETASeconds           *int64                   `json:"eta_seconds"`
	AlreadyMovedOnCancel bool                     `json:"moved_files_stay_moved"`
}

// moveRate is the bytes per second moved over the last minute, or over the
// time since the move started when that is shorter: dividing a move's first
// seconds by a whole minute understated its rate and overstated the time
// left.
func moveRate(j *postgres.MigrationJob, bytesLastMinute int64, now time.Time) int64 {
	window := 60.0
	if j.StartedAt != nil {
		if since := now.Sub(*j.StartedAt).Seconds(); since < window {
			window = max(since, 1)
		}
	}
	return int64(float64(bytesLastMinute) / window)
}

// Get returns a job and its progress.
func (s *StorageMigrationService) Get(ctx context.Context, id uuid.UUID) (*MigrationProgress, error) {
	j, err := s.repo.GetJob(ctx, id)
	if err != nil {
		return nil, err
	}
	st, err := s.repo.Stats(ctx, id)
	if err != nil {
		return nil, err
	}
	p := &MigrationProgress{Job: j, Stats: st, RateBytesPerSec: moveRate(j, st.BytesLastMin, time.Now()),
		AlreadyMovedOnCancel: j.MovedItems > 0 && (j.State == postgres.JobCancelled || j.State == postgres.JobCancelling)}
	if j.State == postgres.JobRunning && p.RateBytesPerSec > 0 {
		eta := st.RemainingBytes / p.RateBytesPerSec
		p.ETASeconds = &eta
	}
	return p, nil
}

// List returns the job history, newest first.
func (s *StorageMigrationService) List(ctx context.Context, before uuid.UUID, limit int) ([]*postgres.MigrationJob, bool, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	return s.repo.ListJobs(ctx, before, limit)
}

// Active returns the active job, or nil.
func (s *StorageMigrationService) Active(ctx context.Context) (*postgres.MigrationJob, error) {
	j, err := s.repo.ActiveJob(ctx)
	if errors.Is(err, postgres.ErrNotFound) {
		return nil, nil
	}
	return j, err
}

// Items lists a job's items in one state (the failure report is
// state=failed).
func (s *StorageMigrationService) Items(ctx context.Context, id uuid.UUID, state string, after int64, limit int) ([]postgres.MigrationItem, bool, error) {
	switch state {
	case postgres.ItemFailed, postgres.ItemSkipped, postgres.ItemMoved, postgres.ItemPending, postgres.ItemCopying, postgres.ItemCancelled:
	default:
		return nil, false, invalidMigration("state must be one of pending, copying, moved, skipped, failed, cancelled")
	}
	if _, err := s.repo.GetJob(ctx, id); err != nil {
		return nil, false, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return s.repo.Items(ctx, id, state, after, limit)
}

// Migration control actions.
const (
	MigrationPause   = "pause"
	MigrationResume  = "resume"
	MigrationCancel  = "cancel"
	MigrationRetry   = "retry"
	MigrationRelease = "release-sources"
)

// ControlResult is the job after an action, and how many items it touched.
type ControlResult struct {
	Job   *postgres.MigrationJob
	Count int64
}

// Control pauses, resumes, cancels, retries the failed files of, or
// releases the kept source copies of a job.
func (s *StorageMigrationService) Control(ctx context.Context, actor, id uuid.UUID, action string) (*ControlResult, error) {
	if err := s.admin.RequireOwner(ctx, actor); err != nil {
		return nil, err
	}
	var j *postgres.MigrationJob
	var n int64
	var err error
	switch action {
	case MigrationPause:
		j, err = s.repo.Pause(ctx, id)
	case MigrationResume:
		j, err = s.repo.Resume(ctx, id)
	case MigrationCancel:
		j, err = s.repo.Cancel(ctx, id)
	case MigrationRetry:
		j, n, err = s.repo.RetryFailed(ctx, id)
	case MigrationRelease:
		j, n, err = s.repo.ReleaseKept(ctx, id)
	default:
		return nil, invalidMigration("unknown action %q", action)
	}
	if err != nil {
		return nil, err
	}
	return &ControlResult{Job: j, Count: n}, nil
}

// Job returns one job without its live numbers.
func (s *StorageMigrationService) Job(ctx context.Context, id uuid.UUID) (*postgres.MigrationJob, error) {
	return s.repo.GetJob(ctx, id)
}

// MigrationNotice is one move event the owner is emailed about.
type MigrationNotice struct {
	Action string // started, paused, resumed, cancelled, ...
	Job    *postgres.MigrationJob
	Actor  string
	IP     string
	Extra  string
}

// MigrationSummary describes a job's outcome in one sentence.
func MigrationSummary(j *postgres.MigrationJob) string {
	if j.Mode == postgres.MigrationModeNewFilesOnly {
		return fmt.Sprintf("New files are now stored on %s; existing files stay where they are.", j.TargetProviderName)
	}
	s := fmt.Sprintf("%d of %d files moved (%s of %s)", j.MovedItems, j.TotalItems, humanBytes(j.MovedBytes), humanBytes(j.TotalBytes))
	if j.FailedItems > 0 {
		s += fmt.Sprintf(", %d failed", j.FailedItems)
	}
	if j.SkippedItems > 0 {
		s += fmt.Sprintf(", %d skipped", j.SkippedItems)
	}
	if j.CancelledItems > 0 {
		s += fmt.Sprintf(", %d not moved (cancelled)", j.CancelledItems)
	}
	s += "."
	if (j.State == postgres.JobCancelled || j.State == postgres.JobCancelling) && j.MovedItems > 0 {
		s += " Files already moved stay on the target."
	}
	return s
}

func humanBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}

// sourceDeletionText describes a job's source deletion policy.
func sourceDeletionText(j *postgres.MigrationJob) string {
	switch j.SourceDeletion {
	case postgres.SourceDeleteDelayed:
		if j.SourceDeletionDays != nil {
			return fmt.Sprintf("deleted %d day(s) after each file is moved", *j.SourceDeletionDays)
		}
	case postgres.SourceKeep:
		return "kept"
	}
	return "deleted once each copy is verified"
}

// NotifyMigration emails the owner about a move event.
func (s *StorageMigrationService) NotifyMigration(ctx context.Context, n MigrationNotice) {
	if s.admin == nil || s.admin.mailer == nil || n.Job == nil {
		return
	}
	owner, err := s.admin.owners.Get(ctx)
	if err != nil {
		return
	}
	actor := n.Actor
	if actor == "" {
		actor = "BurnerByte (automatic)"
	}
	s.admin.mailer.SendAsync("storage-move-alert", owner.Email, "Stored files move "+n.Action+": "+n.Job.TargetProviderName,
		"storage_migration.html", map[string]string{
			"Action":  n.Action,
			"Target":  n.Job.TargetProviderName,
			"Mode":    n.Job.Mode,
			"Summary": MigrationSummary(n.Job),
			"Sources": sourceDeletionText(n.Job),
			"Extra":   n.Extra,
			"JobID":   n.Job.ID.String(),
			"Actor":   actor,
			"IP":      n.IP,
			"When":    time.Now().UTC().Format("2006-01-02 15:04 UTC"),
		})
}

// MigrationAudit is the audit metadata of a job.
func MigrationAudit(j *postgres.MigrationJob, extra map[string]any) map[string]any {
	m := map[string]any{
		"job_id": j.ID.String(), "mode": j.Mode, "state": j.State, "target_provider_name": j.TargetProviderName,
		"selection_kind": j.SelectionKind, "include_new_files": j.IncludeNewFiles, "activated_target": j.ActivatedTarget,
		"source_deletion": j.SourceDeletion, "concurrency": j.Concurrency, "bandwidth_bytes_per_sec": j.BandwidthBytesPerSec,
		"total_items": j.TotalItems, "moved_items": j.MovedItems, "failed_items": j.FailedItems,
		"skipped_items": j.SkippedItems, "cancelled_items": j.CancelledItems,
	}
	if j.TargetProviderID != nil {
		m["target_provider_id"] = j.TargetProviderID.String()
	}
	if j.SourceDeletionDays != nil {
		m["source_deletion_days"] = *j.SourceDeletionDays
	}
	if j.SelectionKind == postgres.SelectionIDs {
		m["selected_ids"] = len(j.Selection.IDs)
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

// MigrationStarted implements worker.MigrationNotifier: the worker
// resolved the selection. The owner was emailed when the move was
// requested; this is logged only.
func (s *StorageMigrationService) MigrationStarted(_ context.Context, j *postgres.MigrationJob) {
	slog.Info("storage move started", "job_id", j.ID, "files", j.TotalItems, "bytes", j.TotalBytes, "target", j.TargetProviderName)
}

// MigrationFinished implements worker.MigrationNotifier: it audits the
// outcome and emails the owner.
func (s *StorageMigrationService) MigrationFinished(ctx context.Context, j *postgres.MigrationJob) {
	if s.audit != nil {
		id := uuid.Nil
		if j.TargetProviderID != nil {
			id = *j.TargetProviderID
		}
		s.audit.Record(ctx, uuid.Nil, nil, "admin.storage_migration_finished", "storage_provider", id, MigrationAudit(j, nil), "")
	}
	s.NotifyMigration(ctx, MigrationNotice{Action: strings.ReplaceAll(j.State, "_", " "), Job: j})
}
