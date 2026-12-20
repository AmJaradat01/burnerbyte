package config

import (
	"net/url"
	"strings"
)

// Passwords that ship in this repository — the development values in
// .env.example, the Makefile and the CI service containers, the fallbacks the
// compose file used before v1.25, and the placeholders in config.example.yaml —
// plus the stock defaults of the images themselves. A deployment running on
// any of them is one leaked port away from handing out its database.
var (
	knownDefaultPostgresPasswords = []string{
		"burnerbyte", "password", "postgres", "change_me", "changeme",
	}
	knownDefaultRedisPasswords = []string{
		"burnerbyte-redis", "burnerbyte", "redis", "password", "change_me", "changeme",
	}
	knownDefaultMinIOSecrets = []string{
		"minioadmin", "burnerbyte-app-secret", "change_me", "changeme", "password",
	}
)

func isKnownDefault(candidate string, known []string) bool {
	c := strings.ToLower(candidate)
	for _, k := range known {
		if c == k {
			return true
		}
	}
	return false
}

// DefaultCredentialWarnings reports infrastructure credentials in cfg that are
// published defaults. It never returns the secret itself, only which
// connection uses one, so the result is safe to log.
//
// It warns rather than refusing to start: these are the intended values for a
// local `make docker-infra` stack, and the bundled services are not reachable
// from outside the compose network by default. The JWT signing key is handled
// separately and fatally in cmd/api, because a known signing key is an
// authentication bypass on its own.
func DefaultCredentialWarnings(c *Config) []string {
	var warnings []string

	if pw, ok := postgresPassword(c.Database.URL); ok && isKnownDefault(pw, knownDefaultPostgresPasswords) {
		warnings = append(warnings, "database.url uses a published default Postgres password; "+
			"set POSTGRES_PASSWORD (or remove it from .env so docker compose generates one) before exposing this deployment")
	}
	if pw, ok := urlPassword(c.Redis.URL); ok && isKnownDefault(pw, knownDefaultRedisPasswords) {
		warnings = append(warnings, "redis.url uses a published default Redis password; "+
			"set REDIS_PASSWORD (or remove it from .env so docker compose generates one) before exposing this deployment")
	}
	if c.MinIO.Endpoint != "" && (isKnownDefault(c.MinIO.SecretKey, knownDefaultMinIOSecrets) ||
		strings.EqualFold(c.MinIO.AccessKey, "minioadmin")) {
		warnings = append(warnings, "minio credentials are a published default; "+
			"set MINIO_APP_PASSWORD / MINIO_ROOT_PASSWORD (or remove them from .env so docker compose generates them)")
	}
	return warnings
}

// postgresPassword extracts the password from either DSN form pgx accepts: a
// postgres:// URL or a libpq keyword/value string ("host=... password=...").
func postgresPassword(dsn string) (string, bool) {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return "", false
	}
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		return urlPassword(dsn)
	}
	for _, field := range strings.Fields(dsn) {
		k, v, found := strings.Cut(field, "=")
		if found && strings.EqualFold(k, "password") {
			return strings.Trim(v, `'`), true
		}
	}
	return "", false
}

// urlPassword returns the password in a URL's userinfo. Redis URLs carry it as
// redis://:password@host, which net/url parses as an empty user with a
// password.
func urlPassword(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User == nil {
		return "", false
	}
	return u.User.Password()
}
