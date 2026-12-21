package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// Signing one session out must cut off that session's access tokens and only
// those: another device's tokens (another family) keep working.
func TestMiddleware_FamilyRevocationIsScopedToTheSession(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := NewSessionRevocationCache(rdb, 15*time.Minute)
	tm := NewTokenManager(config.JWTConfig{Secret: "0123456789abcdef0123456789abcdef", AccessTTL: 15 * time.Minute})

	userID := uuid.New()
	laptop, phone := uuid.New(), uuid.New()
	laptopTok, err := tm.GenerateFamilyAccessToken(userID, "u@example.com", false, uuid.New(), laptop)
	if err != nil {
		t.Fatal(err)
	}
	phoneTok, err := tm.GenerateFamilyAccessToken(userID, "u@example.com", false, uuid.New(), phone)
	if err != nil {
		t.Fatal(err)
	}

	var seen *UserContext
	ok := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen = GetUser(r.Context()) })
	strict := Middleware(tm, &stubUserRepo{&domain.User{ID: userID}}, nil, cache)(ok)
	optional := OptionalAuth(tm, cache)(ok)

	call := func(h http.Handler, tok string) (int, *UserContext) {
		seen = nil
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code, seen
	}

	if code, uc := call(strict, laptopTok); code != http.StatusOK || uc == nil || uc.TokenFamily != laptop {
		t.Fatalf("before revocation: %d %+v", code, uc)
	}

	cache.MarkFamilyRevoked(context.Background(), laptop)

	if code, _ := call(strict, laptopTok); code != http.StatusUnauthorized {
		t.Fatalf("revoked family still accepted: %d", code)
	}
	if _, uc := call(optional, laptopTok); uc != nil {
		t.Fatal("optional auth still recognises a revoked family")
	}
	if code, uc := call(strict, phoneTok); code != http.StatusOK || uc == nil || uc.TokenFamily != phone {
		t.Fatalf("another session was cut off: %d", code)
	}
	if _, uc := call(optional, phoneTok); uc == nil {
		t.Fatal("optional auth dropped another session")
	}
}
