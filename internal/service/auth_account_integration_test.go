package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/mailer"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// DB-backed tests for account deletion without a password, SSO
// re-authentication, resending the verification email and registration of an
// existing address.

func newAccountSvcDB(t *testing.T, pool *pgxpool.Pool, withMailer bool) *AuthService {
	t.Helper()
	cfg := testJWTConfig()
	cfg.Defaults.AllowRegistration = true
	cfg.Password.BcryptCost = 4
	cfg.EmailVerification.Enabled = true
	cfg.Server.FrontendURL = "https://app.example.com"
	var ml *mailer.Mailer
	if withMailer {
		// Nothing listens on port 1: sends fail fast, after the token row
		// the tests look for has been written.
		m, err := mailer.New(config.MailerConfig{Host: "127.0.0.1", Port: 1, From: "noreply@example.com", DialTimeout: 200 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		ml = m
	}
	return NewAuthService(pool, postgres.NewUserRepo(pool), postgres.NewSessionRepo(pool),
		nil, postgres.NewEmailVerificationRepo(pool), nil, postgres.NewSSOIdentityRepo(pool), nil, nil, nil,
		auth.NewTokenManager(cfg.JWT), nil, ml, cfg, nil, nil, nil)
}

// seedSSOOnlyUser creates an account with no password and an okta identity,
// plus a live session whose sign-in time is authAgo in the past (nil: unknown).
func seedSSOOnlyUser(t *testing.T, pool *pgxpool.Pool, authAgo *time.Duration) (userID, sessionID uuid.UUID, email string) {
	t.Helper()
	email = "sso-" + uuid.NewString()[:8] + "@example.com"
	userID = seedUser(t, pool, email)
	mustExec(t, pool, `UPDATE users SET sso_provider = 'okta', email_verified = TRUE WHERE id = $1`, userID)
	mustExec(t, pool, `INSERT INTO user_sso_identities (id, user_id, provider, subject, email, display_name) VALUES ($1,$2,'okta',$3,$4,'')`,
		uuid.New(), userID, "sub-"+userID.String(), email)
	sessionID = uuid.New()
	var authAt *time.Time
	if authAgo != nil {
		t := time.Now().Add(-*authAgo)
		authAt = &t
	}
	mustExec(t, pool, `INSERT INTO sessions (id, user_id, refresh_token_hash, token_family, expires_at, sso_provider_name, authenticated_at)
		VALUES ($1,$2,$3,$4,NOW() + interval '1 day','okta',$5)`, sessionID, userID, uuid.NewString(), uuid.New(), authAt)
	return userID, sessionID, email
}

func userExists(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) bool {
	t.Helper()
	var ok bool
	if err := pool.QueryRow(context.Background(), `SELECT EXISTS(SELECT 1 FROM users WHERE id = $1)`, id).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

func ago(d time.Duration) *time.Duration { return &d }

func TestDeleteAccountIntegration_SSOOnly(t *testing.T) {
	pool := svcTestPool(t)
	svc := newAccountSvcDB(t, pool, false)
	ctx := context.Background()

	t.Run("recent sign-in and typed email delete the account", func(t *testing.T) {
		uid, sid, email := seedSSOOnlyUser(t, pool, ago(time.Minute))
		if err := svc.DeleteAccount(ctx, uid, sid, domain.DeleteAccountInput{ConfirmEmail: "  " + email + " "}, "203.0.113.5"); err != nil {
			t.Fatalf("delete: %v", err)
		}
		if userExists(t, pool, uid) {
			t.Fatal("account must be gone")
		}
	})

	t.Run("wrong email is refused", func(t *testing.T) {
		uid, sid, _ := seedSSOOnlyUser(t, pool, ago(time.Minute))
		if err := svc.DeleteAccount(ctx, uid, sid, domain.DeleteAccountInput{ConfirmEmail: "someone@else.com"}, "203.0.113.5"); !errors.Is(err, ErrDeleteEmailMismatch) {
			t.Fatalf("want ErrDeleteEmailMismatch, got %v", err)
		}
		if !userExists(t, pool, uid) {
			t.Fatal("account must survive")
		}
	})

	t.Run("stale or unknown sign-in requires re-authentication", func(t *testing.T) {
		for name, a := range map[string]*time.Duration{"stale": ago(time.Hour), "unknown": nil} {
			uid, sid, email := seedSSOOnlyUser(t, pool, a)
			if err := svc.DeleteAccount(ctx, uid, sid, domain.DeleteAccountInput{ConfirmEmail: email}, "203.0.113.5"); !errors.Is(err, ErrReauthRequired) {
				t.Fatalf("%s: want ErrReauthRequired, got %v", name, err)
			}
			// Another session's recent sign-in does not count either.
			if err := svc.DeleteAccount(ctx, uid, uuid.New(), domain.DeleteAccountInput{ConfirmEmail: email}, "203.0.113.5"); !errors.Is(err, ErrReauthRequired) {
				t.Fatalf("%s: unknown session: want ErrReauthRequired, got %v", name, err)
			}
			if !userExists(t, pool, uid) {
				t.Fatal("account must survive")
			}
		}
	})

	t.Run("re-authenticating with the linked identity unlocks deletion", func(t *testing.T) {
		uid, sid, email := seedSSOOnlyUser(t, pool, ago(time.Hour))
		other, _, _ := seedSSOOnlyUser(t, pool, nil)

		// An identity linked to somebody else is refused.
		err := svc.ConfirmSSOReauth(ctx, uid, sid, &domain.SSOCallbackResult{Provider: "okta", Subject: "sub-" + other.String()})
		if !errors.Is(err, ErrReauthWrongIdentity) {
			t.Fatalf("foreign identity: want ErrReauthWrongIdentity, got %v", err)
		}
		// A provider saying it authenticated the user long ago is refused.
		old := time.Now().Add(-time.Hour)
		err = svc.ConfirmSSOReauth(ctx, uid, sid, &domain.SSOCallbackResult{Provider: "okta", Subject: "sub-" + uid.String(), AuthTime: &old})
		if !errors.Is(err, ErrReauthNotFresh) {
			t.Fatalf("stale auth_time: want ErrReauthNotFresh, got %v", err)
		}
		now := time.Now()
		if err := svc.ConfirmSSOReauth(ctx, uid, sid, &domain.SSOCallbackResult{Provider: "okta", Subject: "sub-" + uid.String(), AuthTime: &now}); err != nil {
			t.Fatalf("reauth: %v", err)
		}
		if err := svc.DeleteAccount(ctx, uid, sid, domain.DeleteAccountInput{ConfirmEmail: email}, "203.0.113.5"); err != nil {
			t.Fatalf("delete after reauth: %v", err)
		}
	})

	t.Run("a password account still confirms with its password", func(t *testing.T) {
		email := "pw-" + uuid.NewString()[:8] + "@example.com"
		u, _, err := svc.Register(ctx, domain.CreateUserInput{Email: email, Password: "Str0ng-Passw0rd!", DisplayName: "Pw"})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.DeleteAccount(ctx, u.ID, uuid.Nil, domain.DeleteAccountInput{Password: "nope", ConfirmEmail: email}, "203.0.113.5"); !errors.Is(err, ErrIncorrectPassword) {
			t.Fatalf("want ErrIncorrectPassword, got %v", err)
		}
		if err := svc.DeleteAccount(ctx, u.ID, uuid.Nil, domain.DeleteAccountInput{ConfirmEmail: email}, "203.0.113.5"); !errors.Is(err, ErrPasswordRequired) {
			t.Fatalf("want ErrPasswordRequired, got %v", err)
		}
		if err := svc.DeleteAccount(ctx, u.ID, uuid.Nil, domain.DeleteAccountInput{Password: "Str0ng-Passw0rd!"}, "203.0.113.5"); err != nil {
			t.Fatalf("delete with password: %v", err)
		}
	})
}

func countVerificationTokens(t *testing.T, pool *pgxpool.Pool, userID uuid.UUID) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM email_verification_tokens WHERE user_id = $1`, userID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func waitForTokens(t *testing.T, pool *pgxpool.Pool, userID uuid.UUID, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if countVerificationTokens(t, pool, userID) >= want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected %d verification token(s), have %d", want, countVerificationTokens(t, pool, userID))
}

func TestResendVerificationIntegration(t *testing.T) {
	pool := svcTestPool(t)
	svc := newAccountSvcDB(t, pool, true)
	ctx := context.Background()

	unverified := seedUser(t, pool, "unv-"+uuid.NewString()[:8]+"@example.com")
	var email string
	if err := pool.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, unverified).Scan(&email); err != nil {
		t.Fatal(err)
	}
	if err := svc.ResendVerification(ctx, "  "+email+" "); err != nil {
		t.Fatal(err)
	}
	waitForTokens(t, pool, unverified, 1)

	// Inside the cooldown a second request sends nothing.
	if err := svc.ResendVerification(ctx, email); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if n := countVerificationTokens(t, pool, unverified); n != 1 {
		t.Fatalf("cooldown must hold, got %d tokens", n)
	}
	// After the cooldown a new link is sent.
	mustExec(t, pool, `UPDATE email_verification_tokens SET created_at = NOW() - interval '10 minutes' WHERE user_id = $1`, unverified)
	if err := svc.ResendVerification(ctx, email); err != nil {
		t.Fatal(err)
	}
	waitForTokens(t, pool, unverified, 2)

	// Verified accounts, unknown and malformed addresses: silently nothing.
	verified := seedUser(t, pool, "ver-"+uuid.NewString()[:8]+"@example.com")
	mustExec(t, pool, `UPDATE users SET email_verified = TRUE WHERE id = $1`, verified)
	var vEmail string
	_ = pool.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, verified).Scan(&vEmail)
	for _, addr := range []string{vEmail, "nobody-" + uuid.NewString()[:8] + "@example.com", "not an address"} {
		if err := svc.ResendVerification(ctx, addr); err != nil {
			t.Fatalf("%q: %v", addr, err)
		}
	}
	time.Sleep(200 * time.Millisecond)
	if n := countVerificationTokens(t, pool, verified); n != 0 {
		t.Fatalf("a verified account must not be sent a link, got %d", n)
	}
}

func TestRegisterIntegration_ExistingAddressLooksPending(t *testing.T) {
	pool := svcTestPool(t)
	svc := newAccountSvcDB(t, pool, false)
	ctx := context.Background()
	email := "dup-" + uuid.NewString()[:8] + "@example.com"
	if _, _, err := svc.Register(ctx, domain.CreateUserInput{Email: email, Password: "Str0ng-Passw0rd!", DisplayName: "First"}); err != nil {
		t.Fatal(err)
	}
	_, _, err := svc.Register(ctx, domain.CreateUserInput{Email: email, Password: "Other-Passw0rd!", DisplayName: "Second"})
	if !errors.Is(err, ErrRegistrationPendingVerification) {
		t.Fatalf("want ErrRegistrationPendingVerification, got %v", err)
	}
}

func TestConfirmIdentityIntegration(t *testing.T) {
	pool := svcTestPool(t)
	svc := newAccountSvcDB(t, pool, false)
	ctx := context.Background()

	t.Run("password account: right, wrong and missing password", func(t *testing.T) {
		email := "ci-" + uuid.NewString()[:8] + "@example.com"
		u, _, err := svc.Register(ctx, domain.CreateUserInput{Email: email, Password: "Str0ng-Passw0rd!", DisplayName: "Pw"})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.ConfirmIdentity(ctx, u.ID, uuid.Nil, "Str0ng-Passw0rd!", "203.0.113.5"); err != nil {
			t.Fatalf("right password: %v", err)
		}
		if err := svc.ConfirmIdentity(ctx, u.ID, uuid.Nil, "nope", "203.0.113.5"); !errors.Is(err, ErrIncorrectPassword) {
			t.Fatalf("wrong password: want ErrIncorrectPassword, got %v", err)
		}
		if err := svc.ConfirmIdentity(ctx, u.ID, uuid.Nil, "", "203.0.113.5"); !errors.Is(err, ErrPasswordRequired) {
			t.Fatalf("missing password: want ErrPasswordRequired, got %v", err)
		}
	})

	t.Run("password account with SSO linked still needs its password", func(t *testing.T) {
		email := "cil-" + uuid.NewString()[:8] + "@example.com"
		u, _, err := svc.Register(ctx, domain.CreateUserInput{Email: email, Password: "Str0ng-Passw0rd!", DisplayName: "Pw"})
		if err != nil {
			t.Fatal(err)
		}
		mustExec(t, pool, `UPDATE users SET sso_provider = 'okta' WHERE id = $1`, u.ID)
		sid := uuid.New()
		mustExec(t, pool, `INSERT INTO sessions (id, user_id, refresh_token_hash, token_family, expires_at, authenticated_at)
			VALUES ($1,$2,$3,$4,NOW() + interval '1 day',NOW())`, sid, u.ID, uuid.NewString(), uuid.New())
		if err := svc.ConfirmIdentity(ctx, u.ID, sid, "", "203.0.113.5"); !errors.Is(err, ErrPasswordRequired) {
			t.Fatalf("want ErrPasswordRequired despite a recent sign-in, got %v", err)
		}
	})

	t.Run("passwordless account needs a recent sign-in on this session", func(t *testing.T) {
		uid, sid, _ := seedSSOOnlyUser(t, pool, ago(time.Minute))
		if err := svc.ConfirmIdentity(ctx, uid, sid, "", "203.0.113.5"); err != nil {
			t.Fatalf("recent sign-in: %v", err)
		}
		// A password typed by a passwordless account changes nothing.
		if err := svc.ConfirmIdentity(ctx, uid, uuid.New(), "anything", "203.0.113.5"); !errors.Is(err, ErrReauthRequired) {
			t.Fatalf("other session: want ErrReauthRequired, got %v", err)
		}
		stale, staleSID, _ := seedSSOOnlyUser(t, pool, ago(time.Hour))
		if err := svc.ConfirmIdentity(ctx, stale, staleSID, "", "203.0.113.5"); !errors.Is(err, ErrReauthRequired) {
			t.Fatalf("stale sign-in: want ErrReauthRequired, got %v", err)
		}
	})
}
