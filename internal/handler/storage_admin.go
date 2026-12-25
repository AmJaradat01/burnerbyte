package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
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
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

// StorageAdminHandler serves /admin/storage: the storage providers and the
// platform owner. Every system admin can read; only the platform owner can
// change anything. Each change re-verifies the owner (password, or a recent
// sign-in for accounts without one, under the same attempt limits as other
// sensitive actions), activation, removal and ownership transfer also need
// the name typed back, and each is audited and emailed to the owner.
type StorageAdminHandler struct {
	svc          *service.StorageAdminService
	users        *postgres.UserRepo
	identity     IdentityConfirmer
	reauthWindow time.Duration
	reports      func(http.Handler) http.Handler
}

// SetReports installs the middleware that runs the heavy reads (storage
// usage, and the stored files list and totals) as reports
// (middleware.Reports).
func (h *StorageAdminHandler) SetReports(mw func(http.Handler) http.Handler) { h.reports = mw }

// reportsMw is the reports middleware, or one that changes nothing.
func (h *StorageAdminHandler) reportsMw() func(http.Handler) http.Handler {
	if h.reports == nil {
		return func(next http.Handler) http.Handler { return next }
	}
	return h.reports
}

// NewStorageAdminHandler builds the handler. reauthWindow is
// security.reauth_max_age.
func NewStorageAdminHandler(svc *service.StorageAdminService, users *postgres.UserRepo, identity IdentityConfirmer, reauthWindow time.Duration) *StorageAdminHandler {
	return &StorageAdminHandler{svc: svc, users: users, identity: identity, reauthWindow: reauthWindow}
}

// Routes mounts the endpoints; the caller has already required a signed-in
// system admin.
func (h *StorageAdminHandler) Routes(r chi.Router, rl *middleware.RateLimiter) {
	r.Get("/admin/storage/providers", h.List)
	r.Get("/admin/storage/providers/{providerId}", h.Get)
	r.With(h.reportsMw()).Get("/admin/storage/usage", h.Usage)
	r.Get("/admin/storage/kinds", h.Kinds)
	r.Get("/admin/storage/owner", h.Owner)
	r.Get("/admin/storage/owner/candidates", h.OwnerCandidates)
	r.Post("/admin/storage/providers", h.Create)
	r.Patch("/admin/storage/providers/{providerId}", h.Update)
	r.With(rl.StorageTestLimiter).Post("/admin/storage/providers/test", h.TestUnsaved)
	r.With(rl.StorageTestLimiter).Post("/admin/storage/providers/{providerId}/test", h.TestSaved)
	r.Post("/admin/storage/providers/{providerId}/activate", h.Activate)
	r.Delete("/admin/storage/providers/{providerId}", h.Remove)
	r.Post("/admin/storage/owner/transfer", h.TransferOwner)
}

// allow checks a platform permission for the caller. API keys never manage
// storage. It writes the refusal and reports false when the caller lacks
// perm.
func (h *StorageAdminHandler) allow(w http.ResponseWriter, r *http.Request, perm string) bool {
	if rejectAPIKey(w, r) {
		return false
	}
	uc := auth.GetUser(r.Context())
	isOwner := false
	if uc.IsSystemAdmin && perm != rbac.PermPlatformStorageView {
		ok, err := h.svc.IsOwner(r.Context(), uc.UserID)
		if err != nil {
			writeInternalError(w, err)
			return false
		}
		isOwner = ok
	}
	if !rbac.PlatformAllows(uc.IsSystemAdmin, isOwner, perm) {
		if uc.IsSystemAdmin {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": service.ErrNotPlatformOwner.Error(), "code": "not_platform_owner",
			})
		} else {
			writeError(w, http.StatusForbidden, "system admin required")
		}
		return false
	}
	return true
}

// confirmIdentity re-verifies the caller. It writes the refusal and reports
// false when they were not confirmed.
func (h *StorageAdminHandler) confirmIdentity(w http.ResponseWriter, r *http.Request, password, action string) bool {
	uc := auth.GetUser(r.Context())
	err := h.identity.ConfirmIdentity(r.Context(), uc.UserID, uc.SessionID, password, clientip.From(r))
	if err == nil {
		return true
	}
	var lockedErr *service.LockedError
	switch {
	case reauthSessionRevoked(w, r, uc, action, err):
	case errors.As(err, &lockedErr):
		auditReauthLocked(r, uc, action, lockedErr)
		writeLocked(w, lockedErr)
	case errors.Is(err, service.ErrPasswordRequired):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "password is required to change storage settings", "code": "password_required"})
	case errors.Is(err, service.ErrIncorrectPassword):
		writeError(w, http.StatusForbidden, "incorrect password")
	case errors.Is(err, service.ErrReauthRequired):
		writeReauthRequired(w, err, h.reauthWindow)
	default:
		writeError(w, http.StatusInternalServerError, "failed to verify identity")
	}
	return false
}

// confirmed compares a typed confirmation with what it must repeat,
// ignoring surrounding space and, for email addresses, case.
func confirmed(typed, want string, fold bool) bool {
	typed, want = strings.TrimSpace(typed), strings.TrimSpace(want)
	if want == "" {
		return false
	}
	if fold {
		return strings.EqualFold(typed, want)
	}
	return typed == want
}

func writeConfirmationMismatch(w http.ResponseWriter, what string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{
		"error": "type " + what + " exactly to confirm", "code": "confirmation_mismatch",
	})
}

// writeStorageError maps the service's refusals to responses.
func writeStorageError(w http.ResponseWriter, err error) {
	var pf *service.ProbeFailedError
	var inUse *postgres.ProviderInUseError
	switch {
	case errors.Is(err, service.ErrNotPlatformOwner):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error(), "code": "not_platform_owner"})
	case errors.Is(err, service.ErrNoPlatformOwner):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, service.ErrEndpointBlocked):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "code": "endpoint_blocked"})
	case storage.IsValidationError(err):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "code": "invalid_settings"})
	case errors.As(err, &pf):
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error": "the connection test failed: " + pf.Result.Message, "code": "storage_test_failed", "test": pf.Result,
		})
	case errors.As(err, &inUse):
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": err.Error(), "code": "provider_in_use", "objects": inUse.Objects, "pending_deletion": inUse.PendingDeletion,
			"kept_copies": inUse.KeptCopies,
		})
	case errors.Is(err, postgres.ErrProviderMoveTarget):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": "provider_move_in_progress"})
	case errors.Is(err, postgres.ErrProviderActive):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": "provider_active"})
	case errors.Is(err, service.ErrStorageIdentityChange):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": "provider_in_use"})
	case errors.Is(err, postgres.ErrSecretNeedsKey):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "code": "encryption_key_required"})
	case errors.Is(err, postgres.ErrConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "a storage provider with this name already exists", "code": "name_taken"})
	case errors.Is(err, postgres.ErrNotFound):
		writeError(w, http.StatusNotFound, "storage provider not found")
	case errors.Is(err, service.ErrOwnerTransferSelf):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, postgres.ErrOwnerMustBeAdmin):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "code": "not_system_admin"})
	case errors.Is(err, postgres.ErrOwnerChanged):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": "owner_changed"})
	default:
		writeInternalError(w, err)
	}
}

func providerID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "providerId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid provider ID")
		return uuid.Nil, false
	}
	return id, true
}

// notify emails the owner about a change.
func (h *StorageAdminHandler) notify(r *http.Request, action string, v *service.StorageProviderView) {
	uc := auth.GetUser(r.Context())
	h.svc.NotifyStorageChange(r.Context(), service.StorageNotice{
		Action: action, Provider: v.Name, Kind: v.Kind, Actor: uc.Email, IP: clientip.From(r),
	})
}

// providerAudit is the audit metadata of a provider: never a secret.
func providerAudit(v *service.StorageProviderView, extra map[string]any) map[string]any {
	m := map[string]any{"provider_id": v.ID.String(), "kind": v.Kind, "name": v.Name, "bucket": v.Config.Bucket,
		"endpoint": v.Config.Endpoint, "region": v.Config.Region, "auth_mode": v.Config.AuthMode, "secret_set": v.SecretSet}
	for k, val := range extra {
		m[k] = val
	}
	return m
}

// List returns every provider with its usage. Secrets are never returned:
// secret_set names the ones that are set.
func (h *StorageAdminHandler) List(w http.ResponseWriter, r *http.Request) {
	if !h.allow(w, r, rbac.PermPlatformStorageView) {
		return
	}
	list, err := h.svc.List(r.Context())
	if err != nil {
		writeStorageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": list})
}

// Get returns one provider.
func (h *StorageAdminHandler) Get(w http.ResponseWriter, r *http.Request) {
	if !h.allow(w, r, rbac.PermPlatformStorageView) {
		return
	}
	id, ok := providerID(w, r)
	if !ok {
		return
	}
	v, err := h.svc.Get(r.Context(), id)
	if err != nil {
		writeStorageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// Usage returns the files and bytes stored on each provider.
func (h *StorageAdminHandler) Usage(w http.ResponseWriter, r *http.Request) {
	if !h.allow(w, r, rbac.PermPlatformStorageView) {
		return
	}
	usage, err := h.svc.Usage(r.Context())
	if err != nil {
		writeStorageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": usage})
}

// Kinds lists the provider kinds and the settings each takes.
func (h *StorageAdminHandler) Kinds(w http.ResponseWriter, r *http.Request) {
	if !h.allow(w, r, rbac.PermPlatformStorageView) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"kinds": storage.KindCatalog()})
}

// Owner returns the platform owner and whether the caller is the owner.
func (h *StorageAdminHandler) Owner(w http.ResponseWriter, r *http.Request) {
	if !h.allow(w, r, rbac.PermPlatformStorageView) {
		return
	}
	o, err := h.svc.Owner(r.Context())
	if err != nil {
		writeStorageError(w, err)
		return
	}
	uc := auth.GetUser(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"owner": o, "you_are_owner": o.UserID == uc.UserID})
}

// OwnerCandidates lists the system admins the owner can hand the role to.
// Owner only, like the transfer itself.
func (h *StorageAdminHandler) OwnerCandidates(w http.ResponseWriter, r *http.Request) {
	if !h.allow(w, r, rbac.PermPlatformOwnerTransfer) {
		return
	}
	list, err := h.svc.TransferCandidates(r.Context())
	if err != nil {
		writeStorageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"candidates": list})
}

type storageProviderCreateRequest struct {
	service.StorageProviderInput
	Password string `json:"password"`
}

// Create adds a provider. Its connection test must pass; it is saved
// inactive.
func (h *StorageAdminHandler) Create(w http.ResponseWriter, r *http.Request) {
	if !h.allow(w, r, rbac.PermPlatformStorageManage) {
		return
	}
	var in storageProviderCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !h.confirmIdentity(w, r, in.Password, "storage_provider_create") {
		return
	}
	uc := auth.GetUser(r.Context())
	v, res, err := h.svc.Create(r.Context(), uc.UserID, in.StorageProviderInput)
	if err != nil {
		writeStorageError(w, err)
		return
	}
	auditRecordEnhanced(r, uuid.Nil, "admin.storage_provider_created", "storage_provider", v.ID, v.Name, providerAudit(v, nil))
	h.notify(r, "added", v)
	writeJSON(w, http.StatusCreated, map[string]any{"provider": v, "test": res})
}

type storageProviderUpdateRequest struct {
	service.StorageProviderUpdate
	Password string `json:"password"`
}

// Update renames a provider or changes its settings. A secret left out
// keeps the stored one. New settings must pass a connection test.
func (h *StorageAdminHandler) Update(w http.ResponseWriter, r *http.Request) {
	if !h.allow(w, r, rbac.PermPlatformStorageManage) {
		return
	}
	id, ok := providerID(w, r)
	if !ok {
		return
	}
	var in storageProviderUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !h.confirmIdentity(w, r, in.Password, "storage_provider_update") {
		return
	}
	uc := auth.GetUser(r.Context())
	v, res, err := h.svc.Update(r.Context(), uc.UserID, id, in.StorageProviderUpdate)
	if err != nil {
		writeStorageError(w, err)
		return
	}
	extra := map[string]any{"settings_changed": res != nil}
	auditRecordEnhanced(r, uuid.Nil, "admin.storage_provider_updated", "storage_provider", v.ID, v.Name, providerAudit(v, extra))
	h.notify(r, "updated", v)
	out := map[string]any{"provider": v}
	if res != nil {
		out["test"] = res
	}
	writeJSON(w, http.StatusOK, out)
}

type storageProviderTestRequest struct {
	service.StorageProviderInput
	// ProviderID names a saved provider whose stored secret fills the
	// secret fields left empty, as an update would: an edit can be tested
	// before it is saved without typing the credential again.
	ProviderID *uuid.UUID `json:"provider_id,omitempty"`
}

// TestUnsaved runs the connection test (write, read, list, delete of a
// probe object) on settings that are not saved. Rate-limited.
func (h *StorageAdminHandler) TestUnsaved(w http.ResponseWriter, r *http.Request) {
	if !h.allow(w, r, rbac.PermPlatformStorageManage) {
		return
	}
	var in storageProviderTestRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	var (
		res storage.ProbeResult
		err error
	)
	meta := map[string]any{"kind": in.Kind, "saved": false}
	targetID := uuid.Nil
	if in.ProviderID != nil {
		targetID = *in.ProviderID
		meta["provider_id"] = targetID.String()
		res, err = h.svc.TestEdit(r.Context(), targetID, in.StorageProviderInput)
	} else {
		res, err = h.svc.TestUnsaved(r.Context(), in.StorageProviderInput)
	}
	if err != nil {
		writeStorageError(w, err)
		return
	}
	meta["ok"] = res.OK
	auditRecordEnhanced(r, uuid.Nil, "admin.storage_provider_tested", "storage_provider", targetID, strings.TrimSpace(in.Name), meta)
	writeJSON(w, http.StatusOK, res)
}

// TestSaved runs the connection test on a saved provider and records the
// outcome. Rate-limited.
func (h *StorageAdminHandler) TestSaved(w http.ResponseWriter, r *http.Request) {
	if !h.allow(w, r, rbac.PermPlatformStorageManage) {
		return
	}
	id, ok := providerID(w, r)
	if !ok {
		return
	}
	res, err := h.svc.TestSaved(r.Context(), id)
	if err != nil {
		writeStorageError(w, err)
		return
	}
	name := ""
	if v, err := h.svc.Get(r.Context(), id); err == nil {
		name = v.Name
	}
	auditRecordEnhanced(r, uuid.Nil, "admin.storage_provider_tested", "storage_provider", id, name,
		map[string]any{"provider_id": id.String(), "saved": true, "ok": res.OK})
	writeJSON(w, http.StatusOK, res)
}

type storageConfirmRequest struct {
	Password string `json:"password"`
	// Confirm must repeat the provider's name.
	Confirm string `json:"confirm"`
}

// Activate makes a provider the one new files are written to. Its saved
// settings are tested first. The provider's name must be typed back.
func (h *StorageAdminHandler) Activate(w http.ResponseWriter, r *http.Request) {
	if !h.allow(w, r, rbac.PermPlatformStorageManage) {
		return
	}
	id, ok := providerID(w, r)
	if !ok {
		return
	}
	var in storageConfirmRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	before, err := h.svc.Get(r.Context(), id)
	if err != nil {
		writeStorageError(w, err)
		return
	}
	if !confirmed(in.Confirm, before.Name, false) {
		writeConfirmationMismatch(w, "the provider's name")
		return
	}
	if !h.confirmIdentity(w, r, in.Password, "storage_provider_activate") {
		return
	}
	uc := auth.GetUser(r.Context())
	previous := h.activeName(r.Context())
	v, res, err := h.svc.Activate(r.Context(), uc.UserID, id)
	if err != nil {
		writeStorageError(w, err)
		return
	}
	h.recordActivation(r, v, previous, nil)
	writeJSON(w, http.StatusOK, map[string]any{"provider": v, "test": res})
}

// activeName is the name of the active provider, or "" when it cannot be
// read.
func (h *StorageAdminHandler) activeName(ctx context.Context) string {
	list, err := h.svc.List(ctx)
	if err != nil {
		return ""
	}
	for _, p := range list {
		if p.Active {
			return p.Name
		}
	}
	return ""
}

// recordActivation audits and emails a provider becoming the active one.
// Activating it from the providers list and switching to it from Stored
// files ("new files only", or a move that activates its target) record the
// same entry and send the same email; extra says where it came from.
func (h *StorageAdminHandler) recordActivation(r *http.Request, v *service.StorageProviderView, previous string, extra map[string]any) {
	meta := map[string]any{"previous_active": previous}
	for k, val := range extra {
		meta[k] = val
	}
	auditRecordEnhanced(r, uuid.Nil, "admin.storage_provider_activated", "storage_provider", v.ID, v.Name, providerAudit(v, meta))
	h.notify(r, "activated", v)
}

// Remove deletes a provider. The active provider and providers that still
// hold files are refused, with the count. The provider's name must be typed
// back.
func (h *StorageAdminHandler) Remove(w http.ResponseWriter, r *http.Request) {
	if !h.allow(w, r, rbac.PermPlatformStorageManage) {
		return
	}
	id, ok := providerID(w, r)
	if !ok {
		return
	}
	var in storageConfirmRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	before, err := h.svc.Get(r.Context(), id)
	if err != nil {
		writeStorageError(w, err)
		return
	}
	if !confirmed(in.Confirm, before.Name, false) {
		writeConfirmationMismatch(w, "the provider's name")
		return
	}
	if !h.confirmIdentity(w, r, in.Password, "storage_provider_remove") {
		return
	}
	uc := auth.GetUser(r.Context())
	if err := h.svc.Remove(r.Context(), uc.UserID, id); err != nil {
		writeStorageError(w, err)
		return
	}
	auditRecordEnhanced(r, uuid.Nil, "admin.storage_provider_removed", "storage_provider", before.ID, before.Name, providerAudit(before, nil))
	h.notify(r, "removed", before)
	w.WriteHeader(http.StatusNoContent)
}

type ownerTransferRequest struct {
	UserID   uuid.UUID `json:"user_id"`
	Password string    `json:"password"`
	// Confirm must repeat the new owner's email address.
	Confirm string `json:"confirm"`
}

// TransferOwner hands the platform owner role to another system admin. The
// new owner's email must be typed back; both owners are emailed.
func (h *StorageAdminHandler) TransferOwner(w http.ResponseWriter, r *http.Request) {
	if !h.allow(w, r, rbac.PermPlatformOwnerTransfer) {
		return
	}
	var in ownerTransferRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if in.UserID == uuid.Nil {
		writeError(w, http.StatusBadRequest, "user_id is required")
		return
	}
	uc := auth.GetUser(r.Context())
	if in.UserID == uc.UserID {
		writeStorageError(w, service.ErrOwnerTransferSelf)
		return
	}
	target, err := h.users.GetByID(r.Context(), in.UserID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		writeInternalError(w, err)
		return
	}
	if !target.IsSystemAdmin {
		writeStorageError(w, postgres.ErrOwnerMustBeAdmin)
		return
	}
	if !confirmed(in.Confirm, target.Email, true) {
		writeConfirmationMismatch(w, "the new owner's email address")
		return
	}
	if !h.confirmIdentity(w, r, in.Password, "platform_owner_transfer") {
		return
	}
	o, err := h.svc.TransferOwnership(r.Context(), uc.UserID, in.UserID)
	if err != nil {
		writeStorageError(w, err)
		return
	}
	auditRecordEnhanced(r, uuid.Nil, "admin.platform_owner_transferred", "user", target.ID, target.Email, map[string]any{
		"previous_owner_id": uc.UserID.String(), "previous_owner_email": uc.Email,
		"new_owner_id": target.ID.String(), "new_owner_email": target.Email,
	})
	oldName := ""
	if me, err := h.users.GetByID(r.Context(), uc.UserID); err == nil {
		oldName = me.DisplayName
	}
	h.svc.NotifyOwnerTransfer(service.OwnerTransferNotice{
		OldEmail: uc.Email, OldName: oldName, NewEmail: target.Email, NewName: target.DisplayName, IP: clientip.From(r),
	})
	writeJSON(w, http.StatusOK, map[string]any{"owner": o})
}
