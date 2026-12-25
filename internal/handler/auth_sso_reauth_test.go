package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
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
		"":                          {"/profile/delete", true},
		"/profile/delete":           {"/profile/delete", true},
		"/settings?section=general": {"/settings?section=general", true},
		"/settings?section=storage": {"/settings?section=storage", true},
		"/settings?section=files":   {"/settings?section=files", true},
		// 1.30.0 paths, deprecated in 1.30.1 and removed in 1.31.0.
		"/settings":         {"", false},
		"/settings/storage": {"", false},
	}
	for in, tc := range cases {
		got, ok := reauthReturnPath(in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("reauthReturnPath(%q) = %q, %v; want %q, %v", in, got, ok, tc.want, tc.ok)
		}
	}
}

// Every accepted value resolves to a listed path, so nothing outside the
// list can reach a redirect.
func TestReauthReturnPath_OnlyListedPathsComeBack(t *testing.T) {
	accepted := append([]string{""}, reauthReturnPaths...)
	for _, in := range accepted {
		got, ok := reauthReturnPath(in)
		if !ok || !slices.Contains(reauthReturnPaths, got) {
			t.Errorf("reauthReturnPath(%q) = %q, %v; want one of %v", in, got, ok, reauthReturnPaths)
		}
	}
	for _, removed := range []string{"/settings", "/settings/storage"} {
		if slices.Contains(reauthReturnPaths, removed) {
			t.Errorf("%q was removed in 1.31.0 but is listed again", removed)
		}
	}
	for _, p := range reauthReturnPaths {
		if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "#\\ ") {
			t.Errorf("return path %q is not a plain path of the app", p)
		}
	}
}

// Anything but an exact listed value is refused: other pages, other
// sections and queries, variants in case, encoding, slashes or whitespace,
// and any URL that could leave the app.
func TestReauthReturnPath_RefusesEverythingElse(t *testing.T) {
	refused := []string{
		"/settings", "/settings/storage",
		"/", "/admin", "/settings/", "/settings/storage/", "/settings/storage?a=b", "/settings/files",
		"/settings?section=sso", "/settings?section=users", "/settings?section=system", "/settings?section=",
		"/settings?x=1", "/settings?section=files&x=1", "/settings?section=files&section=sso", "/settings?section=files#top",
		"/settings?section=FILES", "/Settings?section=files", "/settings?Section=files", "/settings?section%3Dfiles",
		"/settings%3Fsection=files", "/settings?section=files ", " /settings?section=files", "/settings?section=files\n",
		"/profile/delete/", "/profile/delete?x=1", "/profile/delete#x", "/PROFILE/delete", "/profile/delete/../../admin",
		"/profile/../admin", "/./profile/delete", "//evil.example.com", "///evil.example.com", "/\\evil.example.com",
		"\\evil.example.com", "https://evil.example", "http://app.example.com/settings", "javascript:alert(1)",
		"evil.example.com", "%2F%2Fevil.example.com", "/%2F/evil.example.com", "settings?section=files",
		"/settings?section=files\x00", "/settings\t?section=files",
	}
	for _, in := range refused {
		if got, ok := reauthReturnPath(in); ok || got != "" {
			t.Errorf("reauthReturnPath(%q) = %q, %v; want refused", in, got, ok)
		}
	}
}

// The OpenAPI document lists exactly the accepted values.
func TestReauthReturnPath_MatchesOpenAPI(t *testing.T) {
	data, err := docsFS.ReadFile("docs/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			RequestBody struct {
				Content map[string]struct {
					Schema struct {
						Properties map[string]struct {
							Enum    []string `json:"enum"`
							Default string   `json:"default"`
						} `json:"properties"`
					} `json:"schema"`
				} `json:"content"`
			} `json:"requestBody"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	prop := doc.Paths["/auth/sso/{provider}/reauth"]["post"].RequestBody.Content["application/json"].Schema.Properties["return_to"]
	want := slices.Sorted(slices.Values(reauthReturnPaths))
	got := slices.Sorted(slices.Values(prop.Enum))
	if !slices.Equal(got, want) {
		t.Errorf("openapi return_to enum = %v, want %v", got, want)
	}
	if prop.Default != reauthReturnPaths[0] {
		t.Errorf("openapi return_to default = %q, want %q", prop.Default, reauthReturnPaths[0])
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
	for _, body := range []string{
		`{"return_to":"https://evil.example.com"}`, `{"return_to":"//evil.example.com"}`, `{"return_to":"/admin"}`,
		`{"return_to":"/settings?section=sso"}`, `{"return_to":"/settings?section=files&next=//evil.example.com"}`,
		`{"return_to":"/settings"}`, `{"return_to":"/settings/storage"}`,
		`{"return_to":"/settings/storage/"}`, `{"return_to":"/settings?section=General"}`, `{"return_to":7}`, `{`,
	} {
		rec := httptest.NewRecorder()
		reauthRouter(h, uc).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/auth/sso/github/reauth", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400 (%s)", body, rec.Code, rec.Body.String())
		}
		if strings.Contains(body, "return_to\":\"") && !strings.Contains(rec.Body.String(), "/settings?section=files") {
			t.Fatalf("%s: the refusal should list the allowed pages, got %s", body, rec.Body.String())
		}
	}
}

// The callback sends the browser back to the recorded return_to, whatever
// the callback URL itself carries.
func TestFinishSSOReauth_UsesRecordedReturnTo(t *testing.T) {
	installCapture(t)
	h, _ := newSSOLinkTestHandler(t)
	for stored, want := range map[string]string{
		"/settings?section=general": "https://app.example.com/settings?section=general&reauth_error=",
		"/settings?section=storage": "https://app.example.com/settings?section=storage&reauth_error=",
		"/settings?section=files":   "https://app.example.com/settings?section=files&reauth_error=",
		"/profile/delete":           "https://app.example.com/profile/delete?reauth_error=",
		// Never recorded by this server (the 1.30.0 values among them, which
		// only a 1.30.0 server stored); the default, not the value.
		"/settings":               "https://app.example.com/profile/delete?reauth_error=",
		"/settings/storage":       "https://app.example.com/profile/delete?reauth_error=",
		"":                        "https://app.example.com/profile/delete?reauth_error=",
		"https://evil.test/":      "https://app.example.com/profile/delete?reauth_error=",
		"//evil.test/":            "https://app.example.com/profile/delete?reauth_error=",
		"/settings?section=sso":   "https://app.example.com/profile/delete?reauth_error=",
		"/settings/storage?x=//e": "https://app.example.com/profile/delete?reauth_error=",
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

// End to end against the database: starting a re-authentication from a
// settings section records that section, and a successful callback returns
// there; the removed 1.30.0 paths are refused with 400 and record nothing.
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
	for _, tc := range []struct{ requested, recorded string }{
		{"/settings?section=general", "/settings?section=general"},
		{"/settings?section=storage", "/settings?section=storage"},
		{"/settings?section=files", "/settings?section=files"},
	} {
		body, _ := json.Marshal(map[string]string{"return_to": tc.requested})
		req := httptest.NewRequest(http.MethodPost, "/auth/sso/github/reauth", strings.NewReader(string(body)))
		req.Header.Set("Origin", "https://app.example.com")
		rec := httptest.NewRecorder()
		reauthRouter(h, uc).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: start: status %d (%s)", tc.requested, rec.Code, rec.Body.String())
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
		if data.ReturnTo != tc.recorded || data.Intent != auth.SSOIntentReauth || data.SessionID != sessionID.String() {
			t.Fatalf("%s: unexpected state record %+v", tc.requested, data)
		}

		now := time.Now()
		rec = httptest.NewRecorder()
		h.finishSSOReauth(rec, httptest.NewRequest(http.MethodGet, "/auth/sso/github/callback", nil), "https://app.example.com", "github", data,
			&domain.SSOCallbackResult{Provider: "github", Subject: "sub-" + userID.String(), Email: email, AuthTime: &now})
		if loc := rec.Header().Get("Location"); rec.Code != http.StatusFound || loc != "https://app.example.com"+tc.recorded+"&reauth=ok" {
			t.Fatalf("%s: callback: got %d %q", tc.requested, rec.Code, loc)
		}
	}
	for _, removed := range []string{"/settings", "/settings/storage"} {
		body, _ := json.Marshal(map[string]string{"return_to": removed})
		req := httptest.NewRequest(http.MethodPost, "/auth/sso/github/reauth", strings.NewReader(string(body)))
		req.Header.Set("Origin", "https://app.example.com")
		rec := httptest.NewRecorder()
		reauthRouter(h, uc).ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || len(rec.Result().Cookies()) != 0 {
			t.Fatalf("%s: start: status %d, cookies %v, want 400 and none (%s)", removed, rec.Code, rec.Result().Cookies(), rec.Body.String())
		}
	}
	// The session now counts as recently authenticated.
	if err := svc.ConfirmIdentity(ctx, userID, sessionID, "", "203.0.113.5"); err != nil {
		t.Fatalf("after reauth: %v", err)
	}
}
