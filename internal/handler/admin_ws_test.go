package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/realtime"
)

func adminWSServer(t *testing.T, uc *auth.UserContext) *httptest.Server {
	t.Helper()
	h := NewAdminWSHandler(realtime.NewAdminHub(), []string{"*"}, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if uc != nil {
			r = r.WithContext(context.WithValue(r.Context(), auth.UserContextKey, uc))
		}
		h.AdminStatsWS(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A non-admin's WebSocket is closed with 4403 so the client knows not to
// reconnect; a refused handshake would look like a network failure.
func TestAdminStatsWS_NonAdminGetsTerminalClose(t *testing.T) {
	srv := adminWSServer(t, &auth.UserContext{UserID: uuid.New(), IsSystemAdmin: false})
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_, _, err = conn.ReadMessage()
	var ce *websocket.CloseError
	if !errors.As(err, &ce) || ce.Code != closeForbidden {
		t.Fatalf("want close %d, got %v", closeForbidden, err)
	}
}

func TestAdminStatsWS_PlainHTTPNonAdminIs403(t *testing.T) {
	srv := adminWSServer(t, &auth.UserContext{UserID: uuid.New()})
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d, want 403", resp.StatusCode)
	}
}

func TestAdminStatsWS_SystemAdminConnects(t *testing.T) {
	srv := adminWSServer(t, &auth.UserContext{UserID: uuid.New(), IsSystemAdmin: true})
	conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status %d", resp.StatusCode)
	}
	conn.Close()
}
