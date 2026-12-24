package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/testutil/ownertest"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// reopenSetup marks setup as not completed for the duration of a test and
// restores the singleton row, and the system_config rows Complete writes,
// afterwards, so the database is left as it was found.
func reopenSetup(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	var completed bool
	var completedAt *time.Time
	var completedBy *uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT completed, completed_at, completed_by FROM setup_state WHERE id = TRUE`).
		Scan(&completed, &completedAt, &completedBy); err != nil {
		t.Fatalf("read setup_state: %v", err)
	}
	type cfgRow struct {
		key   string
		value []byte
	}
	var saved []cfgRow
	rows, err := pool.Query(ctx, `SELECT key, value FROM system_configs WHERE key IN ('mailer','storage')`)
	if err != nil {
		t.Fatalf("read system_configs: %v", err)
	}
	for rows.Next() {
		var r cfgRow
		if err := rows.Scan(&r.key, &r.value); err != nil {
			t.Fatal(err)
		}
		saved = append(saved, r)
	}
	rows.Close()

	// Completing setup assigns a platform owner when there is none.
	ownertest.Preserve(t, pool)
	if _, err := pool.Exec(ctx, `UPDATE setup_state SET completed = FALSE, completed_at = NULL, completed_by = NULL WHERE id = TRUE`); err != nil {
		t.Fatalf("reopen setup: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = pool.Exec(ctx, `UPDATE setup_state SET completed = $1, completed_at = $2, completed_by = $3 WHERE id = TRUE`,
			completed, completedAt, completedBy)
		_, _ = pool.Exec(ctx, `DELETE FROM system_configs WHERE key IN ('mailer','storage')`)
		for _, r := range saved {
			_, _ = pool.Exec(ctx, `INSERT INTO system_configs (key, value) VALUES ($1, $2::jsonb)`, r.key, r.value)
		}
	})
}

func newSetupTestHandler(t *testing.T, pool *pgxpool.Pool) *SetupHandler {
	cfg := &config.Config{JWT: config.JWTConfig{
		Secret:     "test-secret-key-at-least-32-bytes-long!!",
		AccessTTL:  15 * time.Minute,
		RefreshTTL: 24 * time.Hour,
	}}
	cfg.Password.BcryptCost = 4
	cfg.Defaults.InviteExpiryTTL = 72 * time.Hour
	h := NewSetupHandler(pool,
		postgres.NewUserRepo(pool), postgres.NewOrgRepo(pool), postgres.NewDomainRepo(pool),
		postgres.NewTeamRepo(pool), postgres.NewSessionRepo(pool), postgres.NewSystemConfigRepo(pool),
		auth.NewTokenManager(cfg.JWT), mustMailer(t, config.MailerConfig{Host: "127.0.0.1", Port: 1, From: "noreply@example.com"}), cfg)
	h.SetStorageAdmin(newStorageAdminService(t, pool, cfg, nil, nil))
	return h
}

func postSetup(t *testing.T, h *SetupHandler, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	h.Complete(rec, httptest.NewRequest(http.MethodPost, "/setup/complete", bytes.NewReader(raw)))
	return rec
}

func setupBody(suffix string) map[string]any {
	return map[string]any{
		"admin": map[string]any{"email": "Owner-" + suffix + "@Example.com", "password": "Sup3r-secret-pass!", "display_name": "Owner"},
		"org":   map[string]any{"name": "Setup Org " + suffix, "logo_url": "https://cdn.example.com/logo.png"},
		"smtp":  map[string]any{"host": "smtp.example.com", "port": 587, "from_address": "noreply@example.com"},
		"domain": map[string]any{
			"domain_name": "  Mail-" + suffix + ".Example.COM ",
		},
		"team": map[string]any{"name": "Core " + suffix},
		"invites": []map[string]any{
			{"email": " Alice-" + suffix + "@Example.com ", "role": "admin"},
			{"email": "", "role": "member"},
		},
	}
}

// The wizard's team step says the domain will be assigned to the team; it
// now is, in the same transaction, with the defaults of a normal assignment.
func TestIntegration_SetupComplete_AssignsDomainToTeam(t *testing.T) {
	pool := handlerTestPool(t)
	// The system admins made here must stay admins while the test runs.
	sweeplock.Shared(t, pool)
	reopenSetup(t, pool)
	h := newSetupTestHandler(t, pool)
	ctx := context.Background()
	suffix := uuid.NewString()[:8]

	rec := postSetup(t, h, setupBody(suffix))
	if rec.Code != http.StatusOK {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		User struct {
			ID uuid.UUID `json:"id"`
		} `json:"user"`
		Org struct {
			ID      uuid.UUID `json:"id"`
			LogoURL *string   `json:"logo_url"`
		} `json:"org"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}

	// The domain name was normalised like the domains endpoint does.
	wantDomain := "mail-" + strings.ToLower(suffix) + ".example.com"
	var domainID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM domains WHERE org_id = $1 AND domain_name = $2`, resp.Org.ID, wantDomain).Scan(&domainID); err != nil {
		t.Fatalf("domain %q not stored normalised: %v", wantDomain, err)
	}

	var teamID uuid.UUID
	var accessLevel string
	var assignedBy *uuid.UUID
	var settings []byte
	err := pool.QueryRow(ctx, `
		SELECT t.id, da.access_level, da.assigned_by, da.settings
		FROM teams t JOIN domain_assignments da ON da.team_id = t.id
		WHERE t.org_id = $1 AND da.domain_id = $2`, resp.Org.ID, domainID).
		Scan(&teamID, &accessLevel, &assignedBy, &settings)
	if err != nil {
		t.Fatalf("domain not assigned to the wizard's team: %v", err)
	}
	if accessLevel != "full" || assignedBy == nil || *assignedBy != resp.User.ID {
		t.Fatalf("assignment defaults: access=%s assigned_by=%v", accessLevel, assignedBy)
	}
	var lead string
	if err := pool.QueryRow(ctx, `SELECT role FROM team_memberships WHERE team_id = $1 AND user_id = $2`, teamID, resp.User.ID).Scan(&lead); err != nil || lead != "lead" {
		t.Fatalf("admin not team lead: %q %v", lead, err)
	}

	// Invites were normalised and kept their role; the blank row was skipped.
	var invEmail, invRole string
	if err := pool.QueryRow(ctx, `SELECT email, org_role FROM invites WHERE org_id = $1`, resp.Org.ID).Scan(&invEmail, &invRole); err != nil {
		t.Fatalf("invite: %v", err)
	}
	if invEmail != "alice-"+strings.ToLower(suffix)+"@example.com" || invRole != "admin" {
		t.Fatalf("invite stored as %q/%q", invEmail, invRole)
	}
	if resp.Org.LogoURL == nil || *resp.Org.LogoURL != "https://cdn.example.com/logo.png" {
		t.Fatalf("logo: %v", resp.Org.LogoURL)
	}
}

// Without a team there is nothing to assign; setup still succeeds.
func TestIntegration_SetupComplete_NoTeamNoAssignment(t *testing.T) {
	pool := handlerTestPool(t)
	// The system admins made here must stay admins while the test runs.
	sweeplock.Shared(t, pool)
	reopenSetup(t, pool)
	h := newSetupTestHandler(t, pool)
	suffix := uuid.NewString()[:8]
	body := setupBody(suffix)
	delete(body, "team")
	rec := postSetup(t, h, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Org struct {
			ID uuid.UUID `json:"id"`
		} `json:"org"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	var n int
	if err := pool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM domain_assignments da JOIN domains d ON d.id = da.domain_id WHERE d.org_id = $1`, resp.Org.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("unexpected assignments: %d %v", n, err)
	}
}

// Invalid input is refused before anything is written, with the rules of the
// normal endpoints.
func TestIntegration_SetupComplete_ValidatesLikeNormalEndpoints(t *testing.T) {
	pool := handlerTestPool(t)
	// The system admins made here must stay admins while the test runs.
	sweeplock.Shared(t, pool)
	reopenSetup(t, pool)
	h := newSetupTestHandler(t, pool)

	cases := map[string]func(b map[string]any){
		"http logo": func(b map[string]any) {
			b["org"].(map[string]any)["logo_url"] = "http://cdn.example.com/logo.png"
		},
		"javascript branding logo": func(b map[string]any) {
			b["branding"] = map[string]any{"logo_url": "javascript:alert(1)"}
		},
		"bad domain":      func(b map[string]any) { b["domain"] = map[string]any{"domain_name": "not a domain"} },
		"internal domain": func(b map[string]any) { b["domain"] = map[string]any{"domain_name": "mail.corp.internal"} },
		"bad invite email": func(b map[string]any) {
			b["invites"] = []map[string]any{{"email": "nobody@localhost", "role": "member"}}
		},
		"bad invite role": func(b map[string]any) {
			b["invites"] = []map[string]any{{"email": "bob@example.com", "role": "superuser"}}
		},
		"duplicate invite": func(b map[string]any) {
			b["invites"] = []map[string]any{{"email": "bob@example.com", "role": "member"}, {"email": "BOB@example.com", "role": "admin"}}
		},
		"blank org name": func(b map[string]any) { b["org"].(map[string]any)["name"] = "   " },
	}
	for name, mutate := range cases {
		suffix := uuid.NewString()[:8]
		body := setupBody(suffix)
		mutate(body)
		rec := postSetup(t, h, body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d (%s), want 400", name, rec.Code, rec.Body.String())
			continue
		}
		var n int
		_ = pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM users WHERE email = $1`,
			"owner-"+strings.ToLower(suffix)+"@example.com").Scan(&n)
		if n != 0 {
			t.Errorf("%s: admin user created despite the 400", name)
		}
	}
	var completed bool
	_ = pool.QueryRow(context.Background(), `SELECT completed FROM setup_state WHERE id = TRUE`).Scan(&completed)
	if completed {
		t.Fatal("setup marked complete after rejected requests")
	}
}

// The wizard's storage step: the provider chosen is tested for real before
// anything is written, saved and made active in the setup transaction, and
// the account that completes setup becomes the platform owner. A provider
// whose test fails leaves setup open.
func TestIntegration_SetupComplete_ChoosesStorageAndOwner(t *testing.T) {
	pool := handlerTestPool(t)
	// Setup changes the active provider and the owner, both global.
	sweeplock.Exclusive(t, pool)
	reopenSetup(t, pool)
	restoreActiveProvider(t, pool)
	ownertest.Clear(t, pool)
	h := newSetupTestHandler(t, pool)
	ctx := context.Background()

	// Kinds the wizard offers.
	rec := httptest.NewRecorder()
	h.StorageKinds(rec, httptest.NewRequest(http.MethodGet, "/setup/storage/kinds", nil))
	var kinds struct {
		Bundled struct{ Kind string }   `json:"bundled"`
		Kinds   []struct{ Kind string } `json:"kinds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &kinds); err != nil || len(kinds.Kinds) != 6 || kinds.Bundled.Kind != "local" {
		t.Fatalf("kinds: %s", rec.Body.String())
	}

	// A test of the bundled storage and of a chosen directory.
	for _, body := range []map[string]any{
		{"kind": "bundled"},
		{"kind": "local", "config": map[string]any{"path": t.TempDir()}},
	} {
		raw, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		h.TestStorage(rec, httptest.NewRequest(http.MethodPost, "/setup/test-storage", bytes.NewReader(raw)))
		var res struct {
			Success bool
			Steps   []struct{ Name string }
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || !res.Success || len(res.Steps) != 5 {
			t.Fatalf("test %v: %d %s", body, rec.Code, rec.Body.String())
		}
	}

	// A directory that cannot be used: 422, nothing written, setup open.
	suffix := uuid.NewString()[:8]
	bad := setupBody(suffix)
	file := t.TempDir() + "/file"
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	bad["storage"] = map[string]any{"kind": "local", "config": map[string]any{"path": file}}
	if rec := postSetup(t, h, bad); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "storage_test_failed") {
		t.Fatalf("failing storage: %d %s", rec.Code, rec.Body.String())
	}
	var completed bool
	_ = pool.QueryRow(ctx, `SELECT completed FROM setup_state`).Scan(&completed)
	if completed {
		t.Fatal("setup completed with storage whose test failed")
	}

	body := setupBody(suffix)
	dir := t.TempDir()
	body["storage"] = map[string]any{"kind": "local", "name": "Data disk " + suffix, "config": map[string]any{"path": dir}}
	rec = postSetup(t, h, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		User struct{ ID uuid.UUID } `json:"user"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)

	var kind, name, path string
	if err := pool.QueryRow(ctx, `SELECT kind, name, config->>'path' FROM storage_providers WHERE is_active`).Scan(&kind, &name, &path); err != nil {
		t.Fatal(err)
	}
	if kind != "local" || name != "Data disk "+suffix || path != dir {
		t.Fatalf("active provider: %s %s %s", kind, name, path)
	}
	var owner uuid.UUID
	var via string
	if err := pool.QueryRow(ctx, `SELECT user_id, assigned_via FROM platform_owner`).Scan(&owner, &via); err != nil {
		t.Fatal(err)
	}
	if owner != resp.User.ID || via != "setup" {
		t.Fatalf("owner %s via %s, want %s via setup", owner, via, resp.User.ID)
	}
	// The bootstrap provider stays, inactive.
	var bootActive bool
	if err := pool.QueryRow(ctx, `SELECT is_active FROM storage_providers WHERE id = $1`, postgres.BootstrapStorageProviderID).Scan(&bootActive); err != nil || bootActive {
		t.Fatalf("bootstrap provider: active=%v err=%v", bootActive, err)
	}
}
