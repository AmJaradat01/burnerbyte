package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// OutboxHandler lets system administrators see and act on the event outbox
// (migration 000068): the side effects of stored emails (webhooks, audit
// entries, live updates) that smtpd performs at least once. Events whose
// effects kept failing past workers.outbox_max_age are dead-lettered; an
// administrator retries them once the cause is fixed, or discards them.
type OutboxHandler struct {
	repo *postgres.OutboxRepo
	now  func() time.Time
}

func NewOutboxHandler(repo *postgres.OutboxRepo) *OutboxHandler {
	return &OutboxHandler{repo: repo, now: time.Now}
}

// Routes mounts the handlers on r. The caller applies authentication and
// RequireSystemAdmin.
func (h *OutboxHandler) Routes(r chi.Router) {
	r.Get("/admin/outbox", h.Summary)
	r.Get("/admin/outbox/dead", h.ListDead)
	r.Post("/admin/outbox/{eventId}/retry", h.Retry)
	r.Delete("/admin/outbox/{eventId}", h.Discard)
}

// Summary returns how many events are pending, overdue and dead-lettered.
func (h *OutboxHandler) Summary(w http.ResponseWriter, r *http.Request) {
	counts, err := h.repo.Counts(r.Context(), h.now())
	if err != nil {
		slog.Error("outbox: count events", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to count outbox events")
		return
	}
	writeJSON(w, http.StatusOK, counts)
}

// ListDead returns a page of dead-lettered events, newest first.
func (h *OutboxHandler) ListDead(w http.ResponseWriter, r *http.Request) {
	page, perPage := parsePagination(r)
	events, total, err := h.repo.ListDead(r.Context(), page, perPage)
	if err != nil {
		slog.Error("outbox: list dead events", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to list dead-lettered events")
		return
	}
	writeJSON(w, http.StatusOK, paginatedResponse(events, total, page, perPage))
}

// Retry makes a dead-lettered event pending again, due now: the worker
// performs its remaining effects on its next pass. Webhook deliveries keep
// the event's id.
func (h *OutboxHandler) Retry(w http.ResponseWriter, r *http.Request) {
	id, ok := h.eventID(w, r)
	if !ok {
		return
	}
	ev, err := h.repo.Retry(r.Context(), id, h.now())
	if h.actionFailed(w, err, "retry") {
		return
	}
	auditRecordEnhanced(r, uuid.Nil, "admin.outbox_event_retried", "outbox_event", ev.ID, ev.Event, outboxAuditMeta(ev))
	writeJSON(w, http.StatusOK, ev)
}

// Discard deletes a dead-lettered event: its remaining effects are given up.
func (h *OutboxHandler) Discard(w http.ResponseWriter, r *http.Request) {
	id, ok := h.eventID(w, r)
	if !ok {
		return
	}
	ev, err := h.repo.Discard(r.Context(), id)
	if h.actionFailed(w, err, "discard") {
		return
	}
	auditRecordEnhanced(r, uuid.Nil, "admin.outbox_event_discarded", "outbox_event", ev.ID, ev.Event, outboxAuditMeta(ev))
	w.WriteHeader(http.StatusNoContent)
}

func (h *OutboxHandler) eventID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "eventId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid event ID")
		return uuid.Nil, false
	}
	return id, true
}

// actionFailed answers err, if any, and reports whether it did.
func (h *OutboxHandler) actionFailed(w http.ResponseWriter, err error, action string) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, postgres.ErrNotFound):
		writeError(w, http.StatusNotFound, "outbox event not found")
	case errors.Is(err, postgres.ErrOutboxNotDead):
		writeError(w, http.StatusConflict, "only dead-lettered events can be retried or discarded")
	default:
		slog.Error("outbox: admin action failed", "action", action, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to "+action+" the event")
	}
	return true
}

// outboxAuditMeta describes an event for the platform audit log: what it
// was about and which effects the action retried or gave up.
func outboxAuditMeta(ev *postgres.OutboxEvent) map[string]any {
	meta := map[string]any{"event": ev.Event, "aggregate_id": ev.AggregateID.String(), "pending": ev.Pending}
	if ev.OrgID != nil {
		meta["org_id"] = ev.OrgID.String()
	}
	if ev.LastError != nil {
		meta["last_error"] = *ev.LastError
	}
	return meta
}
