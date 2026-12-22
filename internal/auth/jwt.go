package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/config"
)

type Claims struct {
	jwt.RegisteredClaims
	Email         string `json:"email"`
	IsSystemAdmin bool   `json:"is_system_admin"`
	// SessionID ("sid") names the refresh-token session the access token was
	// minted for. It lets a request identify its own session — a password
	// change keeps the caller's session and revokes the rest. Empty on tokens
	// minted before this claim existed.
	SessionID string `json:"sid,omitempty"`
	// Family ("fam") names the refresh-token family (one sign-in on one
	// device, across all its rotations) the token was minted for. Signing out
	// or revoking a session revokes its family, and the middleware rejects
	// tokens of a revoked family without touching the user's other devices.
	// Empty on tokens minted before this claim existed.
	Family string `json:"fam,omitempty"`
	// IssuedAtMs repeats iat with millisecond precision. The registered iat
	// claim is whole seconds, while password_changed_at is stored with
	// microseconds, so a token minted in the same second as a password change
	// compared as "before" it and was rejected — the first request after
	// registering or changing a password failed. Zero on older tokens.
	IssuedAtMs int64 `json:"iat_ms,omitempty"`
}

// IssuedBefore reports whether the token was issued strictly before t. It uses
// the millisecond iat when present and otherwise falls back to comparing whole
// seconds, so a token is never judged older than the instant it was minted.
func (c *Claims) IssuedBefore(t time.Time) bool {
	if c.IssuedAtMs > 0 {
		return c.IssuedAtMs < t.UnixMilli()
	}
	if c.IssuedAt == nil {
		return false
	}
	return c.IssuedAt.Unix() < t.Unix()
}

// IssuedAtTime returns when the token was minted: to the millisecond from
// iat_ms when present, otherwise the whole second of iat, otherwise the zero
// time (which every revocation cut-off treats as older than itself).
func (c *Claims) IssuedAtTime() time.Time {
	switch {
	case c.IssuedAtMs > 0:
		return time.UnixMilli(c.IssuedAtMs)
	case c.IssuedAt != nil:
		return c.IssuedAt.Time
	}
	return time.Time{}
}

// FamilyUUID returns the parsed fam claim, or uuid.Nil when absent/invalid.
func (c *Claims) FamilyUUID() uuid.UUID {
	if c.Family == "" {
		return uuid.Nil
	}
	id, err := uuid.Parse(c.Family)
	if err != nil {
		return uuid.Nil
	}
	return id
}

// SessionUUID returns the parsed sid claim, or uuid.Nil when absent/invalid.
func (c *Claims) SessionUUID() uuid.UUID {
	if c.SessionID == "" {
		return uuid.Nil
	}
	id, err := uuid.Parse(c.SessionID)
	if err != nil {
		return uuid.Nil
	}
	return id
}

type TokenManager struct {
	secret     []byte
	accessTTL  time.Duration
	refreshTTL time.Duration
}

func NewTokenManager(cfg config.JWTConfig) *TokenManager {
	return &TokenManager{
		secret:     []byte(cfg.Secret),
		accessTTL:  cfg.AccessTTL,
		refreshTTL: cfg.RefreshTTL,
	}
}

// GenerateAccessToken mints an access token that is not tied to a session.
// Prefer GenerateSessionAccessToken wherever a session row exists.
func (tm *TokenManager) GenerateAccessToken(userID uuid.UUID, email string, isSystemAdmin bool) (string, error) {
	return tm.GenerateSessionAccessToken(userID, email, isSystemAdmin, uuid.Nil)
}

// GenerateSessionAccessToken mints an access token bound to the given
// refresh-token session (carried in the "sid" claim).
func (tm *TokenManager) GenerateSessionAccessToken(userID uuid.UUID, email string, isSystemAdmin bool, sessionID uuid.UUID) (string, error) {
	return tm.GenerateFamilyAccessToken(userID, email, isSystemAdmin, sessionID, uuid.Nil)
}

// GenerateFamilyAccessToken mints an access token bound to a refresh-token
// session ("sid") and its token family ("fam"), so revoking that one sign-in
// also stops the access tokens minted from it.
func (tm *TokenManager) GenerateFamilyAccessToken(userID uuid.UUID, email string, isSystemAdmin bool, sessionID, family uuid.UUID) (string, error) {
	now := time.Now()
	claims := Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID.String(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(tm.accessTTL)),
		},
		Email:         email,
		IsSystemAdmin: isSystemAdmin,
		IssuedAtMs:    now.UnixMilli(),
	}
	if sessionID != uuid.Nil {
		claims.SessionID = sessionID.String()
	}
	if family != uuid.Nil {
		claims.Family = family.String()
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(tm.secret)
}

func (tm *TokenManager) GenerateRefreshToken() (raw string, hash string, err error) {
	raw = uuid.New().String()
	hash = HashToken(raw)
	return raw, hash, nil
}

func (tm *TokenManager) ValidateAccessToken(tokenStr string) (*Claims, error) {
	token, err := jwt.ParseWithClaims(tokenStr, &Claims{}, func(t *jwt.Token) (interface{}, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return tm.secret, nil
	})
	if err != nil {
		return nil, err
	}

	claims, ok := token.Claims.(*Claims)
	if !ok || !token.Valid {
		return nil, fmt.Errorf("invalid token claims")
	}

	return claims, nil
}

func (tm *TokenManager) AccessTTL() time.Duration  { return tm.accessTTL }
func (tm *TokenManager) RefreshTTL() time.Duration { return tm.refreshTTL }

func HashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}
