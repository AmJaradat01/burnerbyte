package middleware

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/clientip"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/redis/go-redis/v9"
)

type visitor struct {
	count   int
	resetAt time.Time
}

// RateLimiter implements a fixed-window rate limiter keyed by IP or user ID.
// It supports separate limits for authenticated, unauthenticated, login,
// and forgot-password requests. Expired entries are cleaned up periodically.
type RateLimiter struct {
	mu       sync.Mutex
	visitors map[string]*visitor
	cfg      config.RateLimitConfig
	cancel   context.CancelFunc
	clientIP *clientip.Resolver
	rdb      *redis.Client
}

// NewRateLimiter creates a rate limiter and starts a background cleanup goroutine.
// Call Stop() to release the goroutine.
func NewRateLimiter(cfg config.RateLimitConfig) *RateLimiter {
	ctx, cancel := context.WithCancel(context.Background())

	rl := &RateLimiter{
		visitors: make(map[string]*visitor),
		cfg:      cfg,
		cancel:   cancel,
		clientIP: clientip.New(cfg.TrustedProxies),
	}
	go rl.cleanup(ctx)
	return rl
}

// Stop cancels the background cleanup goroutine.
func (rl *RateLimiter) Stop() {
	rl.cancel()
}

func (rl *RateLimiter) cleanup(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			rl.mu.Lock()
			now := time.Now()
			for k, v := range rl.visitors {
				if now.After(v.resetAt) {
					delete(rl.visitors, k)
				}
			}
			rl.mu.Unlock()
		}
	}
}

// allow checks whether the given key is within its rate limit for the given
// window. Returns (allowed, remaining, resetUnix).
func (rl *RateLimiter) allow(key string, limit int, window time.Duration) (bool, int, int64) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	v, ok := rl.visitors[key]
	if !ok || now.After(v.resetAt) {
		rl.visitors[key] = &visitor{count: 1, resetAt: now.Add(window)}
		return true, limit - 1, now.Add(window).Unix()
	}
	v.count++
	remaining := limit - v.count
	if remaining < 0 {
		remaining = 0
	}
	return v.count <= limit, remaining, v.resetAt.Unix()
}

// WithRedis enables Redis-based distributed rate limiting.
func (rl *RateLimiter) WithRedis(rdb *redis.Client) {
	rl.rdb = rdb
}

// fixedWindowScript counts one request in a fixed window atomically: it
// increments the counter, starts the window on the first request (and
// repairs a counter that somehow has no expiry), and returns the count with
// the window's remaining milliseconds. Doing this in one script closes the
// gap the separate INCR / EXPIRE / TTL calls left: a failure between INCR
// and EXPIRE produced a counter that never expired, refusing that client
// for good once it passed the limit.
var fixedWindowScript = redis.NewScript(`
local n = redis.call('INCR', KEYS[1])
local ttl = redis.call('PTTL', KEYS[1])
if n == 1 or ttl < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
  ttl = tonumber(ARGV[1])
end
return {n, ttl}
`)

func (rl *RateLimiter) allowRedis(ctx context.Context, key string, limit int, window time.Duration) (bool, int, int64) {
	redisKey := "rl:" + key
	res, err := fixedWindowScript.Run(ctx, rl.rdb, []string{redisKey}, window.Milliseconds()).Int64Slice()
	if err != nil || len(res) != 2 {
		return rl.allow(key, limit, window)
	}
	count, ttlMs := res[0], res[1]
	resetUnix := time.Now().Add(time.Duration(ttlMs) * time.Millisecond).Unix()
	remaining := limit - int(count)
	if remaining < 0 {
		remaining = 0
	}
	return int(count) <= limit, remaining, resetUnix
}

func writeRateLimitHeaders(w http.ResponseWriter, limit, remaining int, resetUnix int64) {
	w.Header().Set("X-RateLimit-Limit", strconv.Itoa(limit))
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
	w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(resetUnix, 10))
}

func rejectRateLimit(w http.ResponseWriter, limit int, resetUnix int64) {
	writeRateLimitHeaders(w, limit, 0, resetUnix)
	retryAfter := resetUnix - time.Now().Unix()
	if retryAfter < 1 {
		retryAfter = 1
	}
	w.Header().Set("Retry-After", strconv.FormatInt(retryAfter, 10))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusTooManyRequests)
	fmt.Fprintf(w, `{"error":"rate limit exceeded","retry_after":%d}`, retryAfter)
}

// Middleware returns a general rate limiter.
//
// Requests made with an API key are keyed by the key (rate_limit.api_key per
// key), so a CI job polling with one key neither throttles its creator's
// browser session nor the creator's other keys. Other authenticated requests
// are keyed by user ID (rate_limit.authenticated), unauthenticated ones by IP
// (rate_limit.unauthenticated).
func (rl *RateLimiter) Middleware(next http.Handler) http.Handler {
	if !rl.cfg.Enabled {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var key string
		var limit int
		uc := auth.GetUser(r.Context())
		if uc != nil && uc.IsAPIKey() && uc.APIKeyID != uuid.Nil {
			key = "apikey:" + uc.APIKeyID.String()
			limit = rl.cfg.APIKey
			if limit <= 0 {
				limit = rl.cfg.Authenticated
			}
			if limit <= 0 {
				limit = 100
			}
		} else if uc != nil {
			key = "user:" + uc.UserID.String()
			limit = rl.cfg.Authenticated
			if limit <= 0 {
				limit = 100
			}
		} else {
			key = "ip:" + rl.RealIP(r)
			limit = rl.cfg.Unauthenticated
			if limit <= 0 {
				limit = 20
			}
		}
		var allowed bool
		var remaining int
		var resetUnix int64
		if rl.rdb != nil {
			allowed, remaining, resetUnix = rl.allowRedis(r.Context(), key, limit, time.Minute)
		} else {
			allowed, remaining, resetUnix = rl.allow(key, limit, time.Minute)
		}
		writeRateLimitHeaders(w, limit, remaining, resetUnix)
		if !allowed {
			rejectRateLimit(w, limit, resetUnix)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// classLimiter returns per-IP middleware with its own bucket (keyed by
// class), so traffic of one endpoint class never consumes another's budget.
func (rl *RateLimiter) classLimiter(class string, limit, fallback int, window time.Duration) func(http.Handler) http.Handler {
	if limit <= 0 {
		limit = fallback
	}
	return func(next http.Handler) http.Handler {
		if !rl.cfg.Enabled {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := class + ":" + rl.RealIP(r)
			var allowed bool
			var remaining int
			var resetUnix int64
			if rl.rdb != nil {
				allowed, remaining, resetUnix = rl.allowRedis(r.Context(), key, limit, window)
			} else {
				allowed, remaining, resetUnix = rl.allow(key, limit, window)
			}
			writeRateLimitHeaders(w, limit, remaining, resetUnix)
			if !allowed {
				rejectRateLimit(w, limit, resetUnix)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// PublicLimiter limits the unauthenticated read endpoints — role
// definitions, invite preview, setup/SSO/demo status and the API docs — per
// IP per minute, in a bucket of their own. Several of them read the
// database, so without a limit they were a free load vector.
func (rl *RateLimiter) PublicLimiter(next http.Handler) http.Handler {
	return rl.classLimiter("public", rl.cfg.Public, 120, time.Minute)(next)
}

// LoginLimiter limits password sign-in attempts and the session-conflict
// resolution that follows them (per IP, per minute).
func (rl *RateLimiter) LoginLimiter(next http.Handler) http.Handler {
	return rl.classLimiter("login", rl.cfg.Login, 5, time.Minute)(next)
}

// RegisterLimiter limits account registration (per IP, per hour).
func (rl *RateLimiter) RegisterLimiter(next http.Handler) http.Handler {
	return rl.classLimiter("register", rl.cfg.Register, 10, time.Hour)(next)
}

// SessionLimiter limits token refresh and logout (per IP, per minute). These
// run on every page load and tab, so they get a generous budget of their own
// instead of sharing — and exhausting — the login bucket.
func (rl *RateLimiter) SessionLimiter(next http.Handler) http.Handler {
	return rl.classLimiter("session", rl.cfg.Session, 60, time.Minute)(next)
}

// SSOLimiter limits the SSO redirect, callback, code exchange and link start
// (per IP, per minute).
func (rl *RateLimiter) SSOLimiter(next http.Handler) http.Handler {
	return rl.classLimiter("sso", rl.cfg.SSO, 30, time.Minute)(next)
}

// TokenLimiter limits endpoints that redeem emailed tokens — email
// verification and password reset — against guessing (per IP, per minute).
func (rl *RateLimiter) TokenLimiter(next http.Handler) http.Handler {
	return rl.classLimiter("token", rl.cfg.Token, 10, time.Minute)(next)
}

// VerificationResendLimiter limits "resend verification email" requests (per
// IP, per hour). Every request can cause an email to be sent, so the budget is
// hourly like forgot-password, in its own bucket.
func (rl *RateLimiter) VerificationResendLimiter(next http.Handler) http.Handler {
	return rl.classLimiter("verify_resend", rl.cfg.VerificationResend, 5, time.Hour)(next)
}

// StorageTestLimiter limits storage connection tests and move starts (per IP, per minute).
// Each one writes, reads, lists and deletes an object on a remote store, so
// they get a small budget of their own.
func (rl *RateLimiter) StorageTestLimiter(next http.Handler) http.Handler {
	return rl.classLimiter("storage_test", rl.cfg.StorageTest, 10, time.Minute)(next)
}

// DemoLimiter returns middleware for the public "try it" demo (per-IP,
// per-minute). More generous than LoginLimiter because the landing page polls a
// demo inbox for incoming mail; still bounded so it can't be abused for load.
func (rl *RateLimiter) DemoLimiter(next http.Handler) http.Handler {
	if !rl.cfg.Enabled {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := "demo:" + rl.RealIP(r)
		limit := 60
		var allowed bool
		var remaining int
		var resetUnix int64
		if rl.rdb != nil {
			allowed, remaining, resetUnix = rl.allowRedis(r.Context(), key, limit, time.Minute)
		} else {
			allowed, remaining, resetUnix = rl.allow(key, limit, time.Minute)
		}
		writeRateLimitHeaders(w, limit, remaining, resetUnix)
		if !allowed {
			rejectRateLimit(w, limit, resetUnix)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ForgotPasswordLimiter returns middleware for forgot-password (per-IP, per-hour).
func (rl *RateLimiter) ForgotPasswordLimiter(next http.Handler) http.Handler {
	if !rl.cfg.Enabled {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := "forgot:" + rl.RealIP(r)
		limit := rl.cfg.ForgotPassword
		if limit <= 0 {
			limit = 3
		}
		var allowed bool
		var remaining int
		var resetUnix int64
		if rl.rdb != nil {
			allowed, remaining, resetUnix = rl.allowRedis(r.Context(), key, limit, time.Hour)
		} else {
			allowed, remaining, resetUnix = rl.allow(key, limit, time.Hour)
		}
		writeRateLimitHeaders(w, limit, remaining, resetUnix)
		if !allowed {
			rejectRateLimit(w, limit, resetUnix)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RealIP extracts the client IP from RemoteAddr (no header trust).
func RealIP(r *http.Request) string {
	return extractIP(r.RemoteAddr)
}

// RealIP reports the client IP for rate-limit keying. It reads the value the
// clientip middleware already resolved, so the limiter, the audit trail and
// the API-key allowlist can never disagree about who the caller is.
func (rl *RateLimiter) RealIP(r *http.Request) string {
	if ip, ok := clientip.FromContext(r.Context()); ok {
		return ip
	}
	// No resolver middleware in the chain (unit tests, embedded use): resolve
	// with our own copy rather than silently ignoring trusted_proxies.
	return rl.clientIP.Resolve(r)
}

func extractIP(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return host
}
