package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// The bootstrap provider takes its settings from the minio: configuration
// while it is managed by it, and its kind is fixed the first time a 1.30
// process starts: minio with an endpoint, the local directory (the layout
// 1.29 used, <root>/<bucket>) without one. A later change of configuration
// does not move it to another kind of store.
func TestStorageSourceBootstrapIntegration(t *testing.T) {
	pool := svcTestPool(t)
	sweeplock.Exclusive(t, pool)
	ctx := context.Background()
	var kind string
	var cfgJSON []byte
	var managed bool
	if err := pool.QueryRow(ctx, `SELECT kind, config, managed_by_config FROM storage_providers WHERE id = $1`,
		postgres.BootstrapStorageProviderID).Scan(&kind, &cfgJSON, &managed); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `UPDATE storage_providers SET kind = $2, config = $3, managed_by_config = $4 WHERE id = $1`,
			postgres.BootstrapStorageProviderID, kind, cfgJSON, managed)
	})
	if _, err := pool.Exec(ctx, `UPDATE storage_providers SET kind = 'minio', config = '{"bootstrap_resolved": false}', managed_by_config = TRUE WHERE id = $1`,
		postgres.BootstrapStorageProviderID); err != nil {
		t.Fatal(err)
	}

	mc := config.MinIOConfig{Endpoint: "minio:9000", AccessKey: "bbadmin", SecretKey: "bb-secret", Bucket: "mail"}
	root := t.TempDir()
	repo := postgres.NewStorageProviderRepo(pool, nil)
	src := NewStorageProviderSource(repo, func() config.MinIOConfig { return mc }, root)
	row, err := repo.Get(ctx, postgres.BootstrapStorageProviderID)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := src.Record(ctx, row)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Kind != storage.KindMinIO || !rec.Trusted || rec.Config.Endpoint != "minio:9000" || rec.Config.Bucket != "mail" ||
		rec.Config.AccessKeyID != "bbadmin" || rec.Secret.SecretAccessKey != "bb-secret" || !rec.Config.CreateBucket {
		t.Fatalf("bootstrap record: %+v", rec)
	}
	// Recorded once: without an endpoint now, it stays MinIO.
	mc.Endpoint = ""
	row, _ = repo.Get(ctx, postgres.BootstrapStorageProviderID)
	var raw map[string]any
	_ = json.Unmarshal(row.Config, &raw)
	if raw["bootstrap_resolved"] != true || row.Kind != storage.KindMinIO {
		t.Fatalf("row after resolving: %s %s", row.Kind, row.Config)
	}
	if rec, _ = src.Record(ctx, row); rec.Kind != storage.KindMinIO {
		t.Fatalf("kind changed with the configuration: %s", rec.Kind)
	}

	// A fresh install without an endpoint resolves to the local directory.
	if _, err := pool.Exec(ctx, `UPDATE storage_providers SET config = '{"bootstrap_resolved": false}' WHERE id = $1`,
		postgres.BootstrapStorageProviderID); err != nil {
		t.Fatal(err)
	}
	row, _ = repo.Get(ctx, postgres.BootstrapStorageProviderID)
	if rec, err = src.Record(ctx, row); err != nil || rec.Kind != storage.KindLocal || rec.Config.Path != filepath.Join(root, "mail") {
		t.Fatalf("local bootstrap: %+v %v", rec, err)
	}
}
