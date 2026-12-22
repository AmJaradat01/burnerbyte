package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// A token minted in the same second as "sign out everywhere", but before it,
// survived: the cut-off was compared in whole seconds.
func TestRevokedBy_MillisecondPrecision(t *testing.T) {
	cut := time.Date(2026, 6, 1, 12, 0, 0, 700_000_000, time.UTC)
	cases := []struct {
		name     string
		issuedAt time.Time
		want     bool
	}{
		{"earlier in the same second", cut.Add(-500 * time.Millisecond), true},
		{"same millisecond", cut.Add(300 * time.Microsecond), true},
		{"next millisecond", cut.Add(time.Millisecond), false},
		{"a second later", cut.Add(time.Second), false},
	}
	for _, c := range cases {
		if got := RevokedBy(c.issuedAt, cut); got != c.want {
			t.Errorf("%s: RevokedBy = %v, want %v", c.name, got, c.want)
		}
	}
	if RevokedBy(cut, time.Time{}) {
		t.Error("no cut-off recorded must not revoke anything")
	}
}

func TestSessionRevocationCache_StoresMillisecondsAndReadsLegacySeconds(t *testing.T) {
	rdb := newTestRedis(t)
	c := NewSessionRevocationCache(rdb, time.Minute)
	uid := uuid.New()
	ctx := context.Background()

	if !c.RevokedAt(ctx, uid).IsZero() {
		t.Fatal("no revocation must read as zero")
	}
	before := time.Now().UnixMilli()
	c.MarkRevoked(ctx, uid)
	got := c.RevokedAt(ctx, uid).UnixMilli()
	if got < before || got > time.Now().UnixMilli() {
		t.Fatalf("cut-off %d not in [%d, now]", got, before)
	}

	// A whole-second value written by an earlier version covers that whole
	// second.
	sec := time.Now().Unix()
	rdb.Set(ctx, c.key(uid), strconv.FormatInt(sec, 10), time.Minute)
	if want := sec*1000 + 999; c.RevokedAt(ctx, uid).UnixMilli() != want {
		t.Fatalf("legacy seconds read as %d, want %d", c.RevokedAt(ctx, uid).UnixMilli(), want)
	}
}

type recordingNotifier struct{ changes []AccessChange }

func (r *recordingNotifier) AccessChanged(_ context.Context, c AccessChange) {
	r.changes = append(r.changes, c)
}

func TestSessionRevocationCache_AnnouncesRevocations(t *testing.T) {
	c := NewSessionRevocationCache(newTestRedis(t), time.Minute)
	n := &recordingNotifier{}
	c.SetAccessNotifier(n)
	uid, fam := uuid.New(), uuid.New()
	c.MarkRevoked(context.Background(), uid)
	c.MarkFamilyRevoked(context.Background(), fam)
	c.MarkFamilyRevoked(context.Background(), uuid.Nil) // ignored
	if len(n.changes) != 2 || n.changes[0].UserID != uid || n.changes[1].Family != fam {
		t.Fatalf("announcements = %+v", n.changes)
	}
}

// The HTTP middleware and the ticket redemption both reject a token minted
// in the same second as, but before, sign-out-everywhere.
func TestMiddleware_RejectsTokenFromTheSameSecondAsSignOutEverywhere(t *testing.T) {
	rdb := newTestRedis(t)
	cache := NewSessionRevocationCache(rdb, 15*time.Minute)
	tm := newTestTokenManager()
	uid, fam := uuid.New(), uuid.New()
	repo := &stubUserRepo{user: &domain.User{ID: uid}}

	tok, err := tm.GenerateFamilyAccessToken(uid, "u@example.com", false, uuid.New(), fam)
	if err != nil {
		t.Fatal(err)
	}
	claims, _ := tm.ValidateAccessToken(tok)
	// Sign-out-everywhere a few milliseconds later, in the same second.
	cut := time.UnixMilli(claims.IssuedAtMs + 3)
	rdb.Set(context.Background(), cache.key(uid), strconv.FormatInt(cut.UnixMilli(), 10), time.Minute)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	if _, rec := captureUser(t, Middleware(tm, repo, nil, cache), req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("token minted before the cut-off accepted: %d", rec.Code)
	}
	if got, _ := captureUser(t, OptionalAuth(tm, cache), req); got != nil {
		t.Fatal("optional auth accepted a revoked token")
	}

	store := NewTicketStore(rdb, time.Minute)
	ticket, _ := store.Issue(context.Background(), TicketGrant{
		UserID: uid, Purpose: TicketPurposeWebSocket, AuthMethod: AuthMethodJWT,
		TokenFamily: fam, TokenIssuedAt: claims.IssuedAtTime(),
	})
	if _, rec := captureUser(t, WSMiddleware(tm, repo, nil, cache, store), upgradeRequest("/ws/notifications?ticket="+ticket)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("ticket bought before the cut-off redeemed: %d", rec.Code)
	}

	// A token minted after the cut-off works.
	time.Sleep(5 * time.Millisecond)
	fresh, _ := tm.GenerateFamilyAccessToken(uid, "u@example.com", false, uuid.New(), uuid.New())
	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	req2.Header.Set("Authorization", "Bearer "+fresh)
	if _, rec := captureUser(t, Middleware(tm, repo, nil, cache), req2); rec.Code != http.StatusOK {
		t.Fatalf("token minted after the cut-off rejected: %d", rec.Code)
	}
}

// ── Revalidator ──

type mutableUserRepo struct {
	user *domain.User
	err  error
}

func (m *mutableUserRepo) GetByID(context.Context, uuid.UUID) (*domain.User, error) {
	if m.err != nil {
		return nil, m.err
	}
	u := *m.user
	return &u, nil
}

type fakeLiveness struct {
	live bool
	err  error
}

func (f *fakeLiveness) FamilyActive(context.Context, uuid.UUID, uuid.UUID) (bool, error) {
	return f.live, f.err
}

type notFoundKeyRepo struct{ fakeAPIKeyRepo }

func (r *notFoundKeyRepo) GetByHash(ctx context.Context, hash string) (*domain.APIKey, error) {
	k, err := r.fakeAPIKeyRepo.GetByHash(ctx, hash)
	if err != nil {
		return nil, postgres.ErrNotFound
	}
	return k, nil
}

func TestRevalidator_Session(t *testing.T) {
	rdb := newTestRedis(t)
	cache := NewSessionRevocationCache(rdb, time.Minute)
	uid, fam := uuid.New(), uuid.New()
	users := &mutableUserRepo{user: &domain.User{ID: uid, Email: "u@example.com", IsSystemAdmin: true}}
	live := &fakeLiveness{live: true}
	v := NewRevalidator(users, nil, cache, live, 15*time.Minute)
	issued := time.Now().Add(-time.Minute)
	uc := &UserContext{UserID: uid, AuthMethod: AuthMethodWSTicket, TokenFamily: fam, TokenIssuedAt: issued}
	ctx := context.Background()

	fresh, until, err := v.Revalidate(ctx, uc)
	if err != nil || !fresh.IsSystemAdmin || !until.IsZero() {
		t.Fatalf("valid session: %+v %v %v", fresh, until, err)
	}

	users.user.IsSystemAdmin = false
	if fresh, _, _ := v.Revalidate(ctx, uc); fresh.IsSystemAdmin {
		t.Fatal("the system-admin flag must come from the current row")
	}

	t.Run("sign-in ended in the database", func(t *testing.T) {
		live.live = false
		defer func() { live.live = true }()
		if _, _, err := v.Revalidate(ctx, uc); !IsRevoked(err) {
			t.Fatalf("want revoked, got %v", err)
		}
	})
	t.Run("liveness unknown is not a revocation", func(t *testing.T) {
		live.err = errors.New("db down")
		defer func() { live.err = nil }()
		if _, _, err := v.Revalidate(ctx, uc); err == nil || IsRevoked(err) {
			t.Fatalf("want a transient error, got %v", err)
		}
	})
	t.Run("family revoked", func(t *testing.T) {
		cache.MarkFamilyRevoked(ctx, fam)
		defer rdb.Del(ctx, cache.familyKey(fam))
		if _, _, err := v.Revalidate(ctx, uc); !IsRevoked(err) {
			t.Fatalf("want revoked, got %v", err)
		}
	})
	t.Run("sign out everywhere", func(t *testing.T) {
		cache.MarkRevoked(ctx, uid)
		defer rdb.Del(ctx, cache.key(uid))
		if _, _, err := v.Revalidate(ctx, uc); !IsRevoked(err) {
			t.Fatalf("want revoked, got %v", err)
		}
	})
	t.Run("password changed", func(t *testing.T) {
		now := time.Now()
		users.user.PasswordChangedAt = &now
		defer func() { users.user.PasswordChangedAt = nil }()
		if _, _, err := v.Revalidate(ctx, uc); !IsRevoked(err) {
			t.Fatalf("want revoked, got %v", err)
		}
	})
	t.Run("account deleted", func(t *testing.T) {
		users.err = postgres.ErrNotFound
		defer func() { users.err = nil }()
		if _, _, err := v.Revalidate(ctx, uc); !IsRevoked(err) {
			t.Fatalf("want revoked, got %v", err)
		}
	})
	t.Run("account lookup failing is not a revocation", func(t *testing.T) {
		users.err = errors.New("db down")
		defer func() { users.err = nil }()
		if _, _, err := v.Revalidate(ctx, uc); err == nil || IsRevoked(err) {
			t.Fatalf("want a transient error, got %v", err)
		}
	})
	t.Run("a token without a family lapses with the token", func(t *testing.T) {
		legacy := &UserContext{UserID: uid, AuthMethod: AuthMethodJWT, TokenIssuedAt: issued}
		_, until, err := v.Revalidate(ctx, legacy)
		if err != nil || !until.Equal(issued.Add(15*time.Minute)) {
			t.Fatalf("until=%v err=%v", until, err)
		}
		legacy.TokenIssuedAt = time.Now().Add(-16 * time.Minute)
		if _, _, err := v.Revalidate(ctx, legacy); !IsRevoked(err) {
			t.Fatalf("expired legacy token: %v", err)
		}
	})
}

func TestRevalidator_APIKey(t *testing.T) {
	uid, teamID, keyID := uuid.New(), uuid.New(), uuid.New()
	raw := "bb_revalidate"
	exp := time.Now().Add(time.Hour)
	key := &domain.APIKey{ID: keyID, TeamID: teamID, CreatedBy: uid, IsActive: true,
		Scopes: []string{"team.inboxes.view", "team.emails.view"}, ExpiresAt: &exp}
	keys := &notFoundKeyRepo{fakeAPIKeyRepo{keys: map[string]*domain.APIKey{hashKey(raw): key}}}
	users := &mutableUserRepo{user: &domain.User{ID: uid, IsSystemAdmin: true}}
	v := NewRevalidator(users, keys, nil, nil, 15*time.Minute)

	// Admit the key through the middleware, as a socket would be.
	req := upgradeRequest("/ws/inboxes/x")
	req.Header.Set("Authorization", "Bearer "+raw)
	uc, rec := captureUser(t, Middleware(newTestTokenManager(), users, keys, nil), req)
	if rec.Code != http.StatusOK || uc == nil {
		t.Fatalf("key not admitted: %d", rec.Code)
	}
	ctx := context.Background()

	fresh, until, err := v.Revalidate(ctx, uc)
	if err != nil || fresh.IsSystemAdmin || !until.Equal(exp) || fresh.APIKeyTeamID != teamID {
		t.Fatalf("valid key: %+v until=%v err=%v", fresh, until, err)
	}

	key.Scopes = []string{"team.inboxes.view"}
	if fresh, _, _ := v.Revalidate(ctx, uc); len(fresh.APIKeyScopes) != 1 {
		t.Fatalf("scopes must be the key's current ones: %v", fresh.APIKeyScopes)
	}

	mutations := map[string]func() func(){
		"revoked": func() func() {
			now := time.Now()
			key.RevokedAt = &now
			return func() { key.RevokedAt = nil }
		},
		"disabled": func() func() {
			key.IsActive = false
			return func() { key.IsActive = true }
		},
		"expired": func() func() {
			past := time.Now().Add(-time.Second)
			key.ExpiresAt = &past
			return func() { key.ExpiresAt = &exp }
		},
		"address no longer allowed": func() func() {
			key.AllowedIPs = []string{"203.0.113.9"}
			return func() { key.AllowedIPs = nil }
		},
		"rotated": func() func() {
			delete(keys.keys, hashKey(raw))
			keys.keys[hashKey("bb_rotated")] = key
			return func() { keys.keys[hashKey(raw)] = key }
		},
		"creator deleted": func() func() {
			users.err = postgres.ErrNotFound
			return func() { users.err = nil }
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			undo := mutate()
			defer undo()
			if _, _, err := v.Revalidate(ctx, uc); !IsRevoked(err) {
				t.Fatalf("want revoked, got %v", err)
			}
		})
	}
}
