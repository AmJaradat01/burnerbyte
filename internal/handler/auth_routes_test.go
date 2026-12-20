package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/middleware"
)

// Every public endpoint that sets the refresh cookie rejects cross-origin
// browser POSTs (login CSRF), while non-browser clients without an Origin
// header still reach the handler.
func TestPublicAuthRoutes_RejectCrossOriginCookieIssuers(t *testing.T) {
	cfg := &config.Config{}
	cfg.CORS.AllowedOrigins = []string{"https://app.example.com"}
	rl := middleware.NewRateLimiter(config.RateLimitConfig{Enabled: false})
	t.Cleanup(rl.Stop)

	h := NewAuthHandler(nil, nil, cfg, nil)
	r := chi.NewRouter()
	h.PublicRoutes(r, rl)

	for _, path := range []string{"/auth/login", "/auth/register", "/auth/login/resolve", "/auth/sso/exchange", "/auth/refresh", "/auth/logout"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{"))
		req.Header.Set("Origin", "https://evil.example")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: cross-origin POST got %d, want 403", path, rec.Code)
		}

		// Same origin (and a malformed body) reaches the handler, which
		// rejects the body itself.
		req = httptest.NewRequest(http.MethodPost, path, strings.NewReader("{"))
		req.Header.Set("Origin", "https://app.example.com")
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code == http.StatusForbidden {
			t.Errorf("%s: allowed origin was rejected", path)
		}
	}
}
