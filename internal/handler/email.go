package handler

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

type EmailHandler struct {
	svc           *service.EmailService
	attachmentSvc *service.AttachmentService
	inboxSvc      *service.InboxService
}

func NewEmailHandler(svc *service.EmailService, attachmentSvc *service.AttachmentService, inboxSvc *service.InboxService) *EmailHandler {
	return &EmailHandler{svc: svc, attachmentSvc: attachmentSvc, inboxSvc: inboxSvc}
}

func (h *EmailHandler) ListEmails(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	if uc.IsAPIKey() && !auth.HasScope(r.Context(), "team.emails.view") {
		writeError(w, http.StatusForbidden, "insufficient scope")
		return
	}
	inboxID, err := uuid.Parse(chi.URLParam(r, "inboxId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid inbox ID")
		return
	}
	page, perPage := parsePagination(r)
	filter, err := parseEmailFilter(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	emails, total, err := h.svc.List(r.Context(), inboxID, uc.UserID, filter, page, perPage)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, paginatedResponse(emails, total, page, perPage))
}

// parseEmailFilter reads the email list's search and filter parameters:
// q, read (true/false), has_attachments (true/false), received_from
// (inclusive) and received_before (exclusive) as RFC 3339 times or
// YYYY-MM-DD dates (midnight UTC), and sort (newest/oldest). Unknown values
// are rejected rather than ignored, so a typo does not silently list
// everything.
func parseEmailFilter(r *http.Request) (domain.EmailFilter, error) {
	q := r.URL.Query()
	f := domain.EmailFilter{Query: q.Get("q"), Sort: q.Get("sort")}
	if utf8.RuneCountInString(f.Query) > domain.MaxEmailQueryRunes {
		return f, fmt.Errorf("search query too long (max %d characters)", domain.MaxEmailQueryRunes)
	}
	var err error
	if f.Read, err = parseOptionalBool(q, "read"); err != nil {
		return f, err
	}
	if f.HasAttachments, err = parseOptionalBool(q, "has_attachments"); err != nil {
		return f, err
	}
	if f.ReceivedFrom, err = parseOptionalTime(q, "received_from"); err != nil {
		return f, err
	}
	if f.ReceivedBefore, err = parseOptionalTime(q, "received_before"); err != nil {
		return f, err
	}
	return f, nil
}

func parseOptionalBool(q url.Values, name string) (*bool, error) {
	v := q.Get(name)
	if v == "" {
		return nil, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return nil, fmt.Errorf("invalid %s: use true or false", name)
	}
	return &b, nil
}

func parseOptionalTime(q url.Values, name string) (*time.Time, error) {
	v := q.Get(name)
	if v == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return &t, nil
	}
	if t, err := time.Parse(time.DateOnly, v); err == nil {
		return &t, nil
	}
	return nil, fmt.Errorf("invalid %s: use an RFC 3339 time or a YYYY-MM-DD date", name)
}

func (h *EmailHandler) GetEmail(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	if uc.IsAPIKey() && !auth.HasScope(r.Context(), "team.emails.view") {
		writeError(w, http.StatusForbidden, "insufficient scope")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "emailId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid email ID")
		return
	}
	email, err := h.svc.GetEmail(r.Context(), id, uc.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, email)
}

func (h *EmailHandler) MarkAllRead(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	if uc.IsAPIKey() && !auth.HasScope(r.Context(), "team.emails.manage") {
		writeError(w, http.StatusForbidden, "insufficient scope")
		return
	}
	inboxID, err := uuid.Parse(chi.URLParam(r, "inboxId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid inbox ID")
		return
	}
	count, inbox, err := h.svc.MarkAllRead(r.Context(), inboxID, uc.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	auditRecordEnhanced(r, inbox.OrgID, "email.all_read", "inbox", inboxID, inbox.FullAddress, map[string]any{
		"inbox_id":      inboxID.String(),
		"count":         count,
		"inbox_address": inbox.FullAddress,
	})
	writeJSON(w, http.StatusOK, map[string]int64{"marked": count})
}

func (h *EmailHandler) MarkReadUnread(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	if uc.IsAPIKey() && !auth.HasScope(r.Context(), "team.emails.manage") {
		writeError(w, http.StatusForbidden, "insufficient scope")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "emailId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid email ID")
		return
	}
	var body struct {
		IsRead bool `json:"is_read"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := h.svc.MarkReadUnread(r.Context(), id, uc.UserID, body.IsRead); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": "updated"})
}

func (h *EmailHandler) DeleteEmail(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	if uc.IsAPIKey() && !auth.HasScope(r.Context(), "team.emails.manage") {
		writeError(w, http.StatusForbidden, "insufficient scope")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "emailId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid email ID")
		return
	}

	email, inbox, err := h.svc.DeleteEmail(r.Context(), id, uc.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	// Recorded under the inbox's org, named by the inbox address like
	// email.received, and without the subject: audit rows outlive the mail
	// they describe, so message content stays out of them.
	auditRecordEnhanced(r, inbox.OrgID, "email.deleted", "email", id, inbox.FullAddress, map[string]any{
		"inbox_id":      inbox.ID.String(),
		"inbox_address": inbox.FullAddress,
		"from_address":  email.FromAddress,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (h *EmailHandler) DownloadAttachment(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	if uc.IsAPIKey() && !auth.HasScope(r.Context(), "team.emails.view") {
		writeError(w, http.StatusForbidden, "insufficient scope")
		return
	}
	if h.attachmentSvc == nil {
		writeError(w, http.StatusNotImplemented, "attachments not configured")
		return
	}
	attachmentID, err := uuid.Parse(chi.URLParam(r, "attachmentId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid attachment ID")
		return
	}
	url, err := h.attachmentSvc.GetDownloadURL(r.Context(), attachmentID, uc.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": url})
}

// AttachmentContent streams an attachment through the API, with the same
// authorization as DownloadAttachment. The browser app downloads through it:
// a presigned URL names the storage endpoint the API uses, which a browser
// often cannot reach (MinIO on a private network, as in the bundled compose
// stack). The content is always sent as an octet-stream attachment, so a
// stored HTML or SVG file is never rendered on the API's origin.
func (h *EmailHandler) AttachmentContent(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	if uc.IsAPIKey() && !auth.HasScope(r.Context(), "team.emails.view") {
		writeError(w, http.StatusForbidden, "insufficient scope")
		return
	}
	if h.attachmentSvc == nil {
		writeError(w, http.StatusNotImplemented, "attachments not configured")
		return
	}
	emailID, err := uuid.Parse(chi.URLParam(r, "emailId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid email ID")
		return
	}
	attachmentID, err := uuid.Parse(chi.URLParam(r, "attachmentId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid attachment ID")
		return
	}
	a, body, size, err := h.attachmentSvc.OpenAttachment(r.Context(), emailID, attachmentID, uc.UserID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	defer body.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", attachmentDisposition(a.Filename))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, body); err != nil {
		slog.Warn("streaming attachment failed", "attachment_id", attachmentID, "error", err)
	}
}

// attachmentDisposition is `attachment` with the file's name, encoded per
// RFC 6266 / 5987 when it is not plain ASCII. A name that cannot be encoded
// is replaced rather than dropped, so the download still has one.
func attachmentDisposition(filename string) string {
	name := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' {
			return '_'
		}
		return r
	}, filename)
	if strings.TrimSpace(name) == "" {
		name = "attachment"
	}
	if v := mime.FormatMediaType("attachment", map[string]string{"filename": name}); v != "" {
		return v
	}
	return "attachment; filename=\"attachment\""
}
