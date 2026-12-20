package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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

func newTestRedis(t *testing.T) *redis.Client {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb
}

func newTestTokenManager() *TokenManager {
	return NewTokenManager(config.JWTConfig{
		Secret:     "test-secret-at-least-thirty-two-characters",
		AccessTTL:  15 * time.Minute,
		RefreshTTL: time.Hour,
	})
}

type fakeAPIKeyRepo struct{ keys map[string]*domain.APIKey }

func (f *fakeAPIKeyRepo) GetByHash(_ context.Context, hash string) (*domain.APIKey, error) {
	if k, ok := f.keys[hash]; ok {
		return k, nil
	}
	return nil, errors.New("not found")
}
func (f *fakeAPIKeyRepo) UpdateLastUsedWithTracking(context.Context, uuid.UUID, string) error {
	return nil
}

func hashKey(raw string) string {
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}

func upgradeRequest(target string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	return req
}

// captureUser runs h and returns the UserContext the inner handler saw.
func captureUser(t *testing.T, mw func(http.Handler) http.Handler, req *http.Request) (*UserContext, *httptest.ResponseRecorder) {
	t.Helper()
	var got *UserContext
	h := mw(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = GetUser(r.Context()) }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return got, rec
}

func TestRedisTicketStore_SingleUseAndProvenance(t *testing.T) {
	store := NewTicketStore(newTestRedis(t), time.Minute)
	ctx := context.Background()
	uid, sid := uuid.New(), uuid.New()
	ticket, err := store.Issue(ctx, TicketGrant{UserID: uid, Purpose: TicketPurposeWebSocket, AuthMethod: AuthMethodJWT, SessionID: sid})
	if err != nil {
		t.Fatal(err)
	}
	if len(ticket) != 64 {
		t.Fatalf("ticket should be 32 random bytes hex-encoded, got %q", ticket)
	}
	g, err := store.Resolve(ctx, ticket)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if g.UserID != uid || g.SessionID != sid || g.AuthMethod != AuthMethodJWT || g.Purpose != TicketPurposeWebSocket {
		t.Fatalf("provenance not preserved: %+v", g)
	}
	if _, err := store.Resolve(ctx, ticket); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("a ticket must be single use, second resolve err = %v", err)
	}
}

func TestRedisTicketStore_RefusesLegacyBareUserIDTickets(t *testing.T) {
	rdb := newTestRedis(t)
	store := NewTicketStore(rdb, time.Minute)
	// The pre-provenance format stored only a user ID; its origin is unknown.
	rdb.Set(context.Background(), "ws_ticket:legacy", uuid.New().String(), time.Minute)
	if _, err := store.Resolve(context.Background(), "legacy"); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("legacy ticket must be refused, got %v", err)
	}
}

// The main middleware must never honour ?ticket=: a ticket used to build a
// scope-free, admin-capable context on any authenticated route.
func TestMiddleware_IgnoresTicketQueryParam(t *testing.T) {
	rdb := newTestRedis(t)
	store := NewTicketStore(rdb, time.Minute)
	uid := uuid.New()
	ticket, _ := store.Issue(context.Background(), TicketGrant{UserID: uid, Purpose: TicketPurposeWebSocket, AuthMethod: AuthMethodJWT})
	repo := &stubUserRepo{user: &domain.User{ID: uid, IsSystemAdmin: true}}

	got, rec := captureUser(t, Middleware(newTestTokenManager(), repo, nil, nil), httptest.NewRequest(http.MethodGet, "/api/v1/admin/users?ticket="+ticket, nil))
	if rec.Code != http.StatusUnauthorized || got != nil {
		t.Fatalf("?ticket= must not authenticate outside WS routes: code=%d ctx=%+v", rec.Code, got)
	}
	// And the ticket was not consumed by the rejected attempt.
	if _, err := store.Resolve(context.Background(), ticket); err != nil {
		t.Fatalf("ticket should remain unconsumed: %v", err)
	}
}

func TestWSMiddleware_RedeemsTicketOnUpgradeOnly(t *testing.T) {
	rdb := newTestRedis(t)
	store := NewTicketStore(rdb, time.Minute)
	uid, sid := uuid.New(), uuid.New()
	repo := &stubUserRepo{user: &domain.User{ID: uid, Email: "u@example.com", IsSystemAdmin: true}}
	mw := WSMiddleware(newTestTokenManager(), repo, nil, nil, store)

	issue := func() string {
		tk, err := store.Issue(context.Background(), TicketGrant{
			UserID: uid, Purpose: TicketPurposeWebSocket, AuthMethod: AuthMethodJWT,
			SessionID: sid, TokenIssuedAt: time.Now(),
		})
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}

	t.Run("valid ticket on upgrade", func(t *testing.T) {
		got, rec := captureUser(t, mw, upgradeRequest("/api/v1/ws/admin-stats?ticket="+issue()))
		if rec.Code != http.StatusOK || got == nil {
			t.Fatalf("expected success, code=%d", rec.Code)
		}
		if got.AuthMethod != AuthMethodWSTicket || got.SessionID != sid || !got.IsSystemAdmin || got.IsAPIKey() {
			t.Fatalf("unexpected ticket context: %+v", got)
		}
	})

	t.Run("plain GET with a ticket is refused", func(t *testing.T) {
		got, rec := captureUser(t, mw, httptest.NewRequest(http.MethodGet, "/api/v1/ws/admin-stats?ticket="+issue(), nil))
		if rec.Code != http.StatusUnauthorized || got != nil {
			t.Fatalf("non-upgrade ticket use must be refused, code=%d", rec.Code)
		}
	})

	t.Run("replay is refused", func(t *testing.T) {
		tk := issue()
		captureUser(t, mw, upgradeRequest("/ws/notifications?ticket="+tk))
		_, rec := captureUser(t, mw, upgradeRequest("/ws/notifications?ticket="+tk))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("replayed ticket accepted: %d", rec.Code)
		}
	})

	t.Run("ticket not minted by a JWT is refused", func(t *testing.T) {
		raw, _ := json.Marshal(TicketGrant{UserID: uid, Purpose: TicketPurposeWebSocket, AuthMethod: AuthMethodAPIKey})
		rdb.Set(context.Background(), "ws_ticket:forged", raw, time.Minute)
		_, rec := captureUser(t, mw, upgradeRequest("/ws/notifications?ticket=forged"))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("API-key provenance ticket accepted: %d", rec.Code)
		}
	})

	t.Run("password changed after the issuing token", func(t *testing.T) {
		tk, _ := store.Issue(context.Background(), TicketGrant{
			UserID: uid, Purpose: TicketPurposeWebSocket, AuthMethod: AuthMethodJWT,
			TokenIssuedAt: time.Now().Add(-time.Minute),
		})
		changed := time.Now()
		r2 := &stubUserRepo{user: &domain.User{ID: uid, PasswordChangedAt: &changed}}
		_, rec := captureUser(t, WSMiddleware(newTestTokenManager(), r2, nil, nil, store), upgradeRequest("/ws/notifications?ticket="+tk))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("ticket outlived a password change: %d", rec.Code)
		}
	})

	t.Run("no ticket falls through to header auth", func(t *testing.T) {
		tm := newTestTokenManager()
		tok, _ := tm.GenerateSessionAccessToken(uid, "u@example.com", false, sid)
		req := upgradeRequest("/ws/notifications")
		req.Header.Set("Authorization", "Bearer "+tok)
		got, rec := captureUser(t, WSMiddleware(tm, repo, nil, nil, store), req)
		if rec.Code != http.StatusOK || got == nil || got.AuthMethod != AuthMethodJWT {
			t.Fatalf("header auth on WS route failed: code=%d ctx=%+v", rec.Code, got)
		}
	})
}

func TestIssueWSTicketHandler_RejectsAPIKeysAndTickets(t *testing.T) {
	store := NewTicketStore(newTestRedis(t), time.Minute)
	h := IssueWSTicketHandler(store)
	uid := uuid.New()

	cases := []struct {
		name string
		uc   *UserContext
		want int
	}{
		{"api key", &UserContext{UserID: uid, AuthMethod: AuthMethodAPIKey, APIKeyScopes: []string{"team.inboxes.view"}, APIKeyTeamID: uuid.New()}, http.StatusForbidden},
		{"legacy api key context (scopes only)", &UserContext{UserID: uid, APIKeyScopes: []string{"team.inboxes.view"}}, http.StatusForbidden},
		{"ticket cannot mint a ticket", &UserContext{UserID: uid, AuthMethod: AuthMethodWSTicket}, http.StatusForbidden},
		{"interactive session", &UserContext{UserID: uid, AuthMethod: AuthMethodJWT, SessionID: uuid.New(), TokenIssuedAt: time.Now()}, http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/ws/ticket", nil)
			req = req.WithContext(context.WithValue(req.Context(), UserContextKey, tc.uc))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tc.want, rec.Body.String())
			}
			if tc.want == http.StatusOK {
				var body map[string]string
				_ = json.Unmarshal(rec.Body.Bytes(), &body)
				g, err := store.Resolve(context.Background(), body["ticket"])
				if err != nil || g.UserID != uid || g.AuthMethod != AuthMethodJWT || g.SessionID != tc.uc.SessionID {
					t.Fatalf("issued ticket lacks provenance: %+v err=%v", g, err)
				}
			}
		})
	}
}

func TestAPIKeyAuth_CarriesTeamAndRejectsScopelessKeys(t *testing.T) {
	creator := uuid.New()
	team := uuid.New()
	good := &domain.APIKey{ID: uuid.New(), TeamID: team, CreatedBy: creator, Scopes: []string{"team.inboxes.view"}, IsActive: true}
	scopeless := &domain.APIKey{ID: uuid.New(), TeamID: team, CreatedBy: creator, Scopes: []string{}, IsActive: true}
	repo := &fakeAPIKeyRepo{keys: map[string]*domain.APIKey{
		hashKey("bb_good"):      good,
		hashKey("bb_scopeless"): scopeless,
	}}
	users := &stubUserRepo{user: &domain.User{ID: creator, IsSystemAdmin: true}}
	mw := Middleware(newTestTokenManager(), users, repo, nil)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer bb_good")
	got, rec := captureUser(t, mw, req)
	if rec.Code != http.StatusOK || got == nil {
		t.Fatalf("valid key rejected: %d", rec.Code)
	}
	if !got.IsAPIKey() || got.APIKeyTeamID != team || got.APIKeyID != good.ID || got.IsSystemAdmin {
		t.Fatalf("API key context must carry its team and never system admin: %+v", got)
	}
	if teamID, ok := APIKeyTeam(context.WithValue(context.Background(), UserContextKey, got)); !ok || teamID != team {
		t.Fatalf("APIKeyTeam = %v,%v", teamID, ok)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer bb_scopeless")
	if _, rec := captureUser(t, mw, req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("a key with no scopes must be refused, got %d", rec.Code)
	}
}

func TestHasScope_SessionVersusKey(t *testing.T) {
	jwt := context.WithValue(context.Background(), UserContextKey, &UserContext{AuthMethod: AuthMethodJWT})
	if !HasScope(jwt, "team.anything") {
		t.Error("sessions are not scope-gated")
	}
	key := context.WithValue(context.Background(), UserContextKey, &UserContext{AuthMethod: AuthMethodAPIKey, APIKeyScopes: []string{}})
	if HasScope(key, "team.inboxes.view") {
		t.Error("a key with an empty scope list must hold no scope")
	}
	if _, ok := APIKeyTeam(jwt); ok {
		t.Error("APIKeyTeam must report false for sessions")
	}
}

// The first access token minted after a password change (or registration,
// which sets password_changed_at) used to be rejected: iat is whole seconds
// while password_changed_at carries microseconds.
func TestJWT_TokenMintedRightAfterPasswordChangeIsAccepted(t *testing.T) {
	tm := newTestTokenManager()
	uid := uuid.New()
	changed := time.Now()
	tok, err := tm.GenerateSessionAccessToken(uid, "u@example.com", false, uuid.New())
	if err != nil {
		t.Fatal(err)
	}
	repo := &stubUserRepo{user: &domain.User{ID: uid, PasswordChangedAt: &changed}}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	got, rec := captureUser(t, Middleware(tm, repo, nil, nil), req)
	if rec.Code != http.StatusOK || got == nil {
		t.Fatalf("fresh token rejected after password change: %d %s", rec.Code, rec.Body.String())
	}
	if got.SessionID == uuid.Nil {
		t.Error("sid claim should populate UserContext.SessionID")
	}

	// A token minted before the change is still rejected.
	later := time.Now().Add(2 * time.Second)
	repo.user.PasswordChangedAt = &later
	_, rec = captureUser(t, Middleware(tm, repo, nil, nil), req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("token older than the password change accepted: %d", rec.Code)
	}
}

func TestClaimsIssuedBefore(t *testing.T) {
	base := time.Date(2026, 1, 1, 12, 0, 0, 500_000_000, time.UTC)
	c := &Claims{IssuedAtMs: base.UnixMilli()}
	if c.IssuedBefore(base) {
		t.Error("a token is not issued before its own instant")
	}
	if !c.IssuedBefore(base.Add(time.Millisecond)) {
		t.Error("ms precision lost")
	}
	// Legacy whole-second token compared at second precision.
	legacy := &Claims{}
	legacy.IssuedAt = nil
	if legacy.IssuedBefore(base) {
		t.Error("missing iat must not be treated as old")
	}
}
