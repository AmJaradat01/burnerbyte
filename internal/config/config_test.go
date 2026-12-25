package config

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// TestPlatformSettingsConcurrency exercises the runtime-mutable settings groups
// under concurrent reads (through the accessors) and writes (through
// WriteLocked) — the exact pattern of PUT /admin/platform racing with request
// handlers and services. Run with -race; correct synchronization must report
// no data race.
//
// Before the lock moved into Config, the platform handler mutated these fields
// in place while the services read them with no shared lock, which the race
// detector flags here if the accessors are bypassed.
func TestPlatformSettingsConcurrency(t *testing.T) {
	cfg := &Config{}
	// Single-threaded seed before any goroutine starts.
	cfg.Password.MinLength = 8
	cfg.Lockout.MaxAttempts = 5
	cfg.Defaults.MaxDomains = 10
	cfg.EmailVerification.Enabled = true

	var wg sync.WaitGroup
	stop := make(chan struct{})

	// Writer: applies new settings repeatedly under the write lock.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			cfg.WriteLocked(func(c *Config) {
				c.Password.MinLength = 8 + i%8
				c.Lockout.MaxAttempts = 1 + i%10
				c.Lockout.Duration = time.Duration(i) * time.Minute
				c.Defaults.MaxDomains = i % 100
				c.EmailVerification.Enabled = i%2 == 0
			})
		}
	}()

	// Readers: read every accessor concurrently with the writer.
	for r := 0; r < 8; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_ = cfg.PasswordPolicy().MinLength
				_ = cfg.LockoutPolicy().MaxAttempts
				_ = cfg.RuntimeDefaults().MaxDomains
				_ = cfg.EmailVerificationEnabled()
			}
		}()
	}

	time.Sleep(50 * time.Millisecond)
	close(stop)
	wg.Wait()
}

// TestEncryptionKeyEnvBinding simulates an env-only deployment (no config file)
// and asserts the encryption key loads from ENCRYPTION_KEY. Without the explicit
// BindEnv, viper's AutomaticEnv + Unmarshal does not populate this nested key
// from a bare (unprefixed) env var, which silently left credential encryption
// off and stored SSO/SMTP/storage secrets in plaintext.
func TestEncryptionKeyEnvBinding(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	t.Setenv("ENCRYPTION_KEY", key)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	if cfg.Encryption.Key != key {
		t.Fatalf("encryption key not bound from ENCRYPTION_KEY: got %q, want it set", cfg.Encryption.Key)
	}
}

// TestCORSAllowedOriginsEnvSplit guards that a comma-separated
// BB_CORS_ALLOWED_ORIGINS env value parses into the []string the CORS and
// WebSocket origin checks consume. The docker-compose CORS passthrough relies on
// this (viper's default decoder composes StringToSliceHookFunc(",")).
func TestCORSAllowedOriginsEnvSplit(t *testing.T) {
	t.Setenv("BB_CORS_ALLOWED_ORIGINS", "https://a.example.com,https://b.example.com")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	got := cfg.CORS.AllowedOrigins
	want := []string{"https://a.example.com", "https://b.example.com"}
	if len(got) != len(want) {
		t.Fatalf("AllowedOrigins = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("AllowedOrigins[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

// TestEnvOnlyDefaults simulates a 12-factor deployment (secrets in env, no
// config.yaml — the test's working directory has none) and asserts the
// operational config loads with sane, non-zero defaults. Every key here is a
// nested viper key: before it was registered via SetDefault, Unmarshal left it
// at its zero value, which broke the running system in non-obvious ways. The
// canary is jwt.access_ttl — at 0 the auth service mints access tokens whose
// exp equals iat, so login "succeeds" (200, expires_in: 0) yet every subsequent
// authenticated request is rejected as expired.
func TestEnvOnlyDefaults(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}

	if cfg.JWT.AccessTTL <= 0 {
		t.Errorf("jwt.access_ttl = %v, want > 0 (tokens would expire on issue)", cfg.JWT.AccessTTL)
	}
	if cfg.JWT.RefreshTTL <= 0 {
		t.Errorf("jwt.refresh_ttl = %v, want > 0", cfg.JWT.RefreshTTL)
	}
	if cfg.JWT.RefreshTTL <= cfg.JWT.AccessTTL {
		t.Errorf("refresh_ttl (%v) must outlast access_ttl (%v)", cfg.JWT.RefreshTTL, cfg.JWT.AccessTTL)
	}

	if cfg.Database.MaxOpenConns < 1 {
		t.Errorf("database.max_open_conns = %d, want >= 1 (pool fails to build at 0)", cfg.Database.MaxOpenConns)
	}

	if cfg.Defaults.DefaultInboxTTL <= 0 {
		t.Errorf("defaults.default_inbox_ttl = %v, want > 0", cfg.Defaults.DefaultInboxTTL)
	}
	if cfg.Defaults.MaxInboxTTL < cfg.Defaults.DefaultInboxTTL {
		t.Errorf("defaults.max_inbox_ttl (%v) must be >= default_inbox_ttl (%v)", cfg.Defaults.MaxInboxTTL, cfg.Defaults.DefaultInboxTTL)
	}
	if cfg.Defaults.MaxInboxesPerDomain < 1 {
		t.Errorf("defaults.max_inboxes_per_domain = %d, want >= 1 (0 blocks all inbox creation)", cfg.Defaults.MaxInboxesPerDomain)
	}
	if cfg.Defaults.MaxDomains < 1 {
		t.Errorf("defaults.max_domains = %d, want >= 1", cfg.Defaults.MaxDomains)
	}
	if cfg.Defaults.MaxSessionsPerUser < 1 {
		t.Errorf("defaults.max_sessions_per_user = %d, want >= 1", cfg.Defaults.MaxSessionsPerUser)
	}

	if cfg.Password.MinLength < 1 {
		t.Errorf("password_policy.min_length = %d, want >= 1", cfg.Password.MinLength)
	}
	if cfg.Lockout.MaxAttempts < 1 {
		t.Errorf("lockout.max_attempts = %d, want >= 1", cfg.Lockout.MaxAttempts)
	}

	if cfg.Server.Port == 0 {
		t.Errorf("server.port = 0, want a default listen port")
	}
	if cfg.Server.ReadTimeout <= 0 {
		t.Errorf("server.read_timeout = %v, want > 0", cfg.Server.ReadTimeout)
	}

	if cfg.Workers.CleanupInterval <= 0 {
		t.Errorf("workers.cleanup_interval = %v, want > 0 (worker would skip)", cfg.Workers.CleanupInterval)
	}

	if cfg.SMTP.Hostname == "" {
		t.Error("smtp.hostname = \"\", want a domain (the 220 greeting and every " +
			"HELO/EHLO reply embed it, and RFC 5321 requires one)")
	}
	if cfg.MinIO.Bucket == "" {
		t.Error("minio.bucket = \"\", want a default bucket name")
	}
}

// TestEnvOverridesReachNestedKeys guards the failure mode described above
// SetDefault in Load: viper's AutomaticEnv silently drops a BB_* value whose
// nested key was never registered. These two groups regressed that way —
// docker-compose set BB_MINIO_* and BB_SMTP_HOSTNAME, the binary ignored every
// one of them, and object storage quietly degraded to local-filesystem
// attachments with no error surfaced.
func TestEnvOverridesReachNestedKeys(t *testing.T) {
	t.Setenv("BB_MINIO_ENDPOINT", "minio:9000")
	t.Setenv("BB_MINIO_ACCESS_KEY", "key-from-env")
	t.Setenv("BB_MINIO_SECRET_KEY", "secret-from-env")
	t.Setenv("BB_MINIO_BUCKET", "bucket-from-env")
	t.Setenv("BB_MINIO_USE_SSL", "true")
	t.Setenv("BB_SMTP_HOSTNAME", "mail.example.com")

	// Every group below shipped unregistered at some point, so each documented
	// BB_* name silently did nothing. .env.example advertises all of them.
	t.Setenv("BB_MAILER_HOST", "smtp.example.com")
	t.Setenv("BB_MAILER_USERNAME", "mailer-user")
	t.Setenv("BB_MAILER_PASSWORD", "mailer-pass")
	t.Setenv("BB_MAILER_FROM", "noreply@example.com")
	t.Setenv("BB_SSO_PROVIDER", "okta")
	t.Setenv("BB_SSO_CLIENT_ID", "sso-client")
	t.Setenv("BB_SSO_CLIENT_SECRET", "sso-secret")
	t.Setenv("BB_SSO_AUTO_PROVISION", "true")
	t.Setenv("BB_RATE_LIMIT_TRUSTED_PROXIES", "10.0.0.0/8")
	t.Setenv("BB_PASSWORD_POLICY_BCRYPT_COST", "12")
	t.Setenv("BB_DEFAULTS_WEBHOOK_MAX_RETRIES", "7")
	t.Setenv("BB_DEFAULTS_ANALYTICS_DEFAULT_DAYS", "14")
	t.Setenv("BB_DEFAULTS_TIMEZONE", "Asia/Amman")
	t.Setenv("BB_EMAIL_VERIFICATION_TTL", "73h")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}

	for _, tc := range []struct{ name, got, want string }{
		{"minio.endpoint", cfg.MinIO.Endpoint, "minio:9000"},
		{"minio.access_key", cfg.MinIO.AccessKey, "key-from-env"},
		{"minio.secret_key", cfg.MinIO.SecretKey, "secret-from-env"},
		{"minio.bucket", cfg.MinIO.Bucket, "bucket-from-env"},
		{"smtp.hostname", cfg.SMTP.Hostname, "mail.example.com"},
		{"mailer.host", cfg.Mailer.Host, "smtp.example.com"},
		{"mailer.username", cfg.Mailer.Username, "mailer-user"},
		{"mailer.password", cfg.Mailer.Password, "mailer-pass"},
		{"mailer.from", cfg.Mailer.From, "noreply@example.com"},
		{"sso.provider", cfg.SSO.Provider, "okta"},
		{"sso.client_id", cfg.SSO.ClientID, "sso-client"},
		{"sso.client_secret", cfg.SSO.ClientSecret, "sso-secret"},
		{"defaults.timezone", cfg.Defaults.Timezone, "Asia/Amman"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q (BB_* override ignored)", tc.name, tc.got, tc.want)
		}
	}
	for _, tc := range []struct {
		name      string
		got, want int
	}{
		{"password_policy.bcrypt_cost", cfg.Password.BcryptCost, 12},
		{"defaults.webhook_max_retries", cfg.Defaults.WebhookMaxRetries, 7},
		{"defaults.analytics_default_days", cfg.Defaults.AnalyticsDefaultDays, 14},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %d, want %d (BB_* override ignored)", tc.name, tc.got, tc.want)
		}
	}
	if !cfg.MinIO.UseSSL {
		t.Error("minio.use_ssl = false, want true (BB_MINIO_USE_SSL override ignored)")
	}
	if !cfg.SSO.AutoProvision {
		t.Error("sso.auto_provision = false, want true (BB_SSO_AUTO_PROVISION override ignored)")
	}
	if cfg.EmailVerification.TTL != 73*time.Hour {
		t.Errorf("email_verification.ttl = %v, want 73h (BB_EMAIL_VERIFICATION_TTL override ignored)", cfg.EmailVerification.TTL)
	}
	if len(cfg.RateLimit.TrustedProxies) != 1 || cfg.RateLimit.TrustedProxies[0] != "10.0.0.0/8" {
		t.Errorf("rate_limit.trusted_proxies = %v, want [10.0.0.0/8]", cfg.RateLimit.TrustedProxies)
	}
}

// TestReservedInboxAliases covers the default list, the comma-separated env
// form and an empty value, which reserves nothing.
func TestReservedInboxAliases(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	got := map[string]bool{}
	for _, a := range cfg.Defaults.ReservedInboxAliases {
		got[a] = true
	}
	// The CA/Browser Forum domain-validation mailboxes must be reserved out
	// of the box.
	for _, want := range []string{"admin", "administrator", "webmaster", "hostmaster", "postmaster", "abuse"} {
		if !got[want] {
			t.Errorf("default reserved_inbox_aliases is missing %q: %v", want, cfg.Defaults.ReservedInboxAliases)
		}
	}

	t.Setenv("BB_DEFAULTS_RESERVED_INBOX_ALIASES", "admin,billing")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	if l := cfg.Defaults.ReservedInboxAliases; len(l) != 2 || l[0] != "admin" || l[1] != "billing" {
		t.Errorf("env reserved_inbox_aliases = %v, want [admin billing]", l)
	}

	// An explicit empty list in the config file reserves nothing.
	t.Setenv("BB_DEFAULTS_RESERVED_INBOX_ALIASES", "")
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("defaults:\n  reserved_inbox_aliases: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BB_CONFIG_PATH", path)
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	if l := cfg.Defaults.ReservedInboxAliases; len(l) != 0 {
		t.Errorf("reserved_inbox_aliases: [] = %v, want none", l)
	}
}

// security.reauth_max_failures defaults to 5, and 0 (disabled) set through
// the environment is honoured rather than replaced by the default.
func TestReauthMaxFailures(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	if cfg.Security.ReauthMaxFailures != 5 {
		t.Errorf("security.reauth_max_failures = %d, want 5", cfg.Security.ReauthMaxFailures)
	}
	t.Setenv("BB_SECURITY_REAUTH_MAX_FAILURES", "0")
	if cfg, err = Load(); err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	if cfg.Security.ReauthMaxFailures != 0 {
		t.Errorf("security.reauth_max_failures = %d with the env set to 0, want 0", cfg.Security.ReauthMaxFailures)
	}
}

// security.webhook_allowed_cidrs is empty by default and takes a
// comma-separated list from the environment.
func TestWebhookAllowedCIDRs(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	if l := cfg.Security.WebhookAllowedCIDRs; len(l) != 0 {
		t.Errorf("default webhook_allowed_cidrs = %v, want none", l)
	}
	t.Setenv("BB_SECURITY_WEBHOOK_ALLOWED_CIDRS", "10.20.0.0/16,fd00:1::/64")
	if cfg, err = Load(); err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	if l := cfg.Security.WebhookAllowedCIDRs; len(l) != 2 || l[0] != "10.20.0.0/16" || l[1] != "fd00:1::/64" {
		t.Errorf("env webhook_allowed_cidrs = %v, want [10.20.0.0/16 fd00:1::/64]", l)
	}
}

// security.storage_allowed_cidrs is empty by default and takes a
// comma-separated list from the environment; storage.signed_links defaults
// to on and can be turned off.
func TestStorageSettings(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	if l := cfg.Security.StorageAllowedCIDRs; len(l) != 0 {
		t.Errorf("default storage_allowed_cidrs = %v, want none", l)
	}
	if !cfg.Storage.SignedLinks {
		t.Error("storage.signed_links should default to true")
	}
	t.Setenv("BB_SECURITY_STORAGE_ALLOWED_CIDRS", "10.30.0.0/16,192.168.5.10")
	t.Setenv("BB_STORAGE_SIGNED_LINKS", "false")
	if cfg, err = Load(); err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	if l := cfg.Security.StorageAllowedCIDRs; len(l) != 2 || l[0] != "10.30.0.0/16" || l[1] != "192.168.5.10" {
		t.Errorf("env storage_allowed_cidrs = %v", l)
	}
	if cfg.Storage.SignedLinks {
		t.Error("BB_STORAGE_SIGNED_LINKS=false should turn signed links off")
	}
}

// The query time limits and the reports pool have safe defaults in an
// env-only deployment, and their BB_ variables reach them.
func TestDatabaseTimeoutsAndReportsPool(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	if cfg.Database.StatementTimeout != 30*time.Second {
		t.Errorf("database.statement_timeout = %v, want 30s", cfg.Database.StatementTimeout)
	}
	if cfg.Database.WorkerStatementTimeout != 5*time.Minute {
		t.Errorf("database.worker_statement_timeout = %v, want 5m", cfg.Database.WorkerStatementTimeout)
	}
	if cfg.Database.ReportsMaxConns != 5 || cfg.Database.ReportsStatementTimeout != time.Minute {
		t.Errorf("reports pool = %d conns, %v; want 5 and 60s", cfg.Database.ReportsMaxConns, cfg.Database.ReportsStatementTimeout)
	}

	t.Setenv("BB_DATABASE_STATEMENT_TIMEOUT", "12s")
	t.Setenv("BB_DATABASE_WORKER_STATEMENT_TIMEOUT", "30m")
	t.Setenv("BB_DATABASE_REPORTS_MAX_CONNS", "3")
	t.Setenv("BB_DATABASE_REPORTS_STATEMENT_TIMEOUT", "2m")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	if cfg.Database.StatementTimeout != 12*time.Second || cfg.Database.WorkerStatementTimeout != 30*time.Minute ||
		cfg.Database.ReportsMaxConns != 3 || cfg.Database.ReportsStatementTimeout != 2*time.Minute {
		t.Errorf("env overrides not applied: %+v", cfg.Database)
	}

	// 0 still means no limit.
	t.Setenv("BB_DATABASE_WORKER_STATEMENT_TIMEOUT", "0s")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	if cfg.Database.WorkerStatementTimeout != 0 {
		t.Errorf("BB_DATABASE_WORKER_STATEMENT_TIMEOUT=0s gave %v, want 0 (no limit)", cfg.Database.WorkerStatementTimeout)
	}
}
