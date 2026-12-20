package database

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestParsePoolConfig_DefaultConnectTimeout(t *testing.T) {
	unsetEnv(t, "PGCONNECT_TIMEOUT")

	cases := map[string]string{
		"url":               "postgres://app:secret@db:5432/app?sslmode=disable",
		"url without query": "postgres://app:secret@db:5432/app",
		"keyword/value":     "host=db port=5432 user=app password=secret dbname=app sslmode=disable",
		"keyword/value one": "host=db",
	}
	for name, dsn := range cases {
		t.Run(name, func(t *testing.T) {
			cfg, err := parsePoolConfig(dsn)
			if err != nil {
				t.Fatalf("parsePoolConfig(%q): %v", dsn, err)
			}
			if got := cfg.ConnConfig.ConnectTimeout; got != defaultConnectTimeout {
				t.Fatalf("ConnectTimeout = %v, want %v", got, defaultConnectTimeout)
			}
			if cfg.ConnConfig.Host != "db" {
				t.Fatalf("Host = %q, want db", cfg.ConnConfig.Host)
			}
		})
	}
}

func TestParsePoolConfig_KeywordValueKeepsSettings(t *testing.T) {
	unsetEnv(t, "PGCONNECT_TIMEOUT")
	cfg, err := parsePoolConfig("host=db port=6543 user=app password=secret dbname=mail sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	c := cfg.ConnConfig
	if c.Port != 6543 || c.User != "app" || c.Password != "secret" || c.Database != "mail" {
		t.Fatalf("parsed %+v", c.Config)
	}
}

func TestParsePoolConfig_ExplicitTimeoutWins(t *testing.T) {
	unsetEnv(t, "PGCONNECT_TIMEOUT")
	cases := map[string]time.Duration{
		"postgres://app@db/app?connect_timeout=12":                12 * time.Second,
		"postgres://app@db/app?sslmode=disable&connect_timeout=0": 0,
		"host=db connect_timeout=9":                               9 * time.Second,
		"host=db connect_timeout = 7":                             7 * time.Second,
	}
	for dsn, want := range cases {
		cfg, err := parsePoolConfig(dsn)
		if err != nil {
			t.Fatalf("parsePoolConfig(%q): %v", dsn, err)
		}
		if got := cfg.ConnConfig.ConnectTimeout; got != want {
			t.Errorf("%q: ConnectTimeout = %v, want %v", dsn, got, want)
		}
	}
}

func TestParsePoolConfig_EnvTimeoutWins(t *testing.T) {
	t.Setenv("PGCONNECT_TIMEOUT", "21")
	cfg, err := parsePoolConfig("host=db")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.ConnConfig.ConnectTimeout; got != 21*time.Second {
		t.Fatalf("ConnectTimeout = %v, want 21s", got)
	}
}

func TestParsePoolConfig_ParameterNameOnly(t *testing.T) {
	unsetEnv(t, "PGCONNECT_TIMEOUT")
	// "connect_timeout" inside another value must not count as the parameter.
	cfg, err := parsePoolConfig("host=db application_name=no_connect_timeout_here")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.ConnConfig.ConnectTimeout; got != defaultConnectTimeout {
		t.Fatalf("ConnectTimeout = %v, want default", got)
	}
}

func TestParsePoolConfig_ErrorHidesPassword(t *testing.T) {
	unsetEnv(t, "PGCONNECT_TIMEOUT")
	for _, dsn := range []string{
		"postgres://app:hunter2pw@db:notaport/app",
		"host=db password=hunter2pw port=notaport",
		"postgres://app:hunter2pw@db/app?pool_max_conns=oops",
	} {
		_, err := parsePoolConfig(dsn)
		if err == nil {
			t.Fatalf("parsePoolConfig(%q): expected an error", dsn)
		}
		if strings.Contains(err.Error(), "hunter2pw") {
			t.Fatalf("error leaks the password: %v", err)
		}
	}
}

// unsetEnv removes key for the duration of the test, restoring it afterwards.
func unsetEnv(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "") // registers the restore
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
}
