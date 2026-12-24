package worker

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// The retention job deletes outbox rows completed before the window and
// keeps newer ones, pending ones and dead-lettered ones.
func TestIntegration_RetentionPurgesCompletedOutboxEvents(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skipf("integration test DB unavailable (%v)", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Skipf("integration test DB not reachable (%v)", err)
	}
	// The purge deletes every old completed row in the database.
	sweeplock.Exclusive(t, pool)

	now := time.Now()
	insert := func(status string, completedAgo time.Duration) uuid.UUID {
		t.Helper()
		id := uuid.New()
		var completed *time.Time
		pending := []string{"webhook"}
		if status == postgres.OutboxDone {
			c := now.Add(-completedAgo)
			completed = &c
			pending = []string{}
		}
		if _, err := pool.Exec(ctx,
			`INSERT INTO event_outbox (id, event, aggregate_id, payload, pending, status, attempts, next_attempt_at, created_at, completed_at)
			 VALUES ($1, 'test.retention', $2, CASE WHEN $3 = 'done' THEN NULL ELSE '{}'::jsonb END, $4, $3, 1, $5, $5, $6)`,
			id, uuid.New(), status, pending, now.Add(-30*24*time.Hour), completed); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM event_outbox WHERE id = $1`, id) })
		return id
	}
	old := insert(postgres.OutboxDone, 8*24*time.Hour)
	recent := insert(postgres.OutboxDone, time.Hour)
	pending := insert(postgres.OutboxPending, 0)
	dead := insert(postgres.OutboxDead, 0)

	job := RetentionJob(nil, nil, nil, nil, func() RetentionSettings {
		return RetentionSettings{OutboxEvents: 7 * 24 * time.Hour}
	}, WithOutboxPurge(postgres.NewOutboxRepo(pool)))
	if err := job(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[uuid.UUID]bool{old: false, recent: true, pending: true, dead: true} {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM event_outbox WHERE id = $1)`, id).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if exists != want {
			t.Fatalf("row %s exists = %v, want %v", id, exists, want)
		}
	}

	// A zero window keeps everything.
	if err := RetentionJob(nil, nil, nil, nil, func() RetentionSettings { return RetentionSettings{} },
		WithOutboxPurge(postgres.NewOutboxRepo(pool)))(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM event_outbox WHERE id = $1`, recent).Scan(&n); err != nil || n != 1 {
		t.Fatalf("recent row: %d, %v", n, err)
	}
}
