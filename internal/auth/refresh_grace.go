package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// RefreshGraceStore remembers, for a few seconds after a refresh token is
// rotated, which refresh token replaced it.
//
// A browser keeps one refresh cookie for all of its tabs. When two tabs load
// at once (or a session is restored) both send that cookie; one request
// rotates it and the other arrives holding a token that is no longer live.
// Refresh answers that second request from the successor session, and with
// this store it can hand back the very same successor token the first request
// received, so both responses set an identical cookie, whatever order they
// arrive in, and no second token chain is ever created.
//
// The successor is stored encrypted under a key derived from the presented
// (old) token, which the server itself never stores: the database keeps only
// SHA-256(token), and the key is a different derivation. Reading Redis alone
// therefore yields nothing usable; only a caller that already holds the old
// token can recover its successor, and only within the grace window.
type RefreshGraceStore struct {
	rdb *redis.Client
}

func NewRefreshGraceStore(rdb *redis.Client) *RefreshGraceStore {
	return &RefreshGraceStore{rdb: rdb}
}

var errGraceMiss = errors.New("no successor recorded")

func graceKey(presented string) string { return "refresh_grace:" + HashToken(presented) }

func graceCipher(presented string) (cipher.AEAD, error) {
	k := sha256.Sum256([]byte("burnerbyte refresh grace v1\x00" + presented))
	block, err := aes.NewCipher(k[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Put records successor as the token that replaced presented, for ttl.
func (s *RefreshGraceStore) Put(ctx context.Context, presented, successor string, ttl time.Duration) error {
	if ttl <= 0 {
		return nil
	}
	aead, err := graceCipher(presented)
	if err != nil {
		return fmt.Errorf("refresh grace cipher: %w", err)
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return fmt.Errorf("refresh grace nonce: %w", err)
	}
	sealed := aead.Seal(nonce, nonce, []byte(successor), []byte(graceKey(presented)))
	return s.rdb.Set(ctx, graceKey(presented), base64.StdEncoding.EncodeToString(sealed), ttl).Err()
}

// Get returns the successor recorded for presented, if any.
func (s *RefreshGraceStore) Get(ctx context.Context, presented string) (string, error) {
	val, err := s.rdb.Get(ctx, graceKey(presented)).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return "", errGraceMiss
		}
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(val)
	if err != nil {
		return "", errGraceMiss
	}
	aead, err := graceCipher(presented)
	if err != nil {
		return "", err
	}
	if len(raw) < aead.NonceSize() {
		return "", errGraceMiss
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], []byte(graceKey(presented)))
	if err != nil {
		return "", errGraceMiss
	}
	return string(plain), nil
}
