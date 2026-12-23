package service

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
)

// countLoginChecks counts the password checks Login makes, real or dummy.
func countLoginChecks(t *testing.T) *int64 {
	t.Helper()
	var n int64
	prevCheck, prevDummy := loginCheckPassword, loginDummyCheckPassword
	loginCheckPassword = func(hash, pw string) bool {
		atomic.AddInt64(&n, 1)
		time.Sleep(5 * time.Millisecond)
		return prevCheck(hash, pw)
	}
	loginDummyCheckPassword = func(pw string, p config.PasswordConfig) {
		atomic.AddInt64(&n, 1)
		time.Sleep(5 * time.Millisecond)
		prevDummy(pw, p)
	}
	t.Cleanup(func() { loginCheckPassword, loginDummyCheckPassword = prevCheck, prevDummy })
	return &n
}

// burstLogins sends n concurrent wrong sign-ins, the i-th from ip(i), and
// counts the answers.
func burstLogins(t *testing.T, svc *AuthService, n int, ip func(int) string) (wrong, ipTrips, acctTrips, locked int64) {
	t.Helper()
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			err := login(svc, "user@corp.com", "wrong-password", ip(i))
			var tripped *LockTrippedError
			var lockedErr *LockedError
			switch {
			case errors.As(err, &tripped):
				if tripped.AccountWide {
					atomic.AddInt64(&acctTrips, 1)
				} else {
					atomic.AddInt64(&ipTrips, 1)
				}
				atomic.AddInt64(&wrong, 1)
			case errors.Is(err, ErrInvalidCredentials):
				atomic.AddInt64(&wrong, 1)
			case errors.As(err, &lockedErr):
				if lockedErr.RetryAfter <= 0 {
					t.Errorf("locked with retry %v", lockedErr.RetryAfter)
				}
				atomic.AddInt64(&locked, 1)
			default:
				t.Errorf("unexpected error %v", err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	return
}

func burstFixture(t *testing.T, perIP, perAccount int) *AuthService {
	t.Helper()
	svc := loginFixture(t, hashedRow(t, nil))
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	svc.lockout = auth.NewLockoutWithPolicy(rdb, func() config.LockoutConfig {
		return config.LockoutConfig{MaxAttempts: perIP, AccountMaxAttempts: perAccount, Duration: time.Minute}
	})
	return svc
}

// 40 concurrent wrong sign-ins from one IP get at most max_attempts password
// checks, and exactly one of them reports the lock it set.
func TestLogin_ConcurrentBurstFromOneIP(t *testing.T) {
	svc := burstFixture(t, 5, 20)
	checks := countLoginChecks(t)
	wrong, ipTrips, acctTrips, locked := burstLogins(t, svc, 40, func(int) string { return "203.0.113.9" })
	if *checks > 5 || wrong != *checks || ipTrips != 1 || acctTrips != 0 || locked != 40-wrong {
		t.Fatalf("checks %d, wrong %d, IP locks %d, account locks %d, refused %d; want <=5 checks and 1 IP lock",
			*checks, wrong, ipTrips, acctTrips, locked)
	}
	// A correct password from another IP still works; the locked IP stays
	// locked even with it.
	if err := login(svc, "user@corp.com", loginTestPassword, "198.51.100.7"); err != nil {
		t.Fatalf("owner on another IP: %v", err)
	}
	var lockedErr *LockedError
	if err := login(svc, "user@corp.com", loginTestPassword, "203.0.113.9"); !errors.As(err, &lockedErr) {
		t.Fatalf("locked IP with the right password: %v, want LockedError", err)
	}
}

// 40 concurrent wrong sign-ins from 40 IPs get at most account_max_attempts
// checks and set the account lock once: one lockout email.
func TestLogin_ConcurrentBurstFromManyIPs(t *testing.T) {
	svc := burstFixture(t, 5, 20)
	// The owner's usual IP is trusted.
	if err := login(svc, "user@corp.com", loginTestPassword, "192.0.2.1"); err != nil {
		t.Fatal(err)
	}
	checks := countLoginChecks(t)
	wrong, ipTrips, acctTrips, locked := burstLogins(t, svc, 40, func(i int) string { return fmt.Sprintf("203.0.113.%d", i+1) })
	if *checks > 20 || wrong != *checks || acctTrips != 1 || ipTrips != 0 || locked != 40-wrong {
		t.Fatalf("checks %d, wrong %d, IP locks %d, account locks %d, refused %d; want <=20 checks and 1 account lock",
			*checks, wrong, ipTrips, acctTrips, locked)
	}
	if err := login(svc, "user@corp.com", loginTestPassword, "192.0.2.1"); err != nil {
		t.Fatalf("the trusted IP must keep working through the account lock: %v", err)
	}
	var lockedErr *LockedError
	if err := login(svc, "user@corp.com", loginTestPassword, "198.51.100.99"); !errors.As(err, &lockedErr) {
		t.Fatalf("an untrusted IP during the account lock: %v, want LockedError", err)
	}
}

// A correct password clears this IP's failures, exactly as before.
func TestLogin_CorrectPasswordClearsThisIPsCount(t *testing.T) {
	svc := burstFixture(t, 3, 12)
	for round := 0; round < 3; round++ {
		for i := 0; i < 2; i++ {
			_ = login(svc, "user@corp.com", "wrong", "203.0.113.9")
		}
		if err := login(svc, "user@corp.com", loginTestPassword, "203.0.113.9"); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
	}
}
