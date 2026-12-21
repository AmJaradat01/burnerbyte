package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

var ErrSSOCodeInvalid = errors.New("invalid or expired SSO code")

type SSOCodeData struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	UserID       string `json:"user_id"`
	// BindingHash is the SHA-256 of the login-binding cookie set in the
	// browser that completed the SSO callback. The exchange must present the
	// same cookie, so a code lifted from that browser and planted in someone
	// else's (login CSRF) is refused.
	BindingHash string `json:"binding_hash,omitempty"`
}

type SSOCodeStore struct {
	rdb *redis.Client
	ttl time.Duration
}

func NewSSOCodeStore(rdb *redis.Client, ttl time.Duration) *SSOCodeStore {
	return &SSOCodeStore{rdb: rdb, ttl: ttl}
}

func (s *SSOCodeStore) Store(ctx context.Context, code string, accessToken, refreshToken string, userID uuid.UUID, bindingHash string) error {
	data, err := json.Marshal(SSOCodeData{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		UserID:       userID.String(),
		BindingHash:  bindingHash,
	})
	if err != nil {
		return fmt.Errorf("marshal sso code data: %w", err)
	}
	return s.rdb.Set(ctx, "sso_code:"+code, data, s.ttl).Err()
}

// Exchange redeems a code (single use). bindingHash is the hash of the
// login-binding cookie the redeeming browser presented; it must match the one
// recorded with the code. The code is consumed either way, so a mismatched
// attempt cannot be retried.
func (s *SSOCodeStore) Exchange(ctx context.Context, code, bindingHash string) (*SSOCodeData, error) {
	key := "sso_code:" + code
	val, err := s.rdb.GetDel(ctx, key).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, ErrSSOCodeInvalid
		}
		return nil, fmt.Errorf("exchange sso code: %w", err)
	}
	var d SSOCodeData
	if err := json.Unmarshal([]byte(val), &d); err != nil {
		return nil, fmt.Errorf("unmarshal sso code data: %w", err)
	}
	if !BindingMatches(d.BindingHash, bindingHash) {
		return nil, ErrSSOCodeInvalid
	}
	return &d, nil
}

// BindingMatches reports whether a presented login-binding hash matches the
// recorded one. An unrecorded binding never matches: every browser hand-off
// is bound when it is created.
func BindingMatches(recorded, presented string) bool {
	return recorded != "" && subtle.ConstantTimeCompare([]byte(recorded), []byte(presented)) == 1
}
