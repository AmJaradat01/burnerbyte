package auth

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// SessionRevocationCache lets the auth middleware reject access tokens the
// moment the sessions behind them are revoked, instead of when they expire.
//
// Two scopes exist:
//
//   - User-wide (MarkRevoked): every access token the user holds that was
//     issued before now stops working. Used when every session of the user is
//     revoked at once ("sign out everywhere", an admin revoking a user's
//     sessions, deactivation).
//   - Family (MarkFamilyRevoked): only the access tokens minted from one token
//     family — one sign-in on one device, across all of its refresh
//     rotations — stop working. Used for signing out, revoking a single
//     session, refresh-token reuse and the session limit, so ending one
//     device's session no longer signs the user's other devices out.
type SessionRevocationCache struct {
	rdb *redis.Client
	ttl time.Duration // should match access token TTL
}

func NewSessionRevocationCache(rdb *redis.Client, accessTTL time.Duration) *SessionRevocationCache {
	return &SessionRevocationCache{rdb: rdb, ttl: accessTTL}
}

func (c *SessionRevocationCache) key(userID uuid.UUID) string {
	return fmt.Sprintf("session_revoked_at:%s", userID)
}

func (c *SessionRevocationCache) familyKey(family uuid.UUID) string {
	return fmt.Sprintf("session_family_revoked:%s", family)
}

// MarkRevoked records the current time as the revocation timestamp for a user.
// Access tokens issued before this time will be rejected by the middleware.
func (c *SessionRevocationCache) MarkRevoked(ctx context.Context, userID uuid.UUID) {
	_ = c.rdb.Set(ctx, c.key(userID), strconv.FormatInt(time.Now().Unix(), 10), c.ttl).Err()
}

// RevokedAt returns the Unix timestamp of the last session revocation for a user.
// Returns 0 if no revocation is recorded (or on error).
func (c *SessionRevocationCache) RevokedAt(ctx context.Context, userID uuid.UUID) int64 {
	val, err := c.rdb.Get(ctx, c.key(userID)).Result()
	if err != nil {
		return 0
	}
	ts, err := strconv.ParseInt(val, 10, 64)
	if err != nil {
		return 0
	}
	return ts
}

// MarkFamilyRevoked records that a token family was revoked. A revoked family
// can never mint another access token (its refresh tokens are dead), so the
// mark only has to outlive the access tokens already issued: one access TTL.
func (c *SessionRevocationCache) MarkFamilyRevoked(ctx context.Context, family uuid.UUID) {
	if family == uuid.Nil {
		return
	}
	_ = c.rdb.Set(ctx, c.familyKey(family), "1", c.ttl).Err()
}

// FamilyRevoked reports whether the token family has been revoked. Errors
// (Redis unreachable) read as "not revoked", the same fail-open stance
// RevokedAt takes: the refresh-token check in the database still holds.
func (c *SessionRevocationCache) FamilyRevoked(ctx context.Context, family uuid.UUID) bool {
	if family == uuid.Nil {
		return false
	}
	n, err := c.rdb.Exists(ctx, c.familyKey(family)).Result()
	return err == nil && n > 0
}
