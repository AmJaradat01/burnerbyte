package postgres

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// rescanningPlan makes the planner of tx's statements choose a nested loop
// that runs a sub-select again for every outer row, without materializing
// it: the plan under which `WHERE id IN (SELECT ... LIMIT n FOR UPDATE SKIP
// LOCKED)` ignores its limit. The batch statements must keep their limit
// under it, as under the planner's usual choices.
func rescanningPlan(t *testing.T, tx pgx.Tx) {
	t.Helper()
	for _, s := range []string{
		"enable_hashjoin", "enable_mergejoin", "enable_hashagg", "enable_sort",
		"enable_bitmapscan", "enable_material",
	} {
		if _, err := tx.Exec(context.Background(), "SET LOCAL "+s+" = off"); err != nil {
			t.Fatal(err)
		}
	}
}

func beginRolledBack(t *testing.T) pgx.Tx {
	t.Helper()
	pool := testPool(t)
	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}

// Each batch of deleteSkipLocked deletes at most its batch size, whatever
// plan PostgreSQL picks, and the batches together delete every matching row.
func TestIntegration_DeleteSkipLocked_HonoursBatchSize(t *testing.T) {
	for _, plan := range []string{"default plan", "rescanning plan"} {
		t.Run(plan, func(t *testing.T) {
			ctx := context.Background()
			tx := beginRolledBack(t)
			if plan == "rescanning plan" {
				rescanningPlan(t, tx)
			}
			if _, err := tx.Exec(ctx, `CREATE TEMP TABLE batch_rows (id bigserial PRIMARY KEY, keep boolean NOT NULL) ON COMMIT DROP`); err != nil {
				t.Fatal(err)
			}
			// 50 rows to delete, 10 to keep.
			if _, err := tx.Exec(ctx, `INSERT INTO batch_rows (keep) SELECT g > 50 FROM generate_series(1, 60) g`); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(ctx, `ANALYZE batch_rows`); err != nil {
				t.Fatal(err)
			}
			remaining := func() (n int) {
				t.Helper()
				if err := tx.QueryRow(ctx, `SELECT count(*) FROM batch_rows WHERE NOT keep`).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			for want := 50; want > 0; {
				n, err := deleteSkipLockedBatch(ctx, tx, "batch_rows", `NOT keep`, 7)
				if err != nil {
					t.Fatal(err)
				}
				if exp := min(7, want); n != int64(exp) {
					t.Fatalf("batch deleted %d rows, want %d (of %d left)", n, exp, want)
				}
				want -= int(n)
				if got := remaining(); got != want {
					t.Fatalf("%d rows left, want %d", got, want)
				}
			}
			// The loop: 2,500 more rows go in three batches of at most 1,000.
			if _, err := tx.Exec(ctx, `INSERT INTO batch_rows (keep) SELECT false FROM generate_series(1, 2500)`); err != nil {
				t.Fatal(err)
			}
			total, err := deleteSkipLocked(ctx, tx, "batch_rows", `NOT keep AND id > $1`, 0)
			if err != nil || total != 2500 || remaining() != 0 {
				t.Fatalf("deleteSkipLocked: %d rows, err %v, %d left", total, err, remaining())
			}
			var kept int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM batch_rows WHERE keep`).Scan(&kept); err != nil || kept != 10 {
				t.Fatalf("kept %d rows, want 10 (%v)", kept, err)
			}
		})
	}
}

// A claim of the storage deletion queue leases at most its limit, whatever
// plan PostgreSQL picks: the oldest due items, and no others.
func TestIntegration_StorageDeletionClaim_HonoursLimit(t *testing.T) {
	for _, plan := range []string{"default plan", "rescanning plan"} {
		t.Run(plan, func(t *testing.T) {
			ctx := context.Background()
			tx := beginRolledBack(t)
			if plan == "rescanning plan" {
				rescanningPlan(t, tx)
			}
			// Due long before anything another test queues, so they are the
			// oldest due items; the transaction is rolled back, so no other
			// test sees them.
			base := time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC)
			prefix := fmt.Sprintf("claim-limit-%d/", time.Now().UnixNano())
			var keys []string
			for i := range 30 {
				key := fmt.Sprintf("%s%02d", prefix, i)
				keys = append(keys, key)
				if _, err := tx.Exec(ctx, `INSERT INTO storage_deletion_queue (provider_id, storage_key, next_attempt_at) VALUES ($1, $2, $3)`,
					BootstrapStorageProviderID, key, base.Add(time.Duration(i)*time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			repo := NewStorageDeletionRepo(tx)
			for round := range 3 {
				items, err := repo.Claim(ctx, 5, time.Hour)
				if err != nil {
					t.Fatal(err)
				}
				if len(items) != 5 {
					t.Fatalf("round %d: claimed %d items, want 5", round, len(items))
				}
				claimed := map[string]bool{}
				for _, it := range items {
					claimed[it.StorageKey] = true
				}
				for _, key := range keys[round*5 : round*5+5] {
					if !claimed[key] {
						t.Fatalf("round %d: %s not claimed (got %v)", round, key, claimed)
					}
				}
			}
			var leased int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM storage_deletion_queue WHERE storage_key = ANY($1) AND next_attempt_at > NOW()`, keys).Scan(&leased); err != nil {
				t.Fatal(err)
			}
			if leased != 15 {
				t.Fatalf("%d items leased, want 15", leased)
			}
		})
	}
}
