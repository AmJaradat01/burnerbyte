package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// DB-backed tests for refresh-token rotation: the real row lock and
// transaction are what make the grace path sound, which the mock harness
// cannot show.

func newRefreshSvcDB(t *testing.T, pool *pgxpool.Pool, grace time.Duration) (*AuthService, *fakeRevocations) {
	t.Helper()
	cfg := testJWTConfig()
	cfg.JWT.RefreshReuseGrace = grace
	cfg.Defaults.MaxSessionsPerUser = 50
	svc := NewAuthService(pool, postgres.NewUserRepo(pool), postgres.NewSessionRepo(pool),
		nil, nil, nil, nil, nil, nil, nil,
		auth.NewTokenManager(cfg.JWT), nil, nil, cfg, nil, nil, nil)
	rev := &fakeRevocations{}
	svc.revocationCache = rev
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	svc.SetRefreshGraceStore(auth.NewRefreshGraceStore(rdb))
	return svc, rev
}

func signInForRefresh(t *testing.T, pool *pgxpool.Pool, svc *AuthService) (uuid.UUID, string) {
	t.Helper()
	userID := seedUser(t, pool, "refresh-"+uuid.NewString()[:8]+"@example.com")
	user, err := svc.userRepo.GetByID(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	tp, err := svc.createSessionDirect(context.Background(), svc.sessionRepo, user, "10.0.0.7", "Mozilla/5.0 test", nil)
	if err != nil {
		t.Fatal(err)
	}
	return userID, tp.RefreshToken
}

func liveSessions(t *testing.T, pool *pgxpool.Pool, userID uuid.UUID) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM sessions WHERE user_id = $1 AND revoked = FALSE`, userID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Two tabs refresh with the same cookie at the same moment: both succeed,
// they converge on one successor, and the family survives.
func TestRefreshIntegration_ConcurrentTabsShareOneSuccessor(t *testing.T) {
	pool := svcTestPool(t)
	svc, rev := newRefreshSvcDB(t, pool, 20*time.Second)
	userID, raw := signInForRefresh(t, pool, svc)

	const tabs = 4
	var wg sync.WaitGroup
	results := make([]string, tabs)
	errs := make([]error, tabs)
	start := make(chan struct{})
	for i := 0; i < tabs; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			tp, err := svc.Refresh(context.Background(), raw, "10.0.0.7", "Mozilla/5.0 test")
			errs[i] = err
			if tp != nil {
				results[i] = tp.RefreshToken
			}
		}(i)
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("tab %d: concurrent refresh from the same browser failed: %v", i, err)
		}
	}
	if n := liveSessions(t, pool, userID); n != 1 {
		t.Fatalf("expected exactly one live successor session, got %d", n)
	}
	// Every tab gets the same successor refresh token, so whichever response
	// the browser processes last, the cookie it keeps is the live one.
	successor := results[0]
	for i, r := range results {
		if r == "" || r != successor {
			t.Fatalf("tab %d received refresh token %q, want the shared successor %q", i, r, successor)
		}
	}
	if len(rev.families) > 0 {
		t.Fatalf("no family may be revoked, got %v", rev.families)
	}
	// The successor keeps working.
	if _, err := svc.Refresh(context.Background(), successor, "10.0.0.7", "Mozilla/5.0 test"); err != nil {
		t.Fatalf("successor token must still refresh: %v", err)
	}
}

// After the grace window the rotated token is reuse again, and from another
// client it is reuse at once: the family is revoked either way.
func TestRefreshIntegration_ReuseOutsideGraceRevokesFamily(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()

	t.Run("from another client inside the window", func(t *testing.T) {
		svc, rev := newRefreshSvcDB(t, pool, 20*time.Second)
		userID, raw := signInForRefresh(t, pool, svc)
		if _, err := svc.Refresh(ctx, raw, "10.0.0.7", "Mozilla/5.0 test"); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Refresh(ctx, raw, "203.0.113.9", "Mozilla/5.0 test"); !errors.Is(err, ErrRefreshTokenReused) {
			t.Fatalf("replay from another IP must be reuse, got %v", err)
		}
		if n := liveSessions(t, pool, userID); n != 0 || len(rev.families) != 1 {
			t.Fatalf("family must be revoked: live=%d published=%v", n, rev.families)
		}
	})

	t.Run("same client after the window", func(t *testing.T) {
		svc, rev := newRefreshSvcDB(t, pool, 20*time.Second)
		userID, raw := signInForRefresh(t, pool, svc)
		if _, err := svc.Refresh(ctx, raw, "10.0.0.7", "Mozilla/5.0 test"); err != nil {
			t.Fatal(err)
		}
		mustExec(t, pool, `UPDATE sessions SET rotated_at = NOW() - interval '1 minute'
			WHERE user_id = $1 AND rotated_at IS NOT NULL`, userID)
		if _, err := svc.Refresh(ctx, raw, "10.0.0.7", "Mozilla/5.0 test"); !errors.Is(err, ErrRefreshTokenReused) {
			t.Fatalf("replay after the window must be reuse, got %v", err)
		}
		if n := liveSessions(t, pool, userID); n != 0 || len(rev.families) != 1 {
			t.Fatalf("family must be revoked: live=%d published=%v", n, rev.families)
		}
	})

	t.Run("after sign-out", func(t *testing.T) {
		svc, _ := newRefreshSvcDB(t, pool, 20*time.Second)
		_, raw := signInForRefresh(t, pool, svc)
		tp, err := svc.Refresh(ctx, raw, "10.0.0.7", "Mozilla/5.0 test")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Logout(ctx, tp.RefreshToken); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Refresh(ctx, raw, "10.0.0.7", "Mozilla/5.0 test"); err == nil {
			t.Fatal("a signed-out chain must not be revived through the grace window")
		}
	})
}

// A sign-in stopped by the session limit hands out a pending token that only
// the browser it started in may redeem: the token records that browser's
// login-binding hash.
func TestSessionLimitIntegration_PendingTokenIsBound(t *testing.T) {
	pool := svcTestPool(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	store := auth.NewPendingLoginStore(rdb, 5*time.Minute)

	cfg := testJWTConfig()
	svc := NewAuthService(pool, postgres.NewUserRepo(pool), postgres.NewSessionRepo(pool),
		nil, nil, nil, nil, nil, nil, nil,
		auth.NewTokenManager(cfg.JWT), nil, nil, cfg, nil, store, nil)

	uid, _, _ := seedSSOOnlyUser(t, pool, nil)
	mustExec(t, pool, `UPDATE users SET max_sessions = 1 WHERE id = $1`, uid)
	user, err := postgres.NewUserRepo(pool).GetByID(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}

	for name, hash := range map[string]string{"browser": "binding-hash", "api client": ""} {
		ctx := WithLoginBinding(context.Background(), LoginBinding{Hash: hash, CookieMode: hash != ""})
		proceed, err := svc.enforceSessionLimit(ctx, user, "10.0.0.1", "ua", nil)
		var limitErr *SessionLimitError
		if proceed || !errors.As(err, &limitErr) {
			t.Fatalf("%s: want SessionLimitError, got proceed=%v err=%v", name, proceed, err)
		}
		pending, err := store.Peek(context.Background(), limitErr.PendingToken)
		if err != nil {
			t.Fatal(err)
		}
		if pending.BindingHash != hash {
			t.Fatalf("%s: binding %q recorded, want %q", name, pending.BindingHash, hash)
		}
	}
}
