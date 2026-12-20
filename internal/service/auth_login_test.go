package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

const loginTestPassword = "Correct-Horse-9"

// loginFixture serves one account (or none) to Login and a real lockout on
// miniredis.
func loginFixture(t *testing.T, row func() *mockRow) *AuthService {
	t.Helper()
	db := &mockDBTX{
		queryRowHandler: func(sql string, args ...any) pgx.Row {
			switch {
			case strings.Contains(sql, "FROM users"):
				if row == nil {
					return &mockRow{err: pgx.ErrNoRows}
				}
				return row()
			case strings.Contains(sql, "enforce_sso"):
				return &mockRow{values: []any{false}}
			case strings.Contains(sql, "COUNT(*)"):
				return &mockRow{values: []any{0}}
			}
			return &mockRow{err: pgx.ErrNoRows}
		},
	}
	cfg := testJWTConfig()
	cfg.Password = config.PasswordConfig{BcryptCost: 4}
	svc, _ := newSessionTestService(db, cfg)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	svc.lockout = auth.NewLockout(rdb, 3, time.Minute)
	return svc
}

func hashedRow(t *testing.T, lock *string) func() *mockRow {
	t.Helper()
	hash, err := auth.HashPassword(loginTestPassword, config.PasswordConfig{BcryptCost: 4})
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	return func() *mockRow { return userScanRow(id, "user@corp.com", &hash, lock) }
}

func login(svc *AuthService, email, password, ip string) error {
	_, _, err := svc.Login(context.Background(), domain.LoginInput{Email: email, Password: password}, ip, "ua")
	return err
}

// Unknown address, SSO-only account, auth-method-locked account and wrong
// password must be indistinguishable to someone without the password.
func TestLogin_FailuresAreIndistinguishable(t *testing.T) {
	sso := "sso"
	cases := map[string]func() *mockRow{
		"unknown address":        nil,
		"wrong password":         hashedRow(t, nil),
		"locked to SSO":          hashedRow(t, &sso),
		"no password (SSO-only)": func() *mockRow { return userScanRow(uuid.New(), "user@corp.com", nil, nil) },
	}
	for name, row := range cases {
		t.Run(name, func(t *testing.T) {
			svc := loginFixture(t, row)
			err := login(svc, "user@corp.com", "wrong-password", "203.0.113.9")
			if !errors.Is(err, ErrInvalidCredentials) {
				t.Fatalf("want ErrInvalidCredentials, got %v", err)
			}
		})
	}
}

// Account properties are disclosed only with the correct password.
func TestLogin_AuthMethodLockRevealedOnlyAfterCorrectPassword(t *testing.T) {
	sso := "sso"
	svc := loginFixture(t, hashedRow(t, &sso))
	err := login(svc, "user@corp.com", loginTestPassword, "203.0.113.9")
	if err == nil || !strings.Contains(err.Error(), "locked to SSO") {
		t.Fatalf("correct password should reveal the auth-method lock, got %v", err)
	}
}

func TestLogin_UnknownAddressIsThrottledLikeARealOne(t *testing.T) {
	for name, row := range map[string]func() *mockRow{"unknown": nil, "existing": hashedRow(t, nil)} {
		t.Run(name, func(t *testing.T) {
			svc := loginFixture(t, row)
			for i := 0; i < 3; i++ {
				_ = login(svc, "user@corp.com", "wrong", "203.0.113.9")
			}
			var locked *LockedError
			if err := login(svc, "user@corp.com", "wrong", "203.0.113.9"); !errors.As(err, &locked) {
				t.Fatalf("want LockedError after 3 failures, got %v", err)
			}
		})
	}
}

// Another IP's failures do not lock the owner out.
func TestLogin_LockIsPerIP(t *testing.T) {
	svc := loginFixture(t, hashedRow(t, nil))
	for i := 0; i < 3; i++ {
		_ = login(svc, "user@corp.com", "wrong", "203.0.113.9")
	}
	if err := login(svc, "user@corp.com", loginTestPassword, "198.51.100.7"); err != nil {
		t.Fatalf("owner on a different IP should still sign in: %v", err)
	}
}
