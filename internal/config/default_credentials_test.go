package config

import (
	"strings"
	"testing"
)

func TestDefaultCredentialWarnings(t *testing.T) {
	tests := []struct {
		name string
		cfg  *Config
		want []string // substrings, one per expected warning, in order
	}{
		{
			name: "development defaults from .env.example",
			cfg: &Config{
				Database: DatabaseConfig{URL: "postgres://burnerbyte:burnerbyte@localhost:5432/burnerbyte?sslmode=disable"},
				Redis:    RedisConfig{URL: "redis://:burnerbyte-redis@localhost:6379/0"},
				MinIO:    MinIOConfig{Endpoint: "localhost:9000", AccessKey: "burnerbyte-app", SecretKey: "burnerbyte-app-secret"},
			},
			want: []string{"database.url", "redis.url", "minio"},
		},
		{
			name: "pre-v1.25 Makefile and CI values",
			cfg: &Config{
				Database: DatabaseConfig{URL: "postgresql://postgres:password@db/burnerbyte"},
				MinIO:    MinIOConfig{Endpoint: "minio:9000", AccessKey: "minioadmin", SecretKey: "something-random-but-root-user"},
			},
			want: []string{"database.url", "minio"},
		},
		{
			name: "keyword/value DSN",
			cfg:  &Config{Database: DatabaseConfig{URL: "host=db user=bb password=Postgres dbname=bb"}},
			want: []string{"database.url"},
		},
		{
			name: "generated secrets",
			cfg: &Config{
				Database: DatabaseConfig{URL: "postgres://burnerbyte:4f9c1e0a8b7d6c5e@postgres:5432/burnerbyte"},
				Redis:    RedisConfig{URL: "redis://:0f1e2d3c4b5a6978@redis:6379"},
				MinIO:    MinIOConfig{Endpoint: "minio:9000", AccessKey: "burnerbyte-app", SecretKey: "9a8b7c6d5e4f3a2b"},
			},
		},
		{
			name: "default MinIO secret with no endpoint is not in use",
			cfg:  &Config{MinIO: MinIOConfig{AccessKey: "minioadmin", SecretKey: "minioadmin"}},
		},
		{
			name: "redis without a password is not a published password",
			cfg:  &Config{Redis: RedisConfig{URL: "redis://localhost:6379/0"}},
		},
		{
			name: "unparseable values never panic",
			cfg: &Config{
				Database: DatabaseConfig{URL: "postgres://%zz"},
				Redis:    RedisConfig{URL: "::not a url::"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DefaultCredentialWarnings(tt.cfg)
			if len(got) != len(tt.want) {
				t.Fatalf("got %d warnings %q, want %d", len(got), got, len(tt.want))
			}
			for i, w := range tt.want {
				if !strings.HasPrefix(got[i], w) {
					t.Errorf("warning %d = %q, want prefix %q", i, got[i], w)
				}
			}
		})
	}
}

// The warning is logged, so it must never contain the credential it flags.
func TestDefaultCredentialWarningsDoNotLeakSecrets(t *testing.T) {
	cfg := Config{
		Database: DatabaseConfig{URL: "postgres://u:burnerbyte@h/db"},
		Redis:    RedisConfig{URL: "redis://:burnerbyte-redis@h:6379"},
		MinIO:    MinIOConfig{Endpoint: "h:9000", AccessKey: "minioadmin", SecretKey: "minioadmin"},
	}
	for _, w := range DefaultCredentialWarnings(&cfg) {
		for _, secret := range []string{"u:burnerbyte@", ":burnerbyte-redis@", "minioadmin"} {
			if strings.Contains(w, secret) {
				t.Errorf("warning %q contains the credential %q", w, secret)
			}
		}
	}
}
