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
		exec(`INSERT INTO attachments (id, email_id, filename, content_type, size_bytes, storage_key) VALUES ($1,$2,'f.bin','application/octet-stream',1,$3)`, uuid.New(), eid, key)
		f.emailIDs = append(f.emailIDs, eid)
		f.keys = append(f.keys, key)
	}
	return f
}

func queuedKeys(t *testing.T, pool *pgxpool.Pool, keys []string) map[string]bool {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT storage_key FROM storage_deletion_queue WHERE storage_key = ANY($1)`, keys)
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

func TestIntegration_StorageDeletionQueueLifecycle(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	ctx := context.Background()
	repo := NewStorageDeletionRepo(pool)

	// Isolate: this test owns the queue for its duration.
	if _, err := pool.Exec(ctx, `DELETE FROM storage_deletion_queue`); err != nil {
		t.Fatal(err)
	}
	f := seedAttachments(t, pool, 2)
	orphan := "attachments/orphan/" + uuid.New().String() + "/x.bin"

	// FilterOrphans: referenced keys are excluded, unknown keys kept.
	got, err := repo.FilterOrphans(ctx, []string{f.keys[0], orphan})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != orphan {
		t.Fatalf("FilterOrphans = %v, want only the orphan", got)
	}
	if n, err := repo.Enqueue(ctx, []string{orphan, orphan}); err != nil || n != 1 {
		t.Fatalf("Enqueue = %d, %v", n, err)
	}
	if got, _ := repo.FilterOrphans(ctx, []string{orphan}); len(got) != 0 {
		t.Fatal("an already-queued key is not a new orphan")
	}

	// Claim leases the item; a second claim sees nothing.
	items, err := repo.Claim(ctx, 10, time.Minute)
	if err != nil || len(items) != 1 || items[0].StorageKey != orphan {
		t.Fatalf("Claim = %v, %v", items, err)
	}
	if again, _ := repo.Claim(ctx, 10, time.Minute); len(again) != 0 {
		t.Fatalf("leased item claimed twice: %v", again)
	}

	// Fail reschedules with the error recorded.
	if err := repo.Fail(ctx, orphan, "boom", time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	items, _ = repo.Claim(ctx, 10, time.Minute)
	if len(items) != 1 || items[0].Attempts != 1 {
		t.Fatalf("after Fail: %v", items)
	}
	var lastErr string
	_ = pool.QueryRow(ctx, `SELECT last_error FROM storage_deletion_queue WHERE storage_key=$1`, orphan).Scan(&lastErr)
	if lastErr != "boom" {
		t.Fatalf("last_error = %q", lastErr)
	}

	if err := repo.Complete(ctx, []string{orphan}); err != nil {
		t.Fatal(err)
	}
	if n, _ := repo.Pending(ctx); n != 0 {
		t.Fatalf("pending = %d after Complete", n)
	}
}
