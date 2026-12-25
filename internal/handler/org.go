package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/clientip"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

// IdentityConfirmer checks that the caller of an irreversible action is the
// account holder (see service.AuthService.ConfirmIdentity).
type IdentityConfirmer interface {
	ConfirmIdentity(ctx context.Context, userID, sessionID uuid.UUID, password, ip string) error
}

// orgDeleter is the part of the org service DeleteOrg uses.
type orgDeleter interface {
	GetOrg(ctx context.Context, id uuid.UUID) (*domain.Organization, error)
	DeleteOrg(ctx context.Context, orgID uuid.UUID) error
}

type OrgHandler struct {
	svc          *service.OrgService
	deleter      orgDeleter
	identity     IdentityConfirmer
	reauthWindow time.Duration
}

// NewOrgHandler builds the org handler. identity confirms the caller before
// an organization is deleted; reauthWindow is security.reauth_max_age, sent
// back to clients that must re-authenticate first.
func NewOrgHandler(svc *service.OrgService, identity IdentityConfirmer, reauthWindow time.Duration) *OrgHandler {
	return &OrgHandler{svc: svc, deleter: svc, identity: identity, reauthWindow: reauthWindow}
}

func (h *OrgHandler) PreviewInvite(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	invite, err := h.svc.PreviewInvite(r.Context(), token)
	if err != nil {
		writeError(w, http.StatusNotFound, "invite not found or expired")
		return
	}
	writeJSON(w, http.StatusOK, invite)
}

func (h *OrgHandler) CreateOrg(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	var input domain.CreateOrgInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	org, err := h.svc.CreateOrg(r.Context(), input, uc.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	auditRecordEnhanced(r, org.ID, "org.created", "org", org.ID, org.Name, map[string]any{"name": org.Name})
	writeJSON(w, http.StatusCreated, org)
}

func (h *OrgHandler) ListOrgs(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	page, perPage := parsePagination(r)

	orgs, total, err := h.svc.ListUserOrgs(r.Context(), uc.UserID, page, perPage)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list orgs")
		return
	}

	writeJSON(w, http.StatusOK, paginatedResponse(orgs, total, page, perPage))
}

func (h *OrgHandler) GetOrg(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.view") {
		return
	}

	org, err := h.svc.GetOrg(r.Context(), orgID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			writeError(w, http.StatusNotFound, "org not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to get org")
		return
	}

	writeJSON(w, http.StatusOK, org)
}

func (h *OrgHandler) UpdateOrg(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.settings.manage") {
		return
	}

	var input domain.UpdateOrgInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// Fetch before state for diff
	beforeOrg, _ := h.svc.GetOrg(r.Context(), orgID)

	org, err := h.svc.UpdateOrg(r.Context(), orgID, input)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	meta := map[string]any{"name": input.Name, "logo_url": input.LogoURL}
	if beforeOrg != nil {
		meta["before"] = map[string]any{"name": beforeOrg.Name, "logo_url": beforeOrg.LogoURL}
		meta["after"] = map[string]any{"name": org.Name, "logo_url": org.LogoURL}
	}
	resourceName := org.Name
	auditRecordEnhanced(r, orgID, "org.updated", "org", orgID, resourceName, meta)
	writeJSON(w, http.StatusOK, org)
}

func (h *OrgHandler) DeleteOrg(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	// API keys never delete an organization (checkOrgPermission refuses them
	// too; this does not depend on it).
	if rejectAPIKey(w, r) {
		return
	}
	if checkOrgPermission(w, r, orgID, "org.delete") {
		return
	}

	// Deleting an organization is irreversible, so the caller confirms it is
	// really them, exactly as for deleting their own account: accounts with a
	// password (SSO linked or not) give it; accounts without one must have
	// signed in or re-authenticated with their identity provider on this
	// session recently. A live access token alone is not enough.
	var input struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	uc := auth.GetUser(r.Context())
	if err := h.identity.ConfirmIdentity(r.Context(), uc.UserID, uc.SessionID, input.Password, clientip.From(r)); err != nil {
		var lockedErr *service.LockedError
		switch {
		case reauthSessionRevoked(w, r, uc, "org_delete", err):
		case errors.As(err, &lockedErr):
			auditReauthLocked(r, uc, "org_delete", lockedErr)
			writeLocked(w, lockedErr)
		case errors.Is(err, service.ErrPasswordRequired):
			writeError(w, http.StatusBadRequest, "password is required to delete an organization")
		case errors.Is(err, service.ErrIncorrectPassword):
			writeError(w, http.StatusForbidden, "incorrect password")
		case errors.Is(err, service.ErrReauthRequired):
			writeReauthRequired(w, err, h.reauthWindow)
		default:
			writeError(w, http.StatusInternalServerError, "failed to verify identity")
		}
		return
	}

	// Fetch org before delete for audit
	beforeOrg, _ := h.deleter.GetOrg(r.Context(), orgID)
	orgName := ""
	if beforeOrg != nil {
		orgName = beforeOrg.Name
	}

	if err := h.deleter.DeleteOrg(r.Context(), orgID); err != nil {
		switch {
		case writeConcurrentChanges(w, err):
		case errors.Is(err, postgres.ErrNotFound):
			writeError(w, http.StatusNotFound, "organization not found")
		default:
			writeInternalError(w, err)
		}
		return
	}

	// Recorded as a platform event: the org row (and, by migration 000051, the
	// FK on its audit rows) is gone, so an org-scoped insert would fail. The
	// org's id and name live in the metadata.
	auditRecordEnhanced(r, uuid.Nil, "org.deleted", "org", orgID, orgName, map[string]any{"org_id": orgID.String(), "name": orgName})
	w.WriteHeader(http.StatusNoContent)
}

func (h *OrgHandler) GetSettings(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.settings.view") {
		return
	}

	settings, err := h.svc.GetSettings(r.Context(), orgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to get settings")
		return
	}

	writeJSON(w, http.StatusOK, settings)
}

func (h *OrgHandler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.settings.manage") {
		return
	}

	var settings domain.OrgSettings
	if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// Fetch before state for diff
	beforeSettings, _ := h.svc.GetSettings(r.Context(), orgID)
	beforeOrg, _ := h.svc.GetOrg(r.Context(), orgID)

	uc := auth.GetUser(r.Context())
	org, err := h.svc.UpdateSettings(r.Context(), orgID, settings, uc != nil && uc.IsSystemAdmin)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	meta := map[string]any{"enforce_sso": settings.EnforceSSO, "default_inbox_ttl": settings.DefaultInboxTTL, "max_inbox_ttl": settings.MaxInboxTTL, "attachments_enabled": settings.AttachmentsEnabled, "renewal_policy": settings.RenewalPolicy, "renewal_ttl": settings.RenewalTTL}
	if beforeSettings != nil {
		meta["before"] = settingsAuditView(beforeSettings)
		meta["after"] = settingsAuditView(&org.Settings)
	}
	resourceName := ""
	if beforeOrg != nil {
		resourceName = beforeOrg.Name
	}
	auditRecordEnhanced(r, orgID, "org.settings.updated", "org", orgID, resourceName, meta)
	writeJSON(w, http.StatusOK, org.Settings)
}

func settingsAuditView(s *domain.OrgSettings) map[string]any {
	return map[string]any{
		"enforce_sso": s.EnforceSSO, "default_inbox_ttl": s.DefaultInboxTTL, "max_inbox_ttl": s.MaxInboxTTL,
		"attachments_enabled": s.AttachmentsEnabled, "renewal_policy": s.RenewalPolicy, "renewal_ttl": s.RenewalTTL,
		"max_domains": s.MaxDomains, "max_teams": s.MaxTeams, "max_inboxes_per_domain": s.MaxInboxesPerDomain,
		"max_attachment_size_mb": s.MaxAttachmentSizeMB,
	}
}

func (h *OrgHandler) DirectAddMember(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.members.add") {
		return
	}
	var input struct {
		UserID string `json:"user_id"`
		Role   string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if input.UserID == "" || input.Role == "" {
		writeError(w, http.StatusBadRequest, "user_id and role are required")
		return
	}
	userID, err := uuid.Parse(input.UserID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user_id")
		return
	}
	// Role-escalation guard: the granted role must rank below the actor's own;
	// only owners grant owner.
	if checkCanGrantOrgRole(w, r, orgID, input.Role) {
		return
	}

	uc := auth.GetUser(r.Context())
	if err := h.svc.DirectAddMember(r.Context(), orgID, uc.UserID, uc.IsSystemAdmin, userID, input.Role); err != nil {
		if err.Error() == "user is already a member of this organization" {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeServiceError(w, err)
		return
	}

	orgName := ""
	if org, err := h.svc.GetOrg(r.Context(), orgID); err == nil && org != nil {
		orgName = org.Name
	}
	auditRecordEnhanced(r, orgID, "member.added", "org", userID, input.UserID, map[string]any{
		"user_id": input.UserID, "role": input.Role, "org_name": orgName, "method": "direct_add",
	})
	writeJSON(w, http.StatusCreated, map[string]string{"message": "member added"})
}

func (h *OrgHandler) InviteMember(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.members.invite") {
		return
	}

	var input domain.InviteMemberInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if checkCanGrantOrgRole(w, r, orgID, input.OrgRole) {
		return
	}

	invite, err := h.svc.InviteMember(r.Context(), orgID, input, uc.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	orgName := ""
	if org, err := h.svc.GetOrg(r.Context(), orgID); err == nil && org != nil {
		orgName = org.Name
	}
	meta := map[string]any{"email": input.Email, "role": input.OrgRole, "org_name": orgName}
	if input.TeamID != nil {
		meta["team_id"] = *input.TeamID
		if invite.TeamRole != nil {
			meta["team_role"] = *invite.TeamRole
		}
	}
	if len(input.AllowedAuth) > 0 {
		meta["allowed_auth"] = input.AllowedAuth
	}
	if len(input.TeamAssignments) > 0 {
		meta["team_assignments"] = input.TeamAssignments
	}
	auditRecordEnhanced(r, orgID, "member.invited", "org", orgID, input.Email, meta)
	writeJSON(w, http.StatusCreated, invite)
}

func (h *OrgHandler) BulkInviteMembers(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.members.invite") {
		return
	}

	var input domain.BulkInviteMemberInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if checkCanGrantOrgRole(w, r, orgID, input.OrgRole) {
		return
	}

	result, err := h.svc.BulkInviteMembers(r.Context(), orgID, input, uc.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	orgName := ""
	if org, err := h.svc.GetOrg(r.Context(), orgID); err == nil && org != nil {
		orgName = org.Name
	}
	auditRecordEnhanced(r, orgID, "member.bulk_invited", "org", orgID, orgName, map[string]any{
		"email_count": len(input.Emails), "created": result.Created,
		"skipped": len(result.Skipped), "failed": len(result.Failed),
		"org_role": input.OrgRole, "org_name": orgName,
	})
	writeJSON(w, http.StatusOK, result)
}

func (h *OrgHandler) ListMembers(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.members.view") {
		return
	}

	page, perPage := parsePagination(r)
	search, ok := parseListSearch(w, r)
	if !ok {
		return
	}
	members, total, err := h.svc.ListMembers(r.Context(), orgID, search, page, perPage)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list members")
		return
	}

	writeJSON(w, http.StatusOK, paginatedResponse(members, total, page, perPage))
}

// GetMyMembership returns the authenticated user's own membership in the org:
// the role and the permission keys that role holds, so the frontend resolves
// the caller's access without listing every member or depending on the role
// catalogue. Membership alone is enough: a custom role without
// org.members.view must still learn its own role, otherwise the UI has
// nothing to gate on. org.members.view keeps guarding the list of other
// people. API keys are refused, like every org-level route.
func (h *OrgHandler) GetMyMembership(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if rejectAPIKey(w, r) {
		return
	}
	if RBAC == nil {
		writeError(w, http.StatusInternalServerError, "RBAC not initialized")
		return
	}
	membership, err := RBAC.GetOrgMembership(r.Context(), uc.UserID, orgID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			// A system admin may open any org without belonging to it; for
			// everyone else this is the same answer as any org route.
			if uc.IsSystemAdmin {
				writeError(w, http.StatusNotFound, "membership not found")
				return
			}
			writeError(w, http.StatusForbidden, rbac.ErrNotOrgMember.Error())
			return
		}
		writeInternalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, domain.MyOrgMembership{
		OrgMembership: *membership,
		Permissions:   RBAC.OrgRolePermissions(membership.Role),
	})
}

func (h *OrgHandler) ChangeRole(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.members.role") {
		return
	}
	userID, err := uuid.Parse(chi.URLParam(r, "userId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user ID")
		return
	}
	// Self-protection: prevent modifying users at the same or higher rank
	if checkOrgRankAbove(w, r, orgID, userID) {
		return
	}

	var input domain.ChangeRoleInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// The NEW role must also rank below the actor (owner only by owners):
	// checking the target's current rank alone let an admin promote a member
	// straight to owner.
	if checkCanGrantOrgRole(w, r, orgID, input.Role) {
		return
	}

	// Fetch current membership to get old role before change
	oldRole := ""
	targetEmail := ""
	if membership, err := h.svc.GetMembership(r.Context(), userID, orgID); err == nil {
		oldRole = membership.Role
		targetEmail = membership.Email
	}

	if err := h.svc.ChangeRole(r.Context(), orgID, userID, input.Role); err != nil {
		writeServiceError(w, err)
		return
	}

	meta := map[string]any{"old_role": oldRole, "new_role": input.Role, "target_user_id": userID.String(), "target_user_email": targetEmail}
	auditRecordEnhanced(r, orgID, "member.role_changed", "org", userID, targetEmail, meta)
	writeJSON(w, http.StatusOK, map[string]string{"message": "role updated"})
}

func (h *OrgHandler) DeactivateUser(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.members.remove") {
		return
	}
	userID, err := uuid.Parse(chi.URLParam(r, "userId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user ID")
		return
	}

	uc := auth.GetUser(r.Context())
	if userID == uc.UserID {
		writeError(w, http.StatusBadRequest, "cannot deactivate yourself")
		return
	}
	// Admins may not deactivate peers or superiors (e.g. an owner).
	if checkOrgRankAbove(w, r, orgID, userID) {
		return
	}

	// Fetch user info for audit before deactivation
	targetEmail := ""
	targetDisplayName := ""
	if membership, err := h.svc.GetMembership(r.Context(), userID, orgID); err == nil {
		targetEmail = membership.Email
		targetDisplayName = membership.DisplayName
	}

	res, err := h.svc.DeactivateUser(r.Context(), orgID, userID)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	auditRecordEnhanced(r, orgID, "member.deactivated", "org", userID, targetEmail, map[string]any{
		"user_id": userID.String(), "email": targetEmail, "display_name": targetDisplayName,
		"expired_inboxes": res.ExpiredInboxes, "sessions_revoked": res.SessionsRevoked,
		"sessions_status": res.SessionsStatus,
	})
	// The service does the session handling itself (revoked once the user
	// belongs to no organization), so the client reports this result instead
	// of making a second, system-admin-only revoke call of its own.
	writeJSON(w, http.StatusOK, map[string]any{
		"message":          "user deactivated",
		"expired_inboxes":  res.ExpiredInboxes,
		"sessions_revoked": res.SessionsRevoked,
		"sessions_status":  res.SessionsStatus,
	})
}

func (h *OrgHandler) RevokeInvite(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.members.invite") {
		return
	}
	inviteID, err := uuid.Parse(chi.URLParam(r, "inviteId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid invite ID")
		return
	}

	// Scoped to orgID: another org's invite is a 404 and is neither deleted
	// nor disclosed in the audit trail.
	invite, err := h.svc.RevokeInvite(r.Context(), orgID, inviteID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	inviteEmail := invite.Email
	auditRecordEnhanced(r, orgID, "invite.revoked", "invite", inviteID, inviteEmail, map[string]any{"invite_id": inviteID.String(), "invite_email": inviteEmail})
	w.WriteHeader(http.StatusNoContent)
}

// ResendInvite re-issues a pending invite with a fresh token and expiry and
// mails it again, keeping its roles, team assignments and allowed_auth. It is
// held to the same checks as creating the invite: org.members.invite, the
// right to grant its org role, and (in the service) the right to grant each
// of its team roles.
func (h *OrgHandler) ResendInvite(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.members.invite") {
		return
	}
	inviteID, err := uuid.Parse(chi.URLParam(r, "inviteId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid invite ID")
		return
	}
	pending, err := h.svc.GetPendingInvite(r.Context(), orgID, inviteID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if checkCanGrantOrgRole(w, r, orgID, pending.OrgRole) {
		return
	}
	invite, err := h.svc.ResendInvite(r.Context(), orgID, inviteID, uc.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	auditRecordEnhanced(r, orgID, "invite.resent", "invite", inviteID, invite.Email, map[string]any{
		"invite_id": inviteID.String(), "invite_email": invite.Email, "role": invite.OrgRole,
		"team_assignments": invite.TeamAssignments, "expires_at": invite.ExpiresAt.Format(time.RFC3339),
	})
	writeJSON(w, http.StatusOK, invite)
}

func (h *OrgHandler) AcceptInvite(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	token := chi.URLParam(r, "token")

	result, err := h.svc.AcceptInvite(r.Context(), token, uc.UserID, uc.Email)
	if err != nil {
		if err.Error() == "invite not found" || err.Error() == "invite expired" {
			writeError(w, http.StatusNotFound, err.Error())
		} else if err.Error() == "email mismatch: this invite was sent to a different email address" {
			writeError(w, http.StatusForbidden, err.Error())
		} else {
			writeServiceError(w, err)
		}
		return
	}

	meta := map[string]any{"email": uc.Email, "org_name": result.OrgName, "org_id": result.OrgID.String()}
	if result.TeamID != nil {
		meta["team_id"] = result.TeamID.String()
		meta["team_name"] = result.TeamName
		meta["team_role"] = result.TeamRole
	}
	auditRecordEnhanced(r, result.OrgID, "invite.accepted", "invite", uc.UserID, uc.Email, meta)
	writeJSON(w, http.StatusOK, map[string]string{"message": "invite accepted"})
}

func (h *OrgHandler) ListPendingInvites(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.members.invite") {
		return
	}
	invites, err := h.svc.ListPendingInvites(r.Context(), orgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list invites")
		return
	}
	if invites == nil {
		invites = []domain.Invite{}
	}
	writeJSON(w, http.StatusOK, fullListResponse(invites))
}

func (h *OrgHandler) SearchMembers(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.members.view") {
		return
	}

	q := r.URL.Query().Get("q")
	var excludeTeamID *uuid.UUID
	if et := r.URL.Query().Get("exclude_team"); et != "" {
		id, err := uuid.Parse(et)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid exclude_team ID")
			return
		}
		excludeTeamID = &id
	}

	results, err := h.svc.SearchMembers(r.Context(), orgID, q, excludeTeamID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to search members")
		return
	}

	writeJSON(w, http.StatusOK, results)
}

// ── Pagination helpers ──

// parsePagination reads page and per_page from the query string. A missing or
// unparsable value falls back to the default; an oversized per_page is clamped
// to domain.MaxPerPage rather than reset to the default, so a client asking for
// more than one page can hold still gets the largest page allowed, and the
// total/total_pages in the response tell it to keep paging.
func parsePagination(r *http.Request) (page, perPage int) {
	page = 1
	perPage = domain.DefaultPerPage
	if v := r.URL.Query().Get("page"); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p > 0 {
			page = p
		}
	}
	if v := r.URL.Query().Get("per_page"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			perPage = domain.ClampPerPage(p)
		}
	}
	return
}

// parseListSearch reads a list endpoint's optional search parameter, trimmed.
// Text longer than domain.MaxSearchLength characters is refused with 400
// (the bool is false once the response is written).
func parseListSearch(w http.ResponseWriter, r *http.Request) (string, bool) {
	search := strings.TrimSpace(r.URL.Query().Get("search"))
	if utf8.RuneCountInString(search) > domain.MaxSearchLength {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("search is at most %d characters", domain.MaxSearchLength))
		return "", false
	}
	return search, true
}

func paginatedResponse(data any, total, page, perPage int) map[string]any {
	// Ensure nil slices serialize as [] not null
	if data == nil || reflect.ValueOf(data).IsNil() {
		data = []any{}
	}
	if perPage < 1 {
		perPage = domain.DefaultPerPage
	}
	totalPages := total / perPage
	if total%perPage > 0 {
		totalPages++
	}
	return map[string]any{
		"data":        data,
		"total":       total,
		"page":        page,
		"per_page":    perPage,
		"total_pages": totalPages,
	}
}

// fullListResponse wraps a list that is returned whole (not paged) in the
// same envelope as paginatedResponse, so every list endpoint carries total and
// total_pages and a client can treat them all alike.
func fullListResponse(data any) map[string]any {
	n := 0
	if data != nil {
		if v := reflect.ValueOf(data); v.Kind() == reflect.Slice && !v.IsNil() {
			n = v.Len()
		}
	}
	perPage := n
	if perPage < 1 {
		perPage = domain.DefaultPerPage
	}
	return paginatedResponse(data, n, 1, perPage)
}
