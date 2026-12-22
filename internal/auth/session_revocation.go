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
//
// Both marks only need to outlive the access tokens they cut off, so they
// expire after one access-token TTL. Live WebSockets outlive that, which is
// why their periodic re-validation (Revalidator) also asks the database
// whether the sign-in still exists. Every mark is also announced through the
// AccessNotifier, when one is set, so open sockets re-validate at once.
type SessionRevocationCache struct {
	rdb      *redis.Client
	ttl      time.Duration // should match access token TTL
	notifier AccessNotifier
}

func NewSessionRevocationCache(rdb *redis.Client, accessTTL time.Duration) *SessionRevocationCache {
	return &SessionRevocationCache{rdb: rdb, ttl: accessTTL}
}

// SetAccessNotifier makes every revocation recorded here also announce an
// AccessChange, so live connections of the user or sign-in close at once.
func (c *SessionRevocationCache) SetAccessNotifier(n AccessNotifier) {
	c.notifier = n
}

func (c *SessionRevocationCache) key(userID uuid.UUID) string {
	return fmt.Sprintf("session_revoked_at:%s", userID)
}

func (c *SessionRevocationCache) familyKey(family uuid.UUID) string {
	return fmt.Sprintf("session_family_revoked:%s", family)
}

// MarkRevoked records the current time, in milliseconds, as the user-wide
// revocation cut-off. Access tokens issued at or before it are rejected by
// the middleware.
func (c *SessionRevocationCache) MarkRevoked(ctx context.Context, userID uuid.UUID) {
	_ = c.rdb.Set(ctx, c.key(userID), strconv.FormatInt(time.Now().UnixMilli(), 10), c.ttl).Err()
	if c.notifier != nil {
		c.notifier.AccessChanged(ctx, AccessChange{UserID: userID})
	}
}

// legacySecondsCutoff separates cut-offs written in whole seconds (before
// they were kept in milliseconds) from millisecond ones: a seconds value for
// any date this software runs at is far below it, a milliseconds value far
// above.
const legacySecondsCutoff = 100_000_000_000

// RevokedAt returns the user's last user-wide session revocation, or the zero
// time if none is recorded (or on error). A value stored in whole seconds by
// an earlier version is read as the end of that second, so the tokens it was
// meant to cut off stay cut off.
func (c *SessionRevocationCache) RevokedAt(ctx context.Context, userID uuid.UUID) time.Time {
	val, err := c.rdb.Get(ctx, c.key(userID)).Result()
	if err != nil {
		return time.Time{}
	}
	ts, err := strconv.ParseInt(val, 10, 64)
	if err != nil || ts <= 0 {
		return time.Time{}
	}
	if ts < legacySecondsCutoff {
		return time.UnixMilli(ts*1000 + 999)
	}
	return time.UnixMilli(ts)
}

// MarkFamilyRevoked records that a token family was revoked. A revoked family
// can never mint another access token (its refresh tokens are dead), so the
// mark only has to outlive the access tokens already issued: one access TTL.
func (c *SessionRevocationCache) MarkFamilyRevoked(ctx context.Context, family uuid.UUID) {
	if family == uuid.Nil {
		return
	}
	_ = c.rdb.Set(ctx, c.familyKey(family), "1", c.ttl).Err()
	if c.notifier != nil {
		c.notifier.AccessChanged(ctx, AccessChange{Family: family})
	}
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
