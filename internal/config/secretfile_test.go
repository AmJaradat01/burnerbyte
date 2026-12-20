package config

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func writeSecret(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// The zero-config compose stack hands every generated secret to api and smtpd
// as <NAME>_FILE; each of these must land in the config field it names.
func TestFileSecretsPopulateConfig(t *testing.T) {
	t.Setenv("DATABASE_URL_FILE", writeSecret(t, "postgres://u:p@db:5432/bb?sslmode=disable\n"))
	t.Setenv("REDIS_URL_FILE", writeSecret(t, "redis://:pw@redis:6379\n"))
	t.Setenv("JWT_SECRET_FILE", writeSecret(t, strings.Repeat("a", 64)+"\n"))
	t.Setenv("ENCRYPTION_KEY_FILE", writeSecret(t, strings.Repeat("b", 64)))
	t.Setenv("BB_MINIO_ACCESS_KEY_FILE", writeSecret(t, "app-user\n"))
	t.Setenv("BB_MINIO_SECRET_KEY_FILE", writeSecret(t, "app-secret\r\n"))
	t.Setenv("BB_MAILER_USERNAME_FILE", writeSecret(t, "mailer-user"))
	t.Setenv("BB_MAILER_PASSWORD_FILE", writeSecret(t, "mailer-pass"))
	t.Setenv("BB_SSO_CLIENT_SECRET_FILE", writeSecret(t, "sso-secret"))
	t.Setenv("BB_METRICS_TOKEN_FILE", writeSecret(t, "metrics-token"))

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	checks := map[string][2]string{
		"database.url":      {cfg.Database.URL, "postgres://u:p@db:5432/bb?sslmode=disable"},
		"redis.url":         {cfg.Redis.URL, "redis://:pw@redis:6379"},
		"jwt.secret":        {cfg.JWT.Secret, strings.Repeat("a", 64)},
		"encryption.key":    {cfg.Encryption.Key, strings.Repeat("b", 64)},
		"minio.access_key":  {cfg.MinIO.AccessKey, "app-user"},
		"minio.secret_key":  {cfg.MinIO.SecretKey, "app-secret"},
		"mailer.username":   {cfg.Mailer.Username, "mailer-user"},
		"mailer.password":   {cfg.Mailer.Password, "mailer-pass"},
		"sso.client_secret": {cfg.SSO.ClientSecret, "sso-secret"},
		"metrics.token":     {cfg.Metrics.Token, "metrics-token"},
	}
	for key, c := range checks {
		if c[0] != c[1] {
			t.Errorf("%s = %q, want %q", key, c[0], c[1])
		}
	}
}

// An operator who sets JWT_SECRET in .env must win over the generated file;
// otherwise rotating the key by editing .env would silently do nothing.
func TestDirectEnvBeatsFile(t *testing.T) {
	t.Setenv("JWT_SECRET", "operator-chosen-secret-that-is-long-enough")
	t.Setenv("JWT_SECRET_FILE", writeSecret(t, "generated-secret-from-the-init-container"))

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.JWT.Secret != "operator-chosen-secret-that-is-long-enough" {
		t.Errorf("jwt.secret = %q, want the direct env value", cfg.JWT.Secret)
	}
}

// docker-compose.yml blanks DATABASE_URL in the container so a host-mode value
// from .env (pointing at localhost) cannot leak in; the file must then apply.
func TestEmptyDirectEnvFallsThroughToFile(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("DATABASE_URL_FILE", writeSecret(t, "postgres://from-file"))

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Database.URL != "postgres://from-file" {
		t.Errorf("database.url = %q, want the file value", cfg.Database.URL)
	}
}

// _FILE is environment-level configuration, so it outranks config.yaml just as
// a plain environment variable does.
func TestFileBeatsConfigFile(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("metrics:\n  token: from-yaml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BB_CONFIG_PATH", cfgPath)
	t.Setenv("BB_METRICS_TOKEN_FILE", writeSecret(t, "from-file"))

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Metrics.Token != "from-file" {
		t.Errorf("metrics.token = %q, want from-file", cfg.Metrics.Token)
	}
}

// An empty file means "deliberately not set" (init-secrets writes one for an
// encryption key it must not generate on an existing database). It must not
// override a lower-precedence source with "".
func TestEmptyFileIsUnset(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("encryption:\n  key: from-yaml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BB_CONFIG_PATH", cfgPath)
	t.Setenv("ENCRYPTION_KEY_FILE", writeSecret(t, "\n"))

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Encryption.Key != "from-yaml" {
		t.Errorf("encryption.key = %q, want the config.yaml value", cfg.Encryption.Key)
	}
}

// Booting without a secret the operator explicitly pointed at is worse than
// not booting: a missing DATABASE_URL starts the first-run installer, and a
// missing ENCRYPTION_KEY stores credentials in plaintext.
func TestUnreadableFileFailsLoad(t *testing.T) {
	t.Setenv("ENCRYPTION_KEY_FILE", filepath.Join(t.TempDir(), "does-not-exist"))
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with an unreadable ENCRYPTION_KEY_FILE")
	} else if !strings.Contains(err.Error(), "ENCRYPTION_KEY_FILE") {
		t.Errorf("error %q does not name the variable", err)
	}

	t.Setenv("ENCRYPTION_KEY_FILE", t.TempDir())
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with ENCRYPTION_KEY_FILE pointing at a directory")
	}

	big := writeSecret(t, strings.Repeat("x", maxSecretFileSize+1))
	t.Setenv("ENCRYPTION_KEY_FILE", big)
	if _, err := Load(); err == nil {
		t.Fatal("Load accepted an oversized secret file")
	}
}

// Only one line ending is trimmed; whitespace inside a secret is significant.
func TestReadSecretFileTrimming(t *testing.T) {
	cases := map[string]string{
		"plain":         "plain",
		"newline\n":     "newline",
		"crlf\r\n":      "crlf",
		" spaced \n":    " spaced ",
		"two-lines\n\n": "two-lines\n",
		"":              "",
		"tab\tinside\n": "tab\tinside",
	}
	for in, want := range cases {
		got, err := readSecretFile(writeSecret(t, in))
		if err != nil {
			t.Fatalf("readSecretFile(%q): %v", in, err)
		}
		if got != want {
			t.Errorf("readSecretFile(%q) = %q, want %q", in, got, want)
		}
	}
}

// Unrelated *_FILE variables (SSL_CERT_FILE is read by Go's own TLS stack)
// must never be pulled into configuration.
func TestUnlistedFileVariablesAreIgnored(t *testing.T) {
	t.Setenv("BB_SMTP_HOSTNAME_FILE", writeSecret(t, "should-not-apply.example"))
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SMTP.Hostname == "should-not-apply.example" {
		t.Error("a non-allowlisted _FILE variable was applied")
	}
}

// Every allowlisted variable must be the name Load() actually binds for its
// key, or <NAME>_FILE would be documented and silently ignored.
func TestFileSecretNamesMatchBindings(t *testing.T) {
	src, err := os.ReadFile("config.go")
	if err != nil {
		t.Fatal(err)
	}
	explicit := map[string]string{}
	for _, m := range regexp.MustCompile(`v\.BindEnv\("([a-z_.]+)", "([A-Z_]+)"\)`).FindAllStringSubmatch(string(src), -1) {
		explicit[m[1]] = m[2]
	}
	registered := registeredKeys(t)
	for _, s := range fileSecrets {
		want, ok := explicit[s.Key]
		if !ok {
			if !registered[s.Key] {
				t.Errorf("%s is allowlisted for _FILE but is not a registered key", s.Key)
				continue
			}
			want = "BB_" + strings.ToUpper(strings.ReplaceAll(s.Key, ".", "_"))
		}
		if s.Env != want {
			t.Errorf("%s: allowlisted as %s, but Load() binds %s", s.Key, s.Env, want)
		}
	}
}
