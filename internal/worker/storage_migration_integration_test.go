package worker

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// The file mover against a real database and real providers. Local disk
// always runs; MinIO and Azure Blob Storage run against their emulators
// when TEST_STORAGE_S3_ENDPOINT and TEST_STORAGE_AZURITE_ENDPOINT are set,
// as in CI's "Storage providers" job.

const azuriteKey = "Eby8vdM02xNOcqFlqUwJPLlmEtlCDXJ1OUzFT50uSRZ6IFsuFq2UVErCz4I6tq/K1SZFPTOtr/KBHBeksoGMGw=="

func moveTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://postgres:password@localhost:5432/burnerbyte_test?sslmode=disable"
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Skipf("integration test DB unavailable (%v); set TEST_DATABASE_URL to run", err)
	}
	if err := pool.Ping(context.Background()); err != nil {
		pool.Close()
		t.Skipf("integration test DB not reachable (%v); set TEST_DATABASE_URL to run", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// buildMoveProvider builds a real provider of the named kind, or skips.
func buildMoveProvider(t *testing.T, kind string) storage.Provider {
	t.Helper()
	var cfg storage.ProviderConfig
	var sec storage.ProviderSecret
	k := kind
	switch kind {
	case "local":
		k, cfg = storage.KindLocal, storage.ProviderConfig{Path: t.TempDir()}
	case "minio":
		ep := os.Getenv("TEST_STORAGE_S3_ENDPOINT")
		if ep == "" {
			t.Skip("TEST_STORAGE_S3_ENDPOINT not set")
		}
		k = storage.KindMinIO
		cfg = storage.ProviderConfig{Endpoint: ep, Bucket: "bb-move-" + randHex(4), AccessKeyID: os.Getenv("TEST_STORAGE_S3_ACCESS_KEY"), CreateBucket: true}
		sec = storage.ProviderSecret{SecretAccessKey: os.Getenv("TEST_STORAGE_S3_SECRET_KEY")}
	case "azure":
		ep := os.Getenv("TEST_STORAGE_AZURITE_ENDPOINT")
		if ep == "" {
			t.Skip("TEST_STORAGE_AZURITE_ENDPOINT not set")
		}
		k = storage.KindAzure
		cfg = storage.ProviderConfig{Endpoint: ep, AccountName: "devstoreaccount1", AuthMode: storage.AuthSharedKey,
			Bucket: "bb-move-" + randHex(4), CreateBucket: true}
		sec = storage.ProviderSecret{AccountKey: azuriteKey}
	default:
		t.Fatalf("unknown kind %s", kind)
	}
	cfg, sec, err := storage.Normalize(k, cfg, sec)
	if err != nil {
		t.Fatal(err)
	}
	p, err := storage.Build(context.Background(), k, cfg, sec, storage.BuildOptions{Timeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.ValidateBucket(context.Background()); err != nil {
		t.Fatalf("%s bucket: %v", kind, err)
	}
	return p
}

type moveRegistry struct {
	mu sync.RWMutex
	m  map[uuid.UUID]storage.Provider
}

func (r *moveRegistry) Provider(id uuid.UUID) (storage.Provider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if p, ok := r.m[id]; ok {
		return p, nil
	}
	return nil, storage.ErrUnknownProvider
}

func (r *moveRegistry) IDs() []uuid.UUID {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]uuid.UUID, 0, len(r.m))
	for id := range r.m {
		out = append(out, id)
	}
	return out
}

func (r *moveRegistry) set(id uuid.UUID, p storage.Provider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m[id] = p
}

type moveFixture struct {
	t       *testing.T
	pool    *pgxpool.Pool
	repo    *postgres.StorageMigrationRepo
	reg     *moveRegistry
	inboxID uuid.UUID
	mu      sync.Mutex
	jobs    map[uuid.UUID]bool
}

type movedFile struct {
	id      uuid.UUID
	emailID uuid.UUID
	key     string
	content []byte
}

func (f movedFile) sum() string {
	s := sha256.Sum256(f.content)
	return hex.EncodeToString(s[:])
}

// newMoveFixture seeds an organization with one inbox. Moves are global
// (one active job at a time), so the test runs alone among sweepers.
func newMoveFixture(t *testing.T) *moveFixture {
	t.Helper()
	pool := moveTestPool(t)
	sweeplock.Exclusive(t, pool)
	ctx := context.Background()
	f := &moveFixture{t: t, pool: pool, repo: postgres.NewStorageMigrationRepo(pool), reg: &moveRegistry{m: map[uuid.UUID]storage.Provider{}},
		jobs: map[uuid.UUID]bool{}}
	// A job another test left active would block this one.
	if _, err := pool.Exec(ctx, `UPDATE storage_migration_jobs SET state = 'cancelled', finished_at = NOW()
	  WHERE state IN ('queued', 'running', 'paused', 'cancelling')`); err != nil {
		t.Fatal(err)
	}
	tag := randHex(4)
	var orgID, teamID, domainID, assignID uuid.UUID
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(pool.QueryRow(ctx, `INSERT INTO organizations (name, slug) VALUES ($1, $1) RETURNING id`, "mv-"+tag).Scan(&orgID))
	must(pool.QueryRow(ctx, `INSERT INTO teams (org_id, name, slug) VALUES ($1, 'Move', 'move') RETURNING id`, orgID).Scan(&teamID))
	must(pool.QueryRow(ctx, `INSERT INTO domains (org_id, domain_name) VALUES ($1, $2) RETURNING id`, orgID, "mv-"+tag+".test").Scan(&domainID))
	must(pool.QueryRow(ctx, `INSERT INTO domain_assignments (team_id, domain_id, access_level) VALUES ($1, $2, 'full') RETURNING id`,
		teamID, domainID).Scan(&assignID))
	must(pool.QueryRow(ctx, `INSERT INTO inboxes (domain_assignment_id, domain_id, address, full_address, expires_at)
	  VALUES ($1, $2, 'box', $3, NOW() + interval '1 day') RETURNING id`, assignID, domainID, "box@mv-"+tag+".test").Scan(&f.inboxID))
	t.Cleanup(func() {
		ctx := context.Background()
		ids := f.registeredIDs()
		_, _ = pool.Exec(ctx, `DELETE FROM emails WHERE inbox_id = $1`, f.inboxID)
		_, _ = pool.Exec(ctx, `DELETE FROM inboxes WHERE id = $1`, f.inboxID)
		_, _ = pool.Exec(ctx, `DELETE FROM domain_assignments WHERE id = $1`, assignID)
		_, _ = pool.Exec(ctx, `DELETE FROM domains WHERE id = $1`, domainID)
		_, _ = pool.Exec(ctx, `DELETE FROM teams WHERE id = $1`, teamID)
		_, _ = pool.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, orgID)
		f.mu.Lock()
		for id := range f.jobs {
			_, _ = pool.Exec(ctx, `DELETE FROM storage_migration_jobs WHERE id = $1`, id)
		}
		f.mu.Unlock()
		_, _ = pool.Exec(ctx, `DELETE FROM storage_deletion_queue WHERE provider_id = ANY($1)`, ids)
		_, _ = pool.Exec(ctx, `DELETE FROM storage_providers WHERE id = ANY($1)`, ids)
	})
	return f
}

func (f *moveFixture) registeredIDs() []uuid.UUID { return f.reg.IDs() }

// addProvider records a provider row (the database only needs its id) and
// registers the real provider under it.
func (f *moveFixture) addProvider(name string, p storage.Provider) uuid.UUID {
	f.t.Helper()
	var id uuid.UUID
	if err := f.pool.QueryRow(context.Background(), `INSERT INTO storage_providers (kind, name, config) VALUES ('local', $1, '{}') RETURNING id`,
		name+" "+randHex(4)).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	f.reg.set(id, p)
	return id
}

// addFile stores a file of size random bytes on provider pid and records
// its email and attachment rows.
func (f *moveFixture) addFile(pid uuid.UUID, size int) movedFile {
	f.t.Helper()
	ctx := context.Background()
	content := make([]byte, size)
	_, _ = rand.Read(content)
	var mf movedFile
	mf.content = content
	if err := f.pool.QueryRow(ctx, `INSERT INTO emails (inbox_id, from_address, to_address, subject, has_attachments, expires_at)
	  VALUES ($1, 'sender@example.com', 'box@example.test', 'Move test', TRUE, NOW() + interval '1 day') RETURNING id`, f.inboxID).Scan(&mf.emailID); err != nil {
		f.t.Fatal(err)
	}
	mf.id = uuid.New()
	mf.key = fmt.Sprintf("attachments/%s/%s/file-%d.bin", mf.emailID, mf.id, size)
	p, err := f.reg.Provider(pid)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := p.Put(ctx, mf.key, bytes.NewReader(content), int64(size), "application/octet-stream"); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `INSERT INTO attachments (id, email_id, filename, content_type, size_bytes, storage_key, provider_id)
	  VALUES ($1, $2, $3, 'application/octet-stream', $4, $5, $6)`, mf.id, mf.emailID, fmt.Sprintf("file-%d.bin", size), size, mf.key, pid); err != nil {
		f.t.Fatal(err)
	}
	return mf
}

type jobOpts struct {
	keep        bool
	delayDays   int
	concurrency int
	bandwidth   int64
	filter      *postgres.InventoryFilter
	includeNew  bool
}

func (f *moveFixture) createJob(target uuid.UUID, files []movedFile, o jobOpts) *postgres.MigrationJob {
	f.t.Helper()
	j := &postgres.MigrationJob{Mode: postgres.MigrationModeMove, State: postgres.JobQueued, TargetProviderID: &target,
		SourceDeletion: postgres.SourceDeleteImmediate, Concurrency: 2, BandwidthBytesPerSec: o.bandwidth, IncludeNewFiles: o.includeNew}
	if o.concurrency > 0 {
		j.Concurrency = o.concurrency
	}
	if o.keep {
		j.SourceDeletion = postgres.SourceKeep
	}
	if o.delayDays > 0 {
		d := o.delayDays
		j.SourceDeletion, j.SourceDeletionDays = postgres.SourceDeleteDelayed, &d
	}
	if o.filter != nil {
		j.SelectionKind, j.Selection = postgres.SelectionFilter, postgres.MigrationSelection{Filter: o.filter}
	} else {
		j.SelectionKind = postgres.SelectionIDs
		for _, mf := range files {
			j.Selection.IDs = append(j.Selection.IDs, mf.id)
		}
	}
	if err := f.repo.CreateJob(context.Background(), j); err != nil {
		f.t.Fatal(err)
	}
	f.mu.Lock()
	f.jobs[j.ID] = true
	f.mu.Unlock()
	return j
}

func (f *moveFixture) runner(cfg StorageMigrationConfig) *StorageMigrationRunner {
	return f.runnerOn(f.reg, cfg)
}

func (f *moveFixture) runnerOn(reg providerLookup, cfg StorageMigrationConfig) *StorageMigrationRunner {
	return f.runnerWith(f.repo, reg, cfg)
}

// runnerWith builds a worker for the fixture's jobs on store.
func (f *moveFixture) runnerWith(store migrationStore, reg providerLookup, cfg StorageMigrationConfig) *StorageMigrationRunner {
	if cfg.PollInterval == 0 {
		cfg.PollInterval = 40 * time.Millisecond
	}
	if cfg.Lease == 0 {
		// Long enough that a healthy copy never loses its lease, even
		// when a loaded machine or database stalls the heartbeats for
		// seconds: a lapsed lease lets the item be claimed again, which
		// changes the attempt counts and the concurrency these tests
		// check. Tests about expiry expire a lease themselves.
		cfg.Lease = time.Minute
	}
	if cfg.BaseBackoff == 0 {
		cfg.BaseBackoff = 30 * time.Millisecond
	}
	if cfg.MaxBackoff == 0 {
		cfg.MaxBackoff = 100 * time.Millisecond
	}
	if cfg.SafetyWindow == 0 {
		cfg.SafetyWindow = time.Hour
	}
	cfg.Jobs = func(id uuid.UUID) bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.jobs[id]
	}
	return NewStorageMigrationRunner(store, reg, nil, cfg)
}

// start runs r until the returned stop is called.
func start(r *StorageMigrationRunner) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Run(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

func (f *moveFixture) waitJob(id uuid.UUID, timeout time.Duration, cond func(j *postgres.MigrationJob) bool) *postgres.MigrationJob {
	f.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		j, err := f.repo.GetJob(context.Background(), id)
		if err != nil {
			f.t.Fatal(err)
		}
		if cond(j) {
			return j
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("job %s: condition not reached in %s; state %s, moved %d/%d, failed %d, skipped %d, cancelled %d (%s)",
				id, timeout, j.State, j.MovedItems, j.TotalItems, j.FailedItems, j.SkippedItems, j.CancelledItems, j.Error)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func finished(j *postgres.MigrationJob) bool { return !postgres.JobActive(j.State) }

func (f *moveFixture) runToEnd(r *StorageMigrationRunner, id uuid.UUID) *postgres.MigrationJob {
	f.t.Helper()
	stop := start(r)
	defer stop()
	return f.waitJob(id, 60*time.Second, finished)
}

func readAll(t *testing.T, p storage.Provider, key string) []byte {
	t.Helper()
	rc, _, err := p.Get(context.Background(), key)
	if err != nil {
		t.Fatalf("get %s: %v", key, err)
	}
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (f *moveFixture) location(id uuid.UUID) *postgres.AttachmentLocation {
	f.t.Helper()
	loc, err := f.repo.Locate(context.Background(), id)
	if err != nil {
		f.t.Fatalf("locate %s: %v", id, err)
	}
	return loc
}

type itemRow struct {
	state, sourceState, checksum, lastError string
	attempts                                int
	targetKey                               string
	id                                      int64
}

func (f *moveFixture) item(jobID, attID uuid.UUID) itemRow {
	f.t.Helper()
	var r itemRow
	if err := f.pool.QueryRow(context.Background(), `SELECT id, state, COALESCE(source_state, ''), COALESCE(checksum_sha256, ''),
	    COALESCE(last_error, ''), attempts, COALESCE(target_key, '')
	  FROM storage_migration_items WHERE job_id = $1 AND attachment_id = $2`, jobID, attID).
		Scan(&r.id, &r.state, &r.sourceState, &r.checksum, &r.lastError, &r.attempts, &r.targetKey); err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f *moveFixture) queued(pid uuid.UUID, key string) (bool, time.Time) {
	f.t.Helper()
	var at time.Time
	err := f.pool.QueryRow(context.Background(), `SELECT next_attempt_at FROM storage_deletion_queue WHERE provider_id = $1 AND storage_key = $2`,
		pid, key).Scan(&at)
	if err != nil {
		return false, time.Time{}
	}
	return true, at
}

// moveBothWays moves files from a to b (deleting the sources after the
// safety window), checks every file and its bookkeeping, then moves them
// back keeping the sources.
func moveBothWays(t *testing.T, srcKind, dstKind string) {
	f := newMoveFixture(t)
	ctx := context.Background()
	src, dst := buildMoveProvider(t, srcKind), buildMoveProvider(t, dstKind)
	a, b := f.addProvider(srcKind+" A", src), f.addProvider(dstKind+" B", dst)
	files := []movedFile{f.addFile(a, 1), f.addFile(a, 70_000), f.addFile(a, 1_100_000), f.addFile(a, 3)}
	var total int64
	for _, mf := range files {
		total += int64(len(mf.content))
	}

	job := f.createJob(b, files, jobOpts{})
	end := f.runToEnd(f.runner(StorageMigrationConfig{}), job.ID)
	if end.State != postgres.JobCompleted || end.MovedItems != 4 || end.MovedBytes != total || end.TotalItems != 4 || end.FailedItems != 0 {
		t.Fatalf("%s -> %s: %+v", srcKind, dstKind, end)
	}
	for _, mf := range files {
		loc := f.location(mf.id)
		if loc.ProviderID != b || loc.StorageKey != mf.key {
			t.Fatalf("file %s at %s/%s", mf.id, loc.ProviderID, loc.StorageKey)
		}
		if got := readAll(t, dst, mf.key); !bytes.Equal(got, mf.content) {
			t.Fatalf("content on the target differs for %s", mf.key)
		}
		it := f.item(job.ID, mf.id)
		if it.state != postgres.ItemMoved || it.checksum != mf.sum() || it.sourceState != "scheduled" || it.attempts != 1 {
			t.Fatalf("item: %+v (want checksum %s)", it, mf.sum())
		}
		// The source is deleted through the deletion queue, after the
		// safety window, from the provider that held it.
		ok, at := f.queued(a, mf.key)
		if !ok || time.Until(at) < 50*time.Minute {
			t.Fatalf("source %s not queued for later deletion (%v %v)", mf.key, ok, at)
		}
		if got := readAll(t, src, mf.key); !bytes.Equal(got, mf.content) {
			t.Fatal("source copy removed before the safety window")
		}
	}

	// And back, keeping the copies on b. The keys on a are queued for
	// deletion, so the copies are written under new keys.
	back := f.createJob(a, files, jobOpts{keep: true})
	end = f.runToEnd(f.runner(StorageMigrationConfig{}), back.ID)
	if end.State != postgres.JobCompleted || end.MovedItems != 4 {
		t.Fatalf("%s -> %s: %+v", dstKind, srcKind, end)
	}
	var keptKeys []string
	for _, mf := range files {
		it := f.item(back.ID, mf.id)
		loc := f.location(mf.id)
		if loc.ProviderID != a || loc.StorageKey != postgres.UniqueMoveKey(mf.key, it.id) || loc.StorageKey == mf.key {
			t.Fatalf("moved back to %s/%s (item %+v)", loc.ProviderID, loc.StorageKey, it)
		}
		if got := readAll(t, src, loc.StorageKey); !bytes.Equal(got, mf.content) {
			t.Fatal("content moved back differs")
		}
		if it.sourceState != "kept" {
			t.Fatalf("source not kept: %+v", it)
		}
		if ok, _ := f.queued(b, mf.key); ok {
			t.Fatal("a kept source copy was queued for deletion")
		}
		keptKeys = append(keptKeys, mf.key)
	}
	// Kept copies are not orphans, and the provider holding them cannot
	// be removed until they are released.
	dq := postgres.NewStorageDeletionRepo(f.pool)
	orphans, err := dq.FilterOrphans(ctx, b, keptKeys)
	if err != nil || len(orphans) != 0 {
		t.Fatalf("kept copies taken for orphans: %v %v", orphans, err)
	}
	var inUse *postgres.ProviderInUseError
	if err := postgres.NewStorageProviderRepo(f.pool, nil).Delete(ctx, b); !errors.As(err, &inUse) || inUse.KeptCopies != 4 {
		t.Fatalf("removing a provider with kept copies: %v", err)
	}
	if _, n, err := f.repo.ReleaseKept(ctx, back.ID); err != nil || n != 4 {
		t.Fatalf("release kept: %d %v", n, err)
	}
	for _, k := range keptKeys {
		if ok, _ := f.queued(b, k); !ok {
			t.Fatalf("released copy %s not queued", k)
		}
	}
}

func TestIntegration_StorageMove_BetweenProviders(t *testing.T) {
	for _, pair := range [][2]string{
		{"local", "local"},
		{"local", "minio"}, {"minio", "local"},
		{"minio", "azure"}, {"azure", "minio"},
		{"local", "azure"},
	} {
		t.Run(pair[0]+"-to-"+pair[1], func(t *testing.T) { moveBothWays(t, pair[0], pair[1]) })
	}
}

// A worker that dies mid-copy leaves its item leased; once the lease
// expires another worker (a restarted process, or a replica) takes it over
// and the job completes.
func TestIntegration_StorageMove_ResumesAfterCrash(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	src, dst := buildMoveProvider(t, "local"), buildMoveProvider(t, "local")
	a, b := f.addProvider("A", src), f.addProvider("B", dst)
	files := []movedFile{f.addFile(a, 10_000), f.addFile(a, 20_000), f.addFile(a, 30_000)}
	job := f.createJob(b, files, jobOpts{concurrency: 1})

	// The crashing worker claims one file only, however slow the machine:
	// its lease is short so that it runs out in the test, and with a
	// second claim a stalled heartbeat could hand it more files before it
	// dies.
	crashed := make(chan postgres.ClaimedItem, 1)
	first := f.runnerWith(&oneClaim{migrationStore: f.repo}, f.reg, StorageMigrationConfig{Lease: 2 * time.Second,
		afterCopy: func(_ context.Context, it postgres.ClaimedItem) error {
			crashed <- it
			// The process dies here: nothing after this line runs for
			// the item, which stays leased with its copy written.
			runtime.Goexit()
			return nil
		}})
	stop := start(first)
	var dead postgres.ClaimedItem
	select {
	case dead = <-crashed:
	case <-time.After(60 * time.Second):
		t.Fatal("the crash was not injected")
	}
	stop()
	var copying int
	var crashedOne bool
	if err := f.pool.QueryRow(ctx, `SELECT count(*), COALESCE(bool_and(id = $2), FALSE)
	  FROM storage_migration_items WHERE job_id = $1 AND state = 'copying'`, job.ID, dead.ID).Scan(&copying, &crashedOne); err != nil {
		t.Fatal(err)
	}
	if copying != 1 || !crashedOne {
		t.Fatalf("%d items left leased by the crashed worker (the crashed one among them: %v), want just it", copying, crashedOne)
	}

	// The restarted worker waits for the lease to run out on its own.
	end := f.runToEnd(f.runner(StorageMigrationConfig{}), job.ID)
	if end.State != postgres.JobCompleted || end.MovedItems != 3 {
		t.Fatalf("after restart: %+v", end)
	}
	for _, mf := range files {
		it := f.item(job.ID, mf.id)
		want := 1
		if it.id == dead.ID {
			want = 2
		}
		if it.attempts != want {
			t.Fatalf("item %d: %d attempts, want %d (only the crashed file is taken over); last error %q", it.id, it.attempts, want, it.lastError)
		}
		if !bytes.Equal(readAll(t, dst, mf.key), mf.content) || f.location(mf.id).ProviderID != b {
			t.Fatal("file not moved after the restart")
		}
	}
}

// oneClaim lets a worker claim files once: after its first claim it finds
// nothing more to do.
type oneClaim struct {
	migrationStore
	done atomic.Bool
}

func (o *oneClaim) ClaimItems(ctx context.Context, jobID uuid.UUID, max int, lease time.Duration) ([]postgres.ClaimedItem, error) {
	if o.done.Load() {
		return nil, nil
	}
	items, err := o.migrationStore.ClaimItems(ctx, jobID, max, lease)
	if len(items) > 0 {
		o.done.Store(true)
	}
	return items, err
}

// Two workers (two API replicas) share a job: every file is copied once.
func TestIntegration_StorageMove_TwoWorkers(t *testing.T) {
	f := newMoveFixture(t)
	src, dst := buildMoveProvider(t, "local"), buildMoveProvider(t, "local")
	a, b := f.addProvider("A", src), f.addProvider("B", dst)
	var files []movedFile
	for i := 0; i < 24; i++ {
		files = append(files, f.addFile(a, 1000+i))
	}
	var puts atomic.Int64
	counting := &moveRegistry{m: map[uuid.UUID]storage.Provider{a: src, b: &countingPuts{Provider: dst, n: &puts}}}
	job := f.createJob(b, files, jobOpts{concurrency: 4})
	stop1, stop2 := start(f.runnerOn(counting, StorageMigrationConfig{})), start(f.runnerOn(counting, StorageMigrationConfig{}))
	end := f.waitJob(job.ID, 60*time.Second, finished)
	stop1()
	stop2()
	if end.State != postgres.JobCompleted || end.MovedItems != 24 {
		t.Fatalf("%+v", end)
	}
	if puts.Load() != 24 {
		t.Fatalf("%d copies written for 24 files", puts.Load())
	}
}

type countingPuts struct {
	storage.Provider
	n *atomic.Int64
}

func (c *countingPuts) Put(ctx context.Context, key string, r io.Reader, size int64, ct string) error {
	c.n.Add(1)
	return c.Provider.Put(ctx, key, r, size, ct)
}

// Pause stops new copies, resume goes on, cancel leaves moved files moved
// and the others where they were. The bandwidth limit is checked on the
// first file; every later copy waits at a gate once written, so the test
// acts on the job at known points however fast or slow the machine is.
func TestIntegration_StorageMove_PauseResumeCancel(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	src, dst := buildMoveProvider(t, "local"), buildMoveProvider(t, "local")
	a, b := f.addProvider("A", src), f.addProvider("B", dst)
	var files []movedFile
	for i := 0; i < 8; i++ {
		files = append(files, f.addFile(a, 96*1024))
	}
	// 128 KiB/s for the job: each 96 KiB file takes about 0.75 s.
	job := f.createJob(b, files, jobOpts{concurrency: 1, bandwidth: 128 * 1024})
	var copies atomic.Int64
	arrived, permit := make(chan int64), make(chan struct{})
	r := f.runner(StorageMigrationConfig{afterCopy: func(ctx context.Context, it postgres.ClaimedItem) error {
		if copies.Add(1) == 1 {
			return nil
		}
		select {
		case arrived <- it.ID:
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case <-permit:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}})
	atGate := func(what string) {
		t.Helper()
		select {
		case <-arrived:
		case <-time.After(30 * time.Second):
			t.Fatalf("no copy reached the gate %s", what)
		}
	}
	began := time.Now()
	stop := start(r)
	defer stop()
	f.waitJob(job.ID, 30*time.Second, func(j *postgres.MigrationJob) bool { return j.MovedItems >= 1 })
	if el := time.Since(began); el < 500*time.Millisecond {
		t.Fatalf("the first 96 KiB file moved in %s under a 128 KiB/s limit", el)
	}

	// The second file is being copied when the job is paused: that copy
	// finishes, then nothing moves.
	atGate("after the first file")
	if _, err := f.repo.Pause(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	permit <- struct{}{}
	deadline := time.Now().Add(30 * time.Second)
	for r.inflightFor(job.ID) > 0 {
		if time.Now().After(deadline) {
			t.Fatal("the copy in progress did not finish after the pause")
		}
		time.Sleep(20 * time.Millisecond)
	}
	paused, err := f.repo.GetJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if paused.State != postgres.JobPaused || paused.MovedItems != 2 {
		t.Fatalf("after the pause: %s, moved %d, want paused with 2 moved", paused.State, paused.MovedItems)
	}
	select {
	case id := <-arrived:
		t.Fatalf("item %d was copied while the job was paused", id)
	case <-time.After(1200 * time.Millisecond):
	}
	still, err := f.repo.GetJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if still.State != postgres.JobPaused || still.MovedItems != paused.MovedItems {
		t.Fatalf("moved while paused: %d -> %d (%s)", paused.MovedItems, still.MovedItems, still.State)
	}
	if _, err := f.repo.Pause(ctx, job.ID); !errors.Is(err, postgres.ErrMigrationState) {
		t.Fatalf("pausing a paused job: %v", err)
	}

	if _, err := f.repo.Resume(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	atGate("after the resume")
	permit <- struct{}{}
	f.waitJob(job.ID, 30*time.Second, func(j *postgres.MigrationJob) bool { return j.MovedItems >= still.MovedItems+1 })

	// The fourth file is being copied when the job is cancelled.
	atGate("before the cancel")
	if _, err := f.repo.Cancel(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	end := f.waitJob(job.ID, 30*time.Second, finished)
	if end.State != postgres.JobCancelled || end.MovedItems != 3 || end.CancelledItems != 5 {
		t.Fatalf("after cancel: %+v", end)
	}
	moved := 0
	for _, mf := range files {
		it := f.item(job.ID, mf.id)
		loc := f.location(mf.id)
		switch it.state {
		case postgres.ItemMoved:
			moved++
			if loc.ProviderID != b {
				t.Fatal("a moved file was moved back by the cancel")
			}
		case postgres.ItemCancelled:
			if loc.ProviderID != a || loc.StorageKey != mf.key {
				t.Fatal("a cancelled file left its source")
			}
			if !bytes.Equal(readAll(t, src, mf.key), mf.content) {
				t.Fatal("a cancelled file's source changed")
			}
			// No copy is left on the target (removed at once, or queued).
			if _, err := dst.Stat(ctx, mf.key); err == nil {
				if ok, _ := f.queued(b, mf.key); !ok {
					t.Fatal("a cancelled copy was left on the target")
				}
			}
		default:
			t.Fatalf("item in state %s after cancel", it.state)
		}
	}
	if int64(moved) != end.MovedItems {
		t.Fatalf("moved %d, counter %d", moved, end.MovedItems)
	}
	if _, err := f.repo.Resume(ctx, job.ID); !errors.Is(err, postgres.ErrMigrationState) {
		t.Fatalf("resuming a cancelled job: %v", err)
	}
}

// corrupting returns altered content for the first `bad` reads of each
// key (or always, with bad < 0).
type corrupting struct {
	storage.Provider
	mu   sync.Mutex
	bad  int
	seen map[string]int
}

func (c *corrupting) Get(ctx context.Context, key string) (io.ReadCloser, storage.ObjectInfo, error) {
	rc, info, err := c.Provider.Get(ctx, key)
	if err != nil {
		return rc, info, err
	}
	c.mu.Lock()
	c.seen[key]++
	n := c.seen[key]
	c.mu.Unlock()
	if c.bad >= 0 && n > c.bad {
		return rc, info, nil
	}
	b, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		return nil, info, err
	}
	if len(b) > 0 {
		b[len(b)/2] ^= 0xff
	}
	return io.NopCloser(bytes.NewReader(b)), info, nil
}

// A copy whose re-read does not match the hash taken while copying is
// never used: it is removed and retried, and reported failed after the
// last attempt; retrying the failed files later moves them.
func TestIntegration_StorageMove_ChecksumMismatch(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	src, dst := buildMoveProvider(t, "local"), buildMoveProvider(t, "local")
	a, b := f.addProvider("A", src), f.addProvider("B", dst)
	flaky, broken := f.addFile(a, 5000), f.addFile(a, 6000)

	// The target corrupts the first read of every copy: the first attempt
	// fails verification, the second succeeds.
	reg := &moveRegistry{m: map[uuid.UUID]storage.Provider{a: src, b: &corrupting{Provider: dst, bad: 1, seen: map[string]int{}}}}
	job := f.createJob(b, []movedFile{flaky}, jobOpts{})
	end := f.runToEnd(f.runnerOn(reg, StorageMigrationConfig{}), job.ID)
	it := f.item(job.ID, flaky.id)
	if end.State != postgres.JobCompleted || it.attempts != 2 || it.checksum != flaky.sum() {
		t.Fatalf("flaky: %+v %+v", end, it)
	}

	// Always corrupt: failed after MaxAttempts, nothing switched, no copy
	// left behind.
	reg = &moveRegistry{m: map[uuid.UUID]storage.Provider{a: src, b: &corrupting{Provider: dst, bad: -1, seen: map[string]int{}}}}
	job = f.createJob(b, []movedFile{broken}, jobOpts{})
	end = f.runToEnd(f.runnerOn(reg, StorageMigrationConfig{MaxAttempts: 3}), job.ID)
	it = f.item(job.ID, broken.id)
	if end.State != postgres.JobCompletedWithErrors || end.FailedItems != 1 || it.state != postgres.ItemFailed || it.attempts != 3 ||
		!strings.Contains(it.lastError, "checksum mismatch") {
		t.Fatalf("broken: %+v %+v", end, it)
	}
	if loc := f.location(broken.id); loc.ProviderID != a {
		t.Fatal("a file whose copy failed verification was switched")
	}
	if _, err := dst.Stat(ctx, broken.key); !storage.IsNotFound(err) {
		t.Fatalf("the corrupt copy was left on the target: %v", err)
	}
	items, _, err := f.repo.Items(ctx, job.ID, postgres.ItemFailed, 0, 10)
	if err != nil || len(items) != 1 || items[0].AttachmentID != broken.id || items[0].Attempts != 3 {
		t.Fatalf("failure report: %+v %v", items, err)
	}

	// Retry the failed file once the target behaves.
	if _, n, err := f.repo.RetryFailed(ctx, job.ID); err != nil || n != 1 {
		t.Fatalf("retry failed: %d %v", n, err)
	}
	end = f.runToEnd(f.runner(StorageMigrationConfig{}), job.ID)
	if end.State != postgres.JobCompleted || end.MovedItems != 1 || end.FailedItems != 0 || f.location(broken.id).ProviderID != b {
		t.Fatalf("after retry: %+v", end)
	}
}

// A file deleted while it is being copied (its email expired, or its inbox
// was removed) is not resurrected: the move skips it and its copy on the
// target is queued for deletion, as is its source by the deletion trigger.
func TestIntegration_StorageMove_FileDeletedDuringMove(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	src, dst := buildMoveProvider(t, "local"), buildMoveProvider(t, "local")
	a, b := f.addProvider("A", src), f.addProvider("B", dst)
	gone, stays := f.addFile(a, 4000), f.addFile(a, 5000)
	job := f.createJob(b, []movedFile{gone, stays}, jobOpts{concurrency: 1})
	r := f.runner(StorageMigrationConfig{afterCopy: func(_ context.Context, it postgres.ClaimedItem) error {
		if it.AttachmentID == gone.id {
			_, err := f.pool.Exec(ctx, `DELETE FROM emails WHERE id = $1`, gone.emailID)
			return err
		}
		return nil
	}})
	end := f.runToEnd(r, job.ID)
	if end.State != postgres.JobCompleted || end.MovedItems != 1 || end.SkippedItems != 1 {
		t.Fatalf("%+v", end)
	}
	if it := f.item(job.ID, gone.id); it.state != postgres.ItemSkipped || !strings.Contains(it.lastError, "deleted") {
		t.Fatalf("item: %+v", it)
	}
	if ok, _ := f.queued(b, gone.key); !ok {
		t.Fatal("the copy of the deleted file is not queued for deletion on the target")
	}
	if ok, _ := f.queued(a, gone.key); !ok {
		t.Fatal("the deleted file's source is not queued for deletion")
	}
	// The deletion job removes both, each from its own provider.
	if err := StorageDeletionJob(postgres.NewStorageDeletionRepo(f.pool), f.reg, StorageDeletionConfig{})(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.Stat(ctx, gone.key); !storage.IsNotFound(err) {
		t.Fatalf("copy of the deleted file still on the target: %v", err)
	}
	if _, err := src.Stat(ctx, gone.key); !storage.IsNotFound(err) {
		t.Fatalf("deleted file still on the source: %v", err)
	}
	if f.location(stays.id).ProviderID != b {
		t.Fatal("the other file was not moved")
	}
}

// Downloads go on working throughout a move: a reader that resolves the
// attachment and opens it on its provider (as the download endpoints do)
// gets the right content before, during and after the switch, and a
// download that opened the source before the switch finishes, because the
// source is deleted only after the safety window.
func TestIntegration_StorageMove_DownloadsKeepWorking(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	dstKind := "local"
	if os.Getenv("TEST_STORAGE_S3_ENDPOINT") != "" {
		dstKind = "minio"
	}
	src, dst := buildMoveProvider(t, "local"), buildMoveProvider(t, dstKind)
	a, b := f.addProvider("A", src), f.addProvider("B", dst)
	var files []movedFile
	for i := 0; i < 6; i++ {
		files = append(files, f.addFile(a, 200_000+i))
	}
	attachments := postgres.NewAttachmentRepo(f.pool)
	download := func(mf movedFile) error {
		att, err := attachments.GetByID(ctx, mf.id)
		if err != nil {
			return err
		}
		p, err := f.reg.Provider(att.ProviderID)
		if err != nil {
			return err
		}
		rc, _, err := p.Get(ctx, att.StorageKey)
		if err != nil {
			return fmt.Errorf("open %s on %s: %w", att.StorageKey, att.ProviderID, err)
		}
		defer func() { _ = rc.Close() }()
		got, err := io.ReadAll(rc)
		if err != nil {
			return err
		}
		if !bytes.Equal(got, mf.content) {
			return errors.New("downloaded content differs")
		}
		return nil
	}
	// A download opened on the source before the move.
	early, _, err := src.Get(ctx, files[0].key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = early.Close() }()

	stopDownloads := make(chan struct{})
	var downloads atomic.Int64
	var failures []error
	var fmu sync.Mutex
	var wg sync.WaitGroup
	for w := 0; w < 3; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := w; ; i++ {
				select {
				case <-stopDownloads:
					return
				default:
				}
				if err := download(files[i%len(files)]); err != nil {
					fmu.Lock()
					failures = append(failures, err)
					fmu.Unlock()
				}
				downloads.Add(1)
			}
		}(w)
	}
	job := f.createJob(b, files, jobOpts{concurrency: 2, bandwidth: 512 * 1024})
	// The deletion queue drains while the move runs, as in production.
	drainCtx, stopDrain := context.WithCancel(ctx)
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		drain := StorageDeletionJob(postgres.NewStorageDeletionRepo(f.pool), f.reg, StorageDeletionConfig{})
		for drainCtx.Err() == nil {
			_ = drain(drainCtx)
			time.Sleep(50 * time.Millisecond)
		}
	}()
	end := f.runToEnd(f.runner(StorageMigrationConfig{SafetyWindow: time.Hour}), job.ID)
	time.Sleep(200 * time.Millisecond)
	close(stopDownloads)
	wg.Wait()
	stopDrain()
	<-drainDone
	if end.State != postgres.JobCompleted || end.MovedItems != 6 {
		t.Fatalf("%+v", end)
	}
	if len(failures) > 0 {
		t.Fatalf("%d of %d downloads failed during the move; first: %v", len(failures), downloads.Load(), failures[0])
	}
	if downloads.Load() < 20 {
		t.Fatalf("only %d downloads ran", downloads.Load())
	}
	if got, err := io.ReadAll(early); err != nil || !bytes.Equal(got, files[0].content) {
		t.Fatalf("a download opened before the switch did not finish: %v", err)
	}
	for _, mf := range files {
		if f.location(mf.id).ProviderID != b {
			t.Fatal("not moved")
		}
		if err := download(mf); err != nil {
			t.Fatalf("download after the move: %v", err)
		}
	}
}

// A filter selection is a snapshot: files that arrive later are moved only
// with include_new_files, in a catch-up pass.
func TestIntegration_StorageMove_FilterSnapshot(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	src, dst := buildMoveProvider(t, "local"), buildMoveProvider(t, "local")
	a, b := f.addProvider("A", src), f.addProvider("B", dst)
	before := f.addFile(a, 1000)
	filter := &postgres.InventoryFilter{ProviderIDs: []uuid.UUID{a}}

	for _, include := range []bool{false, true} {
		job := f.createJob(b, nil, jobOpts{concurrency: 1, filter: filter, includeNew: include})
		var late movedFile
		var once sync.Once
		r := f.runner(StorageMigrationConfig{afterCopy: func(context.Context, postgres.ClaimedItem) error {
			once.Do(func() { late = f.addFile(a, 2000) })
			return nil
		}})
		end := f.runToEnd(r, job.ID)
		if include {
			if end.State != postgres.JobCompleted || end.MovedItems != end.TotalItems {
				t.Fatalf("include_new_files: %+v", end)
			}
			if f.location(late.id).ProviderID != b || end.CatchupPasses < 1 {
				t.Fatalf("a file that arrived during an include_new_files move was not moved: %+v", end)
			}
		} else {
			if end.TotalItems != 1 || f.location(before.id).ProviderID != b {
				t.Fatalf("snapshot: %+v", end)
			}
			if f.location(late.id).ProviderID != a {
				t.Fatal("a file that arrived after the snapshot was moved")
			}
		}
		// Next round starts from a with everything.
		if _, err := f.pool.Exec(ctx, `UPDATE attachments SET provider_id = $1 WHERE id = $2`, a, before.id); err != nil {
			t.Fatal(err)
		}
	}
}

// The orphan sweep never takes a copy a move is writing for an orphan, and
// a provider an active move targets cannot be removed.
func TestIntegration_StorageMove_ProtectsCopiesInFlight(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	src, dst := buildMoveProvider(t, "local"), buildMoveProvider(t, "local")
	a, b := f.addProvider("A", src), f.addProvider("B", dst)
	mf := f.addFile(a, 100)
	job := f.createJob(b, []movedFile{mf}, jobOpts{})
	if _, _, err := f.repo.StartJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	items, err := f.repo.ClaimItems(ctx, job.ID, 1, time.Minute)
	if err != nil || len(items) != 1 {
		t.Fatalf("claim: %v %v", items, err)
	}
	it := items[0]
	if err := f.repo.PrepareTarget(ctx, &it, f.location(mf.id)); err != nil {
		t.Fatal(err)
	}
	dq := postgres.NewStorageDeletionRepo(f.pool)
	if orphans, err := dq.FilterOrphans(ctx, b, []string{it.TargetKey, "attachments/x/y/unrelated"}); err != nil ||
		len(orphans) != 1 || orphans[0] != "attachments/x/y/unrelated" {
		t.Fatalf("orphans while copying: %v %v", orphans, err)
	}
	if err := postgres.NewStorageProviderRepo(f.pool, nil).Delete(ctx, b); !errors.Is(err, postgres.ErrProviderMoveTarget) {
		t.Fatalf("removing the target of an active move: %v", err)
	}
	// A second job is refused while this one is active.
	if err := f.repo.CreateJob(ctx, &postgres.MigrationJob{Mode: postgres.MigrationModeMove, State: postgres.JobQueued, TargetProviderID: &a,
		SelectionKind: postgres.SelectionIDs, Selection: postgres.MigrationSelection{IDs: []uuid.UUID{mf.id}},
		SourceDeletion: postgres.SourceKeep, Concurrency: 1}); !errors.Is(err, postgres.ErrMigrationActive) {
		t.Fatalf("second active job: %v", err)
	}
	if _, err := f.repo.Cancel(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
}

// The end of a job is reported even when the worker stops right after
// committing it: the audit entry and the owner's email must not be lost to
// the cancelled context.
func TestIntegration_StorageMove_EndReportedWhileStopping(t *testing.T) {
	f := newMoveFixture(t)
	src, dst := buildMoveProvider(t, "local"), buildMoveProvider(t, "local")
	a, b := f.addProvider("A", src), f.addProvider("B", dst)
	job := f.createJob(b, []movedFile{f.addFile(a, 3000)}, jobOpts{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := &stopAfterFinish{migrationStore: f.repo, stop: cancel}
	note := &recordingNotifier{}
	r := f.runnerWith(store, f.reg, StorageMigrationConfig{})
	r.notify = note
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Run(ctx)
	}()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		cancel()
		<-done
		t.Fatal("the job did not finish")
	}
	if end := f.waitJob(job.ID, time.Second, finished); end.State != postgres.JobCompleted {
		t.Fatalf("%+v", end)
	}
	note.mu.Lock()
	defer note.mu.Unlock()
	if len(note.finished) != 1 || note.finished[0] != nil {
		t.Fatalf("end reported %d times, context errors %v; want once with a live context", len(note.finished), note.finished)
	}
}

// stopAfterFinish stops the worker as soon as a job's end is committed.
type stopAfterFinish struct {
	migrationStore
	stop func()
}

func (s *stopAfterFinish) Finish(ctx context.Context, id uuid.UUID) (postgres.FinishResult, error) {
	res, err := s.migrationStore.Finish(ctx, id)
	if err == nil && res.Finished {
		s.stop()
	}
	return res, err
}

type recordingNotifier struct {
	mu       sync.Mutex
	finished []error
}

func (n *recordingNotifier) MigrationStarted(context.Context, *postgres.MigrationJob) {}

func (n *recordingNotifier) MigrationFinished(ctx context.Context, _ *postgres.MigrationJob) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.finished = append(n.finished, ctx.Err())
}

// A claim never takes more items than the job's concurrency leaves free,
// however many are due and however many the worker could take.
func TestIntegration_StorageMove_ClaimKeepsToConcurrency(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	src, dst := buildMoveProvider(t, "local"), buildMoveProvider(t, "local")
	a, b := f.addProvider("A", src), f.addProvider("B", dst)
	var files []movedFile
	for i := 0; i < 8; i++ {
		files = append(files, f.addFile(a, 100+i))
	}
	job := f.createJob(b, files, jobOpts{concurrency: 2})
	if _, _, err := f.repo.StartJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	seen := map[int64]bool{}
	for round, want := range []int{2, 0, 2, 0} {
		items, err := f.repo.ClaimItems(ctx, job.ID, 8, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != want {
			t.Fatalf("round %d: claimed %d items, want %d", round, len(items), want)
		}
		for _, it := range items {
			if seen[it.ID] || it.Attempts != 1 {
				t.Fatalf("round %d: item %d claimed again (attempt %d)", round, it.ID, it.Attempts)
			}
			seen[it.ID] = true
		}
		if want == 0 {
			// The two claimed are done with: the next two are free to go.
			if _, err := f.pool.Exec(ctx, `UPDATE storage_migration_items SET state = 'moved', finished_at = NOW(), claimed_until = NULL, claim_token = NULL
			  WHERE job_id = $1 AND state = 'copying'`, job.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
}
