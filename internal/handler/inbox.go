package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

type InboxHandler struct {
	svc *service.InboxService
}

func NewInboxHandler(svc *service.InboxService) *InboxHandler {
	return &InboxHandler{svc: svc}
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (h *InboxHandler) CreateInboxFlat(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	if uc.IsAPIKey() && !auth.HasScope(r.Context(), "team.inboxes.create") {
		writeError(w, http.StatusForbidden, "insufficient scope")
		return
	}
	var input struct {
		DomainAssignmentID string `json:"domain_assignment_id"`
		Alias              string `json:"alias,omitempty"`
		TTL                string `json:"ttl,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	assignmentID, err := uuid.Parse(input.DomainAssignmentID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid domain_assignment_id")
		return
	}
	inbox, err := h.svc.CreateInboxByAssignment(r.Context(), assignmentID, uc.UserID, domain.CreateInboxInput{
		CustomAlias: strPtr(input.Alias),
		TTL:         strPtr(input.TTL),
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if WebhookDispatch != nil {
		WebhookDispatch.Dispatch(r.Context(), inbox.TeamID, "inbox.created", map[string]any{
			"inbox_id": inbox.ID, "address": inbox.Address, "domain_assignment_id": assignmentID,
		})
	}
	auditRecordEnhanced(r, inbox.OrgID, "inbox.created", "inbox", inbox.ID, inbox.FullAddress, map[string]any{"address": inbox.FullAddress, "expires_at": inbox.ExpiresAt.Format(time.RFC3339)})
	writeJSON(w, http.StatusCreated, inbox)
}

func (h *InboxHandler) ListMyInboxes(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	if uc.IsAPIKey() && !auth.HasScope(r.Context(), "team.inboxes.view") {
		writeError(w, http.StatusForbidden, "insufficient scope")
		return
	}
	page, perPage := parsePagination(r)
	filter, err := parseInboxFilter(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	inboxes, total, err := h.svc.ListMine(r.Context(), uc.UserID, filter, page, perPage)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, paginatedResponse(inboxes, total, page, perPage))
}

// parseInboxFilter reads the inbox list's parameters: status
// (active/expiring/expired/all), search (address substring), domain_id,
// team_id, has_unread (true/false) and sort.
func parseInboxFilter(r *http.Request) (domain.InboxFilter, error) {
	q := r.URL.Query()
	f := domain.InboxFilter{Status: q.Get("status"), Search: strings.TrimSpace(q.Get("search")), Sort: q.Get("sort")}
	for _, p := range []struct {
		name string
		dst  **uuid.UUID
	}{{"domain_id", &f.DomainID}, {"team_id", &f.TeamID}} {
		if v := q.Get(p.name); v != "" {
			id, err := uuid.Parse(v)
			if err != nil {
				return f, fmt.Errorf("invalid %s", p.name)
			}
			*p.dst = &id
		}
	}
	if v := q.Get("has_unread"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return f, errors.New("invalid has_unread: use true or false")
		}
		f.HasUnread = b
	}
	return f, nil
}

func (h *InboxHandler) ListInboxes(w http.ResponseWriter, r *http.Request) {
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
	if checkTeamPermission(w, r, orgID, teamID, "team.inboxes.view") {
		return
	}
	page, perPage := parsePagination(r)
	status := r.URL.Query().Get("status")
	if status == "" {
		status = "active"
	}
	inboxes, total, err := h.svc.ListByTeamWithStatus(r.Context(), teamID, uc.UserID, status, page, perPage)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, paginatedResponse(inboxes, total, page, perPage))
}

func (h *InboxHandler) GetInbox(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	if uc.IsAPIKey() && !auth.HasScope(r.Context(), "team.inboxes.view") {
		writeError(w, http.StatusForbidden, "insufficient scope")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "inboxId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid inbox ID")
		return
	}
	inbox, err := h.svc.GetInbox(r.Context(), id, uc.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, inbox)
}

func (h *InboxHandler) ExtendTTL(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	if uc.IsAPIKey() && !auth.HasScope(r.Context(), "team.inboxes.manage") {
		writeError(w, http.StatusForbidden, "insufficient scope")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "inboxId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid inbox ID")
		return
	}
	var body struct {
		Duration string `json:"duration"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && r.ContentLength > 0 {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	inbox, err := h.svc.ExtendTTL(r.Context(), id, uc.UserID, body.Duration)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	auditRecordEnhanced(r, inbox.OrgID, "inbox.extended", "inbox", id, inbox.FullAddress, map[string]any{"address": inbox.FullAddress, "new_expires_at": inbox.ExpiresAt.Format(time.RFC3339)})
	writeJSON(w, http.StatusOK, inbox)
}

func (h *InboxHandler) DeleteInbox(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	if uc.IsAPIKey() && !auth.HasScope(r.Context(), "team.inboxes.manage") {
		writeError(w, http.StatusForbidden, "insufficient scope")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "inboxId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid inbox ID")
		return
	}
	inbox, err := h.svc.DeleteInbox(r.Context(), id, uc.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	auditRecordEnhanced(r, inbox.OrgID, "inbox.deleted", "inbox", id, inbox.FullAddress, map[string]any{"address": inbox.FullAddress, "email_count": inbox.EmailCount})
	w.WriteHeader(http.StatusNoContent)
}
