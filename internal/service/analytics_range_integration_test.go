package service

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// The range view end to end against PostgreSQL: previous-period alignment,
// the to-date comparison of a running period, and team scope.
func TestIntegration_ActivityRangeComparesAlignedPeriods(t *testing.T) {
	pool := svcTestPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	orgID := seedOrg2(t, pool)
	teamID := uuid.New()
	mustExec(t, pool, `INSERT INTO teams (id, org_id, name, slug) VALUES ($1, $2, 'Range', $3)`, teamID, orgID, "range-"+teamID.String()[:8])
	counters := postgres.NewCounterRepo(pool)
	svc := NewAnalyticsService(postgres.NewAnalyticsRepo(pool))
	berlin, _ := time.LoadLocation("Europe/Berlin")
	add := func(team uuid.UUID, emails, inboxes int, size int64, at time.Time) {
		t.Helper()
		if err := counters.AddActivity(ctx, at, orgID, team, emails, inboxes, size); err != nil {
			t.Fatal(err)
		}
	}

	// "Now" is 12:00 on Wednesday 8 April 2026 in Berlin; 7d covers 2-8
	// April and the previous period 26 March - 1 April (with the 23-hour
	// 29 March).
	now := time.Date(2026, 4, 8, 12, 0, 0, 0, berlin)
	add(teamID, 1, 0, 1000, time.Date(2026, 4, 2, 0, 0, 0, 0, berlin))     // first quarter of the range
	add(uuid.Nil, 1, 0, 1000, time.Date(2026, 4, 8, 11, 50, 0, 0, berlin)) // the bucket filling now
	add(uuid.Nil, 0, 2, 0, time.Date(2026, 4, 5, 9, 0, 0, 0, berlin))
	add(teamID, 1, 0, 4000, time.Date(2026, 3, 26, 0, 0, 0, 0, berlin))     // first quarter of the previous period
	add(uuid.Nil, 1, 0, 4000, time.Date(2026, 4, 1, 11, 45, 0, 0, berlin))  // before the same time of day on its last day
	add(uuid.Nil, 1, 0, 4000, time.Date(2026, 4, 1, 12, 15, 0, 0, berlin))  // after it: outside the comparison
	add(uuid.Nil, 1, 0, 4000, time.Date(2026, 3, 25, 23, 45, 0, 0, berlin)) // before the previous period

	r, err := ResolveRange(RangeQuery{Preset: "7d", TZ: "Europe/Berlin"}, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	out, err := svc.ActivityRange(ctx, postgres.ActivityOrg, orgID, r)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Series) != 7 || len(out.PreviousSeries) != 7 {
		t.Fatalf("series %d / previous %d, want 7/7", len(out.Series), len(out.PreviousSeries))
	}
	for i := range out.Series {
		if out.Series[i].Start.In(berlin).Hour() != 0 || out.PreviousSeries[i].Start.In(berlin).Hour() != 0 {
			t.Fatalf("bucket %d does not start at local midnight", i)
		}
		if d := out.Series[i].Start.Sub(out.PreviousSeries[i].Start); d != 7*24*time.Hour && d != 7*24*time.Hour-time.Hour {
			t.Fatalf("bucket %d is %v after its previous bucket", i, d)
		}
	}
	if out.Series[0].EmailsReceived != 1 || out.Series[6].EmailsReceived != 1 || out.Series[3].InboxesCreated != 2 {
		t.Fatalf("series = %+v", out.Series)
	}
	// The previous series is the whole period; its last day holds both.
	if out.PreviousSeries[0].EmailsReceived != 1 || out.PreviousSeries[6].EmailsReceived != 2 {
		t.Fatalf("previous series = %+v", out.PreviousSeries)
	}
	// Totals compare 2 April 00:00 - now with 26 March 00:00 - 1 April 12:00.
	if want := time.Date(2026, 4, 1, 12, 0, 0, 0, berlin); !out.Previous.ComparedUntil.Equal(want) {
		t.Fatalf("compared until %v, want %v", out.Previous.ComparedUntil, want)
	}
	m := map[string]int64{}
	prev := map[string]int64{}
	change := map[string]string{}
	for _, x := range out.Metrics {
		m[x.Key], prev[x.Key], change[x.Key] = x.Current, x.Previous, x.Change
	}
	if m["emails_received"] != 2 || prev["emails_received"] != 2 || change["emails_received"] != "flat" {
		t.Fatalf("emails %d vs %d (%s), want 2 vs 2", m["emails_received"], prev["emails_received"], change["emails_received"])
	}
	if m["inboxes_created"] != 2 || prev["inboxes_created"] != 0 || change["inboxes_created"] != "new" {
		t.Fatalf("inboxes = %d vs %d (%s), want new", m["inboxes_created"], prev["inboxes_created"], change["inboxes_created"])
	}
	if m["storage_bytes"] != 2000 || prev["storage_bytes"] != 8000 || change["storage_bytes"] != "down" {
		t.Fatalf("storage = %d vs %d", m["storage_bytes"], prev["storage_bytes"])
	}
	if out.Range.Timezone != "Europe/Berlin" || out.Range.Granularity != "day" || out.Scope != "org" {
		t.Fatalf("range = %+v scope %s", out.Range, out.Scope)
	}
	if _, off := out.Range.From.Zone(); off != 7200 {
		t.Fatalf("range.from is not given in the zone: %v", out.Range.From)
	}
	if out.Previous.Partial || out.Limits.Earliest != nil {
		t.Fatal("no retention: the comparison is complete and there is no earliest date")
	}

	// The team only sees its own buckets.
	team, err := svc.ActivityRange(ctx, postgres.ActivityTeam, teamID, r)
	if err != nil {
		t.Fatal(err)
	}
	if team.Scope != "team" || team.Metrics[0].Current != 1 || team.Metrics[0].Previous != 1 || team.Metrics[1].Current != 0 {
		t.Fatalf("team metrics = %+v", team.Metrics)
	}

	// With a retention window shorter than the previous period's reach the
	// comparison is flagged partial.
	r, err = ResolveRange(RangeQuery{Preset: "12m", TZ: "Europe/Berlin"}, now, MinActivityRetention)
	if err != nil {
		t.Fatal(err)
	}
	out, err = svc.ActivityRange(ctx, postgres.ActivityOrg, orgID, r)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Previous.Partial || out.Limits.Earliest == nil || len(out.Series) != 12 || len(out.PreviousSeries) != 12 {
		t.Fatalf("12m: partial=%v earliest=%v series=%d previous=%d", out.Previous.Partial, out.Limits.Earliest, len(out.Series), len(out.PreviousSeries))
	}
}
