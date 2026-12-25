package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// A move's selection is resolved resolveBatch files per statement, in the
// files' (created_at, id) order: every selected file becomes exactly one
// item, in that order, and the job's totals count each once, also when the
// files fill the last batch exactly and when a catch-up pass adds the files
// that arrived meanwhile.
func TestIntegration_ResolveSelectionInBatches(t *testing.T) {
	pool := testPool(t)
	// Moves are global: one active job at a time.
	sweeplock.Exclusive(t, pool)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `UPDATE storage_migration_jobs SET state = 'cancelled', finished_at = NOW()
	  WHERE state IN ('queued', 'running', 'paused', 'cancelling')`); err != nil {
		t.Fatal(err)
	}
	prev := resolveBatch
	resolveBatch = 2
	t.Cleanup(func() { resolveBatch = prev })

	f := seedAttachments(t, pool, 6)
	t.Cleanup(func() { dropAttachmentFixture(pool, f) })
	// Distinct sizes, and creation times out of insertion order, so the
	// order and the byte total are checked.
	order := []int{3, 0, 5, 1, 4, 2}
	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	for rank, i := range order {
		if _, err := pool.Exec(ctx, `UPDATE attachments SET size_bytes = $2, created_at = $3 WHERE email_id = $1`,
			f.emailIDs[i], 10+i, base.Add(time.Duration(rank)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	var target uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO storage_providers (kind, name, config) VALUES ('local', $1, '{}') RETURNING id`,
		"resolve "+uuid.NewString()[:8]).Scan(&target); err != nil {
		t.Fatal(err)
	}
	repo := NewStorageMigrationRepo(pool)
	j := &MigrationJob{Mode: MigrationModeMove, State: JobQueued, TargetProviderID: &target, SourceDeletion: SourceDeleteImmediate,
		Concurrency: 1, IncludeNewFiles: true, SelectionKind: SelectionFilter,
		Selection: MigrationSelection{Filter: &InventoryFilter{OrgIDs: []uuid.UUID{f.orgID}}}}
	if err := repo.CreateJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = pool.Exec(ctx, `DELETE FROM storage_migration_jobs WHERE id = $1`, j.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM storage_providers WHERE id = $1`, target)
	})

	started, ok, err := repo.StartJob(ctx, j.ID)
	if err != nil || !ok {
		t.Fatalf("start: %v %v", ok, err)
	}
	// 6 files in batches of 2: the last batch is full, and one more,
	// empty, statement ends the walk.
	if started.State != JobRunning || started.TotalItems != 6 || started.TotalBytes != 10+11+12+13+14+15 {
		t.Fatalf("started: %s, %d items, %d bytes", started.State, started.TotalItems, started.TotalBytes)
	}
	itemEmails := func() []uuid.UUID {
		rows, err := pool.Query(ctx, `SELECT a.email_id FROM storage_migration_items it JOIN attachments a ON a.id = it.attachment_id
		  WHERE it.job_id = $1 ORDER BY it.id`, j.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []uuid.UUID
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			out = append(out, id)
		}
		return out
	}
	got := itemEmails()
	if len(got) != len(order) {
		t.Fatalf("%d items, want %d", len(got), len(order))
	}
	for rank, i := range order {
		if got[rank] != f.emailIDs[i] {
			t.Fatalf("item %d is email %s, want %s (files in creation order)", rank, got[rank], f.emailIDs[i])
		}
	}

	// Files that arrive meanwhile are added by the catch-up pass, once.
	more := seedAttachments(t, pool, 3)
	t.Cleanup(func() { dropAttachmentFixture(pool, more) })
	if _, err := pool.Exec(ctx, `UPDATE inboxes SET domain_id = $2, domain_assignment_id = $3 WHERE id = $1`,
		more.inboxID, f.domainID, f.assignmentID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE storage_migration_items SET state = 'moved' WHERE job_id = $1`, j.ID); err != nil {
		t.Fatal(err)
	}
	res, err := repo.Finish(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Caughtup != 3 || res.Finished || res.Job.TotalItems != 9 || res.Job.TotalBytes != 10+11+12+13+14+15+3 {
		t.Fatalf("catch-up: %+v, job %d items %d bytes", res, res.Job.TotalItems, res.Job.TotalBytes)
	}
	if n := len(itemEmails()); n != 9 {
		t.Fatalf("%d items after the catch-up, want 9", n)
	}
}

// dropAttachmentFixture removes a seeded organization and the deletion
// queue rows its attachments left.
func dropAttachmentFixture(pool interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}, f attachmentFixture) {
	ctx := context.Background()
	_, _ = pool.Exec(ctx, `DELETE FROM emails WHERE id = ANY($1)`, f.emailIDs)
	_, _ = pool.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, f.orgID)
	_, _ = pool.Exec(ctx, `DELETE FROM storage_deletion_queue WHERE provider_id = $1 AND storage_key = ANY($2)`, BootstrapStorageProviderID, f.keys)
}
