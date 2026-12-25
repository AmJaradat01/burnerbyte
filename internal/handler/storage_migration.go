package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/clientip"
	"github.com/amjaradat01/burnerbyte/internal/middleware"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

// StorageMigrationHandler serves the stored-files inventory and file moves
// between storage providers (/admin/storage/files, /admin/storage/migrations).
// Every system admin reads them; only the platform owner starts or controls
// a move (platform.storage.migrate), and each such action re-verifies the
// owner, needs a typed confirmation, is audited and emailed to the owner.
type StorageMigrationHandler struct {
	svc  *service.StorageMigrationService
	base *StorageAdminHandler
}

// SetReports installs the reports middleware (see
// StorageAdminHandler.SetReports).
func (h *StorageMigrationHandler) SetReports(mw func(http.Handler) http.Handler) {
	h.base.SetReports(mw)
}

func (h *StorageMigrationHandler) reportsMw() func(http.Handler) http.Handler {
	return h.base.reportsMw()
}

// NewStorageMigrationHandler builds the handler; base supplies the
// permission check and the re-verification of the storage admin API.
func NewStorageMigrationHandler(svc *service.StorageMigrationService, base *StorageAdminHandler) *StorageMigrationHandler {
	return &StorageMigrationHandler{svc: svc, base: base}
}

// Routes mounts the stored-files and move endpoints; the caller has already
// required a signed-in system admin. Starting a move tests the target's
// connection first, so it shares the storage test limiter.
func (h *StorageMigrationHandler) Routes(r chi.Router, rl *middleware.RateLimiter) {
	r.With(h.reportsMw()).Get("/admin/storage/files", h.Files)
	r.With(h.reportsMw()).Get("/admin/storage/files/totals", h.Totals)
	r.Get("/admin/storage/files/orgs", h.Orgs)
	r.Get("/admin/storage/files/inboxes", h.Inboxes)
	r.Get("/admin/storage/migrations", h.List)
	r.With(rl.StorageTestLimiter).Post("/admin/storage/migrations", h.Create)
	r.Get("/admin/storage/migrations/{jobId}", h.Get)
	r.Get("/admin/storage/migrations/{jobId}/items", h.Items)
	r.Post("/admin/storage/migrations/{jobId}/{action}", h.Control)
}

// writeMigrationError maps the service's refusals to responses.
func writeMigrationError(w http.ResponseWriter, err error) {
	switch {
	case service.IsInvalidMigration(err):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "code": "invalid_migration"})
	case errors.Is(err, postgres.ErrMigrationActive):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": "migration_active"})
	case errors.Is(err, postgres.ErrMigrationState):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": "migration_state"})
	case errors.Is(err, postgres.ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	default:
		writeStorageError(w, err)
	}
}

func queryUUIDs(q map[string][]string, key string) ([]uuid.UUID, error) {
	var out []uuid.UUID
	for _, raw := range q[key] {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			id, err := uuid.Parse(part)
			if err != nil {
				return nil, errors.New(key + " must be UUIDs")
			}
			out = append(out, id)
		}
	}
	return out, nil
}

func queryInt(q map[string][]string, key string) (*int, error) {
	v := strings.TrimSpace(firstQuery(q, key))
	if v == "" {
		return nil, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return nil, errors.New(key + " must be a whole number")
	}
	return &n, nil
}

func queryInt64(q map[string][]string, key string) (*int64, error) {
	v := strings.TrimSpace(firstQuery(q, key))
	if v == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return nil, errors.New(key + " must be a whole number")
	}
	return &n, nil
}

// queryTime takes an RFC 3339 time or a date (YYYY-MM-DD, midnight UTC).
func queryTime(q map[string][]string, key string) (*time.Time, error) {
	v := strings.TrimSpace(firstQuery(q, key))
	if v == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return &t, nil
	}
	if t, err := time.Parse("2006-01-02", v); err == nil {
		return &t, nil
	}
	return nil, errors.New(key + " must be a date (YYYY-MM-DD) or an RFC 3339 time")
}

func firstQuery(q map[string][]string, key string) string {
	if v := q[key]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// parseFileFilter reads the stored-files filter from the query string.
func parseFileFilter(r *http.Request) (service.StoredFileFilter, error) {
	q := r.URL.Query()
	var f service.StoredFileFilter
	var err error
	if f.OrgIDs, err = queryUUIDs(q, "org_id"); err != nil {
		return f, err
	}
	if f.InboxIDs, err = queryUUIDs(q, "inbox_id"); err != nil {
		return f, err
	}
	if f.ProviderIDs, err = queryUUIDs(q, "provider_id"); err != nil {
		return f, err
	}
	for _, raw := range q["type"] {
		for _, part := range strings.Split(raw, ",") {
			if part = strings.TrimSpace(part); part != "" {
				f.TypeGroups = append(f.TypeGroups, part)
			}
		}
	}
	f.ContentType = firstQuery(q, "content_type")
	f.Search = firstQuery(q, "q")
	if f.OlderThanDays, err = queryInt(q, "older_than_days"); err != nil {
		return f, err
	}
	if f.NewerThanDays, err = queryInt(q, "newer_than_days"); err != nil {
		return f, err
	}
	if f.CreatedFrom, err = queryTime(q, "created_from"); err != nil {
		return f, err
	}
	if f.CreatedTo, err = queryTime(q, "created_to"); err != nil {
		return f, err
	}
	if f.MinSize, err = queryInt64(q, "min_size"); err != nil {
		return f, err
	}
	if f.MaxSize, err = queryInt64(q, "max_size"); err != nil {
		return f, err
	}
	return f, nil
}

// Files lists stored files, one keyset page at a time.
func (h *StorageMigrationHandler) Files(w http.ResponseWriter, r *http.Request) {
	if !h.base.allow(w, r, rbac.PermPlatformStorageView) {
		return
	}
	f, err := parseFileFilter(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "code": "invalid_migration"})
		return
	}
	limit := 0
	if n, err := queryInt(r.URL.Query(), "limit"); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	} else if n != nil {
		limit = *n
	}
	page, err := h.svc.Files(r.Context(), f, postgres.InventorySort(r.URL.Query().Get("sort")), r.URL.Query().Get("cursor"), limit)
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// Totals counts the stored files matching the filter and their bytes, in
// all and per provider.
func (h *StorageMigrationHandler) Totals(w http.ResponseWriter, r *http.Request) {
	if !h.base.allow(w, r, rbac.PermPlatformStorageView) {
		return
	}
	f, err := parseFileFilter(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "code": "invalid_migration"})
		return
	}
	t, err := h.svc.FileTotals(r.Context(), f)
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// Orgs lists the organizations, for the organization filter.
func (h *StorageMigrationHandler) Orgs(w http.ResponseWriter, r *http.Request) {
	if !h.base.allow(w, r, rbac.PermPlatformStorageView) {
		return
	}
	orgs, err := h.svc.FileOrgs(r.Context())
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"orgs": orgs, "type_groups": postgres.TypeGroups})
}

// Inboxes finds inboxes by address, for the inbox filter.
func (h *StorageMigrationHandler) Inboxes(w http.ResponseWriter, r *http.Request) {
	if !h.base.allow(w, r, rbac.PermPlatformStorageView) {
		return
	}
	orgs, err := queryUUIDs(r.URL.Query(), "org_id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	list, err := h.svc.FileInboxes(r.Context(), r.URL.Query().Get("q"), orgs)
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"inboxes": list})
}

// List returns the move history, newest first, and the active move.
func (h *StorageMigrationHandler) List(w http.ResponseWriter, r *http.Request) {
	if !h.base.allow(w, r, rbac.PermPlatformStorageView) {
		return
	}
	before := uuid.Nil
	if v := r.URL.Query().Get("before"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "before must be a move ID")
			return
		}
		before = id
	}
	limit := 0
	if n, err := queryInt(r.URL.Query(), "limit"); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	} else if n != nil {
		limit = *n
	}
	jobs, more, err := h.svc.List(r.Context(), before, limit)
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	active, err := h.svc.Active(r.Context())
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"migrations": jobs, "has_more": more, "active": active,
		"default_concurrency": h.svc.DefaultConcurrency()})
}

func jobID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "jobId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid move ID")
		return uuid.Nil, false
	}
	return id, true
}

// Get returns a move and its live progress: counts, bytes, the rate over
// the last minute and the estimated time left. Clients poll it; the ETag
// lets an unchanged answer come back as 304.
func (h *StorageMigrationHandler) Get(w http.ResponseWriter, r *http.Request) {
	if !h.base.allow(w, r, rbac.PermPlatformStorageView) {
		return
	}
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	p, err := h.svc.Get(r.Context(), id)
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	body, err := json.Marshal(p)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if inm := r.Header.Get("If-None-Match"); inm != "" && etagMatches(inm, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func etagMatches(header, etag string) bool {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(part), "W/"))
		if part == etag || part == "*" {
			return true
		}
	}
	return false
}

// Items lists a move's files in one state: state=failed is the failure
// report, with each file's error and attempts.
func (h *StorageMigrationHandler) Items(w http.ResponseWriter, r *http.Request) {
	if !h.base.allow(w, r, rbac.PermPlatformStorageView) {
		return
	}
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	state := q.Get("state")
	if state == "" {
		state = postgres.ItemFailed
	}
	var after int64
	if v, err := queryInt64(q, "after"); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	} else if v != nil {
		after = *v
	}
	limit := 0
	if n, err := queryInt(q, "limit"); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	} else if n != nil {
		limit = *n
	}
	items, more, err := h.svc.Items(r.Context(), id, state, after, limit)
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "has_more": more})
}

type migrationCreateRequest struct {
	service.CreateMigrationInput
	Password string `json:"password"`
	// Confirm must repeat the target provider's name.
	Confirm string `json:"confirm"`
}

// Create starts a move (or, in mode new_files_only, makes the target the
// active provider without moving anything). The target's saved settings
// are tested first; its name must be typed back.
func (h *StorageMigrationHandler) Create(w http.ResponseWriter, r *http.Request) {
	if !h.base.allow(w, r, rbac.PermPlatformStorageMigrate) {
		return
	}
	var in migrationCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if in.TargetProviderID == uuid.Nil {
		writeMigrationError(w, &service.ErrInvalidMigration{Msg: "target_provider_id is required"})
		return
	}
	target, err := h.base.svc.Get(r.Context(), in.TargetProviderID)
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	if !confirmed(in.Confirm, target.Name, false) {
		writeConfirmationMismatch(w, "the target provider's name")
		return
	}
	if !h.base.confirmIdentity(w, r, in.Password, "storage_migration_start") {
		return
	}
	uc := auth.GetUser(r.Context())
	previous := h.base.activeName(r.Context())
	res, err := h.svc.Create(r.Context(), uc.UserID, in.CreateMigrationInput)
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	j := res.Job
	if j.Mode == postgres.MigrationModeNewFilesOnly {
		// Switching new files to another provider is activating it: the
		// same audit entry and email as Activate on the providers list, plus
		// the job's own entry for the move history. Nothing moves, so no
		// move email.
		auditRecordEnhanced(r, uuid.Nil, "admin.storage_migration_new_files_only", "storage_provider", target.ID, target.Name, service.MigrationAudit(j, nil))
		h.base.recordActivation(r, target, previous, map[string]any{"via": "new_files_only", "job_id": j.ID.String()})
		writeJSON(w, http.StatusCreated, map[string]any{"migration": j, "test": res.Test})
		return
	}
	auditRecordEnhanced(r, uuid.Nil, "admin.storage_migration_started", "storage_provider", target.ID, target.Name, service.MigrationAudit(j, nil))
	extra := ""
	if j.ActivatedTarget {
		extra = target.Name + " is now the active provider: new files are stored there."
		h.base.recordActivation(r, target, previous, map[string]any{"via": "storage_migration", "job_id": j.ID.String()})
	}
	h.svc.NotifyMigration(r.Context(), service.MigrationNotice{Action: "started", Job: j, Actor: uc.Email, IP: clientip.From(r), Extra: extra})
	writeJSON(w, http.StatusCreated, map[string]any{"migration": j, "test": res.Test})
}

type migrationControlRequest struct {
	Password string `json:"password"`
	// Confirm must repeat the action's word: pause, resume, cancel, retry
	// or delete (for release-sources).
	Confirm string `json:"confirm"`
}

// ControlConfirmWord is the word an action's confirmation must repeat.
func ControlConfirmWord(action string) string {
	if action == service.MigrationRelease {
		return "delete"
	}
	return action
}

// Control pauses, resumes or cancels a move, retries its failed files, or
// deletes the source copies it kept. Cancelling leaves files already moved
// on the target.
func (h *StorageMigrationHandler) Control(w http.ResponseWriter, r *http.Request) {
	if !h.base.allow(w, r, rbac.PermPlatformStorageMigrate) {
		return
	}
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	action := chi.URLParam(r, "action")
	switch action {
	case service.MigrationPause, service.MigrationResume, service.MigrationCancel, service.MigrationRetry, service.MigrationRelease:
	default:
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	var in migrationControlRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if _, err := h.svc.Job(r.Context(), id); err != nil {
		writeMigrationError(w, err)
		return
	}
	if !confirmed(in.Confirm, ControlConfirmWord(action), true) {
		writeConfirmationMismatch(w, `"`+ControlConfirmWord(action)+`"`)
		return
	}
	if !h.base.confirmIdentity(w, r, in.Password, "storage_migration_"+strings.ReplaceAll(action, "-", "_")) {
		return
	}
	uc := auth.GetUser(r.Context())
	res, err := h.svc.Control(r.Context(), uc.UserID, id, action)
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	j := res.Job
	var auditAction, verb, extra string
	switch action {
	case service.MigrationPause:
		auditAction, verb = "admin.storage_migration_paused", "paused"
	case service.MigrationResume:
		auditAction, verb = "admin.storage_migration_resumed", "resumed"
	case service.MigrationCancel:
		auditAction, verb = "admin.storage_migration_cancelled", "cancelled"
		if j.MovedItems > 0 {
			extra = strconv.FormatInt(j.MovedItems, 10) + " file(s) already moved stay on the target provider."
		}
	case service.MigrationRetry:
		auditAction, verb = "admin.storage_migration_retried", "retried"
		extra = strconv.FormatInt(res.Count, 10) + " failed file(s) were queued again."
	case service.MigrationRelease:
		auditAction, verb = "admin.storage_migration_sources_released", "source copies deleted"
		extra = strconv.FormatInt(res.Count, 10) + " kept source copies were queued for deletion."
	}
	meta := service.MigrationAudit(j, map[string]any{"count": res.Count})
	resID := uuid.Nil
	if j.TargetProviderID != nil {
		resID = *j.TargetProviderID
	}
	auditRecordEnhanced(r, uuid.Nil, auditAction, "storage_provider", resID, j.TargetProviderName, meta)
	h.svc.NotifyMigration(r.Context(), service.MigrationNotice{Action: verb, Job: j, Actor: uc.Email, IP: clientip.From(r), Extra: extra})
	writeJSON(w, http.StatusOK, map[string]any{"migration": j, "count": res.Count, "moved_files_stay_moved": action == service.MigrationCancel})
}
