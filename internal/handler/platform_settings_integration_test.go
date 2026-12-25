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

func putRaw(t *testing.T, h *AdminHandler, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.UpdatePlatformSettings(rec, httptest.NewRequest(http.MethodPut, "/admin/platform", strings.NewReader(body)))
	return rec
}

// A field absent from the PUT keeps its value; an explicit 0 for the max
// inbox TTL removes the limit, and that survives a restart; an invalid value
// is refused and changes nothing.
func TestIntegration_PlatformSettings_AbsentZeroAndInvalid(t *testing.T) {
	pool := handlerTestPool(t)
	isolatePlatformRecord(t, pool)
	repo := postgres.NewSystemConfigRepo(pool)
	cfg := fileConfig()
	h := &AdminHandler{sysConfig: repo, cfg: cfg}

	if rec := putRaw(t, h, `{"max_domains":7,"default_inbox_ttl":"2h","max_inbox_ttl":"72h"}`); rec.Code != http.StatusOK {
		t.Fatalf("first PUT: %d %s", rec.Code, rec.Body.String())
	}
	// Only demo_enabled: everything else is kept.
	if rec := putRaw(t, h, `{"demo_enabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("partial PUT: %d %s", rec.Code, rec.Body.String())
	}
	got := getPlatform(t, h)
	if got.MaxDomains != 7 || got.DefaultInboxTTL != "2h0m0s" || got.MaxInboxTTL != "72h0m0s" || !got.DemoEnabled ||
		got.PasswordMinLength != 8 || got.MaxSessionsPerUser != 5 {
		t.Fatalf("absent fields changed: %+v", got)
	}

	for _, zero := range []string{`0`, `"0"`, `"0s"`, `""`} {
		if rec := putRaw(t, h, `{"max_inbox_ttl":`+zero+`}`); rec.Code != http.StatusOK {
			t.Fatalf("max_inbox_ttl %s: %d %s", zero, rec.Code, rec.Body.String())
		}
		if v := getPlatform(t, h).MaxInboxTTL; v != "" {
			t.Fatalf("max_inbox_ttl %s: reads %q, want \"\" (no limit)", zero, v)
		}
		if _, h2 := restart(t, repo); getPlatform(t, h2).MaxInboxTTL != "" {
			t.Fatalf("max_inbox_ttl %s: the limit came back after a restart (%q)", zero, getPlatform(t, h2).MaxInboxTTL)
		}
		if rec := putRaw(t, h, `{"max_inbox_ttl":"72h"}`); rec.Code != http.StatusOK {
			t.Fatalf("restore limit: %d", rec.Code)
		}
	}
	cfg2, h2 := restart(t, repo)
	if cfg2.RuntimeDefaults().MaxInboxTTL != 72*time.Hour || getPlatform(t, h2).MaxDomains != 7 {
		t.Fatalf("after restart: %+v", getPlatform(t, h2))
	}

	before := getPlatform(t, h)
	for _, body := range []string{
		`{"max_domains":0}`, `{"max_teams":-1}`, `{"max_inboxes_per_domain":0}`, `{"max_attachment_size_mb":0}`,
		`{"max_attachment_size_mb":101}`, `{"password_min_length":5}`, `{"lockout_max_attempts":0}`,
		`{"lockout_duration_mins":1441}`, `{"max_sessions_per_user":0}`,
		`{"default_inbox_ttl":"0s"}`, `{"default_inbox_ttl":""}`, `{"default_inbox_ttl":"soon"}`,
		`{"max_inbox_ttl":"-1h"}`, `{"max_inbox_ttl":"30s"}`, `{"max_inbox_ttl":"9000h"}`,
		`{"max_inbox_ttl":5}`, `{"timezone":"Mars/Olympus"}`, `{"date_format":"YY"}`, `{"time_format":"25h"}`,
		`{"demo_enabled":false,"max_domains":0}`,
	} {
		if rec := putRaw(t, h, body); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d, want 400", body, rec.Code)
		}
	}
	if after := getPlatform(t, h); after != before {
		t.Fatalf("a refused PUT changed the settings:\n got %+v\nwant %+v", after, before)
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
	// Before 1.31.1 an empty max_inbox_ttl was stored for "unchanged": it
	// keeps the configured limit rather than removing it.
	if _, err := pool.Exec(context.Background(),
		`UPDATE system_configs SET value = '{"max_inbox_ttl":"","default_inbox_ttl":"","max_domains":0}'::jsonb WHERE key = 'platform'`); err != nil {
		t.Fatal(err)
	}
	cfg = fileConfig()
	cfg.LoadFromDB(context.Background(), postgres.NewSystemConfigRepo(pool))
	if d := cfg.RuntimeDefaults(); d.MaxInboxTTL != 24*time.Hour || d.DefaultInboxTTL != 10*time.Minute || d.MaxDomains != 10 {
		t.Fatalf("empty stored values replaced the configured ones: %+v", d)
	}
}
