package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// fakeRevocations records MarkRevoked and MarkFamilyRevoked calls.
type fakeRevocations struct {
	mu       sync.Mutex
	users    []uuid.UUID
	families []uuid.UUID
}

func (f *fakeRevocations) MarkRevoked(_ context.Context, userID uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users = append(f.users, userID)
}

func (f *fakeRevocations) MarkFamilyRevoked(_ context.Context, family uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.families = append(f.families, family)
}

func (f *fakeRevocations) marked(userID uuid.UUID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, u := range f.users {
		if u == userID {
			return true
		}
	}
	return false
}

func (f *fakeRevocations) familyMarked(family uuid.UUID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.families {
		if x == family {
			return true
		}
	}
	return false
}

func testJWTConfig() *config.Config {
	return &config.Config{JWT: config.JWTConfig{
		Secret:     "test-secret-key-at-least-32-bytes-long!!",
		AccessTTL:  15 * time.Minute,
		RefreshTTL: 7 * 24 * time.Hour,
	}}
}

func newSessionTestService(db *mockDBTX, cfg *config.Config) (*AuthService, *fakeRevocations) {
	svc := NewAuthService(
		db, postgres.NewUserRepo(db), postgres.NewSessionRepo(db),
		nil, nil, nil, nil, nil, nil, nil,
		auth.NewTokenManager(cfg.JWT), nil, nil, cfg, nil, nil, nil,
	)
	rev := &fakeRevocations{}
	svc.revocationCache = rev
	return svc, rev
}

// authUserRow is userScanRow with control over email_verified and the password
// hash.
func authUserRow(id uuid.UUID, email string, hash *string, verified bool) *mockRow {
	row := userScanRow(id, email, hash, nil)
	row.values[7] = verified
	return row
}

func sessionRow(sessionID, userID, family uuid.UUID, revoked bool, provider *string) *mockRow {
	row := logoutSessionRow(sessionID, userID, family, revoked)
	if provider != nil {
		row.values[10] = provider
	} else {
		var nilStr *string
		row.values[10] = nilStr
	}
	return row
}

// Two refreshes of the same token race and the loser does not qualify for
// the grace window (grace disabled here): it must be treated as reuse — the
// family revoked and the revocation published — instead of minting a second,
// parallel token chain.
func TestRefresh_ConcurrentRotationLoserIsTreatedAsReuse(t *testing.T) {
	sessionID, userID, family := uuid.New(), uuid.New(), uuid.New()
	var familyRevoked, sessionCreated bool

	db := &mockDBTX{
		queryRowHandler: func(sql string, args ...any) pgx.Row {
			switch {
			case strings.Contains(sql, "FROM sessions WHERE refresh_token_hash"):
				return sessionRow(sessionID, userID, family, false, nil)
			case strings.Contains(sql, "FROM users"):
				return authUserRow(userID, "u@corp.com", nil, true)
			}
			return &mockRow{err: pgx.ErrNoRows}
		},
		execHandler: func(sql string, args ...any) (pgconn.CommandTag, error) {
			switch {
			case strings.Contains(sql, "WHERE id = $1 AND revoked = FALSE"):
				return pgconn.NewCommandTag("UPDATE 0"), nil // the other request won
			case strings.Contains(sql, "token_family = $1"):
				familyRevoked = true
			case strings.Contains(sql, "INSERT INTO sessions"):
				sessionCreated = true
			}
			return pgconn.NewCommandTag("UPDATE 1"), nil
		},
	}
	svc, rev := newSessionTestService(db, testJWTConfig())

	tp, err := svc.Refresh(context.Background(), "raw", "1.2.3.4", "ua")
	if !errors.Is(err, ErrRefreshTokenReused) || tp != nil {
		t.Fatalf("losing concurrent refresh must fail as reuse, got tp=%v err=%v", tp, err)
	}
	if !familyRevoked || sessionCreated {
		t.Fatalf("family revoked=%v, new session created=%v", familyRevoked, sessionCreated)
	}
	if !rev.familyMarked(family) {
		t.Fatal("reuse must publish a family revocation so already-minted access tokens die")
	}
	if rev.marked(userID) {
		t.Fatal("reuse of one sign-in's token must not cut off the user's other sign-ins")
	}
}

func TestRefresh_ReplayOfRevokedTokenPublishesRevocation(t *testing.T) {
	sessionID, userID, family := uuid.New(), uuid.New(), uuid.New()
	db := &mockDBTX{
		queryRowHandler: func(sql string, args ...any) pgx.Row {
			if strings.Contains(sql, "FROM sessions WHERE refresh_token_hash") {
				return sessionRow(sessionID, userID, family, true, nil)
			}
			return &mockRow{err: pgx.ErrNoRows}
		},
	}
	svc, rev := newSessionTestService(db, testJWTConfig())
	if _, err := svc.Refresh(context.Background(), "raw", "1.2.3.4", "ua"); !errors.Is(err, ErrRefreshTokenReused) {
		t.Fatalf("expected reuse error, got %v", err)
	}
	if !rev.familyMarked(family) {
		t.Fatal("RevokeByFamily on reuse must be paired with MarkFamilyRevoked")
	}
}

func TestRefresh_RotatesAndBindsSessionID(t *testing.T) {
	sessionID, userID, family := uuid.New(), uuid.New(), uuid.New()
	authAt := time.Now().Add(-time.Hour)
	var newSessionID uuid.UUID
	var carriedAuthAt *time.Time
	var rotatedTo uuid.UUID
	db := &mockDBTX{
		queryRowHandler: func(sql string, args ...any) pgx.Row {
			switch {
			case strings.Contains(sql, "FROM sessions WHERE refresh_token_hash"):
				row := sessionRow(sessionID, userID, family, false, nil)
				row.values[13] = &authAt
				return row
			case strings.Contains(sql, "FROM users"):
				return authUserRow(userID, "u@corp.com", nil, true)
			}
			return &mockRow{err: pgx.ErrNoRows}
		},
		execHandler: func(sql string, args ...any) (pgconn.CommandTag, error) {
			switch {
			case strings.Contains(sql, "rotated_at = NOW()"):
				rotatedTo = args[1].(uuid.UUID)
			case strings.Contains(sql, "INSERT INTO sessions"):
				newSessionID = args[0].(uuid.UUID)
				if args[3].(uuid.UUID) != family {
					t.Errorf("rotated session must stay in the family")
				}
				carriedAuthAt, _ = args[8].(*time.Time)
			}
			return pgconn.NewCommandTag("UPDATE 1"), nil
		},
	}
	cfg := testJWTConfig()
	svc, _ := newSessionTestService(db, cfg)
	tp, err := svc.Refresh(context.Background(), "raw", "1.2.3.4", "ua")
	if err != nil {
		t.Fatal(err)
	}
	claims, err := auth.NewTokenManager(cfg.JWT).ValidateAccessToken(tp.AccessToken)
	if err != nil || claims.SessionUUID() != newSessionID || newSessionID == uuid.Nil {
		t.Fatalf("access token sid %v must name the new session %v (err %v)", claims.SessionUUID(), newSessionID, err)
	}
	if claims.FamilyUUID() != family {
		t.Fatalf("access token fam %v must name the family %v", claims.FamilyUUID(), family)
	}
	if rotatedTo != newSessionID {
		t.Fatalf("the retired session must point at its successor: %v != %v", rotatedTo, newSessionID)
	}
	if carriedAuthAt == nil || !carriedAuthAt.Equal(authAt) {
		t.Fatalf("a refresh must carry the sign-in time forward, got %v", carriedAuthAt)
	}
	if !db.committed {
		t.Fatal("rotation must commit")
	}
}

// graceDB serves a rotated session (rotatedAgo in the past, replaced by
// successorID) and its successor, recorded from successorIP / "ua".
type graceFixture struct {
	sessionID, successorID, userID, family uuid.UUID
	successorHash                          string
	successorRevoked                       bool
	successorIP                            string
	rotatedAgo                             time.Duration
	familyRevoked, sessionCreated          bool
}

func (g *graceFixture) db(t *testing.T) *mockDBTX {
	t.Helper()
	return &mockDBTX{
		queryRowHandler: func(sql string, args ...any) pgx.Row {
			switch {
			case strings.Contains(sql, "FROM sessions WHERE refresh_token_hash"):
				row := sessionRow(g.sessionID, g.userID, g.family, true, nil)
				rotatedAt := time.Now().Add(-g.rotatedAgo)
				row.values[11] = &rotatedAt
				row.values[12] = &g.successorID
				return row
			case strings.Contains(sql, "FROM sessions WHERE id = $1") && args[0].(uuid.UUID) == g.successorID:
				row := sessionRow(g.successorID, g.userID, g.family, g.successorRevoked, nil)
				ip, ua := g.successorIP, "ua"
				row.values[2] = g.successorHash
				row.values[4] = &ip
				row.values[5] = &ua
				return row
			case strings.Contains(sql, "FROM users"):
				return authUserRow(g.userID, "u@corp.com", nil, true)
			}
			return &mockRow{err: pgx.ErrNoRows}
		},
		execHandler: func(sql string, args ...any) (pgconn.CommandTag, error) {
			switch {
			case strings.Contains(sql, "token_family = $1"):
				g.familyRevoked = true
			case strings.Contains(sql, "INSERT INTO sessions"):
				g.sessionCreated = true
			}
			return pgconn.NewCommandTag("UPDATE 1"), nil
		},
	}
}

func newGraceFixture() *graceFixture {
	return &graceFixture{
		sessionID: uuid.New(), successorID: uuid.New(), userID: uuid.New(), family: uuid.New(),
		successorHash: auth.HashToken("successor-raw"), successorIP: "1.2.3.4", rotatedAgo: 2 * time.Second,
	}
}

func graceConfig() *config.Config {
	cfg := testJWTConfig()
	cfg.JWT.RefreshReuseGrace = 20 * time.Second
	return cfg
}

// The second of two tabs refreshing at once presents the token the first one
// just rotated. Same client, inside the window: it is answered from the
// successor — no family revocation, no second chain.
func TestRefresh_GraceWindowAnswersFromSuccessor(t *testing.T) {
	g := newGraceFixture()
	cfg := graceConfig()
	svc, rev := newSessionTestService(g.db(t), cfg)

	tp, err := svc.Refresh(context.Background(), "raw", "1.2.3.4", "ua")
	if err != nil {
		t.Fatalf("a concurrent refresh from the same client must succeed, got %v", err)
	}
	if g.familyRevoked || g.sessionCreated || len(rev.families) > 0 || len(rev.users) > 0 {
		t.Fatalf("grace must neither revoke (%v, %v) nor mint a new chain (%v)", g.familyRevoked, rev.families, g.sessionCreated)
	}
	claims, err := auth.NewTokenManager(cfg.JWT).ValidateAccessToken(tp.AccessToken)
	if err != nil || claims.SessionUUID() != g.successorID || claims.FamilyUUID() != g.family {
		t.Fatalf("grace access token must be bound to the successor: sid=%v fam=%v err=%v", claims.SessionUUID(), claims.FamilyUUID(), err)
	}
	if tp.RefreshToken != "" {
		t.Fatal("without the successor's token on record no refresh token may be returned")
	}
}

// With the successor's refresh token on record, the grace answer carries that
// same token, so both tabs' responses set an identical cookie.
func TestRefresh_GraceWindowReissuesRecordedSuccessor(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	store := auth.NewRefreshGraceStore(rdb)
	if err := store.Put(context.Background(), "raw", "successor-raw", 20*time.Second); err != nil {
		t.Fatal(err)
	}

	g := newGraceFixture()
	svc, _ := newSessionTestService(g.db(t), graceConfig())
	svc.SetRefreshGraceStore(store)

	tp, err := svc.Refresh(context.Background(), "raw", "1.2.3.4", "ua")
	if err != nil {
		t.Fatal(err)
	}
	if tp.RefreshToken != "successor-raw" {
		t.Fatalf("grace must re-issue the recorded successor, got %q", tp.RefreshToken)
	}

	// A recorded token that does not match the successor is never handed out.
	g2 := newGraceFixture()
	g2.successorHash = auth.HashToken("something-else")
	svc2, _ := newSessionTestService(g2.db(t), graceConfig())
	svc2.SetRefreshGraceStore(store)
	tp, err = svc2.Refresh(context.Background(), "raw", "1.2.3.4", "ua")
	if err != nil || tp.RefreshToken != "" {
		t.Fatalf("mismatched successor must not be returned: tp=%+v err=%v", tp, err)
	}
}

// Reuse detection stays intact around the grace window.
func TestRefresh_GraceWindowDoesNotCoverReuse(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*graceFixture, *config.Config)
		ip, ua string
	}{
		{"after the window", func(g *graceFixture, _ *config.Config) { g.rotatedAgo = 30 * time.Second }, "1.2.3.4", "ua"},
		{"from another IP", func(*graceFixture, *config.Config) {}, "9.9.9.9", "ua"},
		{"from another user agent", func(*graceFixture, *config.Config) {}, "1.2.3.4", "curl/8"},
		{"grace disabled", func(_ *graceFixture, c *config.Config) { c.JWT.RefreshReuseGrace = 0 }, "1.2.3.4", "ua"},
		{"successor already revoked", func(g *graceFixture, _ *config.Config) { g.successorRevoked = true }, "1.2.3.4", "ua"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := newGraceFixture()
			cfg := graceConfig()
			tc.mutate(g, cfg)
			svc, rev := newSessionTestService(g.db(t), cfg)
			tp, err := svc.Refresh(context.Background(), "raw", tc.ip, tc.ua)
			if !errors.Is(err, ErrRefreshTokenReused) || tp != nil {
				t.Fatalf("expected reuse, got tp=%v err=%v", tp, err)
			}
			if !g.familyRevoked || !rev.familyMarked(g.family) {
				t.Fatalf("reuse must revoke the family (db=%v, published=%v)", g.familyRevoked, rev.families)
			}
		})
	}
}

func TestRefreshGraceConfigIsBounded(t *testing.T) {
	for in, want := range map[time.Duration]time.Duration{
		0: 0, -time.Second: 0, 20 * time.Second: 20 * time.Second, time.Hour: config.MaxRefreshReuseGrace,
	} {
		if got := (config.JWTConfig{RefreshReuseGrace: in}).RefreshGrace(); got != want {
			t.Errorf("RefreshGrace(%v) = %v, want %v", in, got, want)
		}
	}
}

// With require_email_verification on, an unverified account cannot renew a
// session it obtained earlier.
func TestRefresh_RejectsUnverifiedWhenVerificationRequired(t *testing.T) {
	sessionID, userID, family := uuid.New(), uuid.New(), uuid.New()
	created := false
	db := &mockDBTX{
		queryRowHandler: func(sql string, args ...any) pgx.Row {
			switch {
			case strings.Contains(sql, "FROM sessions WHERE refresh_token_hash"):
				return sessionRow(sessionID, userID, family, false, nil)
			case strings.Contains(sql, "FROM users"):
				return authUserRow(userID, "u@corp.com", nil, false)
			}
			return &mockRow{err: pgx.ErrNoRows}
		},
		execHandler: func(sql string, args ...any) (pgconn.CommandTag, error) {
			if strings.Contains(sql, "INSERT INTO sessions") {
				created = true
			}
			return pgconn.NewCommandTag("UPDATE 1"), nil
		},
	}
	cfg := testJWTConfig()
	cfg.Security.RequireEmailVerification = true
	svc, _ := newSessionTestService(db, cfg)
	_, err := svc.Refresh(context.Background(), "raw", "1.2.3.4", "ua")
	var unverified *EmailNotVerifiedError
	if !errors.As(err, &unverified) || created {
		t.Fatalf("unverified refresh must be refused without a new session, err=%v created=%v", err, created)
	}
}

func TestRegister_NoTokensWhenVerificationRequired(t *testing.T) {
	sessionInserted := false
	db := &mockDBTX{
		execHandler: func(sql string, args ...any) (pgconn.CommandTag, error) {
			if strings.Contains(sql, "INSERT INTO sessions") {
				sessionInserted = true
			}
			return pgconn.NewCommandTag("INSERT 1"), nil
		},
	}
	cfg := testJWTConfig()
	cfg.Defaults.AllowRegistration = true
	cfg.Security.RequireEmailVerification = true
	svc, _ := newSessionTestService(db, cfg)

	user, tp, err := svc.Register(context.Background(), domain.CreateUserInput{
		Email: "new@corp.com", Password: "Str0ng-Passw0rd!", DisplayName: "New User",
	})
	if err != nil {
		t.Fatal(err)
	}
	if user == nil || tp != nil || sessionInserted {
		t.Fatalf("registration must not sign in an unverified account: user=%v tokens=%v session=%v", user != nil, tp, sessionInserted)
	}
	if !db.committed {
		t.Fatal("the user must still be created")
	}
}

// A password change keeps the caller's session, revokes the rest, and hands
// back an access token minted after the change so the caller stays signed in.
func TestChangePassword_KeepsCurrentSessionAndReissuesAccessToken(t *testing.T) {
	userID, current := uuid.New(), uuid.New()
	hash, err := auth.HashPassword("Old-Passw0rd!x", config.PasswordConfig{BcryptCost: 4})
	if err != nil {
		t.Fatal(err)
	}
	var revokedExcept uuid.UUID
	revokedAll := false
	var changedAt time.Time
	db := &mockDBTX{
		queryRowHandler: func(sql string, args ...any) pgx.Row {
			switch {
			case strings.Contains(sql, "FROM users"):
				return authUserRow(userID, "u@corp.com", &hash, true)
			case strings.Contains(sql, "FROM sessions WHERE id = $1 AND user_id = $2"):
				if args[0].(uuid.UUID) == current {
					return sessionRow(current, userID, uuid.New(), false, nil)
				}
			case strings.Contains(sql, "WHERE token_family = $1 AND user_id = $2 AND revoked = FALSE"):
				// The sign-in is still live after the password check.
				return &mockRow{values: []any{true}}
			}
			return &mockRow{err: pgx.ErrNoRows}
		},
		execHandler: func(sql string, args ...any) (pgconn.CommandTag, error) {
			switch {
			case strings.Contains(sql, "UPDATE users"):
				changedAt = *(args[7].(*time.Time))
			case strings.Contains(sql, "id != $2"):
				revokedExcept = args[1].(uuid.UUID)
			case strings.Contains(sql, "WHERE user_id = $1 AND revoked = FALSE"):
				revokedAll = true
			}
			return pgconn.NewCommandTag("UPDATE 1"), nil
		},
	}
	cfg := testJWTConfig()
	svc, _ := newSessionTestService(db, cfg)

	tp, err := svc.ChangePassword(context.Background(), userID,
		domain.ChangePasswordInput{CurrentPassword: "Old-Passw0rd!x", NewPassword: "New-Passw0rd!x"}, current, "1.2.3.4", "ua")
	if err != nil {
		t.Fatal(err)
	}
	if revokedExcept != current || revokedAll {
		t.Fatalf("expected RevokeAllExcept(current); except=%v all=%v", revokedExcept, revokedAll)
	}
	if tp == nil || tp.AccessToken == "" || tp.RefreshToken != "" {
		t.Fatalf("expected a fresh access token only, got %+v", tp)
	}
	claims, err := auth.NewTokenManager(cfg.JWT).ValidateAccessToken(tp.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if claims.SessionUUID() != current {
		t.Fatalf("new token must be bound to the kept session")
	}
	if claims.IssuedBefore(changedAt) {
		t.Fatal("the reissued token would be rejected by the password_changed_at check")
	}

	// Without an identifiable session everything is revoked and a new
	// session (with a refresh token) is created.
	revokedAll, revokedExcept = false, uuid.Nil
	tp, err = svc.ChangePassword(context.Background(), userID,
		domain.ChangePasswordInput{CurrentPassword: "Old-Passw0rd!x", NewPassword: "New-Passw0rd!x"}, uuid.Nil, "1.2.3.4", "ua")
	if err != nil {
		t.Fatal(err)
	}
	if !revokedAll || tp == nil || tp.RefreshToken == "" {
		t.Fatalf("fallback must revoke all and issue a new pair: all=%v tp=%+v", revokedAll, tp)
	}
}

// A login interrupted by the session limit and resolved afterwards must keep
// its auth method: an SSO login resolves into an SSO session, otherwise an
// SSO-locked account is signed out at its first refresh.
func TestResolveLogin_PreservesSSOProvider(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	store := auth.NewPendingLoginStore(rdb, time.Minute)

	userID := uuid.New()
	var createdProvider *string
	inserted := false
	db := &mockDBTX{
		queryRowHandler: func(sql string, args ...any) pgx.Row {
			switch {
			case strings.Contains(sql, "FROM users"):
				return authUserRow(userID, "u@corp.com", nil, true)
			case strings.Contains(sql, "SELECT COUNT(*) FROM sessions"):
				return &mockRow{values: []any{0}}
			}
			return &mockRow{err: pgx.ErrNoRows}
		},
		execHandler: func(sql string, args ...any) (pgconn.CommandTag, error) {
			if strings.Contains(sql, "INSERT INTO sessions") {
				inserted = true
				createdProvider, _ = args[7].(*string)
			}
			return pgconn.NewCommandTag("UPDATE 1"), nil
		},
	}
	cfg := testJWTConfig()
	svc, _ := newSessionTestService(db, cfg)
	svc.pendingLoginStore = store

	provider := "okta"
	token, err := store.Store(context.Background(), auth.PendingLogin{UserID: userID, IP: "1.2.3.4", UserAgent: "ua", SSOProviderName: &provider})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.ResolveLogin(context.Background(), domain.ResolveLoginInput{PendingToken: token, RevokeSessionID: uuid.New()}, "1.2.3.4", "ua"); err != nil {
		t.Fatal(err)
	}
	if !inserted || createdProvider == nil || *createdProvider != "okta" {
		t.Fatalf("resolved session must be an SSO session for okta, got %v", createdProvider)
	}
}
