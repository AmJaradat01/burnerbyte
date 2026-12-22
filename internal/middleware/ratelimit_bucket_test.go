package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
)

func hitAs(h http.Handler, uc *auth.UserContext) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "203.0.113.9:1234"
	if uc != nil {
		req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, uc))
	}
	h.ServeHTTP(rec, req)
	return rec
}

func sessionUser(id uuid.UUID) *auth.UserContext {
	return &auth.UserContext{UserID: id, AuthMethod: auth.AuthMethodJWT}
}

func apiKeyUser(creator, key uuid.UUID) *auth.UserContext {
	return &auth.UserContext{UserID: creator, AuthMethod: auth.AuthMethodAPIKey, APIKeyID: key, APIKeyScopes: []string{}}
}

// Each API key has its own bucket: a key that exhausts its budget throttles
// neither its creator's session nor the creator's other keys.
func TestMiddleware_APIKeysHaveTheirOwnBuckets(t *testing.T) {
	for name, withRedis := range map[string]bool{"memory": false, "redis": true} {
		t.Run(name, func(t *testing.T) {
			rl := NewRateLimiter(config.RateLimitConfig{Enabled: true, Authenticated: 3, APIKey: 2})
			t.Cleanup(rl.Stop)
			if withRedis {
				mr := miniredis.RunT(t)
				rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
				t.Cleanup(func() { _ = rdb.Close() })
				rl.WithRedis(rdb)
			}
			h := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))

			creator, keyA, keyB := uuid.New(), uuid.New(), uuid.New()
			for i := 0; i < 2; i++ {
				if rec := hitAs(h, apiKeyUser(creator, keyA)); rec.Code != http.StatusOK {
					t.Fatalf("key A request %d: %d", i, rec.Code)
				}
			}
			rec := hitAs(h, apiKeyUser(creator, keyA))
			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("key A over its budget: %d, want 429", rec.Code)
			}
			if got := rec.Header().Get("X-RateLimit-Limit"); got != "2" {
				t.Fatalf("key limit header = %q, want rate_limit.api_key (2)", got)
			}

			// The creator's session is untouched and keeps its own limit.
			for i := 0; i < 3; i++ {
				if rec := hitAs(h, sessionUser(creator)); rec.Code != http.StatusOK {
					t.Fatalf("creator session request %d throttled by the key: %d", i, rec.Code)
				}
			}
			if rec := hitAs(h, sessionUser(creator)); rec.Code != http.StatusTooManyRequests {
				t.Fatalf("session over its budget: %d, want 429", rec.Code)
			}

			// Another key of the same creator still works, even with the
			// creator's session bucket exhausted.
			if rec := hitAs(h, apiKeyUser(creator, keyB)); rec.Code != http.StatusOK {
				t.Fatalf("second key throttled by the first key or the session: %d", rec.Code)
			}
		})
	}
}

// Without rate_limit.api_key, a key falls back to the per-user budget size
// (still in its own bucket).
func TestMiddleware_APIKeyLimitFallsBackToAuthenticated(t *testing.T) {
	rl := NewRateLimiter(config.RateLimitConfig{Enabled: true, Authenticated: 4})
	t.Cleanup(rl.Stop)
	h := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	rec := hitAs(h, apiKeyUser(uuid.New(), uuid.New()))
	if got := rec.Header().Get("X-RateLimit-Limit"); got != "4" {
		t.Fatalf("limit = %q, want 4", got)
	}
}

func TestPublicLimiter(t *testing.T) {
	rl := NewRateLimiter(config.RateLimitConfig{Enabled: true, Public: 2, Login: 1})
	t.Cleanup(rl.Stop)
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	public := rl.PublicLimiter(ok)
	for i := 0; i < 2; i++ {
		if c := hit(public); c != http.StatusOK {
			t.Fatalf("public request %d: %d", i, c)
		}
	}
	rec := hitAs(public, nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("public budget not enforced: %d", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	ra, _ := body["retry_after"].(float64)
	if ra < 1 || rec.Header().Get("Retry-After") != strconv.Itoa(int(ra)) {
		t.Fatalf("retry_after = %v, Retry-After = %q", body["retry_after"], rec.Header().Get("Retry-After"))
	}
	// Its own bucket: the login budget is untouched.
	if c := hit(rl.LoginLimiter(ok)); c != http.StatusOK {
		t.Fatalf("login throttled by public traffic: %d", c)
	}

	// Default when unset.
	rl2 := NewRateLimiter(config.RateLimitConfig{Enabled: true})
	t.Cleanup(rl2.Stop)
	if got := hitAs(rl2.PublicLimiter(ok), nil).Header().Get("X-RateLimit-Limit"); got != "120" {
		t.Fatalf("default public limit = %q, want 120", got)
	}
}

// The Redis counter always carries an expiry, even one left without it (by a
// crash between the old INCR and EXPIRE calls), so a client is never refused
// for good.
func TestAllowRedis_RepairsCounterWithoutExpiry(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	rl := NewRateLimiter(config.RateLimitConfig{Enabled: true})
	t.Cleanup(rl.Stop)
	rl.WithRedis(rdb)

	if err := mr.Set("rl:stuck", "1000"); err != nil {
		t.Fatal(err)
	}
	if allowed, _, _ := rl.allowRedis(context.Background(), "stuck", 5, 60_000_000_000); allowed {
		t.Fatal("over the limit must be refused")
	}
	if ttl := mr.TTL("rl:stuck"); ttl <= 0 {
		t.Fatalf("counter left without expiry (ttl %v)", ttl)
	}
	mr.FastForward(61_000_000_000)
	if allowed, _, _ := rl.allowRedis(context.Background(), "stuck", 5, 60_000_000_000); !allowed {
		t.Fatal("a new window must start once the repaired expiry passes")
	}
}
