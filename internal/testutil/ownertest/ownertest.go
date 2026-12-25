// Package ownertest sets and restores the platform owner in integration
// tests.
//
// platform_owner is a singleton the database protects: the row cannot be
// deleted and the owner cannot be demoted. Tests that set or transfer the
// owner, or complete setup (which assigns one), snapshot it first with
// Preserve, which puts it back when the test ends.
//
// `go test ./...` runs packages in parallel against one database, so the
// row is shared by every package's tests. Every helper here first takes the
// owner lock (Lock), a session-level advisory lock held until the test ends,
// so the tests that set, clear, restore or depend on the owner run one at a
// time across packages: a restore from one test never lands while another
// test has set the owner it is about to check. A test that only depends on
// the owner staying as it is calls Lock itself. Tests take sweeplock, when
// they need it, before any helper here, so the two locks are always taken
// in the same order.
package ownertest

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// lockKey2 is the owner lock's second key; the first is sweeplock's, so the
// project's test locks share one namespace.
const lockKey2 int32 = 2

const lockWait = 4 * time.Minute

// holders are the tests in this process holding the owner lock, by name.
var holders sync.Map

// Lock holds the owner lock until the test ends. It is taken once per test:
// again in the same test, or in one of its subtests, it does nothing, since
// a second connection would wait for the first forever.
func Lock(t testing.TB, pool *pgxpool.Pool) {
	t.Helper()
	name := t.Name()
	held := false
	holders.Range(func(k, _ any) bool {
		n := k.(string)
		held = name == n || strings.HasPrefix(name, n+"/")
		return !held
	})
	if held {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), lockWait)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
	if err != nil {
		t.Fatalf("platform owner lock: connect: %v", err)
	}
	// Registered first, so it runs last: the lock is let go only after the
	// test's restores have run.
	t.Cleanup(func() {
		_ = conn.Close(context.Background())
		holders.Delete(name)
	})
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1, $2)`, sweeplock.Key1, lockKey2); err != nil {
		t.Fatalf("platform owner lock: not granted within %s: %v", lockWait, err)
	}
	holders.Store(name, true)
}

type snapshot struct {
	userID, previous *uuid.UUID
	since            time.Time
	via              string
}

// Preserve records the current owner (or that there is none) and restores
// it when the test ends.
func Preserve(t testing.TB, pool *pgxpool.Pool) {
	t.Helper()
	Lock(t, pool)
	ctx := context.Background()
	var s snapshot
	err := pool.QueryRow(ctx, `SELECT user_id, previous_user_id, since, assigned_via FROM platform_owner`).
		Scan(&s.userID, &s.previous, &s.since, &s.via)
	if err != nil && err != pgx.ErrNoRows {
		t.Fatalf("read platform owner: %v", err)
	}
	t.Cleanup(func() {
		withTriggersOff(t, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `DELETE FROM platform_owner`); err != nil {
				return err
			}
			if s.userID == nil {
				return nil
			}
			_, err := tx.Exec(ctx, `INSERT INTO platform_owner (id, user_id, previous_user_id, since, assigned_via)
				SELECT TRUE, $1, $2, $3, $4 WHERE EXISTS (SELECT 1 FROM users WHERE id = $1)`,
				*s.userID, s.previous, s.since, s.via)
			return err
		})
	})
}

// Set makes userID, a system admin, the owner.
func Set(t testing.TB, pool *pgxpool.Pool, userID uuid.UUID) {
	t.Helper()
	Lock(t, pool)
	if _, err := pool.Exec(context.Background(), `INSERT INTO platform_owner (id, user_id, assigned_via) VALUES (TRUE, $1, 'setup')
		ON CONFLICT (id) DO UPDATE SET user_id = EXCLUDED.user_id, previous_user_id = NULL, since = NOW(), assigned_via = 'setup'`, userID); err != nil {
		t.Fatalf("set platform owner: %v", err)
	}
}

// Clear removes the owner, as on a database where setup has not completed.
func Clear(t testing.TB, pool *pgxpool.Pool) {
	t.Helper()
	Lock(t, pool)
	withTriggersOff(t, pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `DELETE FROM platform_owner`)
		return err
	})
}

// withTriggersOff runs fn in a transaction with the platform_owner
// protections (ordinary triggers) switched off. It needs a superuser, which
// the test databases use.
func withTriggersOff(t testing.TB, pool *pgxpool.Pool, fn func(pgx.Tx) error) {
	t.Helper()
	ctx := context.Background()
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
			return err
		}
		return fn(tx)
	})
	if err != nil {
		t.Errorf("platform owner fixture: %v", err)
	}
}

// DemoteAll clears every system-admin flag, the owner's included (bypassing
// the rule that keeps the owner an admin), and restores them when the test
// ends. Tests that count system admins use it under sweeplock.Exclusive.
func DemoteAll(t testing.TB, pool *pgxpool.Pool) {
	t.Helper()
	Lock(t, pool)
	ctx := context.Background()
	var ids []uuid.UUID
	withTriggersOff(t, pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE users SET is_system_admin = FALSE WHERE is_system_admin = TRUE RETURNING id`)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	t.Cleanup(func() {
		if len(ids) > 0 {
			_, _ = pool.Exec(context.Background(), `UPDATE users SET is_system_admin = TRUE WHERE id = ANY($1)`, ids)
		}
	})
}
