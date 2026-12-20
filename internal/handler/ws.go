package handler

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/realtime"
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

// InboxGetter is the minimal interface for verifying inbox access: it returns
// the inbox only when the user created it and is still a member of the team
// holding its domain assignment.
type InboxGetter interface {
	GetAccessibleByID(ctx context.Context, id, userID uuid.UUID) (*domain.Inbox, error)
}

type WSHandler struct {
	hub            *realtime.Hub
	inboxGetter    InboxGetter
	allowedOrigins []string
}

func NewWSHandler(hub *realtime.Hub, inboxGetter InboxGetter, allowedOrigins []string) *WSHandler {
	return &WSHandler{
		hub:            hub,
		inboxGetter:    inboxGetter,
		allowedOrigins: allowedOrigins,
	}
}

// checkOrigin compares the whole origin — scheme, host and port — not just
// the hostname. Matching on hostname alone let an allowlist entry of
// https://app.example.com also admit http://app.example.com and
// http://app.example.com:1337, and this is the socket that carries email
// content. The notification and admin sockets already compared in full;
// this one was the odd on out.
func (h *WSHandler) checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // Non-browser clients send no Origin.
	}
	for _, allowed := range h.allowedOrigins {
		if allowed == "*" || strings.EqualFold(allowed, origin) {
			return true
		}
	}
	return false
}

// InboxWS upgrades the connection to WebSocket and streams real-time email
// notifications for the given inbox. Only the inbox creator, while still a
// member of the inbox's team, can connect.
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
	// inaccessible inboxes look the same (404).
	inbox, err := h.inboxGetter.GetAccessibleByID(r.Context(), inboxID, uc.UserID)
	if err != nil {
		http.Error(w, `{"error":"inbox not found"}`, http.StatusNotFound)
		return
	}
	// An API key (sending its Authorization header on the upgrade) may only
	// stream inboxes on its own team's domains.
	if uc.IsAPIKey() {
		teams, ok := h.inboxGetter.(interface {
			TeamIDOf(ctx context.Context, inboxID uuid.UUID) (uuid.UUID, error)
		})
		if !ok {
			http.Error(w, `{"error":"forbidden: inbox is outside this API key's team"}`, http.StatusForbidden)
			return
		}
		if teamID, err := teams.TeamIDOf(r.Context(), inboxID); err != nil || teamID != uc.APIKeyTeamID {
			http.Error(w, `{"error":"forbidden: inbox is outside this API key's team"}`, http.StatusForbidden)
			return
		}
	}
	if !inbox.IsActive || time.Now().After(inbox.ExpiresAt) {
		http.Error(w, `{"error":"inbox expired"}`, http.StatusGone)
		return
	}

	upgrader := websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
		CheckOrigin:     h.checkOrigin,
	}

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
		conn.Close()
		return
	}

	slog.Info("ws client connected", "inbox_id", inboxID, "user_id", uc.UserID)

	// Both goroutines coordinate via this channel: when the reader exits
	// (client disconnect), it signals the writer to stop.
	done := make(chan struct{})

	// Writer goroutine: sends messages from the hub and periodic pings.
	go func() {
		ticker := time.NewTicker(wsPingPeriod)
		defer func() {
			ticker.Stop()
			conn.Close()
		}()
		for {
			select {
			case msg, ok := <-client.Send:
				conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
				if !ok {
					// Hub closed the channel (unregistered).
					conn.WriteMessage(websocket.CloseMessage, []byte{})
					return
				}
				if err := conn.WriteMessage(websocket.TextMessage, msg); err != nil {
					slog.Debug("ws write error", "error", err, "inbox_id", inboxID)
					return
				}
			case <-ticker.C:
				conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
				if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
					return
				}
			case <-done:
				return
			}
		}
	}()

	// Reader goroutine: reads to detect client disconnect and handle pongs.
	go func() {
		defer func() {
			close(done)
			h.hub.Unregister(client)
			slog.Info("ws client disconnected", "inbox_id", inboxID, "user_id", uc.UserID)
		}()
		conn.SetReadLimit(wsMaxMessageSize)
		conn.SetReadDeadline(time.Now().Add(wsPongWait))
		conn.SetPongHandler(func(appData string) error {
			conn.SetReadDeadline(time.Now().Add(wsPongWait))
			return nil
		})
		for {
			_, _, err := conn.ReadMessage()
			if err != nil {
				if websocket.IsUnexpectedCloseError(err,
					websocket.CloseGoingAway,
					websocket.CloseNormalClosure,
					websocket.CloseNoStatusReceived,
				) {
					slog.Debug("ws unexpected close", "error", err, "inbox_id", inboxID)
				}
				return
			}
		}
	}()
}
