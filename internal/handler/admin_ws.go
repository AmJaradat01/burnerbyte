package handler

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/gorilla/websocket"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/realtime"
)

type AdminWSHandler struct {
	hub     *realtime.AdminHub
	origins []string
	guard   *LiveSocketGuard
}

// NewAdminWSHandler returns the platform stats stream handler. guard keeps
// each stream authorized while it is open; nil leaves streams checked at the
// upgrade only.
func NewAdminWSHandler(hub *realtime.AdminHub, origins []string, guard *LiveSocketGuard) *AdminWSHandler {
	return &AdminWSHandler{hub: hub, origins: origins, guard: guard}
}

// AdminStatsWS streams platform-wide statistics to system admins.
//
// A browser cannot read the status of a refused WebSocket handshake: an HTTP
// 403 reaches the page as a generic close (1006), indistinguishable from a
// network drop, and the dashboard reconnected every 5 seconds forever. A
// WebSocket request from a caller who is not a system admin is therefore
// upgraded and closed at once with code 4403, which the client treats as
// final. Plain HTTP requests still get a 403. An admin who loses the flag
// while connected is closed with 4403 too.
func (h *AdminWSHandler) AdminStatsWS(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	upgrader := newSocketUpgrader(h.origins)
	if uc == nil || !uc.IsSystemAdmin {
		if !websocket.IsWebSocketUpgrade(r) {
			writeError(w, http.StatusForbidden, "admin access required")
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return // Upgrade has already answered (bad origin or handshake).
		}
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(closeForbidden, "admin access required"),
			time.Now().Add(wsWriteWait))
		_ = conn.Close()
		return
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Error("admin ws upgrade failed", "error", err)
		return
	}

	client := &realtime.AdminClient{Send: make(chan []byte, 16)}
	h.hub.Register(client)
	slog.Info("admin stats ws connected", "user_id", uc.UserID)
	h.guard.serve(r.Context(), liveSocket{
		conn:       conn,
		send:       client.Send,
		unregister: func() { h.hub.Unregister(client) },
		uc:         uc,
		subject:    realtime.SocketSubject{UserID: uc.UserID, Family: uc.TokenFamily, APIKeyID: uc.APIKeyID},
		permission: func(_ context.Context, fresh *auth.UserContext) (*socketClose, error) {
			if !fresh.IsSystemAdmin {
				return &socketClose{closeForbidden, "admin access required"}, nil
			}
			return nil, nil
		},
		log: []any{"user_id", uc.UserID, "stream", "admin-stats"},
	})
	slog.Info("admin stats ws disconnected", "user_id", uc.UserID)
}
