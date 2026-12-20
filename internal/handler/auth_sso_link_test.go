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
)

func newSSOLinkTestHandler(t *testing.T) (*AuthHandler, *auth.SSOStateStore) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	cfg := &config.Config{}
	cfg.Server.FrontendURL = "https://app.example.com"
	cfg.CORS.AllowedOrigins = []string{"https://app.example.com"}

	mgr := auth.NewSSOManager(cfg, nil)
	mgr.LoadProviders(context.Background(), []domain.SSOProvider{{
		Name: "github", ProviderType: "github", ClientID: "cid", ClientSecret: "secret",
		RedirectURL: "https://api.example.com/api/v1/auth/sso/github/callback", Enabled: true,
	}})
	store := auth.NewSSOStateStore(rdb, time.Minute)
	return NewAuthHandler(nil, mgr, cfg, store), store
}

func ssoLinkRouter(h *AuthHandler, uc *auth.UserContext) http.Handler {
	r := chi.NewRouter()
	r.Group(func(r chi.Router) {
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if uc != nil {
					req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, uc))
				}
				next.ServeHTTP(w, req)
			})
		})
		r.Post("/auth/sso/{provider}/link", h.SSOLinkStart)
		r.Get("/auth/sso/{provider}", h.SSORedirect)
	})
	return r
}

func TestSSOLinkStart_RecordsIntentForCaller(t *testing.T) {
	h, store := newSSOLinkTestHandler(t)
	userID := uuid.New()
	router := ssoLinkRouter(h, &auth.UserContext{UserID: userID, AuthMethod: auth.AuthMethodJWT})

	req := httptest.NewRequest(http.MethodPost, "/auth/sso/github/link", nil)
	req.Header.Set("Origin", "https://app.example.com")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}

	var body struct {
		RedirectURL string `json:"redirect_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(body.RedirectURL)
	if err != nil || u.Host != "github.com" {
		t.Fatalf("unexpected redirect_url %q", body.RedirectURL)
	}
	state := u.Query().Get("state")

	var stateCookie string
	for _, c := range rec.Result().Cookies() {
		if c.Name == "sso_state" {
			stateCookie = c.Value
			if !c.HttpOnly {
				t.Error("sso_state must be HttpOnly")
			}
		}
	}
	if stateCookie == "" || stateCookie != state {
		t.Fatalf("sso_state cookie %q does not match state %q", stateCookie, state)
	}

	data, err := store.Consume(context.Background(), state)
	if err != nil {
		t.Fatal(err)
	}
	if data.Intent != "link" || data.UserID != userID.String() || data.Origin != "https://app.example.com" {
		t.Errorf("unexpected state record %+v", data)
	}
}

func TestSSOLinkStart_RequiresAuthentication(t *testing.T) {
	h, _ := newSSOLinkTestHandler(t)
	rec := httptest.NewRecorder()
	ssoLinkRouter(h, nil).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/auth/sso/github/link", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", rec.Code)
	}
}

func TestSSOLinkStart_UnknownProvider(t *testing.T) {
	h, _ := newSSOLinkTestHandler(t)
	rec := httptest.NewRecorder()
	ssoLinkRouter(h, &auth.UserContext{UserID: uuid.New()}).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/auth/sso/nope/link", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d", rec.Code)
	}
}

func TestSSORedirect_LoginOnly(t *testing.T) {
	h, store := newSSOLinkTestHandler(t)
	router := ssoLinkRouter(h, nil)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/auth/sso/github?intent=link", nil))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "/link") {
		t.Fatalf("link via public redirect must be refused, got %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/auth/sso/github", nil))
	if rec.Code != http.StatusFound {
		t.Fatalf("login redirect: want 302, got %d", rec.Code)
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	data, err := store.Consume(context.Background(), loc.Query().Get("state"))
	if err != nil || data.Intent != "" || data.UserID != "" {
		t.Fatalf("login state must carry no link intent: %+v %v", data, err)
	}
}
