package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// Writes to the 15-minute activity rollups (org_activity_buckets and
// team_activity_buckets) and their retention purge.

func seedTeam(t *testing.T, pool *pgxpool.Pool, orgID uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO teams (id, org_id, name, slug) VALUES ($1, $2, $3, $4)`,
		id, orgID, "Team "+id.String()[:8], "team-"+id.String()[:8]); err != nil {
		t.Fatalf("seed team: %v", err)
	}
	return id
}

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func utc(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

// addEmails records n emails of size bytes each at the given instants.
func addEmails(t *testing.T, repo *CounterRepo, orgID, teamID uuid.UUID, size int64, at ...time.Time) {
	t.Helper()
	for _, a := range at {
		if err := repo.AddActivity(context.Background(), a, orgID, teamID, 1, 0, size); err != nil {
			t.Fatalf("AddActivity: %v", err)
		}
	}
}

func TestIntegration_ActivityBucketWrites(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	ctx := context.Background()
	counters := NewCounterRepo(pool)
	orgID := seedOrg(t, pool)
	teamID := seedTeam(t, pool, orgID)

	// Two events in the same quarter hour, one in the next; one org-only.
	addEmails(t, counters, orgID, teamID, 100, utc("2026-05-01T10:00:00Z"), utc("2026-05-01T10:14:59Z"), utc("2026-05-01T10:15:00Z"))
	if err := counters.AddActivity(ctx, utc("2026-05-01T10:05:00Z"), orgID, uuid.Nil, 0, 1, 0); err != nil {
		t.Fatal(err)
	}

	type row struct {
		start          time.Time
		emails, inbxes int64
		storage        int64
	}
	read := func(q string, id uuid.UUID) []row {
		rows, err := pool.Query(ctx, q, id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.start, &r.emails, &r.inbxes, &r.storage); err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
		return out
	}
	org := read(`SELECT bucket_start, emails_received, inboxes_created, storage_bytes FROM org_activity_buckets WHERE org_id = $1 ORDER BY bucket_start`, orgID)
	if len(org) != 2 || !org[0].start.Equal(utc("2026-05-01T10:00:00Z")) || org[0].emails != 2 || org[0].inbxes != 1 || org[0].storage != 200 ||
		!org[1].start.Equal(utc("2026-05-01T10:15:00Z")) || org[1].emails != 1 {
		t.Fatalf("org buckets = %+v", org)
	}
	team := read(`SELECT bucket_start, emails_received, inboxes_created, storage_bytes FROM team_activity_buckets WHERE team_id = $1 ORDER BY bucket_start`, teamID)
	if len(team) != 2 || team[0].emails != 2 || team[0].inbxes != 0 {
		t.Fatalf("team buckets = %+v (the org-only inbox must not reach the team)", team)
	}

	// The table refuses a bucket that is not on the 15-minute grid.
	if _, err := pool.Exec(ctx, `INSERT INTO org_activity_buckets (org_id, bucket_start) VALUES ($1, $2)`, orgID, utc("2026-05-01T10:07:00Z")); err == nil {
		t.Fatal("off-grid bucket was accepted")
	}

	// Retention purge removes only buckets before the cutoff. The cutoff is
	// far in the past so the purge cannot touch other tests' rows.
	addEmails(t, counters, orgID, teamID, 100, utc("1999-12-31T23:45:00Z"))
	n, err := counters.PurgeActivityOlderThan(ctx, utc("2000-01-01T00:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	if n < 2 {
		t.Fatalf("purged %d rows, want at least the org and team 1999 buckets", n)
	}
	if got := read(`SELECT bucket_start, emails_received, inboxes_created, storage_bytes FROM org_activity_buckets WHERE org_id = $1 ORDER BY bucket_start`, orgID); len(got) != 2 {
		t.Fatalf("after purge: %+v", got)
	}
}
