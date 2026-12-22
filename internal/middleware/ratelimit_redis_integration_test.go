package middleware

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/testutil/redistest"
)

// Real-Redis tests for the Lua fixed-window limiter (TEST_REDIS_URL).

func TestRedisLimiter_FixedWindowIntegration(t *testing.T) {
	rdb := redistest.Client(t)
	rl := NewRateLimiter(config.RateLimitConfig{Enabled: true})
	t.Cleanup(rl.Stop)
	rl.WithRedis(rdb)
	ctx := context.Background()
	key := redistest.Prefix() + "window"
	t.Cleanup(func() { rdb.Del(context.Background(), "rl:"+key) })

	for i := 1; i <= 3; i++ {
		allowed, remaining, reset := rl.allowRedis(ctx, key, 3, 2*time.Second)
		if !allowed || remaining != 3-i {
			t.Fatalf("request %d: allowed=%v remaining=%d", i, allowed, remaining)
		}
		if d := time.Until(time.Unix(reset, 0)); d > 3*time.Second {
			t.Fatalf("reset %v too far ahead", d)
		}
	}
	if allowed, remaining, _ := rl.allowRedis(ctx, key, 3, 2*time.Second); allowed || remaining != 0 {
		t.Fatalf("4th request: allowed=%v remaining=%d", allowed, remaining)
	}
	ttl, err := rdb.PTTL(ctx, "rl:"+key).Result()
	if err != nil || ttl <= 0 || ttl > 2*time.Second {
		t.Fatalf("counter expiry = %v (%v), want within the 2s window", ttl, err)
	}
	time.Sleep(ttl + 100*time.Millisecond)
	if allowed, _, _ := rl.allowRedis(ctx, key, 3, 2*time.Second); !allowed {
		t.Fatal("a new window must start after the old one expires")
	}
}

// A counter left without an expiry is repaired instead of refusing forever.
func TestRedisLimiter_RepairsStuckCounterIntegration(t *testing.T) {
	rdb := redistest.Client(t)
	rl := NewRateLimiter(config.RateLimitConfig{Enabled: true})
	t.Cleanup(rl.Stop)
	rl.WithRedis(rdb)
	ctx := context.Background()
	key := redistest.Prefix() + "stuck"
	t.Cleanup(func() { rdb.Del(context.Background(), "rl:"+key) })

	if err := rdb.Set(ctx, "rl:"+key, 1000, 0).Err(); err != nil {
		t.Fatal(err)
	}
	if allowed, _, _ := rl.allowRedis(ctx, key, 5, time.Minute); allowed {
		t.Fatal("over the limit must be refused")
	}
	if ttl := rdb.PTTL(ctx, "rl:"+key).Val(); ttl <= 0 {
		t.Fatalf("counter still has no expiry (%v)", ttl)
	}
}

// Concurrent requests are counted atomically: exactly limit get through.
func TestRedisLimiter_ConcurrentIntegration(t *testing.T) {
	rdb := redistest.Client(t)
	rl := NewRateLimiter(config.RateLimitConfig{Enabled: true})
	t.Cleanup(rl.Stop)
	rl.WithRedis(rdb)
	key := redistest.Prefix() + "concurrent"
	t.Cleanup(func() { rdb.Del(context.Background(), "rl:"+key) })

	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if allowed, _, _ := rl.allowRedis(context.Background(), key, 20, time.Minute); allowed {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 20 {
		t.Fatalf("%d requests allowed, want exactly 20", ok.Load())
	}
}

// API keys and sessions use separate Redis buckets.
func TestRedisLimiter_APIKeyBucketIntegration(t *testing.T) {
	rdb := redistest.Client(t)
	rl := NewRateLimiter(config.RateLimitConfig{Enabled: true, Authenticated: 2, APIKey: 1})
	t.Cleanup(rl.Stop)
	rl.WithRedis(rdb)
	creator, key := uuid.New(), uuid.New()
	t.Cleanup(func() {
		rdb.Del(context.Background(), "rl:apikey:"+key.String(), "rl:user:"+creator.String())
	})
	h := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))

	if c := hitAs(h, apiKeyUser(creator, key)).Code; c != http.StatusOK {
		t.Fatalf("key: %d", c)
	}
	if c := hitAs(h, apiKeyUser(creator, key)).Code; c != http.StatusTooManyRequests {
		t.Fatalf("key over budget: %d", c)
	}
	if c := hitAs(h, &auth.UserContext{UserID: creator, AuthMethod: auth.AuthMethodJWT}).Code; c != http.StatusOK {
		t.Fatalf("creator session throttled by its key: %d", c)
	}
}
