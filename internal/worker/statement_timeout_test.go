package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/database"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// A background job whose statement runs past database.worker_statement_timeout
// is cancelled by PostgreSQL. These tests force that with a short limit and
// a statement that has to wait for a lock another transaction holds (a wait
// counts toward statement_timeout), and check that the run is logged at
// warning level with the job's name, that nothing it was doing stays locked
// or leased, and that the next run does the work.

type logRecord struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

type captureHandler struct {
	mu   *sync.Mutex
	recs *[]logRecord
}

func (h captureHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h captureHandler) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h captureHandler) WithGroup(string) slog.Handler            { return h }
func (h captureHandler) Handle(_ context.Context, r slog.Record) error {
	rec := logRecord{level: r.Level, msg: r.Message, attrs: map[string]string{}}
	r.Attrs(func(a slog.Attr) bool {
		rec.attrs[a.Key] = a.Value.String()
		return true
	})
	h.mu.Lock()
	*h.recs = append(*h.recs, rec)
	h.mu.Unlock()
	return nil
}

type logCapture struct {
	mu   sync.Mutex
	recs []logRecord
}

// captureLogs sends slog's default logger to a recorder for the test. No
// test of this package runs in parallel.
func captureLogs(t *testing.T) *logCapture {
	t.Helper()
	c := &logCapture{}
	prev := slog.Default()
	slog.SetDefault(slog.New(captureHandler{mu: &c.mu, recs: &c.recs}))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return c
}

// find returns the records with msg containing substr.
func (c *logCapture) find(substr string) []logRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []logRecord
	for _, r := range c.recs {
		if strings.Contains(r.msg, substr) {
			out = append(out, r)
		}
	}
	return out
}

func (c *logCapture) reset() {
	c.mu.Lock()
	c.recs = nil
	c.mu.Unlock()
}

func statementTimeoutErr() error {
	return fmt.Errorf("expired emails: %w", &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"})
}

func TestRunJob_StatementTimeoutIsAWarningWithTheJobName(t *testing.T) {
	logs := captureLogs(t)
	var gotJob string
	runs := 0
	j := Job{Name: "cleanup", Interval: time.Minute, Fn: func(ctx context.Context) error {
		runs++
		gotJob = database.JobFrom(ctx)
		if runs == 1 {
			return errors.Join(statementTimeoutErr(), nil)
		}
		return nil
	}}
	runJob(context.Background(), j, true)
	if gotJob != "cleanup" {
		t.Fatalf("job context names %q, want cleanup", gotJob)
	}
	warn := logs.find("ran out of time")
	if len(warn) != 1 || warn[0].level != slog.LevelWarn || warn[0].attrs["name"] != "cleanup" || !strings.Contains(warn[0].attrs["error"], "statement timeout") {
		t.Fatalf("timeout log = %+v, want one warning naming the job", warn)
	}
	if errs := logs.find("worker initial run error"); len(errs) != 0 {
		t.Fatalf("a timeout was also logged as an error: %+v", errs)
	}
	// The next tick runs the job again.
	runJob(context.Background(), j, false)
	if runs != 2 {
		t.Fatalf("job ran %d times, want 2", runs)
	}
}

func TestRunJob_OtherFailures(t *testing.T) {
	logs := captureLogs(t)
	runJob(context.Background(), Job{Name: "retention", Fn: func(context.Context) error { return errors.New("boom") }}, false)
	if errs := logs.find("worker error"); len(errs) != 1 || errs[0].level != slog.LevelError || errs[0].attrs["name"] != "retention" {
		t.Fatalf("error log = %+v", errs)
	}
	runJob(context.Background(), Job{Name: "analytics", Fn: func(context.Context) error { panic("bad") }}, false)
	if p := logs.find("worker panic recovered"); len(p) != 1 || p[0].attrs["name"] != "analytics" {
		t.Fatalf("panic log = %+v", p)
	}
	// A statement cancelled because the worker is stopping is not a failure.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	logs.reset()
	runJob(ctx, Job{Name: "cleanup", Fn: func(ctx context.Context) error { return ctx.Err() }}, false)
	if len(logs.find("worker error")) != 0 || len(logs.find("ran out of time")) != 0 {
		t.Fatal("a shutdown was logged as a failure")
	}
	if errorLevel(statementTimeoutErr()) != slog.LevelWarn || errorLevel(errors.New("x")) != slog.LevelError {
		t.Fatal("errorLevel")
	}
}

// timeoutPool is a pool built the way the API builds its main pool, so a
// context's worker statement timeout applies to its statements and a
// statement cancelled by it is logged. Its connections carry an
// application_name of their own, so assertNothingHeld can tell them from
// the connections of tests running in other packages on the same database.
func timeoutPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run")
	}
	app := "bb-worker-timeout-test-" + randHex(4)
	switch {
	case strings.Contains(dsn, "://") && strings.Contains(dsn, "?"):
		dsn += "&application_name=" + app
	case strings.Contains(dsn, "://"):
		dsn += "?application_name=" + app
	default:
		dsn += " application_name=" + app
	}
	pool, err := database.NewPool(context.Background(), dsn, database.PoolOptions{Name: "main", MaxConns: 4, StatementTimeout: 30 * time.Second})
	if err != nil {
		t.Skipf("integration test DB unavailable (%v)", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// blocker holds locks in a transaction of its own until released.
type blocker struct {
	t  *testing.T
	tx pgx.Tx
}

func block(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) *blocker {
	t.Helper()
	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(context.Background(), sql, args...); err != nil {
		_ = tx.Rollback(context.Background())
		t.Fatal(err)
	}
	b := &blocker{t: t, tx: tx}
	t.Cleanup(b.release)
	return b
}

func (b *blocker) release() { _ = b.tx.Rollback(context.Background()) }

// assertNothingHeld checks, once the blocker is gone, that no connection of
// pool (a timeoutPool, the one the job ran on) is left in a transaction and
// that none holds a lock on the named tables. Connections of other tests,
// which go test runs in parallel on the same database, are not counted.
func assertNothingHeld(t *testing.T, pool *pgxpool.Pool, tables ...string) {
	t.Helper()
	ctx := context.Background()
	var app string
	if err := pool.QueryRow(ctx, `SELECT current_setting('application_name')`).Scan(&app); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(app, "bb-worker-timeout-test-") {
		t.Fatalf("assertNothingHeld needs a timeoutPool, got application_name %q", app)
	}
	var idleInTx int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
	  WHERE datname = current_database() AND application_name = $1 AND pid <> pg_backend_pid()
	    AND state LIKE 'idle in transaction%'`, app).Scan(&idleInTx); err != nil {
		t.Fatal(err)
	}
	if idleInTx != 0 {
		t.Fatalf("%d connections left idle in a transaction", idleInTx)
	}
	var locks int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_locks l JOIN pg_class c ON c.oid = l.relation
	  JOIN pg_stat_activity a ON a.pid = l.pid
	  WHERE l.database = (SELECT oid FROM pg_database WHERE datname = current_database())
	    AND a.application_name = $1 AND l.pid <> pg_backend_pid() AND c.relname = ANY($2)`, app, tables).Scan(&locks); err != nil {
		t.Fatal(err)
	}
	if locks != 0 {
		t.Fatalf("%d locks still held on %v", locks, tables)
	}
}

// The cleanup job's expired-email batch has to wait (its trigger queues an
// attachment's object while another transaction is queueing the same key),
// runs out of time, and is reported as a warning naming the job; the
// emails stay, nothing stays locked, and the next run deletes them.
func TestIntegration_CleanupStatementTimeoutResumesOnNextRun(t *testing.T) {
	pool := timeoutPool(t)
	sweeplock.Exclusive(t, pool)
	ctx := context.Background()
	logs := captureLogs(t)

	f := newCleanupFixture(t, pool, 3)
	repo := postgres.NewEmailRepo(pool)
	job := Job{Name: "cleanup", Fn: CleanupJob(postgres.NewInboxRepo(pool), repo, nil, nil, nil, nil, nil, nil, nil)}
	short := database.WithStatementTimeout(ctx, 300*time.Millisecond)

	b := block(t, pool, `INSERT INTO storage_deletion_queue (provider_id, storage_key) VALUES ($1, $2)`,
		postgres.BootstrapStorageProviderID, f.keys[0])
	started := time.Now()
	runJob(short, job, false)
	if took := time.Since(started); took > 10*time.Second {
		t.Fatalf("the run took %v; the statement was not cancelled", took)
	}
	warn := logs.find("worker run stopped: a query ran out of time")
	if len(warn) != 1 || warn[0].level != slog.LevelWarn || warn[0].attrs["name"] != "cleanup" {
		t.Fatalf("run log = %+v, want one warning naming cleanup", warn)
	}
	stmt := logs.find("database: query cancelled")
	if len(stmt) == 0 || stmt[0].level != slog.LevelWarn || stmt[0].attrs["job"] != "cleanup" || stmt[0].attrs["statement_timeout"] != "300ms" {
		t.Fatalf("statement log = %+v, want a warning with job=cleanup", stmt)
	}
	if n := f.emailsLeft(t); n != 3 {
		t.Fatalf("%d of 3 emails left after the cancelled batch, want all", n)
	}
	b.release()
	assertNothingHeld(t, pool, "emails", "attachments", "storage_deletion_queue")

	logs.reset()
	runJob(short, job, false)
	if w := logs.find("ran out of time"); len(w) != 0 {
		t.Fatalf("second run timed out: %+v", w)
	}
	if n := f.emailsLeft(t); n != 0 {
		t.Fatalf("%d expired emails left after the next run", n)
	}
	var queued int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM storage_deletion_queue WHERE provider_id = $1 AND storage_key = ANY($2)`,
		postgres.BootstrapStorageProviderID, f.keys).Scan(&queued); err != nil || queued != 3 {
		t.Fatalf("%d of 3 attachment objects queued (%v)", queued, err)
	}
}

type cleanupFixture struct {
	pool     *pgxpool.Pool
	emailIDs []uuid.UUID
	keys     []string
}

func newCleanupFixture(t *testing.T, pool *pgxpool.Pool, n int) *cleanupFixture {
	t.Helper()
	ctx := context.Background()
	f := &cleanupFixture{pool: pool}
	tag := randHex(4)
	var orgID, teamID, domainID, assignID, inboxID uuid.UUID
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(pool.QueryRow(ctx, `INSERT INTO organizations (name, slug) VALUES ($1, $1) RETURNING id`, "to-"+tag).Scan(&orgID))
	must(pool.QueryRow(ctx, `INSERT INTO teams (org_id, name, slug) VALUES ($1, 'T', 't') RETURNING id`, orgID).Scan(&teamID))
	must(pool.QueryRow(ctx, `INSERT INTO domains (org_id, domain_name) VALUES ($1, $2) RETURNING id`, orgID, "to-"+tag+".test").Scan(&domainID))
	must(pool.QueryRow(ctx, `INSERT INTO domain_assignments (team_id, domain_id, access_level) VALUES ($1, $2, 'full') RETURNING id`,
		teamID, domainID).Scan(&assignID))
	must(pool.QueryRow(ctx, `INSERT INTO inboxes (domain_assignment_id, domain_id, address, full_address, expires_at)
	  VALUES ($1, $2, 'box', $3, NOW() + interval '1 day') RETURNING id`, assignID, domainID, "box@to-"+tag+".test").Scan(&inboxID))
	for i := 0; i < n; i++ {
		var eid uuid.UUID
		must(pool.QueryRow(ctx, `INSERT INTO emails (inbox_id, from_address, to_address, has_attachments, expires_at)
		  VALUES ($1, 'a@b.test', 'box@x.test', TRUE, NOW() - interval '1 minute') RETURNING id`, inboxID).Scan(&eid))
		key := fmt.Sprintf("attachments/%s/%s/f.bin", eid, uuid.New())
		_, err := pool.Exec(ctx, `INSERT INTO attachments (email_id, filename, content_type, size_bytes, storage_key, provider_id)
		  VALUES ($1, 'f.bin', 'application/octet-stream', 1, $2, $3)`, eid, key, postgres.BootstrapStorageProviderID)
		must(err)
		f.emailIDs = append(f.emailIDs, eid)
		f.keys = append(f.keys, key)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = pool.Exec(ctx, `DELETE FROM storage_deletion_queue WHERE provider_id = $1 AND storage_key = ANY($2)`, postgres.BootstrapStorageProviderID, f.keys)
		_, _ = pool.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, orgID)
	})
	return f
}

func (f *cleanupFixture) emailsLeft(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM emails WHERE id = ANY($1)`, f.emailIDs).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The retention job's activity purge waits for a bucket another
// transaction holds and runs out of time: the other purges of the run
// still happen, the run is a warning naming the job, and the next run
// purges the buckets.
func TestIntegration_RetentionStatementTimeoutKeepsOtherStepsAndResumes(t *testing.T) {
	pool := timeoutPool(t)
	sweeplock.Exclusive(t, pool)
	ctx := context.Background()
	logs := captureLogs(t)

	tag := randHex(4)
	var orgID, oldAudit uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name, slug) VALUES ($1, $1) RETURNING id`, "rt-"+tag).Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM organizations WHERE id = $1`, orgID) })
	old := time.Now().Add(-1000 * 24 * time.Hour).Truncate(time.Hour)
	if _, err := pool.Exec(ctx, `INSERT INTO org_activity_buckets (org_id, bucket_start, emails_received) VALUES ($1, $2, 1), ($1, $3, 1)`,
		orgID, old, old.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO audit_logs (org_id, action, resource_type, resource_id, created_at)
	  VALUES ($1, 'inbox.created', 'inbox', gen_random_uuid(), $2) RETURNING id`, orgID, old).Scan(&oldAudit); err != nil {
		t.Fatal(err)
	}
	buckets := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM org_activity_buckets WHERE org_id = $1`, orgID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	window := 731 * 24 * time.Hour
	job := Job{Name: "retention", Fn: RetentionJob(postgres.NewAuditRepo(pool), nil, nil, nil, func() RetentionSettings {
		return RetentionSettings{AuditLogs: window, ActivityBuckets: window}
	}, WithActivityPurge(postgres.NewCounterRepo(pool)))}
	short := database.WithStatementTimeout(ctx, 300*time.Millisecond)

	b := block(t, pool, `SELECT 1 FROM org_activity_buckets WHERE org_id = $1 AND bucket_start = $2 FOR UPDATE`, orgID, old)
	runJob(short, job, false)
	warn := logs.find("worker run stopped: a query ran out of time")
	if len(warn) != 1 || warn[0].attrs["name"] != "retention" || !strings.Contains(warn[0].attrs["error"], "analytics activity buckets") {
		t.Fatalf("run log = %+v", warn)
	}
	var auditLeft int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE id = $1`, oldAudit).Scan(&auditLeft); err != nil || auditLeft != 0 {
		t.Fatalf("the audit purge did not run alongside (%d left, %v)", auditLeft, err)
	}
	if n := buckets(); n != 2 {
		t.Fatalf("%d of 2 buckets left after the cancelled purge, want both", n)
	}
	b.release()
	assertNothingHeld(t, pool, "org_activity_buckets", "team_activity_buckets")

	logs.reset()
	runJob(short, job, false)
	if len(logs.find("ran out of time")) != 0 {
		t.Fatal("second run timed out")
	}
	if n := buckets(); n != 0 {
		t.Fatalf("%d old buckets left after the next run", n)
	}
}

// The file mover: starting a job and claiming its files each wait for the
// job row another transaction holds and run out of time. The job stays
// queued with no items, then running with no file leased and no attempt
// counted; the round is a warning naming the mover; and the move then
// finishes with every file copied once.
func TestIntegration_StorageMoveStatementTimeoutLeavesNoLease(t *testing.T) {
	f := newMoveFixture(t)
	tpool := timeoutPool(t)
	ctx := context.Background()
	logs := captureLogs(t)

	src, dst := buildMoveProvider(t, "local"), buildMoveProvider(t, "local")
	a, b := f.addProvider("timeout A", src), f.addProvider("timeout B", dst)
	files := []movedFile{f.addFile(a, 10), f.addFile(a, 20)}
	job := f.createJob(b, files, jobOpts{})
	repo := postgres.NewStorageMigrationRepo(tpool)
	r := f.runnerWith(repo, f.reg, StorageMigrationConfig{})
	short := database.WithStatementTimeout(database.WithJob(ctx, storageMoverJob), 300*time.Millisecond)
	items := func() (total, leased, attempts int) {
		if err := f.pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE state = 'copying' OR claim_token IS NOT NULL),
		    COALESCE(sum(attempts), 0) FROM storage_migration_items WHERE job_id = $1`, job.ID).Scan(&total, &leased, &attempts); err != nil {
			t.Fatal(err)
		}
		return
	}

	// Starting the job.
	bl := block(t, f.pool, `SELECT 1 FROM storage_migration_jobs WHERE id = $1 FOR UPDATE`, job.ID)
	if err := r.Tick(short); err != nil {
		t.Fatal(err)
	}
	round := logs.find("storage move: job round failed")
	if len(round) != 1 || round[0].level != slog.LevelWarn || round[0].attrs["name"] != storageMoverJob {
		t.Fatalf("round log = %+v, want a warning naming the mover", round)
	}
	if stmt := logs.find("database: query cancelled"); len(stmt) == 0 || stmt[0].attrs["job"] != storageMoverJob {
		t.Fatalf("statement log = %+v", stmt)
	}
	if j, _ := f.repo.GetJob(ctx, job.ID); j.State != postgres.JobQueued || j.TotalItems != 0 {
		t.Fatalf("after the cancelled start: %s with %d items", j.State, j.TotalItems)
	}
	if total, _, _ := items(); total != 0 {
		t.Fatalf("%d items recorded by a start that was cancelled", total)
	}
	bl.release()
	assertNothingHeld(t, tpool, "storage_migration_jobs", "storage_migration_items")

	// Claiming its files.
	if _, started, err := repo.StartJob(ctx, job.ID); err != nil || !started {
		t.Fatalf("start: %v %v", started, err)
	}
	bl = block(t, f.pool, `SELECT 1 FROM storage_migration_jobs WHERE id = $1 FOR UPDATE`, job.ID)
	claimed, err := repo.ClaimItems(short, job.ID, 2, time.Minute)
	if !database.IsStatementTimeout(err) || len(claimed) != 0 {
		t.Fatalf("claim under a held job row: %d items, %v; want a statement timeout", len(claimed), err)
	}
	if total, leased, attempts := items(); total != 2 || leased != 0 || attempts != 0 {
		t.Fatalf("after the cancelled claim: %d items, %d leased, %d attempts; want 2, 0, 0", total, leased, attempts)
	}
	bl.release()
	assertNothingHeld(t, tpool, "storage_migration_jobs", "storage_migration_items")

	end := f.runToEnd(r, job.ID)
	if end.State != postgres.JobCompleted || end.MovedItems != 2 {
		t.Fatalf("move after the timeouts: %+v", end)
	}
	for _, mf := range files {
		if it := f.item(job.ID, mf.id); it.attempts != 1 || it.state != postgres.ItemMoved {
			t.Fatalf("item %+v, want moved on its first attempt", it)
		}
		if loc := f.location(mf.id); loc.ProviderID != b {
			t.Fatalf("file %s still on %s", mf.id, loc.ProviderID)
		}
	}
}
