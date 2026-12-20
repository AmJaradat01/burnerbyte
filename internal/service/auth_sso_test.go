package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// execLog records the statements a mock executed, for asserting what an SSO
// login wrote.
type execLog struct {
	mu    sync.Mutex
	stmts []string
}

func (l *execLog) add(sql string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stmts = append(l.stmts, sql)
}

func (l *execLog) has(fragment string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.stmts {
		if strings.Contains(s, fragment) {
			return true
		}
	}
	return false
}

func newSSOTestService(pool dbPool, db *mockDBTX, cfg *config.Config, providers SSOProviderResolver) *AuthService {
	if cfg == nil {
		cfg = testJWTConfig()
	}
	svc := NewAuthService(
		pool,
		postgres.NewUserRepo(db),
		postgres.NewSessionRepo(db),
		nil, nil,
		postgres.NewOrgRepo(db),
		postgres.NewSSOIdentityRepo(db),
		postgres.NewSSOProviderRepo(db, nil),
		postgres.NewTeamRepo(db),
		postgres.NewSSODomainMappingRepo(db),
		auth.NewTokenManager(cfg.JWT),
		nil, nil, cfg, nil, nil, nil,
	)
	if providers != nil {
		svc.SetSSOProviderResolver(providers)
	}
	return svc
}

func ssoResult(email string, verified bool) *domain.SSOCallbackResult {
	return &domain.SSOCallbackResult{
		Provider:      "okta",
		Subject:       "subject-123",
		Email:         email,
		EmailVerified: verified,
		DisplayName:   "Victim User",
	}
}

// existingUserDB answers GetByProviderSubject with "not linked" and
// GetByEmail with the given user row; identities lists `identities` rows.
func existingUserDB(row *mockRow, identities *mockRows, log *execLog) *mockDBTX {
	return &mockDBTX{
		queryRowHandler: func(sql string, args ...any) pgx.Row {
			switch {
			case strings.Contains(sql, "user_sso_identities"):
				return &mockRow{err: pgx.ErrNoRows}
			case strings.Contains(sql, "FROM users"):
				return row
			}
			return &mockRow{err: pgx.ErrNoRows}
		},
		queryHandler: func(sql string, args ...any) (pgx.Rows, error) {
			return identities, nil
		},
		execHandler: func(sql string, args ...any) (pgconn.CommandTag, error) {
			log.add(sql)
			return pgconn.NewCommandTag("OK 1"), nil
		},
	}
}

// Account pre-hijacking: a squatter registers a password account for the
// victim's address without verifying it. The victim's first SSO sign-in must
// not attach their identity to the squatter's account.
func TestSSOLogin_RefusesAutoLinkToUnverifiedPasswordAccount(t *testing.T) {
	hash := "$2a$12$squatter"
	log := &execLog{}
	db := existingUserDB(authUserRow(uuid.New(), "victim@corp.com", &hash, false), &mockRows{}, log)
	svc := newSSOTestService(nil, db, nil, stubSSOProviders{})

	user, tokens, err := svc.SSOLogin(context.Background(), ssoResult("victim@corp.com", true), "10.0.0.1", "ua")
	if err == nil || user != nil || tokens != nil {
		t.Fatalf("expected refusal, got user=%v tokens=%v err=%v", user != nil, tokens != nil, err)
	}
	if !strings.Contains(err.Error(), "has not been verified") {
		t.Errorf("error should explain the verification requirement: %v", err)
	}
	if log.has("INSERT INTO user_sso_identities") || log.has("UPDATE users") {
		t.Errorf("refused link must not write anything: %v", log.stmts)
	}
}

// An unverified account that already has another SSO identity can't be
// claimed either — someone else controls that identity.
func TestSSOLogin_RefusesAutoLinkWhenUnverifiedAccountHasIdentity(t *testing.T) {
	id := uuid.New()
	log := &execLog{}
	db := existingUserDB(authUserRow(id, "victim@corp.com", nil, false), ssoIdentityRows(id, 1), log)
	svc := newSSOTestService(nil, db, nil, stubSSOProviders{})

	if _, _, err := svc.SSOLogin(context.Background(), ssoResult("victim@corp.com", true), "10.0.0.1", "ua"); err == nil {
		t.Fatal("expected refusal for unverified account with an existing identity")
	}
	if log.has("INSERT INTO user_sso_identities") {
		t.Error("identity must not be linked")
	}
}

func TestSSOLogin_AutoLinksVerifiedAccount(t *testing.T) {
	hash := "$2a$12$owner"
	log := &execLog{}
	db := existingUserDB(authUserRow(uuid.New(), "owner@corp.com", &hash, true), &mockRows{}, log)
	svc := newSSOTestService(nil, db, nil, stubSSOProviders{})

	user, tokens, err := svc.SSOLogin(context.Background(), ssoResult("Owner@Corp.com ", true), "10.0.0.1", "ua")
	if err != nil || user == nil || tokens == nil {
		t.Fatalf("expected verified account to be linked, err=%v", err)
	}
	if !log.has("INSERT INTO user_sso_identities") {
		t.Error("identity should be linked")
	}
}

// Without a provider-verified address, nothing may be matched or created by
// email: no auto-link, no invite match, no new account.
func TestSSOLogin_UnverifiedEmailCannotProvision(t *testing.T) {
	log := &execLog{}
	db := &mockDBTX{
		queryRowHandler: func(sql string, args ...any) pgx.Row { return &mockRow{err: pgx.ErrNoRows} },
		execHandler: func(sql string, args ...any) (pgconn.CommandTag, error) {
			log.add(sql)
			return pgconn.NewCommandTag("OK 1"), nil
		},
	}
	cfg := testJWTConfig()
	cfg.Defaults.AllowRegistration = true
	svc := newSSOTestService(nil, db, cfg, stubSSOProviders{})

	_, _, err := svc.SSOLogin(context.Background(), ssoResult("new@corp.com", false), "10.0.0.1", "ua")
	if err == nil || !strings.Contains(err.Error(), "not verified") {
		t.Fatalf("expected unverified-email refusal, got %v", err)
	}
	if log.has("INSERT INTO users") {
		t.Error("no user may be created from an unverified address")
	}
}

// A user already linked by subject keeps signing in, but an unverified
// assertion must not flip the local account to verified.
func TestSSOLogin_IdentityPathDoesNotVerifyFromUnverifiedAssertion(t *testing.T) {
	userID := uuid.New()
	now := time.Now()
	var verifiedWritten *bool
	db := &mockDBTX{
		queryRowHandler: func(sql string, args ...any) pgx.Row {
			switch {
			case strings.Contains(sql, "user_sso_identities"):
				return &mockRow{values: []any{uuid.New(), userID, "okta", "subject-123", "u@corp.com", "U", any(nil), now, now}}
			case strings.Contains(sql, "FROM users"):
				return authUserRow(userID, "u@corp.com", nil, false)
			}
			return &mockRow{err: pgx.ErrNoRows}
		},
		execHandler: func(sql string, args ...any) (pgconn.CommandTag, error) {
			if strings.Contains(sql, "UPDATE users") && len(args) >= 7 {
				v := args[6].(bool)
				verifiedWritten = &v
			}
			return pgconn.NewCommandTag("OK 1"), nil
		},
	}
	svc := newSSOTestService(nil, db, nil, stubSSOProviders{})

	user, _, err := svc.SSOLogin(context.Background(), ssoResult("u@corp.com", false), "10.0.0.1", "ua")
	if err != nil {
		t.Fatalf("linked identity should still sign in: %v", err)
	}
	if user.EmailVerified || (verifiedWritten != nil && *verifiedWritten) {
		t.Error("unverified assertion must not mark the account verified")
	}
}

// allowed_domains must be enforced for providers resolved from any source,
// and an unresolvable provider must fail closed.
func TestSSOLogin_ProviderPolicy(t *testing.T) {
	db := &mockDBTX{}
	cases := []struct {
		name      string
		providers SSOProviderResolver
		result    *domain.SSOCallbackResult
		want      string
	}{
		{"resolver error fails closed", stubSSOProviders{err: errors.New("unknown provider")}, ssoResult("a@corp.com", true), "not available"},
		{"domain not allowed", stubSSOProviders{cfg: &domain.SSOProvider{AllowedDomains: "corp.com"}}, ssoResult("a@evil.com", true), "not allowed for SSO"},
		{"unverified with allowed_domains", stubSSOProviders{cfg: &domain.SSOProvider{AllowedDomains: "corp.com"}}, ssoResult("a@corp.com", false), "not verified"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newSSOTestService(nil, db, nil, tc.providers)
			_, _, err := svc.SSOLogin(context.Background(), tc.result, "10.0.0.1", "ua")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

// Without a resolver, a provider defined only in the config file is still
// found, so its allowed_domains apply.
func TestResolveSSOProvider_FallsBackToConfigFile(t *testing.T) {
	cfg := testJWTConfig()
	cfg.SSO.Provider = "oidc"
	cfg.SSO.AllowedDomains = "corp.com"
	svc := newSSOTestService(nil, &mockDBTX{}, cfg, nil)

	p, err := svc.resolveSSOProvider(context.Background(), "oidc")
	if err != nil || p.AllowedDomains != "corp.com" {
		t.Fatalf("config-file provider not resolved: %v %+v", err, p)
	}
	if _, err := svc.resolveSSOProvider(context.Background(), "other"); err == nil {
		t.Fatal("unknown provider must not resolve")
	}

	_, _, err = svc.SSOLogin(context.Background(), &domain.SSOCallbackResult{
		Provider: "oidc", Subject: "s", Email: "x@evil.com", EmailVerified: true,
	}, "10.0.0.1", "ua")
	if err == nil || !strings.Contains(err.Error(), "not allowed for SSO") {
		t.Fatalf("config-file allowed_domains not enforced: %v", err)
	}
}

// splitPool hands out a transaction backed by a separate mock so the test can
// tell writes made inside the transaction from writes made on the pool.
type splitPool struct {
	*mockDBTX
	tx *mockDBTX
}

func (p *splitPool) Begin(context.Context) (pgx.Tx, error) { return &mockTx{mockDBTX: p.tx}, nil }

func mappingProvisionFixture(teamInsertErr error) (*splitPool, *execLog, *execLog, *AuthService) {
	providerID := uuid.New()
	teamID := uuid.New()
	orgID := uuid.New()
	now := time.Now()
	poolLog, txLog := &execLog{}, &execLog{}

	reads := func(sql string, args ...any) pgx.Row {
		switch {
		case strings.Contains(sql, "COUNT(*) FROM organizations"):
			return &mockRow{values: []any{1}}
		case strings.Contains(sql, "FROM teams"):
			var nilStr *string
			var nilTime *time.Time
			return &mockRow{values: []any{teamID, orgID, "Eng", "eng", nilStr, false, nilTime, []byte("{}"), now, now}}
		}
		return &mockRow{err: pgx.ErrNoRows}
	}
	rows := func(sql string, args ...any) (pgx.Rows, error) {
		switch {
		case strings.Contains(sql, "sso_domain_mappings"):
			var name *string
			return &mockRows{rows: [][]any{{uuid.New(), providerID, "corp.com", "member", teamID, "admin", now, now, name}}}, nil
		case strings.Contains(sql, "FROM organizations"):
			var logo *string
			return &mockRows{rows: [][]any{{orgID, "Corp", "corp", logo, []byte("{}"), now, now}}}, nil
		}
		return &mockRows{}, nil
	}
	db := &mockDBTX{queryRowHandler: reads, queryHandler: rows,
		execHandler: func(sql string, args ...any) (pgconn.CommandTag, error) {
			poolLog.add(sql)
			return pgconn.NewCommandTag("OK 1"), nil
		}}
	tx := &mockDBTX{queryRowHandler: reads, queryHandler: rows,
		execHandler: func(sql string, args ...any) (pgconn.CommandTag, error) {
			txLog.add(sql)
			if strings.Contains(sql, "INSERT INTO team_memberships") && teamInsertErr != nil {
				return pgconn.CommandTag{}, teamInsertErr
			}
			return pgconn.NewCommandTag("OK 1"), nil
		}}
	pool := &splitPool{mockDBTX: db, tx: tx}

	cfg := testJWTConfig()
	cfg.Defaults.AllowRegistration = false // invite-only: mappings bypass invites
	svc := newSSOTestService(pool, db, cfg, stubSSOProviders{cfg: &domain.SSOProvider{ID: providerID}})
	return pool, poolLog, txLog, svc
}

func TestSSOLogin_DomainMappingProvisionsInsideTransaction(t *testing.T) {
	pool, poolLog, txLog, svc := mappingProvisionFixture(nil)

	user, tokens, err := svc.SSOLogin(context.Background(), ssoResult("new@corp.com", true), "10.0.0.1", "ua")
	if err != nil || user == nil || tokens == nil {
		t.Fatalf("mapping provisioning failed: %v", err)
	}
	if !pool.tx.committed {
		t.Fatal("transaction not committed")
	}
	for _, stmt := range []string{"INSERT INTO users", "INSERT INTO user_sso_identities", "INSERT INTO org_memberships", "INSERT INTO team_memberships"} {
		if !txLog.has(stmt) {
			t.Errorf("%s not executed inside the transaction", stmt)
		}
		if poolLog.has(stmt) {
			t.Errorf("%s executed outside the transaction", stmt)
		}
	}
}

func TestSSOLogin_DomainMappingErrorAbortsProvisioning(t *testing.T) {
	pool, _, _, svc := mappingProvisionFixture(errors.New("fk violation"))

	user, tokens, err := svc.SSOLogin(context.Background(), ssoResult("new@corp.com", true), "10.0.0.1", "ua")
	if err == nil || user != nil || tokens != nil {
		t.Fatalf("membership failure must abort the login, got err=%v", err)
	}
	if pool.tx.committed {
		t.Fatal("transaction must not commit after a membership failure")
	}
}
