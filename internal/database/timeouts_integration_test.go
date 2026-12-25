package database

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// timeoutTestPool connects a pool to TEST_DATABASE_URL with opts; the test
// skips without a database.
func timeoutTestPool(t *testing.T, opts PoolOptions) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	pool, err := NewPool(context.Background(), dsn, opts)
	if err != nil {
		t.Skipf("integration test DB unavailable: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func showStatementTimeout(t *testing.T, ctx context.Context, db *pgxpool.Pool) string {
	t.Helper()
	var v string
	if err := db.QueryRow(ctx, `SHOW statement_timeout`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// A statement running past the pool's statement_timeout is cancelled by
// PostgreSQL, reported as a timeout and marked on the request's flag.
func TestIntegration_StatementTimeoutCancelsSlowQuery(t *testing.T) {
	pool := timeoutTestPool(t, PoolOptions{Name: "main", MaxConns: 2, StatementTimeout: time.Second})
	ctx, flag := TrackTimeouts(context.Background())
	if got := showStatementTimeout(t, ctx, pool); got != "1s" {
		t.Fatalf("statement_timeout = %q, want 1s", got)
	}
	start := time.Now()
	_, err := pool.Exec(ctx, `SELECT pg_sleep(5)`)
	if err == nil {
		t.Fatal("pg_sleep(5) ran to the end under a 1s statement timeout")
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Fatalf("cancelled after %v, want about 1s", took)
	}
	if !IsTimeout(err) || !IsStatementTimeout(err) {
		t.Fatalf("IsTimeout(%v) = %v, IsStatementTimeout = %v", err, IsTimeout(err), IsStatementTimeout(err))
	}
	if !flag.TimedOut() {
		t.Fatal("the request's timeout flag was not set")
	}
	// A fast statement on the same pool is unaffected, and a failure that is
	// not a timeout is not one.
	if _, err := pool.Exec(context.Background(), `SELECT pg_sleep(0.01)`); err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(context.Background(), `SELECT 1/0`)
	if err == nil || IsTimeout(err) {
		t.Fatalf("division by zero: %v, IsTimeout %v", err, IsTimeout(err))
	}
}

// A context asking for another limit gets it on whichever connection it is
// given, and the next statement without one is back on the pool's limit.
func TestIntegration_StatementTimeoutPerContext(t *testing.T) {
	// One connection, so every statement reuses it.
	pool := timeoutTestPool(t, PoolOptions{Name: "main", MaxConns: 1, StatementTimeout: time.Second})
	worker := WithStatementTimeout(context.Background(), 0)
	if got := showStatementTimeout(t, worker, pool); got != "0" {
		t.Fatalf("worker statement_timeout = %q, want 0", got)
	}
	if _, err := pool.Exec(worker, `SELECT pg_sleep(1.5)`); err != nil {
		t.Fatalf("a worker statement without a limit was cancelled: %v", err)
	}
	if got := showStatementTimeout(t, context.Background(), pool); got != "1s" {
		t.Fatalf("after the worker, statement_timeout = %q, want the pool's 1s", got)
	}
	if _, err := pool.Exec(context.Background(), `SELECT pg_sleep(3)`); !IsTimeout(err) {
		t.Fatalf("a request statement after the worker's: %v, want a timeout", err)
	}
	longer := WithStatementTimeout(context.Background(), 5*time.Second)
	if got := showStatementTimeout(t, longer, pool); got != "5s" {
		t.Fatalf("statement_timeout = %q, want 5s", got)
	}
	// Inside a transaction the limit of the context that began it holds.
	tx, err := pool.Begin(worker)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(context.Background(), `SELECT pg_sleep(1.5)`); err != nil {
		t.Fatalf("worker transaction: %v", err)
	}
	if err := tx.Rollback(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// With the reports pool taken by a long report, other statements through the
// router still run at once on the main pool; another report waits for a
// reports connection only until its deadline and is reported as timed out.
func TestIntegration_ReportsPoolExhaustedDoesNotBlockOthers(t *testing.T) {
	main := timeoutTestPool(t, PoolOptions{Name: "main", MaxConns: 2, StatementTimeout: 5 * time.Second})
	reports := timeoutTestPool(t, PoolOptions{Name: "reports", MaxConns: 1, StatementTimeout: 10 * time.Second})
	db := NewRouter(main, reports)

	var held sync.WaitGroup
	held.Add(1)
	started := make(chan struct{})
	go func() {
		defer held.Done()
		ctx := ForReports(context.Background())
		conn, err := reports.Acquire(ctx)
		if err != nil {
			close(started)
			t.Error(err)
			return
		}
		defer conn.Release()
		close(started)
		_, _ = conn.Exec(ctx, `SELECT pg_sleep(1.5)`)
	}()
	<-started

	// Normal work is not held up.
	start := time.Now()
	for i := 0; i < 5; i++ {
		var one int
		if err := db.QueryRow(context.Background(), `SELECT 1`).Scan(&one); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Fatalf("five statements on the main pool took %v while the reports pool was busy", took)
	}

	// Another report waits for the only reports connection until its
	// deadline.
	ctx, flag := TrackTimeouts(ForReports(context.Background()))
	ctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	start = time.Now()
	var one int
	err := db.QueryRow(ctx, `SELECT 1`).Scan(&one)
	if err == nil {
		t.Fatal("a second report got a connection from an exhausted one-connection pool")
	}
	if !errors.Is(err, context.DeadlineExceeded) || !IsTimeout(err) {
		t.Fatalf("second report: %v, want its deadline", err)
	}
	if !flag.TimedOut() {
		t.Fatal("the report's timeout flag was not set by the acquire")
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("the second report waited %v, past its 300ms deadline", took)
	}
	held.Wait()

	// Once the long report is done, reports run again, on the reports pool.
	var pid, reportsPID int
	if err := db.QueryRow(ForReports(context.Background()), `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if err := reports.QueryRow(context.Background(), `SELECT pg_backend_pid()`).Scan(&reportsPID); err != nil {
		t.Fatal(err)
	}
	if pid != reportsPID {
		t.Fatalf("a report ran on backend %d, the reports pool's only connection is %d", pid, reportsPID)
	}
}
