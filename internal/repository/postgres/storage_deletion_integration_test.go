package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// seedInboxWithAttachments creates org/user/team/domain/assignment/inbox, one
// email per entry in keys, and one attachment per key. It returns the ids
// needed to delete through each cascade path.
type attachmentFixture struct {
	orgID, teamID, domainID, assignmentID, inboxID uuid.UUID
	emailIDs                                       []uuid.UUID
	keys                                           []string
}

func seedAttachments(t *testing.T, pool *pgxpool.Pool, n int) attachmentFixture {
	t.Helper()
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("seed: %v\n%s", err, sql)
		}
	}
	f := attachmentFixture{orgID: seedOrg(t, pool), teamID: uuid.New(), domainID: uuid.New(), assignmentID: uuid.New(), inboxID: uuid.New()}
	userID := uuid.New()
	exec(`INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,'U',true)`, userID, "sdq-"+userID.String()[:8]+"@x.test")
	exec(`INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,'T',$3,'{}'::jsonb)`, f.teamID, f.orgID, "t-"+f.teamID.String()[:8])
	exec(`INSERT INTO domains (id, org_id, domain_name) VALUES ($1,$2,$3)`, f.domainID, f.orgID, "sdq-"+f.domainID.String()[:8]+".test")
	exec(`INSERT INTO domain_assignments (id, team_id, domain_id, access_level, settings) VALUES ($1,$2,$3,'full','{}'::jsonb)`, f.assignmentID, f.teamID, f.domainID)
	addr := "box-" + f.inboxID.String()[:8]
	exec(`INSERT INTO inboxes (id, domain_assignment_id, domain_id, created_by, address, full_address, is_active, expires_at)
	      VALUES ($1,$2,$3,$4,$5,$6,true, NOW() + interval '1 hour')`, f.inboxID, f.assignmentID, f.domainID, userID, addr, addr+"@x.test")
	for i := 0; i < n; i++ {
		eid := uuid.New()
		key := "attachments/" + eid.String() + "/" + uuid.New().String() + "/f.bin"
		exec(`INSERT INTO emails (id, inbox_id, from_address, to_address, expires_at) VALUES ($1,$2,'a@b.test','c@d.test', NOW() + interval '1 hour')`, eid, f.inboxID)
		exec(`INSERT INTO attachments (id, email_id, filename, content_type, size_bytes, storage_key, provider_id) VALUES ($1,$2,'f.bin','application/octet-stream',1,$3,$4)`,
			uuid.New(), eid, key, BootstrapStorageProviderID)
		f.emailIDs = append(f.emailIDs, eid)
		f.keys = append(f.keys, key)
	}
	return f
}

func queuedKeys(t *testing.T, pool *pgxpool.Pool, keys []string) map[string]bool {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT storage_key FROM storage_deletion_queue WHERE storage_key = ANY($1) AND provider_id = $2`,
		keys, BootstrapStorageProviderID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var k string
		_ = rows.Scan(&k)
		out[k] = true
	}
	return out
}

// Every cascade path that removes attachment rows must queue their objects.
func TestIntegration_AttachmentDeleteTriggerCoversCascades(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	ctx := context.Background()

	paths := []struct {
		name string
		del  func(f attachmentFixture) error
	}{
		{"direct attachment delete", func(f attachmentFixture) error {
			_, err := pool.Exec(ctx, `DELETE FROM attachments WHERE email_id = ANY($1)`, f.emailIDs)
			return err
		}},
		{"email delete", func(f attachmentFixture) error {
			_, err := pool.Exec(ctx, `DELETE FROM emails WHERE id = ANY($1)`, f.emailIDs)
			return err
		}},
		{"expired email cleanup", func(f attachmentFixture) error {
			if _, err := pool.Exec(ctx, `UPDATE emails SET expires_at = NOW() - interval '1 minute' WHERE id = ANY($1)`, f.emailIDs); err != nil {
				return err
			}
			_, err := NewEmailRepo(pool).DeleteExpired(ctx)
			return err
		}},
		{"inbox delete", func(f attachmentFixture) error {
			_, err := pool.Exec(ctx, `DELETE FROM inboxes WHERE id = $1`, f.inboxID)
			return err
		}},
		{"org delete", func(f attachmentFixture) error {
			_, err := pool.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, f.orgID)
			return err
		}},
	}
	for _, p := range paths {
		t.Run(p.name, func(t *testing.T) {
			f := seedAttachments(t, pool, 3)
			if len(queuedKeys(t, pool, f.keys)) != 0 {
				t.Fatal("nothing should be queued before the delete")
			}
			if err := p.del(f); err != nil {
				t.Fatalf("delete: %v", err)
			}
			if got := queuedKeys(t, pool, f.keys); len(got) != len(f.keys) {
				t.Fatalf("queued %d of %d keys", len(got), len(f.keys))
			}
			_, _ = pool.Exec(ctx, `DELETE FROM storage_deletion_queue WHERE storage_key = ANY($1)`, f.keys)
		})
	}
}

// seedSecondProvider adds an inactive local-disk provider for the test and
// removes it afterwards.
func seedSecondProvider(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	id := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO storage_providers (id, kind, name, config) VALUES ($1, 'local', $2, '{"path":"/tmp/x"}')`,
		id, "second-"+id.String()[:8]); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM storage_deletion_queue WHERE provider_id = $1`, id)
		_, _ = pool.Exec(context.Background(), `DELETE FROM storage_providers WHERE id = $1`, id)
	})
	return id
}

func TestIntegration_StorageDeletionQueueLifecycle(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	ctx := context.Background()
	repo := NewStorageDeletionRepo(pool)
	boot := BootstrapStorageProviderID

	// Isolate: this test owns the queue for its duration.
	if _, err := pool.Exec(ctx, `DELETE FROM storage_deletion_queue`); err != nil {
		t.Fatal(err)
	}
	f := seedAttachments(t, pool, 2)
	other := seedSecondProvider(t, pool)
	orphan := "attachments/orphan/" + uuid.New().String() + "/x.bin"

	// FilterOrphans: referenced keys are excluded, unknown keys kept. A key
	// is referenced only on the provider its row names: the same key on
	// another provider is an orphan there.
	got, err := repo.FilterOrphans(ctx, boot, []string{f.keys[0], orphan})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != orphan {
		t.Fatalf("FilterOrphans = %v, want only the orphan", got)
	}
	if got, _ := repo.FilterOrphans(ctx, other, []string{f.keys[0]}); len(got) != 1 {
		t.Fatalf("a key referenced on another provider is an orphan here: %v", got)
	}
	if n, err := repo.Enqueue(ctx, boot, []string{orphan, orphan}); err != nil || n != 1 {
		t.Fatalf("Enqueue = %d, %v", n, err)
	}
	if got, _ := repo.FilterOrphans(ctx, boot, []string{orphan}); len(got) != 0 {
		t.Fatal("an already-queued key is not a new orphan")
	}
	// The same key on another provider is a separate queue item.
	if n, err := repo.Enqueue(ctx, other, []string{orphan}); err != nil || n != 1 {
		t.Fatalf("Enqueue on the second provider = %d, %v", n, err)
	}

	// Claim leases the items; a second claim sees nothing.
	items, err := repo.Claim(ctx, 10, time.Minute)
	if err != nil || len(items) != 2 {
		t.Fatalf("Claim = %v, %v", items, err)
	}
	providers := map[uuid.UUID]bool{}
	for _, it := range items {
		if it.StorageKey != orphan {
			t.Fatalf("claimed %v", it)
		}
		providers[it.ProviderID] = true
	}
	if !providers[boot] || !providers[other] {
		t.Fatalf("claimed providers %v", providers)
	}
	if again, _ := repo.Claim(ctx, 10, time.Minute); len(again) != 0 {
		t.Fatalf("leased item claimed twice: %v", again)
	}

	// Fail reschedules with the error recorded, for that provider only.
	if err := repo.Fail(ctx, boot, orphan, "boom", time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	items, _ = repo.Claim(ctx, 10, time.Minute)
	if len(items) != 1 || items[0].Attempts != 1 || items[0].ProviderID != boot {
		t.Fatalf("after Fail: %v", items)
	}
	var lastErr string
	_ = pool.QueryRow(ctx, `SELECT last_error FROM storage_deletion_queue WHERE storage_key=$1 AND provider_id=$2`, orphan, boot).Scan(&lastErr)
	if lastErr != "boom" {
		t.Fatalf("last_error = %q", lastErr)
	}

	if err := repo.Complete(ctx, boot, []string{orphan}); err != nil {
		t.Fatal(err)
	}
	if n, _ := repo.Pending(ctx); n != 1 {
		t.Fatalf("pending = %d after completing one provider's item, want 1", n)
	}
	if err := repo.Complete(ctx, other, []string{orphan}); err != nil {
		t.Fatal(err)
	}
	if n, _ := repo.Pending(ctx); n != 0 {
		t.Fatalf("pending = %d after Complete", n)
	}
}
