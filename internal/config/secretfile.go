package config

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/viper"
)

// fileEnvSuffix is appended to a secret's environment variable name to read the
// value from a file instead: JWT_SECRET_FILE=/run/secrets/jwt_secret. This is
// the convention used by Docker/Kubernetes secrets and by the official
// postgres, redis and minio images, and it is how docker-compose.yml hands the
// generated secrets to api and smtpd without ever putting them in `docker
// inspect` output or in the compose file.
const fileEnvSuffix = "_FILE"

// fileSecret is a setting that may be supplied through <Env>_FILE.
type fileSecret struct {
	Key string // viper key, e.g. "jwt.secret"
	Env string // environment variable that carries the value directly
}

// fileSecrets is a deliberate allowlist rather than "any variable ending in
// _FILE": SSL_CERT_FILE and friends are standard variables with their own
// meaning, and reading a certificate bundle into a config key because its name
// happened to match would be a silent and baffling misconfiguration. Only
// settings that carry a credential belong here; path-valued settings such as
// smtp.tls_cert already name a file.
var fileSecrets = []fileSecret{
	{Key: "database.url", Env: "DATABASE_URL"},
	{Key: "redis.url", Env: "REDIS_URL"},
	{Key: "jwt.secret", Env: "JWT_SECRET"},
	{Key: "encryption.key", Env: "ENCRYPTION_KEY"},
	{Key: "minio.access_key", Env: "BB_MINIO_ACCESS_KEY"},
	{Key: "minio.secret_key", Env: "BB_MINIO_SECRET_KEY"},
	{Key: "mailer.username", Env: "BB_MAILER_USERNAME"},
	{Key: "mailer.password", Env: "BB_MAILER_PASSWORD"},
	{Key: "sso.client_secret", Env: "BB_SSO_CLIENT_SECRET"},
	{Key: "metrics.token", Env: "BB_METRICS_TOKEN"},
}

// applyFileSecrets resolves <Env>_FILE for every allowlisted secret.
//
// Precedence, highest first:
//
//  1. <Env> set to a non-empty value — an operator who sets JWT_SECRET in .env
//     always wins over a generated file.
//  2. <Env>_FILE naming a readable file with non-empty content.
//  3. config.yaml, then the registered default.
//
// A file that is named but cannot be read is an error: silently booting
// without the secret would either fail later with a misleading message (no
// database configured → the first-run installer starts) or, worse, run with
// encryption at rest switched off. An empty file counts as unset, which lets a
// provisioning step say "deliberately not generated" (see init-secrets in
// docker-compose.yml) without inventing a sentinel value.
//
// Only one trailing line ending is stripped. `echo secret > file` and
// `printf secret > file` must produce the same value, but leading or embedded
// whitespace is part of the secret and is kept.
func applyFileSecrets(v *viper.Viper) error {
	for _, s := range fileSecrets {
		path := strings.TrimSpace(os.Getenv(s.Env + fileEnvSuffix))
		if path == "" {
			continue
		}
		if os.Getenv(s.Env) != "" {
			continue
		}
		value, err := readSecretFile(path)
		if err != nil {
			// The path is not secret; the content is never included.
			return fmt.Errorf("%s%s: %w", s.Env, fileEnvSuffix, err)
		}
		if value == "" {
			continue
		}
		v.Set(s.Key, value)
	}
	return nil
}

// maxSecretFileSize bounds how much is read: every supported value is a DSN,
// key or token well under this, so a larger file is a wrong path (a log, a
// certificate bundle) rather than a secret.
const maxSecretFileSize = 64 << 10

func readSecretFile(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s is a directory, not a file", path)
	}
	if info.Size() > maxSecretFileSize {
		return "", fmt.Errorf("%s is %d bytes; a secret file must be under %d", path, info.Size(), maxSecretFileSize)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	s := string(raw)
	s = strings.TrimSuffix(s, "\n")
	s = strings.TrimSuffix(s, "\r")
	return s, nil
}
