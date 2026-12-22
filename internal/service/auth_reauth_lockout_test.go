package service

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// The password re-verification of sensitive actions (change password,
// delete the account, delete an organization) goes through the sign-in
// lockout. loginFixture's lockout allows 3 failures per IP per minute.

const reauthIP = "203.0.113.9"

func changePassword(svc *AuthService, current, ip string) error {
	_, err := svc.ChangePassword(context.Background(), uuid.New(),
		domain.ChangePasswordInput{CurrentPassword: current, NewPassword: "New-Passw0rd!x"}, uuid.Nil, ip, "ua")
	return err
}

func confirmIdentity(svc *AuthService, password, ip string) error {
	return svc.ConfirmIdentity(context.Background(), uuid.New(), uuid.Nil, password, ip)
}

func deleteAccount(svc *AuthService, password, ip string) error {
	return svc.DeleteAccount(context.Background(), uuid.New(), uuid.Nil, domain.DeleteAccountInput{Password: password}, ip)
}

func TestReauth_RepeatedWrongPasswordsLock(t *testing.T) {
	cases := map[string]struct {
		attempt   func(svc *AuthService, password, ip string) error
		wrongErr  error
		checkGood bool
	}{
		"change password":                        {changePassword, ErrCurrentPasswordIncorrect, false},
		"confirm identity (delete organization)": {confirmIdentity, ErrIncorrectPassword, true},
		"delete account":                         {deleteAccount, ErrIncorrectPassword, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			svc := loginFixture(t, hashedRow(t, nil))
			for i := 0; i < 3; i++ {
				if err := tc.attempt(svc, "wrong", reauthIP); !errors.Is(err, tc.wrongErr) {
					t.Fatalf("attempt %d: want %v, got %v", i, tc.wrongErr, err)
				}
			}
			// Locked now: even the right password is refused, without being
			// checked, so a guess made during the lock learns nothing.
			var locked *LockedError
			if err := tc.attempt(svc, loginTestPassword, reauthIP); !errors.As(err, &locked) {
				t.Fatalf("want LockedError after 3 failures, got %v", err)
			}
			if locked.RetryAfter <= 0 {
				t.Fatalf("RetryAfter = %v, want > 0", locked.RetryAfter)
			}
			// The lock is per IP, exactly as for sign-in.
			if tc.checkGood {
				if err := tc.attempt(svc, loginTestPassword, "198.51.100.7"); err != nil {
					t.Fatalf("another IP should not be locked: %v", err)
				}
			}
		})
	}
}

// Re-verification failures and sign-in failures share one count.
func TestReauth_FailuresCountTowardSignInLockout(t *testing.T) {
	svc := loginFixture(t, hashedRow(t, nil))
	_ = confirmIdentity(svc, "wrong", reauthIP)
	_ = changePassword(svc, "wrong", reauthIP)
	_ = login(svc, "user@corp.com", "wrong", reauthIP)

	var locked *LockedError
	if err := login(svc, "user@corp.com", loginTestPassword, reauthIP); !errors.As(err, &locked) {
		t.Fatalf("sign-in should be locked by the re-verification failures, got %v", err)
	}
	if err := confirmIdentity(svc, loginTestPassword, reauthIP); !errors.As(err, &locked) {
		t.Fatalf("re-verification should be locked too, got %v", err)
	}
}

// A sign-in lock also locks re-verification.
func TestReauth_LockedBySignInFailures(t *testing.T) {
	svc := loginFixture(t, hashedRow(t, nil))
	for i := 0; i < 3; i++ {
		_ = login(svc, "user@corp.com", "wrong", reauthIP)
	}
	var locked *LockedError
	if err := changePassword(svc, loginTestPassword, reauthIP); !errors.As(err, &locked) {
		t.Fatalf("want LockedError, got %v", err)
	}
}

// A correct password clears this IP's failures, as a successful sign-in does.
func TestReauth_SuccessResetsFailures(t *testing.T) {
	svc := loginFixture(t, hashedRow(t, nil))
	for i := 0; i < 2; i++ {
		_ = confirmIdentity(svc, "wrong", reauthIP)
	}
	if err := confirmIdentity(svc, loginTestPassword, reauthIP); err != nil {
		t.Fatalf("right password: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := confirmIdentity(svc, "wrong", reauthIP); !errors.Is(err, ErrIncorrectPassword) {
			t.Fatalf("after reset, attempt %d: want ErrIncorrectPassword, got %v", i, err)
		}
	}
	if err := confirmIdentity(svc, loginTestPassword, reauthIP); err != nil {
		t.Fatalf("2 failures after a success must not lock: %v", err)
	}
}

// A missing password is a validation error, not a guess: it neither counts
// nor is refused by the lock.
func TestReauth_MissingPasswordDoesNotCount(t *testing.T) {
	svc := loginFixture(t, hashedRow(t, nil))
	for i := 0; i < 5; i++ {
		if err := confirmIdentity(svc, "", reauthIP); !errors.Is(err, ErrPasswordRequired) {
			t.Fatalf("want ErrPasswordRequired, got %v", err)
		}
	}
	if err := confirmIdentity(svc, loginTestPassword, reauthIP); err != nil {
		t.Fatalf("empty submissions must not lock: %v", err)
	}
}
