package handler

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

type DomainAssignmentHandler struct {
	svc       *service.DomainAssignmentService
	inboxRepo *postgres.InboxRepo
	teamSvc   *service.TeamService
}

func NewDomainAssignmentHandler(svc *service.DomainAssignmentService, inboxRepo *postgres.InboxRepo, teamSvc *service.TeamService) *DomainAssignmentHandler {
	return &DomainAssignmentHandler{svc: svc, inboxRepo: inboxRepo, teamSvc: teamSvc}
}

func (h *DomainAssignmentHandler) ListMyDomains(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	// The service returns only assignments the caller can create inboxes
	// on; an API key is limited to its own team there.
	assignments, err := h.svc.ListByUser(r.Context(), uc.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list domains")
		return
	}
	if assignments == nil {
		assignments = []domain.DomainAssignment{}
	}
	writeJSON(w, http.StatusOK, fullListResponse(assignments))
}

func (h *DomainAssignmentHandler) AssignDomain(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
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
	if checkOrgPermission(w, r, orgID, "org.domains.manage") {
		return
	}
	var input domain.CreateAssignmentInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// The service binds both the team and the domain to orgID; the permission
	// above is evaluated against orgID only.
	a, err := h.svc.AssignDomain(r.Context(), orgID, teamID, input, uc.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	domainName := a.DomainName
	teamName := ""
	if h.teamSvc != nil {
		if team, err := h.teamSvc.GetTeam(r.Context(), orgID, teamID); err == nil && team != nil {
			teamName = team.Name
		}
	}
	auditRecordEnhanced(r, orgID, "domain.assigned", "domain_assignment", a.ID, domainName, map[string]any{"domain_id": a.DomainID.String(), "team_id": teamID.String(), "domain_name": domainName, "team_name": teamName})
	writeJSON(w, http.StatusCreated, a)
}

func (h *DomainAssignmentHandler) ListAssignments(w http.ResponseWriter, r *http.Request) {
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
	// checkTeamPermission binds teamID to orgID before granting anything.
	if checkTeamPermission(w, r, orgID, teamID, "team.domains.view") {
		return
	}
	page, perPage := parsePagination(r)
	assignments, total, err := h.svc.ListByTeam(r.Context(), teamID, page, perPage)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list assignments")
		return
	}
	writeJSON(w, http.StatusOK, paginatedResponse(assignments, total, page, perPage))
}

func (h *DomainAssignmentHandler) UpdateAssignment(w http.ResponseWriter, r *http.Request) {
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
	if checkTeamPermission(w, r, orgID, teamID, "team.domains.manage") {
		return
	}
	domainID, err := uuid.Parse(chi.URLParam(r, "domainId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid domain ID")
		return
	}
	var input domain.UpdateAssignmentInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// access_level and attachments_enabled are org-controlled: a team lead
	// (team.domains.manage) may only narrow max_inbox_ttl.
	// A permission lookup that failed answers 500 rather than treating an
	// org admin as a team lead and refusing the change.
	orgLevel := false
	if RBAC != nil && !denyScopeSilently(r, "org.domains.manage") {
		if orgLevel, err = RBAC.OrgPermission(r, orgID, "org.domains.manage"); err != nil {
			writeInternalError(w, err)
			return
		}
	}

	// Fetch before state for diff (bound to the org)
	beforeAssignment, err := h.svc.GetInOrg(r.Context(), orgID, teamID, domainID)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	a, err := h.svc.UpdateAssignment(r.Context(), orgID, teamID, domainID, input, orgLevel)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	meta := map[string]any{
		"before": map[string]any{"access_level": beforeAssignment.AccessLevel, "settings": beforeAssignment.Settings},
		"after":  map[string]any{"access_level": a.AccessLevel, "settings": a.Settings},
	}
	auditRecordEnhanced(r, orgID, "domain_assignment.updated", "domain_assignment", a.ID, a.DomainName, meta)
	writeJSON(w, http.StatusOK, a)
}

func (h *DomainAssignmentHandler) Unassign(w http.ResponseWriter, r *http.Request) {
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
	if checkOrgPermission(w, r, orgID, "org.domains.manage") {
		return
	}
	domainID, err := uuid.Parse(chi.URLParam(r, "domainId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid domain ID")
		return
	}

	force := r.URL.Query().Get("force") == "true"
	res, err := h.svc.Unassign(r.Context(), orgID, teamID, domainID, force)
	if errors.Is(err, service.ErrAssignmentHasActiveInboxes) {
		inboxes := res.Inboxes
		if inboxes == nil {
			inboxes = []postgres.DomainInboxImpact{}
		}
		// Creator emails are member PII: only show them to callers who may
		// list the org's members.
		canViewMembers := false
		if RBAC != nil {
			var cerr error
			if canViewMembers, cerr = RBAC.OrgPermission(r, orgID, "org.members.view"); cerr != nil {
				writeInternalError(w, cerr)
				return
			}
		}
		if !canViewMembers {
			for i := range inboxes {
				inboxes[i].CreatedByEmail = ""
			}
		}
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":          "domain assignment has active inboxes",
			"active_inboxes": res.ActiveInboxes,
			"inboxes":        inboxes,
			"message":        "Add ?force=true to unassign this domain and expire its active inboxes",
		})
		return
	}
	if err != nil {
		writeServiceError(w, err)
		return
	}
	domainName := res.Assignment.DomainName
	auditRecordEnhanced(r, orgID, "domain.unassigned", "domain_assignment", domainID, domainName, map[string]any{"domain_id": domainID.String(), "team_id": teamID.String(), "domain_name": domainName, "force": force, "active_inboxes_expired": res.ExpiredInboxes})
	w.WriteHeader(http.StatusNoContent)
}

// denyScopeSilently reports whether an API-key request lacks permissionKey,
// without writing a response.
func denyScopeSilently(r *http.Request, permissionKey string) bool {
	uc := auth.GetUser(r.Context())
	return uc != nil && len(uc.APIKeyScopes) > 0 && !auth.HasScope(r.Context(), permissionKey)
}

// BulkAssign handles POST /orgs/{orgId}/domains/bulk-assign: assigns up to 50
// of the org's domains to one of its teams with one access level ("full" when
// omitted). Each domain goes through the single assign path and is reported
// ok, not_found or failed with the reason (not verified, already assigned).
func (h *DomainAssignmentHandler) BulkAssign(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.domains.manage") {
		return
	}
	in, ok := decodeBulkAssign(w, r)
	if !ok {
		return
	}
	out, err := h.svc.BulkAssign(r.Context(), orgID, in.TeamID, in.DomainIDs, in.AccessLevel, uc.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	for _, a := range out.Assigned {
		auditRecordEnhanced(r, orgID, "domain.assigned", "domain_assignment", a.ID, a.DomainName, map[string]any{
			"domain_id": a.DomainID.String(), "team_id": in.TeamID.String(), "domain_name": a.DomainName,
			"team_name": out.TeamName, "access_level": a.AccessLevel, "bulk": true,
		})
	}
	writeJSON(w, http.StatusOK, out.Result)
}

// BulkUnassign handles POST /orgs/{orgId}/domains/bulk-unassign: removes up to
// 50 domains from one team. Without force, a domain whose assignment still
// has active inboxes is reported failed and stays assigned; with force those
// inboxes are expired, as the single unassign does.
func (h *DomainAssignmentHandler) BulkUnassign(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org ID")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.domains.manage") {
		return
	}
	in, ok := decodeBulkAssign(w, r)
	if !ok {
		return
	}
	out, err := h.svc.BulkUnassign(r.Context(), orgID, in.TeamID, in.DomainIDs, in.Force)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	for _, res := range out.Unassigned {
		a := res.Assignment
		auditRecordEnhanced(r, orgID, "domain.unassigned", "domain_assignment", a.DomainID, a.DomainName, map[string]any{
			"domain_id": a.DomainID.String(), "team_id": in.TeamID.String(), "domain_name": a.DomainName,
			"team_name": out.TeamName, "force": in.Force, "active_inboxes_expired": res.ExpiredInboxes, "bulk": true,
		})
	}
	writeJSON(w, http.StatusOK, out.Result)
}
