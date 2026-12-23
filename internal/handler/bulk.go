package handler

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

// BulkHandler serves the bulk inbox and email endpoints. Each answers 200
// with a report for every requested id (ok, forbidden, not_found or failed);
// a malformed request, an unknown action or more than domain.MaxBulkIDs ids
// is a 400 and changes nothing. Every change is audited like the matching
// single-item action, with "bulk": true in its metadata.
type BulkHandler struct {
	inboxSvc *service.InboxService
	emailSvc *service.EmailService
}

func NewBulkHandler(inboxSvc *service.InboxService, emailSvc *service.EmailService) *BulkHandler {
	return &BulkHandler{inboxSvc: inboxSvc, emailSvc: emailSvc}
}

// maxBulkBodyBytes bounds a bulk request body: 100 ids are under 4 KiB.
const maxBulkBodyBytes = 64 << 10

func decodeBulkRequest(w http.ResponseWriter, r *http.Request) (domain.BulkRequest, bool) {
	var in domain.BulkRequest
	r.Body = http.MaxBytesReader(w, r.Body, maxBulkBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return in, false
	}
	if len(in.IDs) == 0 {
		writeError(w, http.StatusBadRequest, "ids is required")
		return in, false
	}
	if len(domain.UniqueIDs(in.IDs)) > domain.MaxBulkIDs {
		writeError(w, http.StatusBadRequest, "a bulk request may name at most 100 ids")
		return in, false
	}
	return in, true
}

// BulkEmails handles POST /emails/bulk: mark_read, mark_unread or delete for
// up to 100 emails, which may be in different inboxes.
func (h *BulkHandler) BulkEmails(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	if uc.IsAPIKey() && !auth.HasScope(r.Context(), "team.emails.manage") {
		writeError(w, http.StatusForbidden, "insufficient scope")
		return
	}
	in, ok := decodeBulkRequest(w, r)
	if !ok {
		return
	}
	out, err := h.emailSvc.Bulk(r.Context(), uc.UserID, in.Action, in.IDs)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	for _, g := range out.Applied {
		switch in.Action {
		case domain.EmailBulkDelete:
			// Like the single delete: under the inbox's org, named by the
			// inbox address, without the subject.
			for _, e := range g.Emails {
				auditRecordEnhanced(r, g.Inbox.OrgID, "email.deleted", "email", e.ID, g.Inbox.FullAddress, map[string]any{
					"inbox_id":      g.Inbox.ID.String(),
					"inbox_address": g.Inbox.FullAddress,
					"from_address":  e.FromAddress,
					"bulk":          true,
				})
			}
		default:
			ids := make([]string, len(g.Emails))
			for i, e := range g.Emails {
				ids[i] = e.ID.String()
			}
			auditRecordEnhanced(r, g.Inbox.OrgID, "email.bulk_marked", "inbox", g.Inbox.ID, g.Inbox.FullAddress, map[string]any{
				"inbox_id":      g.Inbox.ID.String(),
				"inbox_address": g.Inbox.FullAddress,
				"is_read":       in.Action == domain.EmailBulkMarkRead,
				"count":         len(g.Emails),
				"email_ids":     ids,
				"bulk":          true,
			})
		}
	}
	writeJSON(w, http.StatusOK, out.Result)
}

// BulkInboxes handles POST /inboxes/bulk: delete, extend (with an optional
// duration) or mark_read (every email read) for up to 100 inboxes.
func (h *BulkHandler) BulkInboxes(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	in, ok := decodeBulkRequest(w, r)
	if !ok {
		return
	}
	scope := "team.inboxes.manage"
	if in.Action == domain.InboxBulkMarkRead {
		scope = "team.emails.manage"
	}
	if uc.IsAPIKey() && !auth.HasScope(r.Context(), scope) {
		writeError(w, http.StatusForbidden, "insufficient scope")
		return
	}
	switch in.Action {
	case domain.InboxBulkDelete:
		res, deleted, err := h.inboxSvc.BulkDelete(r.Context(), uc.UserID, in.IDs)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		for _, ib := range deleted {
			auditRecordEnhanced(r, ib.OrgID, "inbox.deleted", "inbox", ib.ID, ib.FullAddress, map[string]any{
				"address": ib.FullAddress, "email_count": ib.EmailCount, "bulk": true,
			})
		}
		writeJSON(w, http.StatusOK, res)
	case domain.InboxBulkExtend:
		res, extended, err := h.inboxSvc.BulkExtend(r.Context(), uc.UserID, in.IDs, in.Duration)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		for _, ib := range extended {
			auditRecordEnhanced(r, ib.OrgID, "inbox.extended", "inbox", ib.ID, ib.FullAddress, map[string]any{
				"address": ib.FullAddress, "new_expires_at": ib.ExpiresAt.Format(time.RFC3339), "bulk": true,
			})
		}
		writeJSON(w, http.StatusOK, res)
	case domain.InboxBulkMarkRead:
		res, marked, err := h.emailSvc.MarkInboxesRead(r.Context(), uc.UserID, in.IDs)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		for _, m := range marked {
			auditRecordEnhanced(r, m.Inbox.OrgID, "email.all_read", "inbox", m.Inbox.ID, m.Inbox.FullAddress, map[string]any{
				"inbox_id": m.Inbox.ID.String(), "count": m.Marked, "inbox_address": m.Inbox.FullAddress, "bulk": true,
			})
		}
		writeJSON(w, http.StatusOK, res)
	default:
		writeError(w, http.StatusBadRequest, "invalid action: use delete, extend or mark_read")
	}
}

// domainBulkAssignBody is decoded by the domain bulk assign/unassign routes.
func decodeBulkAssign(w http.ResponseWriter, r *http.Request) (domain.BulkAssignRequest, bool) {
	var in domain.BulkAssignRequest
	r.Body = http.MaxBytesReader(w, r.Body, maxBulkBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return in, false
	}
	if in.TeamID == uuid.Nil {
		writeError(w, http.StatusBadRequest, "team_id is required")
		return in, false
	}
	if len(in.DomainIDs) == 0 {
		writeError(w, http.StatusBadRequest, "domain_ids is required")
		return in, false
	}
	if len(domain.UniqueIDs(in.DomainIDs)) > service.MaxBulkDomainIDs {
		writeError(w, http.StatusBadRequest, "bulk operation limited to 50 domain IDs")
		return in, false
	}
	return in, true
}
