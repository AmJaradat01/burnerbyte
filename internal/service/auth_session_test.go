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

// fakeRevocations records MarkRevoked calls.
type fakeRevocations struct {
	mu    sync.Mutex
	users []uuid.UUID
}

func (f *fakeRevocations) MarkRevoked(_ context.Context, userID uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users = append(f.users, userID)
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

// Two refreshes of the same token race: both read the session as live, but
// the conditional revoke lets only one of them win. The loser must be treated
// as reuse — the family revoked and the revocation published — instead of
// minting a second, parallel token chain.
func TestRefresh_ConcurrentRotationLoserIsTreatedAsReuse(t *testing.T) {
	sessionID, userID, family := uuid.New(), uuid.New(), uuid.New()
	var familyRevoked, sessionCreated bool

	db := &mockDBTX{
		queryRowHandler: func(sql string, args ...any) pgx.Row {
			if strings.Contains(sql, "FROM sessions WHERE refresh_token_hash") {
				return sessionRow(sessionID, userID, family, false, nil)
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
	if !rev.marked(userID) {
		t.Fatal("reuse must publish a revocation so already-minted access tokens die")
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
	if !rev.marked(userID) {
		t.Fatal("RevokeByFamily on reuse must be paired with MarkRevoked")
	}
}

func TestRefresh_RotatesAndBindsSessionID(t *testing.T) {
	sessionID, userID, family := uuid.New(), uuid.New(), uuid.New()
	var newSessionID uuid.UUID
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
			if strings.Contains(sql, "INSERT INTO sessions") {
				newSessionID = args[0].(uuid.UUID)
				if args[3].(uuid.UUID) != family {
					t.Errorf("rotated session must stay in the family")
				}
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
			case strings.Contains(sql, "FROM sessions WHERE id = $1 AND user_id = $2 AND revoked = FALSE"):
				if args[0].(uuid.UUID) == current {
					return sessionRow(current, userID, uuid.New(), false, nil)
				}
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
