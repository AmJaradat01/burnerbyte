package handler

import (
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
}

func NewAdminWSHandler(hub *realtime.AdminHub, origins []string) *AdminWSHandler {
	return &AdminWSHandler{hub: hub, origins: origins}
}

// closeForbidden is the WebSocket close code sent to a caller who may not
// use the stream (4000-4999 is the application range; 4403 mirrors HTTP 403).
const closeForbidden = 4403

func (h *AdminWSHandler) upgrader() websocket.Upgrader {
	return websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool {
			origin := r.Header.Get("Origin")
			if origin == "" {
				return true
			}
			for _, o := range h.origins {
				if o == "*" || o == origin {
					return true
				}
			}
			return false
		},
	}
}

// AdminStatsWS streams platform-wide statistics to system admins.
//
// A browser cannot read the status of a refused WebSocket handshake: an HTTP
// 403 reaches the page as a generic close (1006), indistinguishable from a
// network drop, and the dashboard reconnected every 5 seconds forever. A
// WebSocket request from a caller who is not a system admin is therefore
// upgraded and closed at once with code 4403, which the client treats as
// final. Plain HTTP requests still get a 403.
func (h *AdminWSHandler) AdminStatsWS(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	upgrader := h.upgrader()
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

	done := make(chan struct{})

	// Writer
	go func() {
		pingTicker := time.NewTicker(wsPingPeriod)
		defer pingTicker.Stop()
		defer conn.Close()
		for {
			select {
			case msg, ok := <-client.Send:
				if !ok {
					conn.WriteMessage(websocket.CloseMessage, nil)
					return
				}
				conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
				if err := conn.WriteMessage(websocket.TextMessage, msg); err != nil {
					return
				}
			case <-pingTicker.C:
				conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
				if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
					return
				}
			case <-done:
				return
			}
		}
	}()

	// Reader (handles pong/close)
	conn.SetReadLimit(512)
	conn.SetReadDeadline(time.Now().Add(wsPongWait))
	conn.SetPongHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(wsPongWait))
		return nil
	})
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			break
		}
	}
	close(done)
	h.hub.Unregister(client)
	slog.Info("admin stats ws disconnected", "user_id", uc.UserID)
}
