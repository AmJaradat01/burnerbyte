package handler

import (
	"log/slog"
	"net/http"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/realtime"
)

type NotifWSHandler struct {
	hub     *realtime.NotifHub
	origins []string
	guard   *LiveSocketGuard
}

// NewNotifWSHandler returns the notification stream handler. guard keeps
// each stream authorized while it is open; nil leaves streams checked at the
// upgrade only.
func NewNotifWSHandler(hub *realtime.NotifHub, origins []string, guard *LiveSocketGuard) *NotifWSHandler {
	return &NotifWSHandler{hub: hub, origins: origins, guard: guard}
}

// NotificationsWS streams the caller's notifications until the client goes
// away or the session it was opened with ends.
func (h *NotifWSHandler) NotificationsWS(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	if uc == nil {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	upgrader := newSocketUpgrader(h.origins)
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Error("notif ws upgrade failed", "error", err)
		return
	}

	client := &realtime.NotifClient{UserID: uc.UserID, Send: make(chan []byte, 64)}
	if !h.hub.Register(client) {
		_ = conn.Close()
		return
	}
	slog.Info("notif ws connected", "user_id", uc.UserID)
	h.guard.serve(r.Context(), liveSocket{
		conn:       conn,
		send:       client.Send,
		unregister: func() { h.hub.Unregister(client) },
		uc:         uc,
		subject:    realtime.SocketSubject{UserID: uc.UserID, Family: uc.TokenFamily, APIKeyID: uc.APIKeyID},
		log:        []any{"user_id", uc.UserID, "stream", "notifications"},
	})
	slog.Info("notif ws disconnected", "user_id", uc.UserID)
}
