package auth

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/testutil/redistest"
)

// Real-Redis tests for the reservation path the sign-in and re-verification
// checks use: attempts are counted before the password is checked.

func reserveLockout(t *testing.T, perIP, perAccount int) (*Lockout, string) {
	t.Helper()
	rdb := redistest.Client(t)
	email := redistest.Prefix() + fmt.Sprintf("reserve-%d@example.com", time.Now().UnixNano())
	l := NewLockoutWithPolicy(rdb, func() config.LockoutConfig {
		return config.LockoutConfig{MaxAttempts: perIP, AccountMaxAttempts: perAccount, Duration: time.Minute, TrustedIPTTL: time.Hour}
	})
	t.Cleanup(func() {
		ctx := context.Background()
		_ = l.ResetAccount(ctx, email)
		for i := 0; i < 64; i++ {
			k := lockoutKeysFor(email, fmt.Sprintf("198.51.100.%d", i))
			rdb.Del(ctx, k.pairAttempts, k.pairLocked, k.trusted)
		}
	})
	return l, email
}

// burst runs n concurrent wrong attempts, the i-th from ip(i), and returns
// how many got to check a password and how many tripped each lock.
func burst(t *testing.T, l *Lockout, email string, n int, ip func(int) string) (checked, ipTrips, acctTrips, refused int64) {
	t.Helper()
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			ctx := context.Background()
			a, locked, retry, err := l.Reserve(ctx, email, ip(i))
			if err != nil {
				t.Error(err)
				return
			}
			if locked {
				if retry <= 0 {
					t.Errorf("refused with retry %v", retry)
				}
				atomic.AddInt64(&refused, 1)
				return
			}
			atomic.AddInt64(&checked, 1)
			time.Sleep(5 * time.Millisecond) // the password check
			res, err := a.Failed(ctx)
			if err != nil {
				t.Error(err)
				return
			}
			if res.IPLocked {
				atomic.AddInt64(&ipTrips, 1)
			}
			if res.AccountLocked {
				atomic.AddInt64(&acctTrips, 1)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	return
}

func TestReserve_BurstFromOneIPIntegration(t *testing.T) {
	l, email := reserveLockout(t, 5, 20)
	checked, ipTrips, acctTrips, refused := burst(t, l, email, 40, func(int) string { return "198.51.100.1" })
	if checked != 5 || ipTrips != 1 || acctTrips != 0 || refused != 35 {
		t.Fatalf("checked %d, IP locks %d, account locks %d, refused %d; want 5, 1, 0, 35", checked, ipTrips, acctTrips, refused)
	}
	// Another IP is not affected by this IP's lock.
	if _, locked, _, err := l.Reserve(context.Background(), email, "198.51.100.2"); err != nil || locked {
		t.Fatalf("another IP: locked %v, err %v", locked, err)
	}
}

func TestReserve_BurstFromManyIPsIntegration(t *testing.T) {
	l, email := reserveLockout(t, 5, 20)
	ctx := context.Background()
	// A trusted IP: it signed in to the address before.
	a, _, _, err := l.Reserve(ctx, email, "198.51.100.63")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Succeeded(ctx); err != nil {
		t.Fatal(err)
	}

	checked, ipTrips, acctTrips, refused := burst(t, l, email, 40, func(i int) string { return fmt.Sprintf("198.51.100.%d", i) })
	if checked != 20 || ipTrips != 0 || acctTrips != 1 || refused != 20 {
		t.Fatalf("checked %d, IP locks %d, account locks %d, refused %d; want 20, 0, 1, 20", checked, ipTrips, acctTrips, refused)
	}
	if _, locked, _, _ := l.Reserve(ctx, email, "198.51.100.50"); !locked {
		t.Fatal("an untrusted IP should be refused while the account is locked")
	}
	if _, locked, _, _ := l.Reserve(ctx, email, "198.51.100.63"); locked {
		t.Fatal("the trusted IP must keep working through the account lock")
	}
}

// A correct password clears this IP's failures, as before, and does not
// count towards the account-wide limit; an unchecked reservation is taken
// back.
func TestReserve_SuccessAndReleaseIntegration(t *testing.T) {
	l, email := reserveLockout(t, 3, 4)
	ctx := context.Background()
	ip := "198.51.100.7"
	k := lockoutKeysFor(email, ip)
	for i := 0; i < 2; i++ {
		a, _, _, _ := l.Reserve(ctx, email, ip)
		if _, err := a.Failed(ctx); err != nil {
			t.Fatal(err)
		}
	}
	a, _, _, _ := l.Reserve(ctx, email, ip)
	if err := a.Succeeded(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := l.rdb.Exists(ctx, k.pairAttempts).Result(); n != 0 {
		t.Fatal("a correct password must clear this IP's failures")
	}
	if n, _ := l.rdb.Get(ctx, k.acctAttempts).Int(); n != 2 {
		t.Fatalf("account counter %d after 2 failures and a success, want 2", n)
	}
	a, _, _, _ = l.Reserve(ctx, email, "198.51.100.8")
	if err := a.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := l.rdb.Get(ctx, k.acctAttempts).Int(); n != 2 {
		t.Fatalf("account counter %d after a released attempt, want 2", n)
	}
	// Once done, an attempt does nothing more.
	if res, err := a.Failed(ctx); err != nil || res.Locked {
		t.Fatalf("Failed after Release: %+v %v", res, err)
	}
}
