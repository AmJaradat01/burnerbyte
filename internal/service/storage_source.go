package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"strings"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

// DefaultLocalStorageRoot is where the bootstrap provider keeps attachments
// when no MinIO endpoint is configured (relative to the working directory,
// as since 1.0).
const DefaultLocalStorageRoot = "./data/attachments"

// StorageProviderSource loads the configured storage providers from the
// database for storage.Manager. Precedence: every provider's settings come
// from its storage_providers row, except the bootstrap provider while it is
// still managed by the configuration (managed_by_config): its settings are
// config.yaml's minio: section and BB_MINIO_* (with the 1.29 admin
// editor's saved "storage" settings on top, as LoadFromDB applies them).
// Once the owner saves the bootstrap provider through the admin API, its row
// holds the settings and the minio: section is no longer read for it.
type StorageProviderSource struct {
	repo      *postgres.StorageProviderRepo
	bootstrap func() config.MinIOConfig
	localRoot string
}

// NewStorageProviderSource builds the source. bootstrap returns the minio:
// configuration in effect; localRoot is the directory the bootstrap
// provider uses when no MinIO endpoint is configured.
func NewStorageProviderSource(repo *postgres.StorageProviderRepo, bootstrap func() config.MinIOConfig, localRoot string) *StorageProviderSource {
	if localRoot == "" {
		localRoot = DefaultLocalStorageRoot
	}
	return &StorageProviderSource{repo: repo, bootstrap: bootstrap, localRoot: localRoot}
}

// BootstrapSettings maps the minio: configuration to provider settings: the
// bundled (or any) MinIO when an endpoint is set, else the local directory.
// The local layout is the one LocalFS always used: <root>/<bucket>/<key>.
func (s *StorageProviderSource) BootstrapSettings(kind string) (storage.ProviderConfig, storage.ProviderSecret) {
	mc := s.bootstrap()
	bucket := mc.Bucket
	if bucket == "" {
		bucket = "burnerbyte"
	}
	if kind == storage.KindLocal {
		return storage.ProviderConfig{Path: filepath.Join(s.localRoot, bucket)}, storage.ProviderSecret{}
	}
	cfg := storage.ProviderConfig{
		Bucket:       bucket,
		Endpoint:     mc.Endpoint,
		UseSSL:       mc.UseSSL,
		AuthMode:     storage.AuthAccessKey,
		AccessKeyID:  mc.AccessKey,
		Addressing:   storage.AddressingAuto,
		CreateBucket: true,
	}
	sec := storage.ProviderSecret{SecretAccessKey: mc.SecretKey}
	if ncfg, nsec, err := storage.Normalize(storage.KindMinIO, cfg, sec); err == nil {
		ncfg.CreateBucket = true
		return ncfg, nsec
	}
	return cfg, sec
}

// bootstrapKind is the kind the configuration asks for.
func (s *StorageProviderSource) bootstrapKind() string {
	if s.bootstrap().Endpoint == "" {
		return storage.KindLocal
	}
	return storage.KindMinIO
}

// Record turns one row into a registry record, resolving the bootstrap
// provider's settings from the configuration.
func (s *StorageProviderSource) Record(ctx context.Context, row *postgres.StorageProviderRow) (storage.Record, error) {
	rec := storage.Record{
		ID: row.ID, Kind: row.Kind, Name: row.Name, Active: row.Active, ManagedByConfig: row.ManagedByConfig,
	}
	if row.ManagedByConfig {
		var raw struct {
			Resolved bool `json:"bootstrap_resolved"`
		}
		_ = json.Unmarshal(row.Config, &raw)
		if !raw.Resolved {
			kind, err := s.repo.ResolveBootstrap(ctx, s.bootstrapKind())
			if err != nil {
				return rec, fmt.Errorf("resolve bootstrap storage provider: %w", err)
			}
			rec.Kind = kind
			slog.Info("bootstrap storage provider resolved from configuration", "kind", kind)
		}
		rec.Config, rec.Secret = s.BootstrapSettings(rec.Kind)
		rec.Trusted = true
		return rec, nil
	}
	if err := json.Unmarshal(row.Config, &rec.Config); err != nil {
		return rec, fmt.Errorf("storage provider %s config: %w", row.ID, err)
	}
	if len(row.Secret) > 0 {
		if err := json.Unmarshal(row.Secret, &rec.Secret); err != nil {
			return rec, fmt.Errorf("storage provider %s credential: %w", row.ID, err)
		}
	}
	// A local directory involves no network; nothing to guard. Nor does the
	// MinIO the deployment configured, when a provider saved here points at
	// exactly that server (see TrustedEndpoint).
	rec.Trusted = row.Kind == storage.KindLocal || s.TrustedEndpoint(row.Kind, rec.Config)
	return rec, nil
}

// TrustedEndpoint reports whether a provider of this kind and settings
// points at the MinIO server the deployment itself configured (the minio:
// section, BB_MINIO_ENDPOINT): kind minio and exactly the configured host
// and port. That server was chosen by the operator, not by an API caller,
// and the bundled one lives on the internal Docker network, so such a
// provider is not subject to the SSRF guard, before or after the owner
// saves the bootstrap provider's settings through the API. Every other
// endpoint, including other hosts on the same network, still is.
func (s *StorageProviderSource) TrustedEndpoint(kind string, cfg storage.ProviderConfig) bool {
	if s == nil || s.bootstrap == nil || kind != storage.KindMinIO || cfg.Endpoint == "" {
		return false
	}
	mc := s.bootstrap()
	if mc.Endpoint == "" {
		return false
	}
	bcfg, _, err := storage.Normalize(storage.KindMinIO, storage.ProviderConfig{
		Bucket: "burnerbyte", Endpoint: mc.Endpoint, UseSSL: mc.UseSSL, AuthMode: storage.AuthAccessKey,
		AccessKeyID: "x", Addressing: storage.AddressingAuto,
	}, storage.ProviderSecret{SecretAccessKey: "x"})
	if err != nil {
		return false
	}
	want, ok := canonicalHostPort(bcfg.Endpoint, bcfg.UseSSL)
	if !ok {
		return false
	}
	got, ok := canonicalHostPort(cfg.Endpoint, cfg.UseSSL)
	return ok && got == want
}

// canonicalHostPort lowercases the host and fills in the scheme's default
// port, so "MinIO:80" over http and "minio" compare equal.
func canonicalHostPort(hostport string, useSSL bool) (string, bool) {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		host, port = hostport, "80"
		if useSSL {
			port = "443"
		}
	}
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if host == "" || port == "" {
		return "", false
	}
	return net.JoinHostPort(host, port), true
}

// LoadProviders implements storage.RecordSource.
func (s *StorageProviderSource) LoadProviders(ctx context.Context) ([]storage.Record, error) {
	rows, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]storage.Record, 0, len(rows))
	for _, row := range rows {
		rec, err := s.Record(ctx, row)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, nil
}
