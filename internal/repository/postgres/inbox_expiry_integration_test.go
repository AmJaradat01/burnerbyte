package postgres

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// expiryFixture is one org with a team, a domain assigned to it and a user,
// for seeding inboxes with chosen expiries.
type expiryFixture struct {
	org, team, domainID, assignment, user uuid.UUID
	domainName                            string
}

func seedExpiryFixture(t *testing.T, pool *pgxpool.Pool) expiryFixture {
	t.Helper()
	ctx := context.Background()
	f := expiryFixture{org: seedOrg(t, pool), team: uuid.New(), domainID: uuid.New(), assignment: uuid.New(), user: uuid.New()}
	f.domainName = "exp-" + f.domainID.String()[:8] + ".example.com"
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,'U',true)`, []any{f.user, "exp-" + f.user.String()[:8] + "@corp.com"}},
		{`INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,'T',$3,'{}'::jsonb)`, []any{f.team, f.org, "t-" + f.team.String()[:8]}},
		{`INSERT INTO domains (id, org_id, domain_name) VALUES ($1,$2,$3)`, []any{f.domainID, f.org, f.domainName}},
		{`INSERT INTO domain_assignments (id, team_id, domain_id, access_level, settings) VALUES ($1,$2,$3,'full','{}'::jsonb)`, []any{f.assignment, f.team, f.domainID}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	return f
}

// inbox inserts an inbox expiring at expiresAt and returns its id.
func (f expiryFixture) inbox(t *testing.T, pool *pgxpool.Pool, expiresAt time.Time) uuid.UUID {
	t.Helper()
	id := uuid.New()
	local := "x" + id.String()[:10]
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO inboxes (id, domain_assignment_id, domain_id, created_by, address, full_address, is_active, expires_at)
		 VALUES ($1,$2,$3,$4,$5,$6,TRUE,$7)`,
		id, f.assignment, f.domainID, f.user, local, local+"@"+f.domainName, expiresAt); err != nil {
		t.Fatalf("seed inbox: %v", err)
	}
	return id
}

func inboxExists(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) bool {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM inboxes WHERE id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

// drainExpired runs DeleteExpiredBatch until a short batch and returns every
// row it reported, failing if a batch exceeds the limit.
func drainExpired(t *testing.T, repo *InboxRepo, limit int) []uuid.UUID {
	t.Helper()
	var out []uuid.UUID
	for {
		batch, err := repo.DeleteExpiredBatch(context.Background(), limit)
		if err != nil {
			t.Fatalf("delete batch: %v", err)
		}
		if len(batch) > limit {
			t.Fatalf("batch of %d exceeds the limit %d", len(batch), limit)
		}
		for _, ib := range batch {
			out = append(out, ib.ID)
		}
		if len(batch) < limit {
			return out
		}
	}
}

// Expiry is bounded and exact: each batch holds at most the limit, every
// expired inbox is deleted and reported exactly once with its org, team and
// domain, and live inboxes stay.
func TestIntegration_DeleteExpiredBatch_BatchesAndReportsDeletedRows(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	repo := NewInboxRepo(pool)
	f := seedExpiryFixture(t, pool)

	expired := map[uuid.UUID]bool{}
	for i := 0; i < 7; i++ {
		expired[f.inbox(t, pool, time.Now().Add(-time.Duration(i+1)*time.Minute))] = true
	}
	live := f.inbox(t, pool, time.Now().Add(time.Hour))

	// Expired inboxes of other tests may be in the shared database too; only
	// ours are checked, but a batch may carry the others.
	ctx := context.Background()
	seen := map[uuid.UUID]int{}
	for {
		batch, err := repo.DeleteExpiredBatch(ctx, 3)
		if err != nil {
			t.Fatal(err)
		}
		if len(batch) > 3 {
			t.Fatalf("batch of %d exceeds the limit", len(batch))
		}
		for _, ib := range batch {
			if !expired[ib.ID] {
				continue
			}
			seen[ib.ID]++
			if ib.OrgID != f.org || ib.TeamID != f.team || ib.DomainName != f.domainName || ib.CreatedBy != f.user {
				t.Fatalf("row reported without its context: %+v", ib)
			}
		}
		if len(batch) < 3 {
			break
		}
	}
	for id := range expired {
		if seen[id] != 1 {
			t.Errorf("inbox %s reported %d times, want once", id, seen[id])
		}
		if inboxExists(t, pool, id) {
			t.Errorf("inbox %s reported but not deleted", id)
		}
	}
	if !inboxExists(t, pool, live) {
		t.Fatal("a live inbox was deleted")
	}
}

// The race the cleanup worker used to lose: an inbox being extended while
// cleanup runs. Its row is locked by the extend, so the batch skips it
// without waiting and without reporting it; once the extend commits the
// inbox is live and is never deleted.
func TestIntegration_DeleteExpiredBatch_SkipsInboxBeingExtended(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	repo := NewInboxRepo(pool)
	f := seedExpiryFixture(t, pool)
	ctx := context.Background()

	racing := f.inbox(t, pool, time.Now().Add(-time.Minute))
	other := f.inbox(t, pool, time.Now().Add(-time.Minute))

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE inboxes SET expires_at = NOW() + interval '1 hour' WHERE id = $1`, racing); err != nil {
		t.Fatal(err)
	}

	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	batch, err := repo.DeleteExpiredBatch(waitCtx, 1000)
	if err != nil {
		t.Fatalf("cleanup blocked on or failed at the locked row: %v", err)
	}
	reported := map[uuid.UUID]bool{}
	for _, ib := range batch {
		reported[ib.ID] = true
	}
	if reported[racing] {
		t.Fatal("the inbox being extended was reported as expired")
	}
	if !reported[other] {
		t.Fatal("an unrelated expired inbox was not deleted")
	}

	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range drainExpired(t, repo, 1000) {
		if id == racing {
			t.Fatal("the extended inbox was deleted after the extend committed")
		}
	}
	if !inboxExists(t, pool, racing) {
		t.Fatal("the extended inbox is gone")
	}
}

// Two cleanup workers running at once (two API replicas) share the work: no
// row is reported twice, none is missed.
func TestIntegration_DeleteExpiredBatch_ConcurrentWorkers(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	repo := NewInboxRepo(pool)
	f := seedExpiryFixture(t, pool)

	mine := map[uuid.UUID]bool{}
	for i := 0; i < 40; i++ {
		mine[f.inbox(t, pool, time.Now().Add(-time.Minute))] = true
	}

	var mu sync.Mutex
	counts := map[uuid.UUID]int{}
	var wg sync.WaitGroup
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				batch, err := repo.DeleteExpiredBatch(context.Background(), 5)
				if err != nil {
					t.Errorf("worker: %v", err)
					return
				}
				mu.Lock()
				for _, ib := range batch {
					counts[ib.ID]++
				}
				mu.Unlock()
				if len(batch) < 5 {
					return
				}
			}
		}()
	}
	wg.Wait()
	for id := range mine {
		if counts[id] != 1 {
			t.Errorf("inbox %s reported %d times, want exactly once", id, counts[id])
		}
	}
}

// ExtendTTL only moves a live inbox: an inactive or already-expired one is
// ErrNotFound and keeps its state, so the cleanup worker still removes it.
func TestIntegration_ExtendTTL_OnlyLiveInboxes(t *testing.T) {
	pool := testPool(t)
	sweeplock.Shared(t, pool)
	repo := NewInboxRepo(pool)
	f := seedExpiryFixture(t, pool)
	ctx := context.Background()
	future := time.Now().Add(time.Hour)

	expired := f.inbox(t, pool, time.Now().Add(-time.Minute))
	if err := repo.ExtendTTL(ctx, expired, future); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired inbox: err = %v, want ErrNotFound", err)
	}
	inactive := f.inbox(t, pool, time.Now().Add(time.Minute))
	if _, err := pool.Exec(ctx, `UPDATE inboxes SET is_active = FALSE WHERE id = $1`, inactive); err != nil {
		t.Fatal(err)
	}
	if err := repo.ExtendTTL(ctx, inactive, future); !errors.Is(err, ErrNotFound) {
		t.Fatalf("inactive inbox: err = %v, want ErrNotFound", err)
	}
	live := f.inbox(t, pool, time.Now().Add(time.Minute))
	if err := repo.ExtendTTL(ctx, live, future); err != nil {
		t.Fatalf("live inbox: %v", err)
	}
	var exp time.Time
	if err := pool.QueryRow(ctx, `SELECT expires_at FROM inboxes WHERE id = $1`, expired).Scan(&exp); err != nil || exp.After(time.Now()) {
		t.Fatalf("expired inbox was moved: %v %v", exp, err)
	}
}

// An expired inbox whose notification another transaction holds (an account
// deletion removing its user's notifications, which then clears the inbox's
// creator) is left for the next batch instead of waited on: deleting it
// would cascade to that notification and wait for a transaction that is
// about to wait for this one.
func TestIntegration_DeleteExpiredBatch_SkipsInboxWithLockedNotification(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	repo := NewInboxRepo(pool)
	f := seedExpiryFixture(t, pool)
	ctx := context.Background()

	held := f.inbox(t, pool, time.Now().Add(-time.Minute))
	free := f.inbox(t, pool, time.Now().Add(-time.Minute))
	for _, id := range []uuid.UUID{held, free} {
		if _, err := pool.Exec(ctx, `INSERT INTO notifications (user_id, title, inbox_id) VALUES ($1,'n',$2)`, f.user, id); err != nil {
			t.Fatal(err)
		}
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM notifications WHERE inbox_id = $1`, held); err != nil {
		t.Fatal(err)
	}

	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	batch, err := repo.DeleteExpiredBatch(waitCtx, 1000)
	if err != nil {
		t.Fatalf("cleanup blocked on or failed at the locked notification: %v", err)
	}
	reported := map[uuid.UUID]bool{}
	for _, ib := range batch {
		reported[ib.ID] = true
	}
	if reported[held] || !inboxExists(t, pool, held) {
		t.Fatal("the inbox with a locked notification was deleted")
	}
	if !reported[free] || inboxExists(t, pool, free) {
		t.Fatal("an unrelated expired inbox was not deleted")
	}

	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, id := range drainExpired(t, repo, 1000) {
		found = found || id == held
	}
	if !found {
		t.Fatal("the skipped inbox was not deleted by the next batch")
	}
}

// The background deletes skip rows another transaction holds rather than
// wait for them, and remove them on a later run.
func TestIntegration_BackgroundDeletes_SkipLockedRows(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	ctx := context.Background()
	user := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,'U',true)`,
		user, "skip-"+user.String()[:8]+"@corp.com"); err != nil {
		t.Fatal(err)
	}
	var held, free uuid.UUID
	for _, id := range []*uuid.UUID{&held, &free} {
		if err := pool.QueryRow(ctx,
			`INSERT INTO sessions (user_id, refresh_token_hash, token_family, expires_at)
			 VALUES ($1,$2,gen_random_uuid(),NOW() - interval '1 hour') RETURNING id`,
			user, uuid.NewString()).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE sessions SET revoked = TRUE WHERE id = $1`, held); err != nil {
		t.Fatal(err)
	}

	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := NewSessionRepo(pool).DeleteExpired(waitCtx); err != nil {
		t.Fatalf("session cleanup blocked on or failed at the locked row: %v", err)
	}
	exists := func(id uuid.UUID) bool {
		var n int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM sessions WHERE id = $1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	if !exists(held) || exists(free) {
		t.Fatalf("held kept=%v, free deleted=%v", exists(held), !exists(free))
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSessionRepo(pool).DeleteExpired(ctx); err != nil {
		t.Fatal(err)
	}
	if exists(held) {
		t.Fatal("the skipped session was not deleted by the next run")
	}
}

// A busy inbox (a notification held by another transaction) does not make
// the batch come back short: the next expired inboxes take its place, so the
// worker, which stops at a short batch, keeps going until nothing else is
// left. Before, one busy row among the first `limit` ended the whole run.
func TestIntegration_DeleteExpiredBatch_BusyRowDoesNotShortenBatch(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	repo := NewInboxRepo(pool)
	f := seedExpiryFixture(t, pool)
	ctx := context.Background()

	// The busy inbox expired first, so it leads every batch.
	held := f.inbox(t, pool, time.Now().AddDate(-50, 0, 0))
	if _, err := pool.Exec(ctx, `INSERT INTO notifications (user_id, title, inbox_id) VALUES ($1,'n',$2)`, f.user, held); err != nil {
		t.Fatal(err)
	}
	var free []uuid.UUID
	for i := 0; i < 7; i++ {
		free = append(free, f.inbox(t, pool, time.Now().Add(-time.Minute)))
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM notifications WHERE inbox_id = $1`, held); err != nil {
		t.Fatal(err)
	}

	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	batch, err := repo.DeleteExpiredBatch(waitCtx, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(batch) != 3 {
		t.Fatalf("batch of %d, want a full batch of 3 despite the busy inbox", len(batch))
	}
	for _, ib := range batch {
		if ib.ID == held {
			t.Fatal("the busy inbox was deleted")
		}
	}

	// Draining until a short batch, as the worker does, clears every other
	// expired inbox while the busy one is still held.
	drainExpired(t, repo, 3)
	for _, id := range free {
		if inboxExists(t, pool, id) {
			t.Fatal("an expired inbox was left behind because of the busy one")
		}
	}
	if !inboxExists(t, pool, held) {
		t.Fatal("the busy inbox was deleted")
	}
}
