// Package sweeplock keeps integration tests that sweep the shared test
// database apart from the tests whose rows such a sweep would take.
//
// `go test ./...` runs packages in parallel, and CI points all of them at one
// database. Some code under test is global by design: the expired-inbox
// cleanup, the expired session, token, invite and API key deletes, the
// expired-email delete, audit, delivery-log and activity retention, the stale
// unverified domain release, the storage deletion queue, the encryption of
// plaintext webhook secrets, the event outbox's claim of due rows and its
// purge of completed ones. A test that runs one of them changes every
// matching row in the database, including rows another package's test
// created a moment ago and is about to check. Tests that demote every system
// admin to check the last-admin rule are global in the same way.
//
// Two kinds of test take a lock here, first thing, before seeding anything:
//
//   - Exclusive: the test runs a global sweep (directly, through a worker
//     job, or through a service that calls one), or empties or drains a
//     global table. It runs alone among the tests below, across all packages.
//   - Shared: the test needs rows a sweep would remove (inboxes past their
//     expiry or expired by a removal, expired invites, old activity buckets,
//     stale unverified domains, plaintext webhook secrets, system admins)
//     to stay as written until it has checked them. Shared holders run
//     alongside each other, so these tests keep their parallelism; only a
//     sweep waits for them, and they wait for a sweep.
//
// Shared and exclusive rather than one exclusive lock for both: the survivor
// tests far outnumber the sweepers and never disturb each other, so making
// them exclusive would serialise them for nothing. PostgreSQL queues lock
// requests in order, so a waiting sweep is not starved by a stream of shared
// holders: later shared requests queue behind it.
//
// The lock is a session-level advisory lock on a connection of its own (not
// one of the test's pool), held until the test's cleanup closes it, which
// also releases it if the test binary dies. It uses the two-key form, whose
// lock space is separate from the single bigint keys the application takes,
// so it can never collide with them. A process outside the test binaries (a
// script sweeping the same database) takes the same lock with
//
//	SELECT pg_advisory_lock(1650619507, 1)         -- exclusive
//	SELECT pg_advisory_lock_shared(1650619507, 1)  -- shared
//
// A test must take the lock once, at most: a second request from the same
// test runs on a second connection and would wait for the first.
package sweeplock

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Key1 and Key2 name the lock: 0x62627473 is "bbts", for BurnerByte tests.
const (
	Key1 int32 = 0x62627473
	Key2 int32 = 1
)

// waitLimit bounds how long a test waits for the lock. Every holder is a
// single test, so a wait this long means a holder is stuck.
const waitLimit = 4 * time.Minute

// Exclusive makes the calling test the only holder of the sweep lock, across
// every package's test binary, until it ends. Call it from tests that run a
// global sweep.
func Exclusive(t testing.TB, pool *pgxpool.Pool) {
	t.Helper()
	acquire(t, pool, `SELECT pg_advisory_lock($1, $2)`)
}

// Shared holds the sweep lock in shared mode until the calling test ends, so
// no global sweep runs meanwhile. Call it from tests whose sweepable rows
// must survive until they are checked.
func Shared(t testing.TB, pool *pgxpool.Pool) {
	t.Helper()
	acquire(t, pool, `SELECT pg_advisory_lock_shared($1, $2)`)
}

func acquire(t testing.TB, pool *pgxpool.Pool, sql string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), waitLimit)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
	if err != nil {
		t.Fatalf("sweep lock: connect: %v", err)
	}
	// Closing the session releases the lock.
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	if _, err := conn.Exec(ctx, sql, Key1, Key2); err != nil {
		t.Fatalf("sweep lock: not granted within %s: %v", waitLimit, err)
	}
}
