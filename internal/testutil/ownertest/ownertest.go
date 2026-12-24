// Package ownertest sets and restores the platform owner in integration
// tests.
//
// platform_owner is a singleton the database protects: the row cannot be
// deleted and the owner cannot be demoted. Tests that set or transfer the
// owner, or complete setup (which assigns one), snapshot it first with
// Preserve, which puts it back when the test ends. They change global state,
// so they also hold sweeplock.Exclusive (or, for setup, Shared: setup only
// assigns an owner when there is none).
package ownertest

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type snapshot struct {
	userID, previous *uuid.UUID
	since            time.Time
	via              string
}

// Preserve records the current owner (or that there is none) and restores
// it when the test ends.
func Preserve(t testing.TB, pool *pgxpool.Pool) {
	t.Helper()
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
	if _, err := pool.Exec(context.Background(), `INSERT INTO platform_owner (id, user_id, assigned_via) VALUES (TRUE, $1, 'setup')
		ON CONFLICT (id) DO UPDATE SET user_id = EXCLUDED.user_id, previous_user_id = NULL, since = NOW(), assigned_via = 'setup'`, userID); err != nil {
		t.Fatalf("set platform owner: %v", err)
	}
}

// Clear removes the owner, as on a database where setup has not completed.
func Clear(t testing.TB, pool *pgxpool.Pool) {
	t.Helper()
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
