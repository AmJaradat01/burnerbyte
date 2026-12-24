package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// outboxRows inserts n pending rows due at now. Claims are global, so the
// tests that claim hold the exclusive sweep lock.
func outboxRows(t *testing.T, pool *pgxpool.Pool, repo *OutboxRepo, now time.Time, n int, orgID uuid.UUID) []uuid.UUID {
	t.Helper()
	ids := make([]uuid.UUID, n)
	for i := range ids {
		ids[i] = uuid.New()
		if err := repo.Insert(context.Background(), &OutboxEvent{
			ID: ids[i], Event: "email.received", AggregateID: uuid.New(), OrgID: &orgID,
			Payload: json.RawMessage(`{"k":"v"}`), Pending: []string{"webhook", "audit", "realtime"},
			Attempts: 1, NextAttemptAt: now, CreatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM event_outbox WHERE id = ANY($1)`, ids)
	})
	return ids
}

func TestIntegration_OutboxClaimSkipsLockedAndLeases(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	repo := NewOutboxRepo(pool)
	ctx := context.Background()
	orgID := seedOrg(t, pool)
	now := time.Now().UTC().Truncate(time.Microsecond)
	ids := outboxRows(t, pool, repo, now, 40, orgID)
	mine := map[uuid.UUID]bool{}
	for _, id := range ids {
		mine[id] = true
	}

	// Concurrent claimers (replicas) never take the same row.
	var mu sync.Mutex
	seen := map[uuid.UUID]int{}
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				got, err := repo.Claim(ctx, now, time.Minute, 3)
				if err != nil {
					t.Error(err)
					return
				}
				if len(got) == 0 {
					return
				}
				mu.Lock()
				for _, e := range got {
					seen[e.ID]++
					if mine[e.ID] && (e.Attempts != 2 || !e.NextAttemptAt.Equal(now.Add(time.Minute))) {
						t.Errorf("claimed row: attempts %d next %s", e.Attempts, e.NextAttemptAt)
					}
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	for _, id := range ids {
		if seen[id] != 1 {
			t.Fatalf("row %s claimed %d times, want once", id, seen[id])
		}
	}
	// Leased: not due again until the lease ends.
	if got, _ := repo.Claim(ctx, now.Add(30*time.Second), time.Minute, 100); len(got) != 0 {
		for _, e := range got {
			if mine[e.ID] {
				t.Fatal("a leased row was claimed again")
			}
		}
	}
	again, err := repo.Claim(ctx, now.Add(time.Minute), time.Minute, 100)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range again {
		if mine[e.ID] {
			n++
		}
	}
	if n != len(ids) {
		t.Fatalf("%d of %d rows claimable after the lease", n, len(ids))
	}
}

func TestIntegration_OutboxSettleTransitions(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	repo := NewOutboxRepo(pool)
	ctx := context.Background()
	orgID := seedOrg(t, pool)
	now := time.Now().UTC().Truncate(time.Microsecond)
	ids := outboxRows(t, pool, repo, now, 3, orgID)

	// Partial completion without a reschedule keeps the lease.
	if err := repo.Settle(ctx, ids[0], OutboxSettlement{Now: now, Completed: []string{"audit"}}); err != nil {
		t.Fatal(err)
	}
	e, _ := repo.Get(ctx, ids[0])
	if e.Status != OutboxPending || len(e.Pending) != 2 || e.Pending[0] != "webhook" || e.Pending[1] != "realtime" || !e.NextAttemptAt.Equal(now) {
		t.Fatalf("after partial settle: %+v", e)
	}
	// A failure reschedules with the error.
	next := now.Add(10 * time.Second)
	if err := repo.Settle(ctx, ids[0], OutboxSettlement{Now: now, Completed: []string{"webhook"}, Reschedule: true,
		NextAttempt: next, Error: "realtime: down", DeadBefore: now.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	e, _ = repo.Get(ctx, ids[0])
	if e.Status != OutboxPending || len(e.Pending) != 1 || !e.NextAttemptAt.Equal(next) || e.LastError == nil || *e.LastError != "realtime: down" {
		t.Fatalf("after failed settle: %+v", e)
	}
	// Completing the rest marks it done and drops the payload.
	if err := repo.Settle(ctx, ids[0], OutboxSettlement{Now: now, Completed: []string{"realtime"}, Reschedule: true}); err != nil {
		t.Fatal(err)
	}
	e, _ = repo.Get(ctx, ids[0])
	if e.Status != OutboxDone || len(e.Pending) != 0 || e.Payload != nil || e.CompletedAt == nil || !e.CompletedAt.Equal(now) {
		t.Fatalf("after completion: %+v", e)
	}
	// A done row is not changed by a late settlement (a duplicate run).
	if err := repo.Settle(ctx, ids[0], OutboxSettlement{Now: now, Reschedule: true, Error: "late"}); err != nil {
		t.Fatal(err)
	}
	if e, _ = repo.Get(ctx, ids[0]); e.Status != OutboxDone {
		t.Fatalf("a late settlement changed a done row: %+v", e)
	}

	// Past the max age a failure dead-letters the row.
	if err := repo.Settle(ctx, ids[1], OutboxSettlement{Now: now, Reschedule: true, NextAttempt: next,
		Error: "still down", DeadBefore: now.Add(time.Second)}); err != nil {
		t.Fatal(err)
	}
	if e, _ = repo.Get(ctx, ids[1]); e.Status != OutboxDead || len(e.Pending) != 3 {
		t.Fatalf("expected dead: %+v", e)
	}
	counts, err := repo.Counts(ctx, now)
	if err != nil || counts.Dead < 1 || counts.Pending < 1 {
		t.Fatalf("counts %+v, %v", counts, err)
	}
	dead, total, err := repo.ListDead(ctx, 1, 500)
	if err != nil || total < 1 {
		t.Fatalf("list dead: %d, %v", total, err)
	}
	found := false
	for _, d := range dead {
		if d.ID == ids[1] {
			found = true
			if d.Payload != nil || d.LastError == nil || *d.LastError != "still down" {
				t.Fatalf("listed dead row: %+v", d)
			}
		}
	}
	if !found {
		t.Fatal("dead row not listed")
	}

	// Retry and discard apply to dead rows only.
	if _, err := repo.Retry(ctx, ids[2], now); !errors.Is(err, ErrOutboxNotDead) {
		t.Fatalf("retry of a pending row: %v", err)
	}
	if _, err := repo.Discard(ctx, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("discard of a missing row: %v", err)
	}
	later := now.Add(time.Hour)
	r, err := repo.Retry(ctx, ids[1], later)
	if err != nil || r.Status != OutboxPending || r.Attempts != 0 || !r.CreatedAt.Equal(later) || !r.NextAttemptAt.Equal(later) {
		t.Fatalf("retry: %+v, %v", r, err)
	}
	if err := repo.Settle(ctx, ids[1], OutboxSettlement{Now: later, Reschedule: true, NextAttempt: later, DeadBefore: later.Add(time.Second)}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Discard(ctx, ids[1]); err != nil {
		t.Fatalf("discard: %v", err)
	}
	if _, err := repo.Get(ctx, ids[1]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("discarded row still there: %v", err)
	}
}

func TestIntegration_OutboxPurgeCompleted(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	repo := NewOutboxRepo(pool)
	ctx := context.Background()
	orgID := seedOrg(t, pool)
	now := time.Now().UTC().Truncate(time.Microsecond)
	ids := outboxRows(t, pool, repo, now, 3, orgID)
	old := now.Add(-8 * 24 * time.Hour)
	if err := repo.Settle(ctx, ids[0], OutboxSettlement{Now: old, Completed: []string{"webhook", "audit", "realtime"}}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Settle(ctx, ids[1], OutboxSettlement{Now: now, Completed: []string{"webhook", "audit", "realtime"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.PurgeCompletedBefore(ctx, now.Add(-7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Get(ctx, ids[0]); !errors.Is(err, ErrNotFound) {
		t.Fatal("an old completed row survived the purge")
	}
	for _, id := range ids[1:] {
		if _, err := repo.Get(ctx, id); err != nil {
			t.Fatalf("purge removed a recent or pending row: %v", err)
		}
	}
}

// An audit entry stored under a fixed id is stored once, however often it
// is recorded; one whose org no longer exists is reported, not retried.
func TestIntegration_AuditCreateOnce(t *testing.T) {
	pool := testPool(t)
	repo := NewAuditRepo(pool)
	ctx := context.Background()
	orgID := seedOrg(t, pool)
	e := &domain.AuditEntry{ID: uuid.New(), OrgID: orgID, Action: "email.received", ResourceType: "email", ResourceID: uuid.New(), Metadata: map[string]any{}}
	for i, want := range []bool{true, false, false} {
		stored, err := repo.CreateOnce(ctx, e)
		if err != nil || stored != want {
			t.Fatalf("call %d: stored %v, %v; want %v", i, stored, err, want)
		}
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM audit_logs WHERE id = $1`, e.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d rows, %v", n, err)
	}
	gone := &domain.AuditEntry{ID: uuid.New(), OrgID: uuid.New(), Action: "email.received", ResourceType: "email", ResourceID: uuid.New(), Metadata: map[string]any{}}
	if _, err := repo.CreateOnce(ctx, gone); !errors.Is(err, ErrAuditSubjectGone) {
		t.Fatalf("entry of a deleted org: %v, want ErrAuditSubjectGone", err)
	}
}

// Every attempt and every redelivery of one webhook delivery shares its
// delivery id; each is logged (the unique index of 000043 rejected all but
// the first).
func TestIntegration_DeliveryLogsKeepEveryAttempt(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	orgID := seedOrg(t, pool)
	teamID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,'T',$3,'{}'::jsonb)`, teamID, orgID, "t-"+teamID.String()[:8]); err != nil {
		t.Fatal(err)
	}
	userID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,'U',true)`, userID, "dl-"+userID.String()[:8]+"@corp.test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM webhooks WHERE created_by = $1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
	})
	repo := NewWebhookRepo(pool)
	wh := &domain.Webhook{ID: uuid.New(), TeamID: teamID, CreatedBy: userID, URL: "https://example.com/h", Secret: "s", Events: []string{"email.received"}, Active: true}
	if err := repo.Create(ctx, wh); err != nil {
		t.Fatal(err)
	}
	key := uuid.NewString() + ":" + wh.ID.String()
	for attempt := 1; attempt <= 3; attempt++ {
		if err := repo.LogDelivery(ctx, &domain.WebhookDeliveryLog{ID: uuid.New(), WebhookID: wh.ID, Event: "email.received",
			Payload: json.RawMessage(`{}`), Attempt: attempt, IdempotencyKey: key}); err != nil {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
	}
}

// The counts of received emails, recorded with each email and folded into
// the counters and rollups: each record is applied once.
func TestIntegration_FoldEmailCounts(t *testing.T) {
	pool := testPool(t)
	// The fold takes every record in the database.
	sweeplock.Exclusive(t, pool)
	ctx := context.Background()
	orgID := seedOrg(t, pool)
	teamID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,'T',$3,'{}'::jsonb)`, teamID, orgID, "t-"+teamID.String()[:8]); err != nil {
		t.Fatal(err)
	}
	counters := NewCounterRepo(pool)
	for i := 0; i < 3; i++ {
		w := counters.EmailReceivedWithEmail(EmailReceivedCounts{OrgID: orgID, TeamID: teamID, SizeBytes: 10, Hour: 4, DomainName: "d.test", SenderDomain: "s.test"})
		// As a side write of an email: one stored row.
		if _, err := pool.Exec(ctx, "WITH stored AS (SELECT 1 AS id) "+w.Query, w.Args...); err != nil {
			t.Fatal(err)
		}
	}
	// An email that was not stored (stored is empty) records nothing.
	w := counters.EmailReceivedWithEmail(EmailReceivedCounts{OrgID: orgID, SizeBytes: 99, Hour: 1})
	if _, err := pool.Exec(ctx, "WITH stored AS (SELECT 1 AS id WHERE false) "+w.Query, w.Args...); err != nil {
		t.Fatal(err)
	}
	// A fold applies at most its limit. Other packages' tests may be
	// recording counts meanwhile, so fold until this test's are applied.
	if n, err := counters.FoldEmailCounts(ctx, 2); err != nil || n != 2 {
		t.Fatalf("first fold: %d, %v", n, err)
	}
	mine := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM email_count_deltas WHERE org_id = $1`, orgID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for i := 0; mine() > 0; i++ {
		if i == 100 {
			t.Fatal("the counts were never folded")
		}
		if _, err := counters.FoldEmailCounts(ctx, 1000); err != nil {
			t.Fatal(err)
		}
	}
	// Folding again applies nothing twice (checked by the totals below).
	if _, err := counters.FoldEmailCounts(ctx, 1000); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]int{
		`SELECT total_emails_received FROM org_analytics_counters WHERE org_id = $1`:                           3,
		`SELECT total_storage_bytes::int FROM org_analytics_counters WHERE org_id = $1`:                        30,
		`SELECT emails_received FROM daily_email_stats WHERE org_id = $1`:                                      3,
		`SELECT emails_received FROM hourly_email_stats WHERE org_id = $1 AND hour = 4`:                        3,
		`SELECT emails_received FROM daily_domain_email_stats WHERE org_id = $1 AND domain_name = 'd.test'`:    3,
		`SELECT emails_received FROM daily_sender_domain_stats WHERE org_id = $1 AND sender_domain = 's.test'`: 3,
		`SELECT SUM(emails_received)::int FROM org_activity_buckets WHERE org_id = $1`:                         3,
		`SELECT COUNT(*)::int FROM email_count_deltas WHERE org_id = $1`:                                       0,
	} {
		var got int
		if err := pool.QueryRow(ctx, q, orgID).Scan(&got); err != nil || got != want {
			t.Fatalf("%s = %d (%v), want %d", q, got, err, want)
		}
	}
	for q, want := range map[string]int{
		`SELECT total_emails_received FROM team_analytics_counters WHERE team_id = $1`:   3,
		`SELECT emails_received FROM daily_team_email_stats WHERE team_id = $1`:          3,
		`SELECT SUM(emails_received)::int FROM team_activity_buckets WHERE team_id = $1`: 3,
	} {
		var got int
		if err := pool.QueryRow(ctx, q, teamID).Scan(&got); err != nil || got != want {
			t.Fatalf("%s = %d (%v), want %d", q, got, err, want)
		}
	}
	var bucket time.Time
	if err := pool.QueryRow(ctx, `SELECT bucket_start FROM org_activity_buckets WHERE org_id = $1`, orgID).Scan(&bucket); err != nil {
		t.Fatal(err)
	}
	if !bucket.Equal(ActivityBucket(bucket)) {
		t.Fatalf("activity bucket %s is not on a quarter hour", bucket)
	}
}
