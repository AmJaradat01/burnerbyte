package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

// GET /auth/sessions marks the session the request came from, not the most
// recently used one; revoking it clears this browser's refresh cookie.
func TestSessions_CurrentFlagIntegration(t *testing.T) {
	pool := handlerTestPool(t)
	installCapture(t)
	ctx := context.Background()

	cfg := &config.Config{JWT: config.JWTConfig{Secret: "test-secret-key-at-least-32-bytes-long!!", AccessTTL: 15 * time.Minute, RefreshTTL: time.Hour}}
	svc := service.NewAuthService(pool, postgres.NewUserRepo(pool), postgres.NewSessionRepo(pool),
		nil, nil, nil, nil, nil, nil, nil, auth.NewTokenManager(cfg.JWT), nil, nil, cfg, nil, nil, nil)
	h := NewAuthHandler(svc, nil, cfg, nil)

	userID := uuid.New()
	email := "sess-" + userID.String()[:8] + "@example.com"
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,'S',TRUE)`, userID, email); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID) })
	seed := func(lastUsedAgo time.Duration) (id, family uuid.UUID) {
		t.Helper()
		id, family = uuid.New(), uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO sessions (id, user_id, refresh_token_hash, token_family, expires_at, last_used_at)
			VALUES ($1,$2,$3,$4,NOW() + interval '1 day', NOW() - $5::interval)`,
			id, userID, uuid.NewString(), family, lastUsedAgo.String()); err != nil {
			t.Fatal(err)
		}
		return id, family
	}
	mine, myFamily := seed(time.Hour) // this browser, idle for a while
	other, _ := seed(time.Second)     // another device, just used

	uc := &auth.UserContext{UserID: userID, Email: email, AuthMethod: auth.AuthMethodJWT, SessionID: mine, TokenFamily: myFamily}
	withUser := func(req *http.Request) *http.Request {
		return req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, uc))
	}

	rec := httptest.NewRecorder()
	h.ListSessions(rec, withUser(httptest.NewRequest(http.MethodGet, "/auth/sessions", nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	var list []struct {
		ID      uuid.UUID `json:"id"`
		Current bool      `json:"current"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("got %d sessions, want 2", len(list))
	}
	for _, s := range list {
		if s.Current != (s.ID == mine) {
			t.Fatalf("session %s current = %v (mine %s, other %s)", s.ID, s.Current, mine, other)
		}
	}

	revoke := func(id uuid.UUID) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, "/auth/sessions/"+id.String(), nil)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("sessionId", id.String())
		req = withUser(req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx)))
		rec := httptest.NewRecorder()
		h.RevokeSession(rec, req)
		return rec
	}
	clearsCookie := func(rec *httptest.ResponseRecorder) bool {
		for _, c := range rec.Result().Cookies() {
			if c.Name == refreshCookieName && c.MaxAge < 0 {
				return true
			}
		}
		return false
	}

	if rec := revoke(other); rec.Code != http.StatusNoContent || clearsCookie(rec) {
		t.Fatalf("revoking another device: %d, clears cookie %v", rec.Code, clearsCookie(rec))
	}
	if rec := revoke(mine); rec.Code != http.StatusNoContent || !clearsCookie(rec) {
		t.Fatalf("revoking this session must clear the refresh cookie: %d, clears %v", rec.Code, clearsCookie(rec))
	}
}
