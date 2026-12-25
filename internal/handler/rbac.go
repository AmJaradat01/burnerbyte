package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/database"
	"github.com/amjaradat01/burnerbyte/internal/middleware"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

// RBAC is the shared role checker, set during initialization.
var RBAC *rbac.Checker

func InitRBAC(c *rbac.Checker) { RBAC = c }

// AuditRecorder is the subset of *audit.Recorder that handlers use. It is an
// interface so tests can substitute a fake that captures the recorded metadata.
// *audit.Recorder satisfies it, so production wiring is unchanged.
type AuditRecorder interface {
	RecordFromRequest(r *http.Request, orgID uuid.UUID, action, resourceType string, resourceID uuid.UUID, metadata any)
	RecordEnhanced(r *http.Request, orgID uuid.UUID, action, resourceType string, resourceID uuid.UUID, resourceName string, metadata map[string]any)
}

// Audit is the shared audit recorder for all handlers.
var Audit AuditRecorder

func InitAudit(rec AuditRecorder) { Audit = rec }

// WebhookDispatch is the shared webhook dispatcher for all handlers.
var WebhookDispatch webhookDispatcher

type webhookDispatcher interface {
	Dispatch(ctx context.Context, teamID uuid.UUID, event string, data any)
}

func InitWebhookDispatch(d webhookDispatcher) { WebhookDispatch = d }

// denyByScope returns true (and writes 403) when the request is authenticated
// with an API key whose scopes do not include permissionKey. It is a no-op for
// JWT/session auth. API-key scopes share the same keys as RBAC permissions, so
// this confines a key to exactly what it was granted. Keys only ever hold
// team.* scopes, so any org.* permissionKey is unsatisfiable and org-level
// endpoints reject API keys outright.
func denyByScope(w http.ResponseWriter, r *http.Request, permissionKey string) bool {
	uc := auth.GetUser(r.Context())
	if uc.IsAPIKey() && !auth.HasScope(r.Context(), permissionKey) {
		writeError(w, http.StatusForbidden, "API key is missing the required scope: "+permissionKey)
		return true
	}
	return false
}

// rejectAPIKey returns true (and writes 403) for any API-key-authenticated
// request. Used on endpoints no API-key scope covers (account self-service),
// so a leaked or narrowly-scoped key cannot reach them.
func rejectAPIKey(w http.ResponseWriter, r *http.Request) bool {
	uc := auth.GetUser(r.Context())
	if uc.IsAPIKey() {
		writeError(w, http.StatusForbidden, "this endpoint cannot be accessed with an API key")
		return true
	}
	return false
}

// checkOrgPermission returns true if the permission check fails (and writes the error response).
func checkOrgPermission(w http.ResponseWriter, r *http.Request, orgID uuid.UUID, permissionKey string) bool {
	if RBAC == nil {
		writeError(w, http.StatusInternalServerError, "RBAC not initialized")
		return true
	}
	// API keys are team-scoped credentials; no org-level operation accepts
	// them, whatever scopes they carry.
	if rejectAPIKey(w, r) {
		return true
	}
	if denyByScope(w, r, permissionKey) {
		return true
	}
	if err := RBAC.RequireOrgPermission(r, orgID, permissionKey); err != nil {
		writeCheckError(w, err)
		return true
	}
	return false
}

// checkTeamPermission returns true if the permission check fails (and writes the error response).
func checkTeamPermission(w http.ResponseWriter, r *http.Request, orgID, teamID uuid.UUID, permissionKey string) bool {
	if RBAC == nil {
		writeError(w, http.StatusInternalServerError, "RBAC not initialized")
		return true
	}
	if denyByScope(w, r, permissionKey) {
		return true
	}
	if err := RBAC.RequireTeamPermission(r, orgID, teamID, permissionKey); err != nil {
		writeCheckError(w, err)
		return true
	}
	return false
}

// checkOrgRankAbove returns true if the rank check fails (and writes the error response).
// Used for self-protection on org role change operations.
func checkOrgRankAbove(w http.ResponseWriter, r *http.Request, orgID, targetUserID uuid.UUID) bool {
	if RBAC == nil {
		writeError(w, http.StatusInternalServerError, "RBAC not initialized")
		return true
	}
	if err := RBAC.RequireRankAbove(r, orgID, targetUserID); err != nil {
		writeCheckError(w, err)
		return true
	}
	return false
}

// checkCanGrantOrgRole returns true if the actor may not hand out newRole in
// the org (and writes a 403). The new role must rank strictly below the actor's
// own role; only owners grant owner; system admins are exempt.
func checkCanGrantOrgRole(w http.ResponseWriter, r *http.Request, orgID uuid.UUID, newRole string) bool {
	if RBAC == nil {
		writeError(w, http.StatusInternalServerError, "RBAC not initialized")
		return true
	}
	if err := RBAC.RequireCanGrantOrgRole(r, orgID, newRole); err != nil {
		writeCheckError(w, err)
		return true
	}
	return false
}

// checkCanGrantTeamRole returns true (and writes 403) if the actor may not
// grant newRole in teamID.
func checkCanGrantTeamRole(w http.ResponseWriter, r *http.Request, orgID, teamID uuid.UUID, newRole string) bool {
	if RBAC == nil {
		writeError(w, http.StatusInternalServerError, "RBAC not initialized")
		return true
	}
	if err := RBAC.RequireCanGrantTeamRole(r, orgID, teamID, newRole); err != nil {
		writeCheckError(w, err)
		return true
	}
	return false
}

// checkTeamRankAbove returns true if the rank check fails (and writes the error response).
// Used for self-protection on team role change and removal operations. Org
// admins/owners holding org.teams.manage pass via their org rank even when they
// are not members of the team.
func checkTeamRankAbove(w http.ResponseWriter, r *http.Request, orgID, teamID, targetUserID uuid.UUID) bool {
	if RBAC == nil {
		writeError(w, http.StatusInternalServerError, "RBAC not initialized")
		return true
	}
	if err := RBAC.RequireTeamRankAbove(r, orgID, teamID, targetUserID); err != nil {
		if errors.Is(err, rbac.ErrNotTeamMember) {
			writeError(w, http.StatusNotFound, "member not found")
			return true
		}
		writeCheckError(w, err)
		return true
	}
	return false
}

// writeCheckError answers a failed rbac check: 403 with the reason for a
// denial, as before, and a generic 500 when the check could not be completed
// (rbac.ErrCheckFailed: the database timed out or was unreachable), which
// says nothing about the caller's access and must not read as one.
func writeCheckError(w http.ResponseWriter, err error) {
	if errors.Is(err, rbac.ErrCheckFailed) {
		writeInternalError(w, err)
		return
	}
	writeError(w, http.StatusForbidden, err.Error())
}

// auditRecordEnhanced is a convenience wrapper for enhanced audit recording in handlers.
func auditRecordEnhanced(r *http.Request, orgID uuid.UUID, action, resourceType string, resourceID uuid.UUID, resourceName string, meta map[string]any) {
	if Audit != nil {
		Audit.RecordEnhanced(r, orgID, action, resourceType, resourceID, resourceName, meta)
	}
}

// isInternalError reports whether err comes from the database driver or the
// runtime rather than from a deliberate service-layer validation message. Those
// carry SQL, constraint and column names, so they are logged server-side and
// answered with a generic 500 instead of being echoed to the client.
func isInternalError(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return true
	}
	var connErr *pgconn.ConnectError
	if errors.As(err, &connErr) {
		return true
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(err, pgx.ErrTxClosed) || errors.Is(err, pgx.ErrTxCommitRollback) ||
		errors.Is(err, rbac.ErrCheckFailed)
}

// writeConcurrentChanges answers service.ErrConcurrentChanges with 409 and
// code "concurrent_changes" (nothing was changed; the client may retry) and
// reports whether err was that error. 409 rather than 503: the server is
// healthy, the conflict is with other requests changing the same data, and
// there is no meaningful Retry-After to give.
func writeConcurrentChanges(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, service.ErrConcurrentChanges) {
		return false
	}
	writeJSON(w, http.StatusConflict, map[string]string{
		"error": err.Error(),
		"code":  "concurrent_changes",
	})
	return true
}

// writeInternalError logs err and writes a generic 500.
func writeInternalError(w http.ResponseWriter, err error) {
	if database.IsStatementTimeout(err) {
		// Logged with its statement where it was cancelled. A context
		// deadline is answered 503 only when it is the request's own report
		// deadline, which QueryTimeouts knows from the request's flag.
		middleware.WriteQueryTimeout(w)
		return
	}
	slog.Error("internal error", "error", err)
	writeError(w, http.StatusInternalServerError, "internal server error")
}

// writeServiceError maps service-layer errors to HTTP status codes. Known
// sentinels and message patterns (forbidden, not found, conflict) map to their
// statuses; database/driver errors are logged and answered with a generic 500
// so constraint names and SQL never reach the client; anything else is treated
// as a validation message (400). Use this instead of
// writeError(w, http.StatusBadRequest, err.Error()).
func writeServiceError(w http.ResponseWriter, err error) {
	var lockedErr *service.LockedError
	var blockedErr *service.AccountDeletionBlockedError
	switch {
	case writeConcurrentChanges(w, err):
		return
	case errors.As(err, &lockedErr):
		writeLocked(w, lockedErr)
		return
	case errors.As(err, &blockedErr):
		writeDeletionBlocked(w, blockedErr)
		return
	case errors.Is(err, postgres.ErrNotFound), errors.Is(err, pgx.ErrNoRows):
		// Sentinel-wrapping errors carry only service-authored text.
		writeError(w, http.StatusNotFound, err.Error())
		return
	case errors.Is(err, postgres.ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
		return
	case isInternalError(err):
		writeInternalError(w, err)
		return
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "forbidden"):
		writeError(w, http.StatusForbidden, msg)
	case strings.Contains(msg, "not found"):
		writeError(w, http.StatusNotFound, msg)
	case strings.Contains(msg, "already taken") || strings.Contains(msg, "already exists") || strings.Contains(msg, "already assigned") || strings.Contains(msg, "already linked") || strings.Contains(msg, "already a member") || strings.Contains(msg, "already registered"):
		writeError(w, http.StatusConflict, msg)
	case strings.Contains(msg, "cannot lock") || strings.Contains(msg, "cannot unlink") || strings.Contains(msg, "must re-authenticate") || strings.Contains(msg, "must set a password"):
		writeError(w, http.StatusForbidden, msg)
	case strings.Contains(msg, "locked to SSO") || strings.Contains(msg, "locked to password"):
		writeError(w, http.StatusForbidden, msg)
	case strings.Contains(msg, "cannot grant") || strings.Contains(msg, "only an owner") || strings.Contains(msg, "same or higher rank"):
		writeError(w, http.StatusForbidden, msg)
	case strings.Contains(msg, "limit reached"):
		writeError(w, http.StatusConflict, msg)
	default:
		writeError(w, http.StatusBadRequest, msg)
	}
}
