package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

func TestReauthReturnPath(t *testing.T) {
	cases := map[string]struct {
		want string
		ok   bool
	}{
		"":                        {"/profile/delete", true},
		"/profile/delete":         {"/profile/delete", true},
		"/settings":               {"/settings", true},
		"/settings/":              {"", false},
		"/settings/storage":       {"/settings/storage", true},
		"/settings/storage/":      {"", false},
		"/settings/storage?a=b":   {"", false},
		"/settings?x=1":           {"", false},
		"/settings?section=files": {"/settings?section=files", true},
		"/settings?section=sso":   {"", false},
		"//evil.example.com":      {"", false},
		"https://evil.example":    {"", false},
		"/profile/delete/../../":  {"", false},
		"/admin":                  {"", false},
	}
	for in, tc := range cases {
		got, ok := reauthReturnPath(in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("reauthReturnPath(%q) = %q, %v; want %q, %v", in, got, ok, tc.want, tc.ok)
		}
	}
}

func reauthRouter(h *AuthHandler, uc *auth.UserContext) http.Handler {
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, uc)))
		})
	})
	r.Post("/auth/sso/{provider}/reauth", h.SSOReauthStart)
	return r
}

// A return_to outside the allowlist is refused before anything is recorded.
func TestSSOReauthStart_RejectsUnlistedReturnTo(t *testing.T) {
	h, _ := newSSOLinkTestHandler(t)
	uc := &auth.UserContext{UserID: uuid.New(), AuthMethod: auth.AuthMethodJWT, SessionID: uuid.New()}
	for _, body := range []string{`{"return_to":"https://evil.example.com"}`, `{"return_to":"//evil.example.com"}`, `{"return_to":"/admin"}`, `{`} {
		rec := httptest.NewRecorder()
		reauthRouter(h, uc).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/auth/sso/github/reauth", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400 (%s)", body, rec.Code, rec.Body.String())
		}
	}
}

// The callback sends the browser back to the recorded return_to, whatever
// the callback URL itself carries.
func TestFinishSSOReauth_UsesRecordedReturnTo(t *testing.T) {
	installCapture(t)
	h, _ := newSSOLinkTestHandler(t)
	for stored, want := range map[string]string{
		"/settings":               "https://app.example.com/settings?reauth_error=",
		"/settings?section=files": "https://app.example.com/settings?section=files&reauth_error=",
		"":                        "https://app.example.com/profile/delete?reauth_error=",
		"https://evil.test/":      "https://app.example.com/profile/delete?reauth_error=",
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/auth/sso/github/callback?return_to=/admin", nil)
		// Unparseable ids fail before the service is consulted.
		h.finishSSOReauth(rec, req, "https://app.example.com", "github",
			&auth.SSOStateData{Intent: auth.SSOIntentReauth, UserID: "x", SessionID: "y", ReturnTo: stored},
			&domain.SSOCallbackResult{Provider: "github"})
		if rec.Code != http.StatusFound || !strings.HasPrefix(rec.Header().Get("Location"), want) {
			t.Fatalf("stored %q: got %d %q, want prefix %q", stored, rec.Code, rec.Header().Get("Location"), want)
		}
	}
}

// End to end against the database: starting a re-authentication from the
// settings page records /settings, and a successful callback returns there.
func TestSSOReauth_ReturnsToSettingsIntegration(t *testing.T) {
	pool := handlerTestPool(t)
	installCapture(t)
	ctx := context.Background()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	cfg := &config.Config{JWT: config.JWTConfig{Secret: "test-secret-key-at-least-32-bytes-long!!", AccessTTL: 15 * time.Minute, RefreshTTL: time.Hour}}
	cfg.Server.FrontendURL = "https://app.example.com"
	cfg.CORS.AllowedOrigins = []string{"https://app.example.com"}
	svc := service.NewAuthService(pool, postgres.NewUserRepo(pool), postgres.NewSessionRepo(pool),
		nil, nil, nil, postgres.NewSSOIdentityRepo(pool), nil, nil, nil,
		auth.NewTokenManager(cfg.JWT), nil, nil, cfg, nil, nil, nil)
	mgr := auth.NewSSOManager(cfg, nil)
	mgr.LoadProviders(ctx, []domain.SSOProvider{{
		Name: "github", ProviderType: "github", ClientID: "cid", ClientSecret: "secret",
		RedirectURL: "https://api.example.com/api/v1/auth/sso/github/callback", Enabled: true,
	}})
	store := auth.NewSSOStateStore(rdb, time.Minute)
	h := NewAuthHandler(svc, mgr, cfg, store)

	userID, sessionID := uuid.New(), uuid.New()
	email := "reauth-" + userID.String()[:8] + "@example.com"
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}
	exec(`INSERT INTO users (id, email, display_name, email_verified, sso_provider) VALUES ($1,$2,'R',TRUE,'github')`, userID, email)
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID) })
	exec(`INSERT INTO user_sso_identities (id, user_id, provider, subject, email, display_name) VALUES ($1,$2,'github',$3,$4,'')`,
		uuid.New(), userID, "sub-"+userID.String(), email)
	exec(`INSERT INTO sessions (id, user_id, refresh_token_hash, token_family, expires_at, sso_provider_name, authenticated_at)
		VALUES ($1,$2,$3,$4,NOW() + interval '1 day','github',NOW() - interval '1 hour')`, sessionID, userID, uuid.NewString(), uuid.New())

	uc := &auth.UserContext{UserID: userID, Email: email, AuthMethod: auth.AuthMethodJWT, SessionID: sessionID}
	req := httptest.NewRequest(http.MethodPost, "/auth/sso/github/reauth", strings.NewReader(`{"return_to":"/settings"}`))
	req.Header.Set("Origin", "https://app.example.com")
	rec := httptest.NewRecorder()
	reauthRouter(h, uc).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("start: status %d (%s)", rec.Code, rec.Body.String())
	}
	var started struct {
		RedirectURL string `json:"redirect_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(started.RedirectURL)
	data, err := store.Consume(ctx, u.Query().Get("state"))
	if err != nil {
		t.Fatal(err)
	}
	if data.ReturnTo != "/settings" || data.Intent != auth.SSOIntentReauth || data.SessionID != sessionID.String() {
		t.Fatalf("unexpected state record %+v", data)
	}

	now := time.Now()
	rec = httptest.NewRecorder()
	h.finishSSOReauth(rec, httptest.NewRequest(http.MethodGet, "/auth/sso/github/callback", nil), "https://app.example.com", "github", data,
		&domain.SSOCallbackResult{Provider: "github", Subject: "sub-" + userID.String(), Email: email, AuthTime: &now})
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusFound || loc != "https://app.example.com/settings?reauth=ok" {
		t.Fatalf("callback: got %d %q", rec.Code, loc)
	}
	// The session now counts as recently authenticated.
	if err := svc.ConfirmIdentity(ctx, userID, sessionID, "", "203.0.113.5"); err != nil {
		t.Fatalf("after reauth: %v", err)
	}
}
