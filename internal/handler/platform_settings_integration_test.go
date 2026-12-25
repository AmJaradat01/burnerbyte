package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// fileConfig is the configuration a server starts with before LoadFromDB:
// the config file and environment, with the demo IDs set and the demo off.
func fileConfig() *config.Config {
	c := &config.Config{}
	c.Demo = config.DemoConfig{AssignmentID: uuid.NewString(), UserID: uuid.NewString()}
	c.Password.MinLength = 8
	c.Lockout.MaxAttempts = 5
	c.Lockout.Duration = 15 * time.Minute
	c.Defaults.DefaultInboxTTL = 10 * time.Minute
	c.Defaults.MaxInboxTTL = 24 * time.Hour
	c.Defaults.MaxAttachmentSizeMB = 10
	c.Defaults.MaxDomains = 10
	c.Defaults.MaxTeams = 10
	c.Defaults.MaxInboxesPerDomain = 100
	c.Defaults.MaxSessionsPerUser = 5
	return c
}

// isolatePlatformRecord removes the stored platform record for the test and
// puts the original back afterwards.
func isolatePlatformRecord(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	var orig []byte
	_ = pool.QueryRow(ctx, `SELECT value FROM system_configs WHERE key = 'platform'`).Scan(&orig)
	if _, err := pool.Exec(ctx, `DELETE FROM system_configs WHERE key = 'platform'`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM system_configs WHERE key = 'platform'`)
		if orig != nil {
			_, _ = pool.Exec(ctx, `INSERT INTO system_configs (key, value) VALUES ('platform', $1)`, orig)
		}
	})
}

func getPlatform(t *testing.T, h *AdminHandler) PlatformSettings {
	t.Helper()
	rec := httptest.NewRecorder()
	h.GetPlatformSettings(rec, httptest.NewRequest(http.MethodGet, "/admin/platform", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /admin/platform: %d %s", rec.Code, rec.Body.String())
	}
	var ps PlatformSettings
	if err := json.Unmarshal(rec.Body.Bytes(), &ps); err != nil {
		t.Fatal(err)
	}
	return ps
}

func putPlatform(t *testing.T, h *AdminHandler, ps PlatformSettings) {
	t.Helper()
	body, _ := json.Marshal(ps)
	rec := httptest.NewRecorder()
	h.UpdatePlatformSettings(rec, httptest.NewRequest(http.MethodPut, "/admin/platform", strings.NewReader(string(body))))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /admin/platform: %d %s", rec.Code, rec.Body.String())
	}
}

// restart builds a fresh config from the same file and environment and
// loads the stored settings, as the API does at startup.
func restart(t *testing.T, repo *postgres.SystemConfigRepo) (*config.Config, *AdminHandler) {
	t.Helper()
	cfg := fileConfig()
	cfg.LoadFromDB(context.Background(), repo)
	return cfg, &AdminHandler{sysConfig: repo, cfg: cfg}
}

// Every field PUT /admin/platform accepts survives a restart: demo_enabled
// used to be applied at runtime but never read back at startup, so the demo
// reverted to the config file's value.
func TestIntegration_PlatformSettings_SurviveRestart(t *testing.T) {
	pool := handlerTestPool(t)
	isolatePlatformRecord(t, pool)
	repo := postgres.NewSystemConfigRepo(pool)

	cfg := fileConfig()
	h := &AdminHandler{sysConfig: repo, cfg: cfg}

	want := getPlatform(t, h)
	if want.DemoEnabled {
		t.Fatal("demo should start off")
	}
	want.AllowRegistration = true
	want.EmailVerification = true
	want.PasswordMinLength = 12
	want.PasswordRequireUpper = true
	want.PasswordRequireLower = true
	want.PasswordRequireNum = true
	want.PasswordRequireSpec = true
	want.LockoutMaxAttempts = 7
	want.LockoutDurationMins = 45
	want.Timezone = "Europe/Berlin"
	want.DateFormat = "DD/MM/YYYY"
	want.TimeFormat = "12h"
	want.DefaultInboxTTL = "2h0m0s"
	want.MaxInboxTTL = "72h0m0s"
	want.MaxAttachmentSizeMB = 25
	want.MaxDomains = 7
	want.MaxTeams = 9
	want.MaxInboxesPerDomain = 50
	want.MaxSessionsPerUser = 3
	want.DemoEnabled = true
	putPlatform(t, h, want)

	if got := getPlatform(t, h); got != want {
		t.Fatalf("after PUT:\n got %+v\nwant %+v", got, want)
	}
	try := NewTryHandler(nil, nil, cfg)
	if !try.enabled() {
		t.Fatal("demo should be on after the PUT")
	}

	cfg2, h2 := restart(t, repo)
	if got := getPlatform(t, h2); got != want {
		t.Fatalf("after restart:\n got %+v\nwant %+v", got, want)
	}
	try2 := NewTryHandler(nil, nil, cfg2)
	rec := httptest.NewRecorder()
	try2.Status(rec, httptest.NewRequest(http.MethodGet, "/try/status", nil))
	if !strings.Contains(rec.Body.String(), `"enabled":true`) {
		t.Fatalf("/try/status after restart: %s, want enabled", rec.Body.String())
	}

	// Turning the demo off is kept too.
	want.DemoEnabled = false
	putPlatform(t, h2, want)
	if _, h3 := restart(t, repo); getPlatform(t, h3).DemoEnabled {
		t.Fatal("demo turned off came back on after a restart")
	}
}

// A field left unset in the PUT (0, "" or a zero TTL) keeps the current
// value, and the stored record says so: after a restart the server runs with
// the same value, not the config file's.
func TestIntegration_PlatformSettings_UnsetFieldsKeepTheRunningValue(t *testing.T) {
	pool := handlerTestPool(t)
	isolatePlatformRecord(t, pool)
	repo := postgres.NewSystemConfigRepo(pool)
	h := &AdminHandler{sysConfig: repo, cfg: fileConfig()}

	ps := getPlatform(t, h)
	ps.MaxDomains = 7
	ps.DefaultInboxTTL = "2h"
	ps.MaxInboxTTL = "72h"
	putPlatform(t, h, ps)

	ps = getPlatform(t, h)
	ps.MaxDomains = 0
	ps.DefaultInboxTTL = ""
	ps.MaxInboxTTL = "0s"
	putPlatform(t, h, ps)

	for name, hh := range map[string]*AdminHandler{"running": h, "restarted": func() *AdminHandler { _, x := restart(t, repo); return x }()} {
		got := getPlatform(t, hh)
		if got.MaxDomains != 7 || got.DefaultInboxTTL != "2h0m0s" || got.MaxInboxTTL != "72h0m0s" {
			t.Fatalf("%s: max_domains=%d default_inbox_ttl=%q max_inbox_ttl=%q, want 7, 2h0m0s, 72h0m0s",
				name, got.MaxDomains, got.DefaultInboxTTL, got.MaxInboxTTL)
		}
	}
}

// A record saved before demo_enabled was part of it leaves the configured
// demo setting alone.
func TestIntegration_PlatformSettings_OldRecordKeepsConfiguredDemo(t *testing.T) {
	pool := handlerTestPool(t)
	isolatePlatformRecord(t, pool)
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO system_configs (key, value) VALUES ('platform', '{"allow_registration":true,"max_domains":4}'::jsonb)`); err != nil {
		t.Fatal(err)
	}
	cfg := fileConfig()
	cfg.Demo.Enabled = true
	cfg.LoadFromDB(context.Background(), postgres.NewSystemConfigRepo(pool))
	if !cfg.DemoEnabled() {
		t.Fatal("a record without demo_enabled turned the configured demo off")
	}
	if got := cfg.PlatformSettings(); !got.AllowRegistration || got.MaxDomains != 4 {
		t.Fatalf("the stored fields were not applied: %+v", got)
	}
}
