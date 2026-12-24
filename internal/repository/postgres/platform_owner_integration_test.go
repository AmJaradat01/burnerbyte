package postgres

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/testutil/ownertest"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

func newSystemAdmin(t *testing.T, pool *pgxpool.Pool, admin bool) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO users (id, email, display_name, email_verified, is_system_admin) VALUES ($1, $2, 'Admin', TRUE, $3)`,
		id, "po-"+id.String()[:8]+"@x.test", admin); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, id) })
	return id
}

// The database keeps exactly one owner, a system admin: no second row, no
// delete, no demotion of the owner, no deleting the owner's account, and no
// non-admin owner.
func TestIntegration_PlatformOwnerConstraints(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	ctx := context.Background()
	repo := NewPlatformOwnerRepo(pool)
	a := newSystemAdmin(t, pool, true)
	b := newSystemAdmin(t, pool, true)
	member := newSystemAdmin(t, pool, false)
	// After the users: its cleanup (restoring the owner) runs before theirs.
	ownertest.Preserve(t, pool)
	ownertest.Clear(t, pool)

	if _, err := repo.Get(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no owner yet: %v", err)
	}
	if err := repo.Assign(ctx, member, "setup"); !errors.Is(err, ErrOwnerMustBeAdmin) {
		t.Fatalf("a non-admin owner: %v", err)
	}
	if err := repo.Assign(ctx, a, "setup"); err != nil {
		t.Fatal(err)
	}
	// Assign never replaces an owner.
	if err := repo.Assign(ctx, b, "setup"); err != nil {
		t.Fatal(err)
	}
	if o, err := repo.Get(ctx); err != nil || o.UserID != a || o.AssignedVia != "setup" {
		t.Fatalf("owner = %+v, %v", o, err)
	}
	for name, sql := range map[string]string{
		"a second row":           `INSERT INTO platform_owner (id, user_id, assigned_via) VALUES (FALSE, '` + b.String() + `', 'setup')`,
		"a duplicate row":        `INSERT INTO platform_owner (id, user_id, assigned_via) VALUES (TRUE, '` + b.String() + `', 'setup')`,
		"deleting the owner row": `DELETE FROM platform_owner`,
		"demoting the owner":     `UPDATE users SET is_system_admin = FALSE WHERE id = '` + a.String() + `'`,
		"deleting the owner":     `DELETE FROM users WHERE id = '` + a.String() + `'`,
		"a non-admin owner":      `UPDATE platform_owner SET user_id = '` + member.String() + `'`,
	} {
		if _, err := pool.Exec(ctx, sql); err == nil {
			t.Errorf("%s was allowed", name)
		}
	}
	if ok, _ := repo.IsOwner(ctx, a); !ok {
		t.Fatal("the owner changed")
	}
	// Transfer: only to a system admin, only from the current owner.
	if err := repo.Transfer(ctx, a, member); !errors.Is(err, ErrOwnerMustBeAdmin) {
		t.Fatalf("transfer to a member: %v", err)
	}
	if err := repo.Transfer(ctx, b, a); !errors.Is(err, ErrOwnerChanged) {
		t.Fatalf("transfer by a non-owner: %v", err)
	}
	if err := repo.Transfer(ctx, a, b); err != nil {
		t.Fatal(err)
	}
	o, err := repo.Get(ctx)
	if err != nil || o.UserID != b || o.AssignedVia != "transfer" || o.PreviousUserID == nil || *o.PreviousUserID != a {
		t.Fatalf("after transfer: %+v, %v", o, err)
	}
	// The previous owner is an ordinary admin again: it can be demoted.
	if _, err := pool.Exec(ctx, `UPDATE users SET is_system_admin = FALSE WHERE id = $1`, a); err != nil {
		t.Fatalf("demoting the previous owner: %v", err)
	}
}

// Two transfers started at once by the same owner: exactly one wins, the
// other sees the owner changed, and the table still has one owner.
func TestIntegration_PlatformOwnerConcurrentTransfer(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	ownertest.Preserve(t, pool)
	ctx := context.Background()
	repo := NewPlatformOwnerRepo(pool)
	for round := 0; round < 5; round++ {
		owner := newSystemAdmin(t, pool, true)
		b, c := newSystemAdmin(t, pool, true), newSystemAdmin(t, pool, true)
		// Runs before these users are deleted.
		t.Cleanup(func() { ownertest.Clear(t, pool) })
		ownertest.Set(t, pool, owner)

		start := make(chan struct{})
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, to := range []uuid.UUID{b, c} {
			wg.Add(1)
			go func(i int, to uuid.UUID) {
				defer wg.Done()
				<-start
				errs[i] = repo.Transfer(ctx, owner, to)
			}(i, to)
		}
		close(start)
		wg.Wait()
		won := -1
		for i, err := range errs {
			switch {
			case err == nil:
				if won >= 0 {
					t.Fatal("both transfers succeeded")
				}
				won = i
			case !errors.Is(err, ErrOwnerChanged):
				t.Fatalf("transfer %d: %v", i, err)
			}
		}
		if won < 0 {
			t.Fatal("neither transfer succeeded")
		}
		var n int
		var current uuid.UUID
		if err := pool.QueryRow(ctx, `SELECT COUNT(*), MIN(user_id::text)::uuid FROM platform_owner`).Scan(&n, &current); err != nil {
			t.Fatal(err)
		}
		if n != 1 || current != []uuid.UUID{b, c}[won] {
			t.Fatalf("owners %d, current %s", n, current)
		}
		ownertest.Clear(t, pool)
	}
}

// Migration 000065's backfill, replayed in a transaction that is rolled
// back: the account that completed setup becomes the owner; when that is
// NULL (or no longer an admin) the oldest system admin does, and the row
// says so; a database whose setup is not complete gets no owner.
func TestIntegration_PlatformOwnerBackfill(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	ctx := context.Background()
	up := readMigrationFile(t, "000065_platform_owner.up.sql")
	down := readMigrationFile(t, "000065_platform_owner.down.sql")

	run := func(t *testing.T, prepare func(tx pgx.Tx) (want uuid.UUID, via string)) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		mustTx(t, tx, `SET LOCAL lock_timeout = '20s'`)
		mustTx(t, tx, down)
		want, via := prepare(tx)
		mustTx(t, tx, up)
		var got uuid.UUID
		var gotVia string
		err = tx.QueryRow(ctx, `SELECT user_id, assigned_via FROM platform_owner`).Scan(&got, &gotVia)
		if want == uuid.Nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				t.Fatalf("want no owner, got %s via %s (%v)", got, gotVia, err)
			}
			return
		}
		if err != nil || got != want || gotVia != via {
			t.Fatalf("owner %s via %s (%v), want %s via %s", got, gotVia, err, want, via)
		}
	}
	admin := func(tx pgx.Tx, created time.Time, isAdmin bool) uuid.UUID {
		id := uuid.New()
		mustTx(t, tx, `INSERT INTO users (id, email, display_name, email_verified, is_system_admin, created_at) VALUES ($1,$2,'A',TRUE,$3,$4)`,
			id, "bf-"+id.String()[:8]+"@x.test", isAdmin, created)
		return id
	}
	// Well before anything another test creates, so it is the oldest.
	ancient := time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC)

	t.Run("completed_by", func(t *testing.T) {
		run(t, func(tx pgx.Tx) (uuid.UUID, string) {
			_ = admin(tx, ancient, true)
			who := admin(tx, time.Now(), true)
			mustTx(t, tx, `UPDATE setup_state SET completed = TRUE, completed_by = $1`, who)
			return who, "setup"
		})
	})
	t.Run("completed_by is NULL: the oldest admin", func(t *testing.T) {
		run(t, func(tx pgx.Tx) (uuid.UUID, string) {
			oldest := admin(tx, ancient, true)
			_ = admin(tx, ancient.Add(time.Hour), true)
			mustTx(t, tx, `UPDATE setup_state SET completed = TRUE, completed_by = NULL`)
			return oldest, "oldest_admin"
		})
	})
	t.Run("completed_by no longer an admin: the oldest admin", func(t *testing.T) {
		run(t, func(tx pgx.Tx) (uuid.UUID, string) {
			oldest := admin(tx, ancient, true)
			demoted := admin(tx, time.Now(), false)
			mustTx(t, tx, `UPDATE setup_state SET completed = TRUE, completed_by = $1`, demoted)
			return oldest, "oldest_admin"
		})
	})
	t.Run("setup not complete: no owner", func(t *testing.T) {
		run(t, func(tx pgx.Tx) (uuid.UUID, string) {
			_ = admin(tx, ancient, true)
			mustTx(t, tx, `UPDATE setup_state SET completed = FALSE, completed_by = NULL`)
			return uuid.Nil, ""
		})
	})
}

func readMigrationFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mustTx(t *testing.T, tx pgx.Tx, sql string, args ...any) {
	t.Helper()
	if _, err := tx.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
}
