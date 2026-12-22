// Package redistest connects integration tests to a real Redis server.
//
// Unit tests use miniredis, which does not run every command the way Redis
// does (Lua scripting, SET NX with expiry, pub/sub delivery across
// connections). Tests that exercise those paths call Client, which skips the
// test unless TEST_REDIS_URL names a server, e.g.
// TEST_REDIS_URL=redis://localhost:6379/0. CI sets it for the job that runs
// a Redis service.
package redistest

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Client returns a client for TEST_REDIS_URL, or skips the test when it is
// unset. The server is shared: tests must use keys of their own (see Prefix)
// and must not flush it.
func Client(t testing.TB) *redis.Client {
	t.Helper()
	url := os.Getenv("TEST_REDIS_URL")
	if url == "" {
		t.Skip("TEST_REDIS_URL not set; skipping real-Redis integration test")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatalf("TEST_REDIS_URL: %v", err)
	}
	rdb := redis.NewClient(opts)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		_ = rdb.Close()
		t.Fatalf("TEST_REDIS_URL is set but Redis is not reachable: %v", err)
	}
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb
}

// Prefix returns a string unique to this test run, for building key names
// that cannot collide with other tests sharing the server.
func Prefix() string {
	return "bbtest:" + uuid.NewString()[:12] + ":"
}
