package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/amjaradat01/burnerbyte/internal/config"
)

func hit(h http.Handler) int {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.RemoteAddr = "203.0.113.9:1234"
	h.ServeHTTP(rec, req)
	return rec.Code
}

// Each endpoint class has its own bucket: exhausting the login budget must
// not stop the same client refreshing its session, and vice versa.
func TestClassLimitersUseSeparateBuckets(t *testing.T) {
	rl := NewRateLimiter(config.RateLimitConfig{Enabled: true, Login: 2, Session: 3, SSO: 1, Token: 1, Register: 1})
	t.Cleanup(rl.Stop)
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})

	login := rl.LoginLimiter(ok)
	session := rl.SessionLimiter(ok)
	for i := 0; i < 2; i++ {
		if c := hit(login); c != http.StatusOK {
			t.Fatalf("login %d: %d", i, c)
		}
	}
	if c := hit(login); c != http.StatusTooManyRequests {
		t.Fatalf("login budget not enforced: %d", c)
	}
	for i := 0; i < 3; i++ {
		if c := hit(session); c != http.StatusOK {
			t.Fatalf("session request %d blocked by the login bucket: %d", i, c)
		}
	}
	if c := hit(session); c != http.StatusTooManyRequests {
		t.Fatalf("session budget not enforced: %d", c)
	}

	for name, mw := range map[string]func(http.Handler) http.Handler{
		"sso": rl.SSOLimiter, "token": rl.TokenLimiter, "register": rl.RegisterLimiter,
	} {
		h := mw(ok)
		if c := hit(h); c != http.StatusOK {
			t.Fatalf("%s first request: %d", name, c)
		}
		if c := hit(h); c != http.StatusTooManyRequests {
			t.Fatalf("%s budget not enforced: %d", name, c)
		}
	}
}

func TestClassLimitersDisabled(t *testing.T) {
	rl := NewRateLimiter(config.RateLimitConfig{Enabled: false, Login: 1})
	t.Cleanup(rl.Stop)
	h := rl.LoginLimiter(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	for i := 0; i < 5; i++ {
		if c := hit(h); c != http.StatusOK {
			t.Fatalf("disabled limiter rejected: %d", c)
		}
	}
}
