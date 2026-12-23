package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/testutil/redistest"
)

// DB + real-Redis tests (TEST_DATABASE_URL, TEST_REDIS_URL) for
// security.reauth_max_failures: after that many wrong passwords in a row on
// one session while confirming a sensitive action, the session is revoked.

type reauthRevokeFixture struct {
	svc     *AuthService
	revoked *fakeRevocations
	pool    *pgxpool.Pool
}

func newReauthRevokeFixture(t *testing.T, maxFailures int) *reauthRevokeFixture {
	t.Helper()
	pool := svcTestPool(t)
	cfg := testJWTConfig()
	cfg.Password.BcryptCost = 4
	cfg.Security.ReauthMaxFailures = maxFailures
	svc := NewAuthService(pool, postgres.NewUserRepo(pool), postgres.NewSessionRepo(pool),
		nil, postgres.NewEmailVerificationRepo(pool), nil, nil, nil, nil, nil,
		auth.NewTokenManager(cfg.JWT), nil, nil, cfg, nil, nil, nil)
	// Generous per-IP and account limits, so only the per-session count
	// is under test; each attempt also comes from its own IP.
	svc.lockout = auth.NewLockoutWithPolicy(redistest.Client(t), func() config.LockoutConfig {
		return config.LockoutConfig{MaxAttempts: 100, AccountMaxAttempts: 1000, Duration: time.Minute}
	})
	rev := &fakeRevocations{}
	svc.revocationCache = rev
	return &reauthRevokeFixture{svc: svc, revoked: rev, pool: pool}
}

// seedPasswordSession creates an account with the test password and a live
// session, returning the user, session and token family.
func (f *reauthRevokeFixture) seedPasswordSession(t *testing.T) (userID, sessionID, family uuid.UUID) {
	t.Helper()
	hash, err := auth.HashPassword(loginTestPassword, config.PasswordConfig{BcryptCost: 4})
	if err != nil {
		t.Fatal(err)
	}
	userID = seedUser(t, f.pool, "pw-"+uuid.NewString()[:8]+"@example.com")
	mustExec(t, f.pool, `UPDATE users SET password_hash = $2, email_verified = TRUE WHERE id = $1`, userID, hash)
	sessionID, family = uuid.New(), uuid.New()
	mustExec(t, f.pool, `INSERT INTO sessions (id, user_id, refresh_token_hash, token_family, expires_at)
		VALUES ($1,$2,$3,$4,NOW() + interval '1 day')`, sessionID, userID, uuid.NewString(), family)
	return userID, sessionID, family
}

func (f *reauthRevokeFixture) sessionRevoked(t *testing.T, sessionID uuid.UUID) bool {
	t.Helper()
	var revoked bool
	if err := f.pool.QueryRow(context.Background(), `SELECT revoked FROM sessions WHERE id = $1`, sessionID).Scan(&revoked); err != nil {
		t.Fatal(err)
	}
	return revoked
}

var reauthIPSeq int

func nextReauthIP() string {
	reauthIPSeq++
	return fmt.Sprintf("198.51.100.%d", reauthIPSeq%250+1)
}

func TestReauthRevoke_RevokesSessionAfterMaxFailuresIntegration(t *testing.T) {
	f := newReauthRevokeFixture(t, 3)
	ctx := context.Background()
	attempts := map[string]struct {
		try      func(uid, sid uuid.UUID, password string) error
		wrongErr error
	}{
		"change password": {func(uid, sid uuid.UUID, pw string) error {
			_, err := f.svc.ChangePassword(ctx, uid, domain.ChangePasswordInput{CurrentPassword: pw, NewPassword: "New-Passw0rd!x"}, sid, nextReauthIP(), "ua")
			return err
		}, ErrCurrentPasswordIncorrect},
		"delete account": {func(uid, sid uuid.UUID, pw string) error {
			return f.svc.DeleteAccount(ctx, uid, sid, domain.DeleteAccountInput{Password: pw}, nextReauthIP())
		}, ErrIncorrectPassword},
		"confirm identity (delete organization)": {func(uid, sid uuid.UUID, pw string) error {
			return f.svc.ConfirmIdentity(ctx, uid, sid, pw, nextReauthIP())
		}, ErrIncorrectPassword},
	}
	for name, tc := range attempts {
		t.Run(name, func(t *testing.T) {
			uid, sid, family := f.seedPasswordSession(t)
			for i := 0; i < 2; i++ {
				if err := tc.try(uid, sid, "wrong"); !errors.Is(err, tc.wrongErr) {
					t.Fatalf("failure %d: want %v, got %v", i+1, tc.wrongErr, err)
				}
			}
			if f.sessionRevoked(t, sid) {
				t.Fatal("revoked before reaching the limit")
			}
			if err := tc.try(uid, sid, "wrong"); !errors.Is(err, ErrReauthSessionRevoked) {
				t.Fatalf("failure 3: want ErrReauthSessionRevoked, got %v", err)
			}
			if !f.sessionRevoked(t, sid) {
				t.Fatal("session not revoked in the database")
			}
			// Revoked through the usual path: the family is marked, which
			// rejects its access tokens and closes its live sockets.
			if !f.revoked.familyMarked(family) {
				t.Fatal("token family not marked revoked")
			}
		})
	}
}

// A correct password resets the count; other sessions have their own.
func TestReauthRevoke_SuccessResetsAndSessionsAreSeparateIntegration(t *testing.T) {
	f := newReauthRevokeFixture(t, 3)
	ctx := context.Background()
	uid, sid, _ := f.seedPasswordSession(t)
	confirm := func(sid uuid.UUID, pw string) error { return f.svc.ConfirmIdentity(ctx, uid, sid, pw, nextReauthIP()) }

	for i := 0; i < 2; i++ {
		_ = confirm(sid, "wrong")
	}
	if err := confirm(sid, loginTestPassword); err != nil {
		t.Fatalf("right password: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := confirm(sid, "wrong"); !errors.Is(err, ErrIncorrectPassword) {
			t.Fatalf("after reset, failure %d: %v", i+1, err)
		}
	}
	if f.sessionRevoked(t, sid) {
		t.Fatal("a success must reset the count")
	}

	// Another session of the same account counts on its own.
	other := uuid.New()
	mustExec(t, f.pool, `INSERT INTO sessions (id, user_id, refresh_token_hash, token_family, expires_at)
		VALUES ($1,$2,$3,$4,NOW() + interval '1 day')`, other, uid, uuid.NewString(), uuid.New())
	if err := confirm(other, "wrong"); !errors.Is(err, ErrIncorrectPassword) {
		t.Fatalf("other session: %v", err)
	}
	if f.sessionRevoked(t, other) || f.sessionRevoked(t, sid) {
		t.Fatal("one failure on another session must not revoke anything")
	}
}

// 0 disables it, and a token without a session id is never counted.
func TestReauthRevoke_DisabledAndNoSessionIntegration(t *testing.T) {
	ctx := context.Background()
	t.Run("disabled", func(t *testing.T) {
		f := newReauthRevokeFixture(t, 0)
		uid, sid, _ := f.seedPasswordSession(t)
		for i := 0; i < 6; i++ {
			if err := f.svc.ConfirmIdentity(ctx, uid, sid, "wrong", nextReauthIP()); !errors.Is(err, ErrIncorrectPassword) {
				t.Fatalf("failure %d: %v", i+1, err)
			}
		}
		if f.sessionRevoked(t, sid) {
			t.Fatal("revoked with reauth_max_failures = 0")
		}
	})
	t.Run("no session id", func(t *testing.T) {
		f := newReauthRevokeFixture(t, 2)
		uid, sid, _ := f.seedPasswordSession(t)
		for i := 0; i < 4; i++ {
			if err := f.svc.ConfirmIdentity(ctx, uid, uuid.Nil, "wrong", nextReauthIP()); !errors.Is(err, ErrIncorrectPassword) {
				t.Fatalf("failure %d: %v", i+1, err)
			}
		}
		if f.sessionRevoked(t, sid) {
			t.Fatal("a sid-less token must not revoke a session")
		}
	})
}

// A burst of concurrent wrong passwords on one session (a stolen access
// token used from many IPs at once) gets exactly reauth_max_failures
// password checks: the attempt is counted before the password is checked,
// and attempts past the limit are refused unchecked. Exactly one request
// revokes the session (and is audited by the handler), and a correct
// password afterwards is refused because the session has ended.
func TestReauthRevoke_ConcurrentBurstIntegration(t *testing.T) {
	const limit, burst = 5, 40
	f := newReauthRevokeFixture(t, limit)
	ctx := context.Background()
	uid, sid, family := f.seedPasswordSession(t)

	var checks atomic.Int32
	orig := reauthCheckPassword
	reauthCheckPassword = func(hash, password string) bool {
		checks.Add(1)
		return orig(hash, password)
	}
	t.Cleanup(func() { reauthCheckPassword = orig })

	ips := make([]string, burst)
	for i := range ips {
		ips[i] = nextReauthIP()
	}
	start := make(chan struct{})
	errs := make(chan error, burst)
	var wg sync.WaitGroup
	for i := 0; i < burst; i++ {
		wg.Add(1)
		go func(ip string) {
			defer wg.Done()
			<-start
			errs <- f.svc.ConfirmIdentity(ctx, uid, sid, "wrong", ip)
		}(ips[i])
	}
	close(start)
	wg.Wait()
	close(errs)

	var incorrect, revoked, exhausted int
	for err := range errs {
		switch {
		case errors.Is(err, ErrIncorrectPassword):
			incorrect++
		case errors.Is(err, ErrReauthSessionRevoked):
			revoked++
		case errors.Is(err, ErrReauthAttemptsExhausted):
			exhausted++
		default:
			t.Fatalf("unexpected answer: %v", err)
		}
	}
	if n := checks.Load(); n != limit {
		t.Fatalf("%d password checks, want exactly %d", n, limit)
	}
	if incorrect != limit-1 || revoked != 1 || exhausted != burst-limit {
		t.Fatalf("answers: %d incorrect, %d revoked, %d refused; want %d, 1, %d",
			incorrect, revoked, exhausted, limit-1, burst-limit)
	}
	if !f.sessionRevoked(t, sid) || !f.revoked.familyMarked(family) {
		t.Fatal("session not revoked")
	}

	// The right password on the revoked session: refused, unchecked.
	if err := f.svc.ConfirmIdentity(ctx, uid, sid, loginTestPassword, nextReauthIP()); !errors.Is(err, ErrReauthAttemptsExhausted) {
		t.Fatalf("right password after the burst: %v, want ErrReauthAttemptsExhausted", err)
	}
	if n := checks.Load(); n != limit {
		t.Fatalf("the refused attempt was checked (%d checks)", n)
	}
}

// A correct password on a session signed out while the password was being
// checked does not confirm anything.
func TestReauthRevoke_RightPasswordOnRevokedSessionIntegration(t *testing.T) {
	f := newReauthRevokeFixture(t, 5)
	ctx := context.Background()
	uid, sid, _ := f.seedPasswordSession(t)

	orig := reauthCheckPassword
	reauthCheckPassword = func(hash, password string) bool {
		ok := orig(hash, password)
		// Another request signs the session out meanwhile.
		mustExec(t, f.pool, `UPDATE sessions SET revoked = TRUE WHERE id = $1`, sid)
		return ok
	}
	t.Cleanup(func() { reauthCheckPassword = orig })

	if err := f.svc.ConfirmIdentity(ctx, uid, sid, loginTestPassword, nextReauthIP()); !errors.Is(err, ErrReauthSessionSignedOut) {
		t.Fatalf("ConfirmIdentity: %v, want ErrReauthSessionSignedOut", err)
	}
	var before string
	if err := f.pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, uid).Scan(&before); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.ChangePassword(ctx, uid, domain.ChangePasswordInput{CurrentPassword: loginTestPassword, NewPassword: "New-Passw0rd!x"}, sid, nextReauthIP(), "ua")
	if !errors.Is(err, ErrReauthSessionSignedOut) {
		t.Fatalf("ChangePassword: %v, want ErrReauthSessionSignedOut", err)
	}
	var after string
	if err := f.pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, uid).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatal("password changed on a revoked session")
	}
}
