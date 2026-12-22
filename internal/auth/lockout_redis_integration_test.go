package auth

import (
	"context"
	"testing"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/testutil/redistest"
)

// Real-Redis tests for the sign-in lockout (TEST_REDIS_URL): the account-wide
// lock is taken with SET NX so the "account locked" notification fires once
// per lock period.

func TestLockout_AccountLockSetNXIntegration(t *testing.T) {
	rdb := redistest.Client(t)
	ctx := context.Background()
	email := redistest.Prefix() + "user@example.com"
	l := NewLockoutWithPolicy(rdb, func() config.LockoutConfig {
		return config.LockoutConfig{MaxAttempts: 2, AccountMaxAttempts: 3, Duration: 2 * time.Second}
	})
	t.Cleanup(func() {
		_ = l.ResetAccount(context.Background(), email)
		for _, ip := range []string{"198.51.100.1", "198.51.100.2", "198.51.100.3", "198.51.100.4"} {
			k := lockoutKeysFor(email, ip)
			rdb.Del(context.Background(), k.pairAttempts, k.pairLocked, k.trusted)
		}
	})

	// A trusted IP (one that signed in before) is exempt from the account lock.
	if err := l.RecordSuccess(ctx, email, "198.51.100.4"); err != nil {
		t.Fatal(err)
	}

	// One failure from each of three IPs: no IP reaches its own limit, but
	// the third trips the account-wide one, exactly once.
	var tripped int
	for _, ip := range []string{"198.51.100.1", "198.51.100.2", "198.51.100.3"} {
		res, err := l.RecordFailure(ctx, email, ip)
		if err != nil {
			t.Fatal(err)
		}
		if res.AccountLocked {
			tripped++
		}
	}
	if tripped != 1 {
		t.Fatalf("account lock reported %d times, want once", tripped)
	}
	// Further failures while locked do not report it again (SET NX).
	if res, err := l.RecordFailure(ctx, email, "198.51.100.1"); err != nil || res.AccountLocked || !res.Locked {
		t.Fatalf("while locked: %+v, %v", res, err)
	}
	k := lockoutKeysFor(email, "")
	if ttl := rdb.PTTL(ctx, k.acctLocked).Val(); ttl <= 0 || ttl > 2*time.Second {
		t.Fatalf("account lock expiry = %v, want within the 2s duration", ttl)
	}

	locked, retry, err := l.Check(ctx, email, "203.0.113.50")
	if err != nil || !locked || retry <= 0 {
		t.Fatalf("new IP: locked=%v retry=%v err=%v", locked, retry, err)
	}
	if locked, _, err := l.Check(ctx, email, "198.51.100.4"); err != nil || locked {
		t.Fatalf("trusted IP must not be locked: %v %v", locked, err)
	}

	// The lock lapses on its own after the duration.
	time.Sleep(2100 * time.Millisecond)
	if locked, _, err := l.Check(ctx, email, "203.0.113.50"); err != nil || locked {
		t.Fatalf("lock did not expire: %v %v", locked, err)
	}
}

func TestLockout_ResetAccountIntegration(t *testing.T) {
	rdb := redistest.Client(t)
	ctx := context.Background()
	email := redistest.Prefix() + "reset@example.com"
	l := NewLockout(rdb, 1, time.Minute)
	t.Cleanup(func() {
		_ = l.ResetAccount(context.Background(), email)
		k := lockoutKeysFor(email, "198.51.100.9")
		rdb.Del(context.Background(), k.pairAttempts, k.pairLocked, k.trusted)
	})
	for i := 0; i < 4; i++ {
		if _, err := l.RecordFailure(ctx, email, "198.51.100.9"); err != nil {
			t.Fatal(err)
		}
	}
	if locked, _, _ := l.Check(ctx, email, "203.0.113.9"); !locked {
		t.Fatal("account should be locked for other IPs")
	}
	if err := l.ResetAccount(ctx, email); err != nil {
		t.Fatal(err)
	}
	if locked, _, _ := l.Check(ctx, email, "203.0.113.9"); locked {
		t.Fatal("ResetAccount must lift the account lock")
	}
}
