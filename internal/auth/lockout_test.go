package auth

import (
	"context"
	"testing"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/config"
)

func newTestLockout(t *testing.T, perIP, perAccount int) *Lockout {
	t.Helper()
	return NewLockoutWithPolicy(newTestRedis(t), func() config.LockoutConfig {
		return config.LockoutConfig{MaxAttempts: perIP, AccountMaxAttempts: perAccount, Duration: time.Minute, TrustedIPTTL: time.Hour}
	})
}

func fail(t *testing.T, l *Lockout, email, ip string, n int) FailureResult {
	t.Helper()
	var res FailureResult
	for i := 0; i < n; i++ {
		var err error
		if res, err = l.RecordFailure(context.Background(), email, ip); err != nil {
			t.Fatal(err)
		}
	}
	return res
}

func isLocked(t *testing.T, l *Lockout, email, ip string) bool {
	t.Helper()
	locked, _, err := l.Check(context.Background(), email, ip)
	if err != nil {
		t.Fatal(err)
	}
	return locked
}

// Failures from one IP lock only that IP: an attacker elsewhere cannot lock
// the owner out by guessing.
func TestLockout_PerIPLockDoesNotAffectOtherIPs(t *testing.T) {
	l := newTestLockout(t, 3, 100)
	res := fail(t, l, "victim@corp.com", "203.0.113.9", 3)
	if !res.Locked {
		t.Fatal("third failure should lock the attacking IP")
	}
	if !isLocked(t, l, "victim@corp.com", "203.0.113.9") {
		t.Error("attacking IP should be locked")
	}
	if isLocked(t, l, "victim@corp.com", "198.51.100.7") {
		t.Error("owner's IP must not be locked by another IP's failures")
	}
	if isLocked(t, l, "other@corp.com", "203.0.113.9") {
		t.Error("lock must be scoped to the address")
	}
}

// Addresses are normalised before keying.
func TestLockout_KeysOnNormalisedEmail(t *testing.T) {
	l := newTestLockout(t, 2, 100)
	fail(t, l, "Victim@Corp.com", "203.0.113.9", 1)
	fail(t, l, " victim@corp.COM", "203.0.113.9", 1)
	if !isLocked(t, l, "victim@corp.com", "203.0.113.9") {
		t.Error("differently-cased attempts must share a counter")
	}
}

// A distributed attack trips the account-wide threshold, which locks every
// IP except those with a recent successful sign-in.
func TestLockout_AccountWideLockSparesTrustedIPs(t *testing.T) {
	l := newTestLockout(t, 3, 4)
	ctx := context.Background()
	owner := "198.51.100.7"
	if err := l.RecordSuccess(ctx, "victim@corp.com", owner); err != nil {
		t.Fatal(err)
	}

	var res FailureResult
	for i, ip := range []string{"203.0.113.1", "203.0.113.2", "203.0.113.3", "203.0.113.4"} {
		res = fail(t, l, "victim@corp.com", ip, 1)
		if i < 3 && res.AccountLocked {
			t.Fatalf("account locked too early at failure %d", i+1)
		}
	}
	if !res.AccountLocked {
		t.Fatal("fourth failure should trip the account-wide lock")
	}
	if !isLocked(t, l, "victim@corp.com", "203.0.113.200") {
		t.Error("untrusted IPs must be locked once the account threshold is reached")
	}
	if isLocked(t, l, "victim@corp.com", owner) {
		t.Error("the owner's trusted IP must keep working")
	}

	// Another failure does not report the account lock again.
	if fail(t, l, "victim@corp.com", "203.0.113.5", 1).AccountLocked {
		t.Error("account lock should be reported once per lock period")
	}

	if err := l.ResetAccount(ctx, "victim@corp.com"); err != nil {
		t.Fatal(err)
	}
	if isLocked(t, l, "victim@corp.com", "203.0.113.200") {
		t.Error("ResetAccount should lift the account-wide lock")
	}
}

func TestLockout_SuccessClearsIPFailures(t *testing.T) {
	l := newTestLockout(t, 3, 100)
	ctx := context.Background()
	fail(t, l, "u@corp.com", "198.51.100.7", 2)
	if err := l.RecordSuccess(ctx, "u@corp.com", "198.51.100.7"); err != nil {
		t.Fatal(err)
	}
	if fail(t, l, "u@corp.com", "198.51.100.7", 2).Locked {
		t.Error("counter should restart after a successful sign-in")
	}
}

// The policy is read on each call, so admin changes apply immediately.
func TestLockout_PolicyIsLive(t *testing.T) {
	max := 10
	l := NewLockoutWithPolicy(newTestRedis(t), func() config.LockoutConfig {
		return config.LockoutConfig{MaxAttempts: max, Duration: time.Minute}
	})
	fail(t, l, "u@corp.com", "198.51.100.7", 2)
	max = 3
	if !fail(t, l, "u@corp.com", "198.51.100.7", 1).Locked {
		t.Error("lowered max_attempts should take effect without a restart")
	}
}

func TestLockout_NilIsDisabled(t *testing.T) {
	var l *Lockout
	if locked, _, err := l.Check(context.Background(), "a@b.co", "1.2.3.4"); locked || err != nil {
		t.Fatal("nil lockout must allow")
	}
	if _, err := l.RecordFailure(context.Background(), "a@b.co", "1.2.3.4"); err != nil {
		t.Fatal(err)
	}
}
