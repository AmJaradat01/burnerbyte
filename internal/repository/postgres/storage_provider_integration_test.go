package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	appcrypto "github.com/amjaradat01/burnerbyte/internal/crypto"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// restoreProviders puts the active provider back and removes the providers
// a test added.
func restoreProviders(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	var active uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM storage_providers WHERE is_active`).Scan(&active); err != nil {
		t.Fatal(err)
	}
	var existing []uuid.UUID
	rows, err := pool.Query(ctx, `SELECT id FROM storage_providers`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id uuid.UUID
		_ = rows.Scan(&id)
		existing = append(existing, id)
	}
	rows.Close()
	t.Cleanup(func() {
		ctx := context.Background()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Error(err)
			return
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		for _, q := range []struct {
			sql string
			arg any
		}{
			{`UPDATE storage_providers SET is_active = FALSE WHERE is_active AND id <> $1`, active},
			{`UPDATE storage_providers SET is_active = TRUE WHERE id = $1`, active},
			{`DELETE FROM storage_deletion_queue WHERE provider_id <> ALL($1)`, existing},
			{`DELETE FROM storage_providers WHERE id <> ALL($1)`, existing},
		} {
			if _, err := tx.Exec(ctx, q.sql, q.arg); err != nil {
				t.Errorf("restore providers: %v", err)
				return
			}
		}
		if err := tx.Commit(ctx); err != nil {
			t.Errorf("restore providers: %v", err)
		}
	})
}

func newLocalRow(name string) *StorageProviderRow {
	return &StorageProviderRow{Kind: "local", Name: name, Config: json.RawMessage(`{"path":"/srv/` + name + `"}`)}
}

// Exactly one provider is active at any time: a second active row is
// refused at once, none at all is refused at commit, and Activate moves the
// flag in one transaction.
func TestIntegration_StorageProvidersExactlyOneActive(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	restoreProviders(t, pool)
	ctx := context.Background()
	repo := NewStorageProviderRepo(pool, nil)
	p := newLocalRow("one-active-" + uuid.NewString()[:6])
	if err := repo.Create(ctx, p, time.Now(), "ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE storage_providers SET is_active = TRUE WHERE id = $1`, p.ID); err == nil {
		t.Fatal("a second active provider was allowed")
	}
	if _, err := pool.Exec(ctx, `UPDATE storage_providers SET is_active = FALSE WHERE is_active`); err == nil {
		t.Fatal("no active provider was allowed")
	}
	if err := repo.Activate(ctx, p.ID, uuid.Nil); err != nil {
		t.Fatal(err)
	}
	var active uuid.UUID
	var n int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*), MIN(id::text)::uuid FROM storage_providers WHERE is_active`).Scan(&n, &active); err != nil || n != 1 || active != p.ID {
		t.Fatalf("active: %d %s %v", n, active, err)
	}
	// Activating the active provider again changes nothing.
	if err := repo.Activate(ctx, p.ID, uuid.Nil); err != nil {
		t.Fatal(err)
	}
	if err := repo.Activate(ctx, uuid.New(), uuid.Nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("activating an unknown provider: %v", err)
	}
	// Names are unique, ignoring case and surrounding space.
	if err := repo.Create(ctx, newLocalRow(" "+strings.ToUpper(p.Name)+" "), time.Now(), "ok"); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate name: %v", err)
	}
}

// A provider is removed only when it is inactive and nothing lives on it:
// no attachment rows, nothing waiting to be deleted.
func TestIntegration_StorageProviderDeleteRefusals(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	restoreProviders(t, pool)
	ctx := context.Background()
	repo := NewStorageProviderRepo(pool, nil)
	p := newLocalRow("delete-" + uuid.NewString()[:6])
	if err := repo.Create(ctx, p, time.Now(), "ok"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, BootstrapStorageProviderID); !errors.Is(err, ErrProviderActive) {
		// Only when the bootstrap provider is the active one, as on a test
		// database.
		var active bool
		_ = pool.QueryRow(ctx, `SELECT is_active FROM storage_providers WHERE id = $1`, BootstrapStorageProviderID).Scan(&active)
		if active {
			t.Fatalf("deleting the active provider: %v", err)
		}
	}
	f := seedAttachments(t, pool, 2)
	if _, err := pool.Exec(ctx, `UPDATE attachments SET provider_id = $1 WHERE storage_key = ANY($2)`, p.ID, f.keys); err != nil {
		t.Fatal(err)
	}
	var inUse *ProviderInUseError
	if err := repo.Delete(ctx, p.ID); !errors.As(err, &inUse) || inUse.Objects != 2 {
		t.Fatalf("delete with files: %v", err)
	}
	usage, err := repo.Usage(ctx)
	if err != nil || usage[p.ID].Objects != 2 || usage[p.ID].Bytes != 2 {
		t.Fatalf("usage: %+v %v", usage[p.ID], err)
	}
	// Deleting the rows queues the objects for deletion from p; that still
	// blocks the removal.
	if _, err := pool.Exec(ctx, `DELETE FROM attachments WHERE storage_key = ANY($1)`, f.keys); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, p.ID); !errors.As(err, &inUse) || inUse.Objects != 0 || inUse.PendingDeletion != 2 {
		t.Fatalf("delete with queued deletions: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM storage_deletion_queue WHERE provider_id = $1`, p.ID); err != nil {
		t.Fatal(err)
	}
	// The foreign keys refuse a delete that skipped the checks.
	if err := repo.Delete(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Get(ctx, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

// Credentials are encrypted at rest and refused without a key.
func TestIntegration_StorageProviderSecretEncrypted(t *testing.T) {
	pool := testPool(t)
	// restoreProviders removes every provider added meanwhile, other
	// packages' included: like the other tests here, run alone.
	sweeplock.Exclusive(t, pool)
	restoreProviders(t, pool)
	ctx := context.Background()
	enc, err := appcrypto.NewEncryptor("000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	if err != nil {
		t.Fatal(err)
	}
	secret := json.RawMessage(`{"secret_access_key":"plain-secret-value"}`)
	if err := NewStorageProviderRepo(pool, nil).Create(ctx, &StorageProviderRow{Kind: "s3", Name: "x-" + uuid.NewString()[:6],
		Config: json.RawMessage(`{}`), Secret: secret}, time.Now(), ""); !errors.Is(err, ErrSecretNeedsKey) {
		t.Fatalf("without a key: %v", err)
	}
	repo := NewStorageProviderRepo(pool, enc)
	p := &StorageProviderRow{Kind: "s3", Name: "enc-" + uuid.NewString()[:6], Config: json.RawMessage(`{}`), Secret: secret}
	if err := repo.Create(ctx, p, time.Now(), ""); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := pool.QueryRow(ctx, `SELECT secret_encrypted FROM storage_providers WHERE id = $1`, p.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "plain-secret-value") {
		t.Fatal("secret stored in plain text")
	}
	got, err := repo.Get(ctx, p.ID)
	if err != nil || string(got.Secret) != string(secret) {
		t.Fatalf("decrypted secret: %s %v", got.Secret, err)
	}
}
