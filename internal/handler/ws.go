package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/realtime"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

const (
	// Time allowed to write a message to the peer.
	wsWriteWait = 10 * time.Second

	// Time allowed to read the next pong message from the peer.
	wsPongWait = 60 * time.Second

	// Send pings to peer with this period. Must be less than pongWait.
	wsPingPeriod = (wsPongWait * 9) / 10

	// Maximum message size allowed from peer (control frames only).
	wsMaxMessageSize = 512
)

// InboxGetter authorizes a live inbox stream: it returns the inbox only when
// the caller created it, is still a member of the team holding its domain
// assignment, and their team role holds team.inboxes.view and
// team.emails.view. An API key is also held to its own team and scopes.
// *service.InboxService satisfies it.
type InboxGetter interface {
	AuthorizeInboxStream(ctx context.Context, id, userID uuid.UUID) (*domain.Inbox, error)
}

type WSHandler struct {
	hub            *realtime.Hub
	inboxGetter    InboxGetter
	allowedOrigins []string
	guard          *LiveSocketGuard
}

// NewWSHandler returns the inbox stream handler. guard keeps each stream
// authorized while it is open; nil leaves streams checked at the upgrade
// only.
func NewWSHandler(hub *realtime.Hub, inboxGetter InboxGetter, allowedOrigins []string, guard *LiveSocketGuard) *WSHandler {
	return &WSHandler{
		hub:            hub,
		inboxGetter:    inboxGetter,
		allowedOrigins: allowedOrigins,
		guard:          guard,
	}
}

// inboxStreamVerdict maps the outcome of AuthorizeInboxStream for a socket
// that is already open: nil when it may continue, a close decision when not,
// or the error itself when it could not be decided.
//
// Only real denials close the socket, because clients treat 4403, 4404 and
// 4410 as final: the role no longer holds the permission
// (service.ErrTeamPermission), the inbox is gone or out of reach
// (postgres.ErrNotFound), or it has expired. Anything else, a database
// timeout included, means the check could not be completed; the guard
// retries it and closes with 1013 only after liveSocketUnverifiedLimit
// intervals without a completed check.
func inboxStreamVerdict(inbox *domain.Inbox, err error, now time.Time) (*socketClose, error) {
	if err != nil {
		switch {
		case errors.Is(err, rbac.ErrCheckFailed):
			return nil, err
		case errors.Is(err, service.ErrTeamPermission):
			return &socketClose{closeForbidden, "your role no longer allows viewing this inbox"}, nil
		case errors.Is(err, postgres.ErrNotFound):
			return &socketClose{closeNotFound, "inbox not found"}, nil
		}
		return nil, err
	}
	if !inbox.IsActive || now.After(inbox.ExpiresAt) {
		return &socketClose{closeGone, "inbox expired"}, nil
	}
	return nil, nil
}

// InboxWS upgrades the connection to WebSocket and streams real-time email
// notifications for the given inbox. Only the inbox creator, while still a
// member of the inbox's team and holding the team's inbox and email view
// permissions, can connect, and the stream closes as soon as that stops
// being true (see LiveSocketGuard).
func (h *WSHandler) InboxWS(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	if uc == nil {
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
		return
	}

	inboxID, err := uuid.Parse(chi.URLParam(r, "inboxId"))
	if err != nil {
		http.Error(w, `{"error":"invalid inbox ID"}`, http.StatusBadRequest)
		return
	}

	// Verify the inbox exists and the user may still access it. Unknown and
	// unreachable inboxes look the same (404); a reachable inbox whose team
	// role withholds the view permissions is 403.
	inbox, err := h.inboxGetter.AuthorizeInboxStream(r.Context(), inboxID, uc.UserID)
	if err != nil {
		switch verdict, cerr := inboxStreamVerdict(nil, err, time.Now()); {
		case cerr != nil:
			// The check could not be completed: not a denial.
			slog.Error("ws inbox authorization failed", "error", cerr, "inbox_id", inboxID)
			http.Error(w, `{"error":"internal server error"}`, http.StatusInternalServerError)
		case verdict.code == closeForbidden:
			http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
		default:
			http.Error(w, `{"error":"inbox not found"}`, http.StatusNotFound)
		}
		return
	}
	if !inbox.IsActive || time.Now().After(inbox.ExpiresAt) {
		http.Error(w, `{"error":"inbox expired"}`, http.StatusGone)
		return
	}

	upgrader := newSocketUpgrader(h.allowedOrigins)
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Error("ws upgrade failed", "error", err, "inbox_id", inboxID)
		return
	}

	client := &realtime.Client{
		InboxID: inboxID,
		UserID:  uc.UserID,
		Send:    make(chan []byte, 256),
	}
	if !h.hub.Register(client) {
		_ = conn.Close()
		return
	}

	slog.Info("ws client connected", "inbox_id", inboxID, "user_id", uc.UserID)
	h.guard.serve(r.Context(), liveSocket{
		conn:       conn,
		send:       client.Send,
		unregister: func() { h.hub.Unregister(client) },
		uc:         uc,
		subject: realtime.SocketSubject{
			UserID: uc.UserID, Family: uc.TokenFamily, APIKeyID: uc.APIKeyID,
			InboxID: inboxID, TeamID: inbox.TeamID, OrgID: inbox.OrgID,
		},
		permission: func(ctx context.Context, fresh *auth.UserContext) (*socketClose, error) {
			current, err := h.inboxGetter.AuthorizeInboxStream(ctx, inboxID, fresh.UserID)
			return inboxStreamVerdict(current, err, time.Now())
		},
		log: []any{"inbox_id", inboxID, "user_id", uc.UserID},
	})
	slog.Info("ws client disconnected", "inbox_id", inboxID, "user_id", uc.UserID)
}
