package auth

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// A WebSocket is authorized once, at the upgrade, and may then stay open for
// hours: server pings keep it alive with no limit on its lifetime. Signing
// out, changing the password, revoking a session or an API key, deleting the
// account or losing a role must close it too, or a stolen token keeps
// streaming mail long after the account holder thought it was cut off.
//
// The Revalidator re-applies to a live connection the same checks that
// admitted it, against the current state of the account, the sign-in and the
// key. The socket handlers call it on a timer and whenever an AccessChange
// selects them.

// RevokedError reports that the identity a live connection was admitted with
// is no longer valid. Any other error from Revalidate means the check could
// not be completed (the database or Redis is unreachable) and says nothing
// about the identity.
type RevokedError struct{ Reason string }

func (e *RevokedError) Error() string { return e.Reason }

// IsRevoked reports whether err is a *RevokedError.
func IsRevoked(err error) bool {
	var r *RevokedError
	return errors.As(err, &r)
}

func revoked(reason string) error { return &RevokedError{Reason: reason} }

// SessionLiveness answers whether a sign-in still exists: whether the
// refresh-token family has a session that is neither revoked nor expired.
// *postgres.SessionRepo satisfies it.
type SessionLiveness interface {
	FamilyActive(ctx context.Context, userID, family uuid.UUID) (bool, error)
}

// Revalidator re-checks the identity behind a long-lived connection.
type Revalidator struct {
	users       UserRepo
	keys        APIKeyRepo
	revocations SessionRevocationChecker
	sessions    SessionLiveness
	accessTTL   time.Duration
	now         func() time.Time
}

// NewRevalidator returns a Revalidator. revocations and sessions may be nil
// (the corresponding checks are skipped); keys may be nil when API keys are
// not accepted on the connections it guards.
func NewRevalidator(users UserRepo, keys APIKeyRepo, revocations SessionRevocationChecker, sessions SessionLiveness, accessTTL time.Duration) *Revalidator {
	return &Revalidator{
		users: users, keys: keys, revocations: revocations, sessions: sessions,
		accessTTL: accessTTL, now: time.Now,
	}
}

// Revalidate re-applies to uc the checks that admitted it.
//
// For an interactive session (an access token, or the WebSocket ticket it
// bought) these are the middleware's own: the account still exists, and the
// token predates neither a password change, a user-wide revocation nor the
// revocation of its sign-in. Because the revocation marks in Redis expire
// with the access tokens they cut off, while a socket outlives them, the
// sign-in itself must also still be live in the database. A token from
// before sign-ins were tracked (no token family) lapses when it would have
// expired.
//
// For an API key: the presented key still exists under the same hash (a
// rotation retires the old secret), is not revoked, disabled or expired,
// still has a team and scopes, still allows the connection's address, and
// its creator still exists.
//
// It returns a refreshed copy of uc carrying the account's current
// system-admin flag and the key's current scopes and team, for the caller's
// own permission checks, and the time at which the identity lapses on its
// own (zero when it has no fixed end). A *RevokedError means the identity is
// no longer valid; any other error means the check could not be completed.
func (v *Revalidator) Revalidate(ctx context.Context, uc *UserContext) (*UserContext, time.Time, error) {
	if uc == nil || uc.UserID == uuid.Nil {
		return nil, time.Time{}, revoked("unauthorized")
	}
	if uc.IsAPIKey() {
		return v.revalidateAPIKey(ctx, uc)
	}
	return v.revalidateSession(ctx, uc)
}

func (v *Revalidator) revalidateSession(ctx context.Context, uc *UserContext) (*UserContext, time.Time, error) {
	user, err := v.users.GetByID(ctx, uc.UserID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, time.Time{}, revoked("account deleted")
		}
		return nil, time.Time{}, err
	}
	if aerr := checkSessionToken(ctx, user, uc.TokenIssuedAt, uc.TokenFamily, v.revocations); aerr != nil {
		return nil, time.Time{}, revoked(aerr.msg)
	}

	var until time.Time
	if uc.TokenFamily == uuid.Nil {
		// Nothing in the database names this sign-in, so the token's own
		// lifetime is the only bound there is.
		until = uc.TokenIssuedAt.Add(v.accessTTL)
		if !v.now().Before(until) {
			return nil, time.Time{}, revoked("session expired")
		}
	} else if v.sessions != nil {
		live, err := v.sessions.FamilyActive(ctx, user.ID, uc.TokenFamily)
		if err != nil {
			return nil, time.Time{}, err
		}
		if !live {
			return nil, time.Time{}, revoked("session ended")
		}
	}

	fresh := *uc
	fresh.Email = user.Email
	fresh.DisplayName = user.DisplayName
	fresh.IsSystemAdmin = user.IsSystemAdmin
	return &fresh, until, nil
}

func (v *Revalidator) revalidateAPIKey(ctx context.Context, uc *UserContext) (*UserContext, time.Time, error) {
	if v.keys == nil || uc.apiKeyHash == "" {
		return nil, time.Time{}, revoked("invalid API key")
	}
	key, err := v.keys.GetByHash(ctx, uc.apiKeyHash)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			// Deleted, or rotated: the secret this connection presented is
			// no longer a key.
			return nil, time.Time{}, revoked("invalid API key")
		}
		return nil, time.Time{}, err
	}
	if key.ID != uc.APIKeyID {
		return nil, time.Time{}, revoked("invalid API key")
	}
	if aerr := checkAPIKey(key, uc.clientIP, v.now()); aerr != nil {
		return nil, time.Time{}, revoked(aerr.msg)
	}
	user, err := v.users.GetByID(ctx, key.CreatedBy)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, time.Time{}, revoked("API key user not found")
		}
		return nil, time.Time{}, err
	}

	fresh := *uc
	fresh.Email = user.Email
	fresh.DisplayName = user.DisplayName
	fresh.IsSystemAdmin = false // API keys never grant system admin
	fresh.APIKeyScopes = append([]string(nil), key.Scopes...)
	fresh.APIKeyTeamID = key.TeamID
	var until time.Time
	if key.ExpiresAt != nil {
		until = *key.ExpiresAt
	}
	return &fresh, until, nil
}
