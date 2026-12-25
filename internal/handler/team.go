package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

type TeamHandler struct {
	svc *service.TeamService
}

func NewTeamHandler(svc *service.TeamService) *TeamHandler {
	return &TeamHandler{svc: svc}
}

func (h *TeamHandler) CreateTeam(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.teams.create") {
		return
	}
	var input domain.CreateTeamInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// Assigning domains is what POST .../teams/{teamId}/domains does, and that
	// requires org.domains.manage. Creating a team must not be a way around
	// it for a role that may only create teams.
	if len(input.Domains) > 0 && checkOrgPermission(w, r, orgID, "org.domains.manage") {
		return
	}
	result, err := h.svc.CreateTeam(r.Context(), orgID, input, uc.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	auditRecordEnhanced(r, orgID, "team.created", "team", result.Team.ID, result.Team.Name, map[string]any{"name": result.Team.Name})
	writeJSON(w, http.StatusCreated, result)
}

func (h *TeamHandler) ListTeams(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	// Any member may list the teams they belong to; org.view is not needed.
	// A custom org role without it still has its team memberships (which
	// /members/me/teams lists anyway), and the web app sends such members
	// here. Members who cannot manage teams only ever see their own teams
	// below, with or without org.view. API keys stay refused, as on every
	// org-level route.
	if rejectAPIKey(w, r) {
		return
	}
	if RBAC == nil {
		writeError(w, http.StatusInternalServerError, "RBAC not initialized")
		return
	}
	uc := auth.GetUser(r.Context())
	if !uc.IsSystemAdmin {
		if _, err := RBAC.GetOrgRole(r.Context(), uc.UserID, orgID); err != nil {
			// Only a missing membership is a denial; a lookup that failed
			// says nothing about access.
			if !errors.Is(err, postgres.ErrNotFound) {
				writeInternalError(w, err)
				return
			}
			writeError(w, http.StatusForbidden, rbac.ErrNotOrgMember.Error())
			return
		}
	}

	search, ok := parseListSearch(w, r)
	if !ok {
		return
	}
	page, perPage := parsePagination(r)
	opts := postgres.ListTeamsOpts{
		Page:    page,
		PerPage: perPage,
		Search:  search,
	}
	if isArchivedStr := r.URL.Query().Get("is_archived"); isArchivedStr != "" {
		val, err := strconv.ParseBool(isArchivedStr)
		if err == nil {
			opts.IsArchived = &val
		}
	}

	// Org roles that manage teams see every team; everyone else sees only the
	// teams they belong to. Decided by the org-scoped permission rather than a
	// rank threshold so custom org roles behave as configured.
	// A permission lookup that failed answers 500: falling back to the
	// caller's own teams would return a valid-looking but wrong list.
	isAdmin := uc.IsSystemAdmin
	if !isAdmin {
		var err error
		if isAdmin, err = RBAC.OrgPermission(r, orgID, "org.teams.manage"); err != nil {
			writeInternalError(w, err)
			return
		}
	}

	if isAdmin {
		// Admins see all teams
		teams, total, err := h.svc.ListByOrg(r.Context(), orgID, opts)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list teams")
			return
		}
		writeJSON(w, http.StatusOK, paginatedResponse(teams, total, page, perPage))
	} else {
		// Normal members see only their teams
		teams, total, err := h.svc.ListByUserMembership(r.Context(), orgID, uc.UserID, opts)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list teams")
			return
		}
		writeJSON(w, http.StatusOK, paginatedResponse(teams, total, page, perPage))
	}
}

// ListMyTeamRoles returns the caller's own team memberships in the org with
// the team role held in each. Any member of the org may read their own rows;
// API keys are refused because they are confined to a single team.
func (h *TeamHandler) ListMyTeamRoles(w http.ResponseWriter, r *http.Request) {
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
	if !uc.IsSystemAdmin {
		if _, err := RBAC.GetOrgRole(r.Context(), uc.UserID, orgID); err != nil {
			writeError(w, http.StatusForbidden, rbac.ErrNotOrgMember.Error())
			return
		}
	}
	roles, err := h.svc.ListMyTeamRoles(r.Context(), orgID, uc.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list team memberships")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": roles})
}

func (h *TeamHandler) GetTeam(w http.ResponseWriter, r *http.Request) {
	orgID, _ := uuid.Parse(chi.URLParam(r, "orgId"))
	id, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID")
		return
	}
	if checkTeamPermission(w, r, orgID, id, "team.view") {
		return
	}
	detail, err := h.svc.GetTeamDetail(r.Context(), orgID, id)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			writeError(w, http.StatusNotFound, "team not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to get team")
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (h *TeamHandler) UpdateTeam(w http.ResponseWriter, r *http.Request) {
	orgID, _ := uuid.Parse(chi.URLParam(r, "orgId"))
	id, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID")
		return
	}
	if checkTeamPermission(w, r, orgID, id, "team.settings.manage") {
		return
	}
	var input domain.UpdateTeamInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// A team's attachments_enabled is org-controlled (org.domains.manage),
	// like the assignment-level setting; the rest of the team's settings
	// are the team lead's (team.settings.manage). A permission lookup that
	// failed answers 500 rather than refusing an org admin's change.
	orgLevel := false
	if input.Settings != nil && input.Settings.AttachmentsEnabled != nil && !denyScopeSilently(r, "org.domains.manage") {
		if orgLevel, err = RBAC.OrgPermission(r, orgID, "org.domains.manage"); err != nil {
			writeInternalError(w, err)
			return
		}
	}
	beforeTeam, _ := h.svc.GetTeam(r.Context(), orgID, id)
	team, err := h.svc.UpdateTeam(r.Context(), orgID, id, input, orgLevel)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	meta := map[string]any{"name": input.Name}
	if beforeTeam != nil {
		meta["before"] = map[string]any{"name": beforeTeam.Name, "settings": beforeTeam.Settings}
		meta["after"] = map[string]any{"name": team.Name, "settings": team.Settings}
	}
	auditRecordEnhanced(r, orgID, "team.updated", "team", id, team.Name, meta)
	writeJSON(w, http.StatusOK, team)
}

func (h *TeamHandler) DeleteTeam(w http.ResponseWriter, r *http.Request) {
	orgID, _ := uuid.Parse(chi.URLParam(r, "orgId"))
	id, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.teams.delete") {
		return
	}
	beforeTeam, _ := h.svc.GetTeam(r.Context(), orgID, id)
	teamName := ""
	if beforeTeam != nil {
		teamName = beforeTeam.Name
	}
	if err := h.svc.DeleteTeam(r.Context(), orgID, id); err != nil {
		if !writeConcurrentChanges(w, err) {
			writeError(w, http.StatusInternalServerError, "failed to delete team")
		}
		return
	}
	auditRecordEnhanced(r, orgID, "team.deleted", "team", id, teamName, map[string]any{"team_id": id.String(), "name": teamName})
	w.WriteHeader(http.StatusNoContent)
}

func (h *TeamHandler) AddMember(w http.ResponseWriter, r *http.Request) {
	orgID, _ := uuid.Parse(chi.URLParam(r, "orgId"))
	teamID, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID")
		return
	}
	if checkTeamPermission(w, r, orgID, teamID, "team.members.manage") {
		return
	}
	var input domain.AddTeamMemberInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if checkCanGrantTeamRole(w, r, orgID, teamID, input.Role) {
		return
	}
	if err := h.svc.AddMember(r.Context(), teamID, input); err != nil {
		writeServiceError(w, err)
		return
	}
	teamName := ""
	if team, err := h.svc.GetTeam(r.Context(), orgID, teamID); err == nil {
		teamName = team.Name
	}
	auditRecordEnhanced(r, orgID, "team.member_added", "team", teamID, teamName, map[string]any{
		"target_user_email": input.Email,
		"target_user_id":    input.UserID,
		"team_name":         teamName,
		"role":              input.Role,
	})
	writeJSON(w, http.StatusCreated, map[string]string{"message": "member added"})
}

func (h *TeamHandler) ListMembers(w http.ResponseWriter, r *http.Request) {
	orgID, _ := uuid.Parse(chi.URLParam(r, "orgId"))
	teamID, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID")
		return
	}
	if checkTeamPermission(w, r, orgID, teamID, "team.members.view") {
		return
	}
	search, ok := parseListSearch(w, r)
	if !ok {
		return
	}
	page, perPage := parsePagination(r)
	opts := postgres.ListMembersOpts{
		Page:    page,
		PerPage: perPage,
		Search:  search,
		Role:    r.URL.Query().Get("role"),
	}
	members, total, err := h.svc.ListMembers(r.Context(), teamID, opts)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list members")
		return
	}
	writeJSON(w, http.StatusOK, paginatedResponse(members, total, page, perPage))
}

func (h *TeamHandler) ChangeRole(w http.ResponseWriter, r *http.Request) {
	orgID, _ := uuid.Parse(chi.URLParam(r, "orgId"))
	teamID, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID")
		return
	}
	if checkTeamPermission(w, r, orgID, teamID, "team.members.role") {
		return
	}
	userID, err := uuid.Parse(chi.URLParam(r, "userId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user ID")
		return
	}
	// Self-protection: prevent modifying users at the same or higher rank
	if checkTeamRankAbove(w, r, orgID, teamID, userID) {
		return
	}
	var input domain.ChangeTeamRoleInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if checkCanGrantTeamRole(w, r, orgID, teamID, input.Role) {
		return
	}
	oldRole := ""
	if membership, err := h.svc.GetMembership(r.Context(), userID, teamID); err == nil {
		oldRole = membership.Role
	}
	if err := h.svc.ChangeRole(r.Context(), teamID, userID, input.Role); err != nil {
		writeServiceError(w, err)
		return
	}
	teamName := ""
	if team, err := h.svc.GetTeam(r.Context(), orgID, teamID); err == nil {
		teamName = team.Name
	}
	auditRecordEnhanced(r, orgID, "team.member_role_changed", "team", teamID, teamName, map[string]any{
		"target_user_id": userID.String(),
		"team_name":      teamName,
		"old_role":       oldRole,
		"new_role":       input.Role,
	})
	writeJSON(w, http.StatusOK, map[string]string{"message": "role updated"})
}

func (h *TeamHandler) RemoveMember(w http.ResponseWriter, r *http.Request) {
	orgID, _ := uuid.Parse(chi.URLParam(r, "orgId"))
	teamID, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID")
		return
	}
	if checkTeamPermission(w, r, orgID, teamID, "team.members.manage") {
		return
	}
	userID, err := uuid.Parse(chi.URLParam(r, "userId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user ID")
		return
	}
	// Self-protection: members can only remove people they outrank (org
	// admins/owners pass via their org rank). Leaving is POST .../leave.
	if checkTeamRankAbove(w, r, orgID, teamID, userID) {
		return
	}
	if err := h.svc.RemoveMember(r.Context(), teamID, userID); err != nil {
		writeServiceError(w, err)
		return
	}
	teamName := ""
	if team, err := h.svc.GetTeam(r.Context(), orgID, teamID); err == nil {
		teamName = team.Name
	}
	auditRecordEnhanced(r, orgID, "team.member_removed", "team", teamID, teamName, map[string]any{
		"target_user_id": userID.String(),
		"team_name":      teamName,
	})
	w.WriteHeader(http.StatusNoContent)
}

// ── New endpoints ──

func (h *TeamHandler) ArchiveTeam(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	teamID, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.teams.manage") {
		return
	}
	team, err := h.svc.ArchiveTeam(r.Context(), orgID, teamID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			writeError(w, http.StatusNotFound, "team not found")
			return
		}
		writeServiceError(w, err)
		return
	}
	auditRecordEnhanced(r, orgID, "team.archived", "team", teamID, team.Name, map[string]any{"team_name": team.Name})
	writeJSON(w, http.StatusOK, team)
}

func (h *TeamHandler) RestoreTeam(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	teamID, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.teams.manage") {
		return
	}
	team, err := h.svc.RestoreTeam(r.Context(), orgID, teamID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			writeError(w, http.StatusNotFound, "team not found")
			return
		}
		writeServiceError(w, err)
		return
	}
	auditRecordEnhanced(r, orgID, "team.restored", "team", teamID, team.Name, map[string]any{"team_name": team.Name})
	writeJSON(w, http.StatusOK, team)
}

func (h *TeamHandler) GetImpact(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	teamID, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.teams.manage") {
		return
	}
	impact, err := h.svc.GetImpact(r.Context(), orgID, teamID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			writeError(w, http.StatusNotFound, "team not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to get impact")
		return
	}
	writeJSON(w, http.StatusOK, impact)
}

func (h *TeamHandler) LeaveTeam(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	teamID, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID")
		return
	}
	if checkTeamPermission(w, r, orgID, teamID, "team.view") {
		return
	}
	uc := auth.GetUser(r.Context())
	if err := h.svc.LeaveTeam(r.Context(), orgID, teamID, uc.UserID); err != nil {
		writeServiceError(w, err)
		return
	}
	teamName := ""
	if team, err := h.svc.GetTeam(r.Context(), orgID, teamID); err == nil {
		teamName = team.Name
	}
	auditRecordEnhanced(r, orgID, "team.member_left", "team", teamID, teamName, map[string]any{
		"user_id":   uc.UserID.String(),
		"team_name": teamName,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (h *TeamHandler) BulkAddMembers(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	teamID, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID")
		return
	}
	if checkTeamPermission(w, r, orgID, teamID, "team.members.manage") {
		return
	}
	var input domain.BulkAddMembersInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	for _, m := range input.Members {
		if checkCanGrantTeamRole(w, r, orgID, teamID, m.Role) {
			return
		}
	}
	result, err := h.svc.BulkAddMembers(r.Context(), teamID, input.Members)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	teamName := ""
	if team, err := h.svc.GetTeam(r.Context(), orgID, teamID); err == nil {
		teamName = team.Name
	}
	auditRecordEnhanced(r, orgID, "team.members_bulk_added", "team", teamID, teamName, map[string]any{
		"team_name":   teamName,
		"added_count": result.AddedCount,
	})
	writeJSON(w, http.StatusOK, result)
}

func (h *TeamHandler) BulkRemoveMembers(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	teamID, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID")
		return
	}
	if checkTeamPermission(w, r, orgID, teamID, "team.members.manage") {
		return
	}
	var input domain.BulkRemoveMembersInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// Rank-check every target up front; anyone the actor doesn't outrank is
	// reported as failed and left in place. Non-members fall through to the
	// service, which reports them as skipped.
	if RBAC == nil {
		writeError(w, http.StatusInternalServerError, "RBAC not initialized")
		return
	}
	var allowed []uuid.UUID
	var denied []domain.BulkMemberFailed
	for _, uid := range input.UserIDs {
		if err := RBAC.RequireTeamRankAbove(r, orgID, teamID, uid); err != nil && !errors.Is(err, rbac.ErrNotTeamMember) {
			if errors.Is(err, rbac.ErrCheckFailed) {
				// Nothing has been removed yet; fail the whole request
				// rather than report a member as outranking the actor.
				writeInternalError(w, err)
				return
			}
			denied = append(denied, domain.BulkMemberFailed{Identifier: uid.String(), Reason: err.Error()})
			continue
		}
		allowed = append(allowed, uid)
	}
	result := &domain.BulkMemberResult{Skipped: []domain.BulkMemberSkipped{}}
	if len(allowed) > 0 {
		res, err := h.svc.BulkRemoveMembers(r.Context(), teamID, allowed)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		result = res
	}
	result.Failed = append(result.Failed, denied...)
	teamName := ""
	if team, err := h.svc.GetTeam(r.Context(), orgID, teamID); err == nil {
		teamName = team.Name
	}
	auditRecordEnhanced(r, orgID, "team.members_bulk_removed", "team", teamID, teamName, map[string]any{
		"team_name":     teamName,
		"removed_count": result.RemovedCount,
	})
	writeJSON(w, http.StatusOK, result)
}

func (h *TeamHandler) TransferTeam(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	teamID, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID")
		return
	}
	// System admin check is done via middleware in route registration
	var input domain.TransferTeamInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	result, err := h.svc.TransferTeam(r.Context(), orgID, teamID, input.TargetOrgID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	// Audit in source org
	teamName := ""
	if result.Team != nil {
		teamName = result.Team.Name
	}
	auditRecordEnhanced(r, orgID, "team.transferred", "team", teamID, teamName, map[string]any{
		"team_name":       teamName,
		"source_org_id":   orgID.String(),
		"target_org_id":   input.TargetOrgID.String(),
		"expired_inboxes": result.ExpiredInboxes,
	})
	// Audit in target org
	auditRecordEnhanced(r, input.TargetOrgID, "team.transferred", "team", teamID, teamName, map[string]any{
		"team_name":     teamName,
		"source_org_id": orgID.String(),
		"target_org_id": input.TargetOrgID.String(),
	})
	writeJSON(w, http.StatusOK, result)
}
