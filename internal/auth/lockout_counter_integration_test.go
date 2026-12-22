package auth

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/testutil/redistest"
)

// Real-Redis tests for the failure counter behind the lockout
// (TEST_REDIS_URL). The counter is incremented and given its expiry in one
// Lua script, so it can never be left without a TTL.

func TestIncrWindow_StartsWindowOnFirstFailureIntegration(t *testing.T) {
	rdb := redistest.Client(t)
	ctx := context.Background()
	key := redistest.Prefix() + "lockout:attempts"
	t.Cleanup(func() { rdb.Del(context.Background(), key) })

	n, ttl, err := incrWindow(ctx, rdb, key, 400*time.Millisecond)
	if err != nil || n != 1 {
		t.Fatalf("first: n=%d err=%v", n, err)
	}
	if ttl <= 0 || ttl > 400*time.Millisecond {
		t.Fatalf("first: ttl=%v, want within the window", ttl)
	}
	// Later failures in the window count up and do not extend it.
	time.Sleep(150 * time.Millisecond)
	n, ttl, err = incrWindow(ctx, rdb, key, 400*time.Millisecond)
	if err != nil || n != 2 {
		t.Fatalf("second: n=%d err=%v", n, err)
	}
	if ttl <= 0 || ttl > 300*time.Millisecond {
		t.Fatalf("second: ttl=%v, want the first window's remainder", ttl)
	}
	if pttl := rdb.PTTL(ctx, key).Val(); pttl <= 0 || pttl > 300*time.Millisecond {
		t.Fatalf("key PTTL=%v, the window must not be extended", pttl)
	}
	// After the window the count starts over.
	time.Sleep(350 * time.Millisecond)
	if n, _, err := incrWindow(ctx, rdb, key, 400*time.Millisecond); err != nil || n != 1 {
		t.Fatalf("after window: n=%d err=%v", n, err)
	}
}

// A counter left without an expiry (by the old INCR-then-EXPIRE code when
// the EXPIRE was lost) is repaired by the next failure, so it cannot keep
// the address locked forever.
func TestIncrWindow_RepairsCounterWithoutTTLIntegration(t *testing.T) {
	rdb := redistest.Client(t)
	ctx := context.Background()
	email := redistest.Prefix() + "stuck@example.com"
	ip := "198.51.100.20"
	k := lockoutKeysFor(email, ip)
	t.Cleanup(func() {
		rdb.Del(context.Background(), k.pairAttempts, k.pairLocked, k.acctAttempts, k.acctLocked, k.trusted)
	})
	// Stale counters with no TTL, as a crash between INCR and EXPIRE left them.
	if err := rdb.Set(ctx, k.pairAttempts, 3, 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := rdb.Set(ctx, k.acctAttempts, 7, 0).Err(); err != nil {
		t.Fatal(err)
	}
	if ttl := rdb.PTTL(ctx, k.pairAttempts).Val(); ttl != -1 {
		t.Fatalf("setup: PTTL=%v, want -1 (no expiry)", ttl)
	}

	l := NewLockoutWithPolicy(rdb, func() config.LockoutConfig {
		return config.LockoutConfig{MaxAttempts: 10, AccountMaxAttempts: 50, Duration: time.Minute}
	})
	if _, err := l.RecordFailure(ctx, email, ip); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{k.pairAttempts, k.acctAttempts} {
		ttl := rdb.PTTL(ctx, key).Val()
		if ttl <= 0 || ttl > time.Minute {
			t.Fatalf("%s PTTL=%v after a failure, want the window repaired", key, ttl)
		}
	}
	if got := rdb.Get(ctx, k.pairAttempts).Val(); got != "4" {
		t.Fatalf("pair count = %s, want 4 (the count is kept)", got)
	}
}

// Concurrent failures are each counted once, and the key always ends up
// with an expiry.
func TestIncrWindow_ConcurrentIntegration(t *testing.T) {
	rdb := redistest.Client(t)
	ctx := context.Background()
	email := redistest.Prefix() + "race@example.com"
	ip := "198.51.100.30"
	k := lockoutKeysFor(email, ip)
	t.Cleanup(func() {
		rdb.Del(context.Background(), k.pairAttempts, k.pairLocked, k.acctAttempts, k.acctLocked, k.trusted)
	})
	const workers = 40
	l := NewLockoutWithPolicy(rdb, func() config.LockoutConfig {
		// Limits above the worker count, so no lock resets the counters.
		return config.LockoutConfig{MaxAttempts: workers + 1, AccountMaxAttempts: workers + 1, Duration: time.Minute}
	})

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := l.RecordFailure(ctx, email, ip); err != nil {
				errs <- err
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	for _, key := range []string{k.pairAttempts, k.acctAttempts} {
		if n, _ := rdb.Get(ctx, key).Int(); n != workers {
			t.Fatalf("%s = %d, want %d", key, n, workers)
		}
		if ttl := rdb.PTTL(ctx, key).Val(); ttl <= 0 || ttl > time.Minute {
			t.Fatalf("%s PTTL=%v, want within the window", key, ttl)
		}
	}
	// The next failure trips the per-IP lock, which carries its own expiry.
	res, err := l.RecordFailure(ctx, email, ip)
	if err != nil || !res.Locked {
		t.Fatalf("41st failure: %+v %v", res, err)
	}
	if ttl := rdb.PTTL(ctx, k.pairLocked).Val(); ttl <= 0 || ttl > time.Minute {
		t.Fatalf("lock PTTL=%v", ttl)
	}
}
