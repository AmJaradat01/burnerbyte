package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/netguard"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

// The MinIO the deployment configured (the bundled one, on the internal
// Docker network) stays reachable after the owner saves the bootstrap
// provider through the API, and for any minio provider pointing at exactly
// that host and port. Other internal hosts stay blocked by the SSRF guard.
func TestTrustedBootstrapEndpoint(t *testing.T) {
	guard, err := netguard.NewGuard(nil)
	if err != nil {
		t.Fatal(err)
	}
	src := NewStorageProviderSource(nil, func() config.MinIOConfig {
		return config.MinIOConfig{Endpoint: "10.20.30.40:9000", AccessKey: "bb", SecretKey: "bb-secret", Bucket: "burnerbyte"}
	}, t.TempDir())
	svc := NewStorageAdminService(nil, nil, nil, src, guard, nil, nil)
	ctx := context.Background()

	minio := func(endpoint string) storage.ProviderConfig {
		return storage.ProviderConfig{Bucket: "other", Endpoint: endpoint, AuthMode: storage.AuthAccessKey, AccessKeyID: "k"}
	}
	for _, ep := range []string{"10.20.30.40:9000", "http://10.20.30.40:9000"} {
		cfg, sec, err := storage.Normalize(storage.KindMinIO, minio(ep), storage.ProviderSecret{SecretAccessKey: "s"})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.CheckEndpoints(ctx, storage.KindMinIO, cfg, sec); err != nil {
			t.Errorf("configured MinIO %s refused: %v", ep, err)
		}
		if !src.TrustedEndpoint(storage.KindMinIO, cfg) {
			t.Errorf("configured MinIO %s not trusted", ep)
		}
	}

	// Another internal host, another port of the same host, or another kind
	// at the same address: still refused.
	for _, c := range []struct {
		kind string
		cfg  storage.ProviderConfig
	}{
		{storage.KindMinIO, minio("10.20.30.41:9000")},
		{storage.KindMinIO, minio("10.20.30.40:9001")},
		{storage.KindMinIO, minio("127.0.0.1:9000")},
		{storage.KindS3, storage.ProviderConfig{Bucket: "other", Region: "us-east-1", Endpoint: "10.20.30.40:9000", AuthMode: storage.AuthAccessKey, AccessKeyID: "k"}},
	} {
		cfg, sec, err := storage.Normalize(c.kind, c.cfg, storage.ProviderSecret{SecretAccessKey: "s"})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.CheckEndpoints(ctx, c.kind, cfg, sec); !errors.Is(err, ErrEndpointBlocked) {
			t.Errorf("%s %s: want ErrEndpointBlocked, got %v", c.kind, cfg.Endpoint, err)
		}
		if src.TrustedEndpoint(c.kind, cfg) {
			t.Errorf("%s %s trusted", c.kind, cfg.Endpoint)
		}
	}

	// A saved row (the bootstrap provider after the owner edited it, so no
	// longer managed by the configuration) is built without the guard only
	// when it points at the configured MinIO.
	rec := func(endpoint string) storage.Record {
		b, _ := json.Marshal(minio(endpoint))
		r, err := src.Record(ctx, &postgres.StorageProviderRow{ID: uuid.New(), Kind: storage.KindMinIO, Name: "Bundled storage", Config: b})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if !rec("10.20.30.40:9000").Trusted {
		t.Error("edited bootstrap provider on the configured MinIO is dialled through the guard")
	}
	if rec("10.20.30.99:9000").Trusted {
		t.Error("a provider on another internal host is trusted")
	}

	// Without a configured endpoint (local bootstrap), nothing is trusted.
	none := NewStorageProviderSource(nil, func() config.MinIOConfig { return config.MinIOConfig{} }, "")
	if none.TrustedEndpoint(storage.KindMinIO, minio("10.20.30.40:9000")) {
		t.Error("trusted without a configured endpoint")
	}
}
