package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// Range queries of the analytics range view against a real PostgreSQL:
// bucket boundaries in the viewer's zone, DST days, empty ranges and scope.

func emailsOf(points []ActivityPoint) []int64 {
	out := make([]int64, len(points))
	for i, p := range points {
		out[i] = p.EmailsReceived
	}
	return out
}

func equalInts(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestIntegration_ActivitySeriesDayBoundariesFollowTheZone(t *testing.T) {
	pool := testPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	repo := NewAnalyticsRepo(pool)
	orgID := seedOrg(t, pool)
	// 22:30 UTC is 23:30 in Berlin (CET, +01:00) on 10 March; 23:15 UTC is
	// already 00:15 on 11 March there.
	addEmails(t, NewCounterRepo(pool), orgID, uuid.Nil, 10, utc("2026-03-10T22:30:00Z"), utc("2026-03-10T23:15:00Z"))

	utcSeries, err := repo.ActivitySeries(ctx, ActivityOrg, orgID, GranularityDay, utc("2026-03-10T00:00:00Z"), utc("2026-03-12T00:00:00Z"), "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if got := emailsOf(utcSeries); !equalInts(got, []int64{2, 0}) {
		t.Fatalf("UTC days = %v, want [2 0]", got)
	}

	berlin := mustLoc(t, "Europe/Berlin")
	from := time.Date(2026, 3, 10, 0, 0, 0, 0, berlin)
	to := time.Date(2026, 3, 12, 0, 0, 0, 0, berlin)
	s, err := repo.ActivitySeries(ctx, ActivityOrg, orgID, GranularityDay, from, to, "Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	if got := emailsOf(s); !equalInts(got, []int64{1, 1}) {
		t.Fatalf("Berlin days = %v, want [1 1]", got)
	}
	if !s[0].Start.Equal(from) || !s[1].Start.Equal(from.AddDate(0, 0, 1)) {
		t.Fatalf("bucket starts = %v, %v; want local midnights", s[0].Start, s[1].Start)
	}
}

func TestIntegration_ActivitySeriesHalfHourZone(t *testing.T) {
	pool := testPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	repo := NewAnalyticsRepo(pool)
	orgID := seedOrg(t, pool)
	// India is +05:30: 18:15 UTC is 23:45 on 1 June, 18:30 UTC is midnight.
	addEmails(t, NewCounterRepo(pool), orgID, uuid.Nil, 10, utc("2026-06-01T18:15:00Z"), utc("2026-06-01T18:30:00Z"))
	kolkata := mustLoc(t, "Asia/Kolkata")
	from := time.Date(2026, 6, 1, 0, 0, 0, 0, kolkata)
	s, err := repo.ActivitySeries(ctx, ActivityOrg, orgID, GranularityDay, from, from.AddDate(0, 0, 2), "Asia/Kolkata")
	if err != nil {
		t.Fatal(err)
	}
	if got := emailsOf(s); !equalInts(got, []int64{1, 1}) {
		t.Fatalf("Kolkata days = %v, want [1 1]", got)
	}
	// Hourly: the 23:00 local hour starts at 17:30 UTC.
	h, err := repo.ActivitySeries(ctx, ActivityOrg, orgID, GranularityHour, from.Add(22*time.Hour), from.Add(26*time.Hour), "Asia/Kolkata")
	if err != nil {
		t.Fatal(err)
	}
	if got := emailsOf(h); !equalInts(got, []int64{0, 1, 1, 0}) {
		t.Fatalf("Kolkata hours 22-01 = %v, want [0 1 1 0]", got)
	}
	if !h[1].Start.Equal(utc("2026-06-01T17:30:00Z")) {
		t.Fatalf("23:00 IST bucket starts at %v, want 17:30 UTC", h[1].Start)
	}
}

// Berlin springs forward on 29 March 2026: 02:00 CET becomes 03:00 CEST at
// 01:00 UTC, so that local day has 23 hours.
func TestIntegration_ActivitySeriesSpringForward(t *testing.T) {
	pool := testPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	repo := NewAnalyticsRepo(pool)
	orgID := seedOrg(t, pool)
	berlin := mustLoc(t, "Europe/Berlin")
	addEmails(t, NewCounterRepo(pool), orgID, uuid.Nil, 10,
		utc("2026-03-28T23:00:00Z"), // 00:00 CET on the 29th: first instant of the day
		utc("2026-03-29T00:45:00Z"), // 01:45 CET
		utc("2026-03-29T01:00:00Z"), // 03:00 CEST, right after the gap
		utc("2026-03-29T21:45:00Z"), // 23:45 CEST: last quarter of the 29th
		utc("2026-03-29T22:00:00Z"), // 00:00 CEST on the 30th
	)

	from := time.Date(2026, 3, 28, 0, 0, 0, 0, berlin)
	to := time.Date(2026, 3, 31, 0, 0, 0, 0, berlin)
	days, err := repo.ActivitySeries(ctx, ActivityOrg, orgID, GranularityDay, from, to, "Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	if got := emailsOf(days); !equalInts(got, []int64{0, 4, 1}) {
		t.Fatalf("days 28-30 = %v, want [0 4 1]", got)
	}
	if _, off := days[1].Start.In(berlin).Zone(); off != 3600 {
		t.Errorf("29 March starts at offset %d, want +01:00", off)
	}
	if _, off := days[2].Start.In(berlin).Zone(); off != 7200 {
		t.Errorf("30 March starts at offset %d, want +02:00", off)
	}
	if d := days[2].Start.Sub(days[1].Start); d != 23*time.Hour {
		t.Errorf("29 March lasts %v, want 23h", d)
	}

	// Hourly over the 29th: 23 buckets, local 02:00 never appears.
	day := time.Date(2026, 3, 29, 0, 0, 0, 0, berlin)
	hours, err := repo.ActivitySeries(ctx, ActivityOrg, orgID, GranularityHour, day, time.Date(2026, 3, 30, 0, 0, 0, 0, berlin), "Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	if len(hours) != 23 {
		t.Fatalf("hours on 29 March = %d, want 23", len(hours))
	}
	for i, h := range hours {
		if h.Start.In(berlin).Hour() == 2 {
			t.Fatalf("bucket %d is 02:00 local, which does not exist that day", i)
		}
	}
	if hours[0].EmailsReceived != 1 || hours[1].EmailsReceived != 1 || hours[2].EmailsReceived != 1 || hours[22].EmailsReceived != 1 {
		t.Fatalf("hourly = %v", emailsOf(hours))
	}
	if hours[2].Start.In(berlin).Hour() != 3 {
		t.Fatalf("third bucket is %v, want 03:00 CEST", hours[2].Start.In(berlin))
	}
}

// Berlin falls back on 25 October 2026: 03:00 CEST becomes 02:00 CET at
// 01:00 UTC, so 02:00-03:00 happens twice and the day has 25 hours.
func TestIntegration_ActivitySeriesFallBack(t *testing.T) {
	pool := testPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	repo := NewAnalyticsRepo(pool)
	orgID := seedOrg(t, pool)
	berlin := mustLoc(t, "Europe/Berlin")
	addEmails(t, NewCounterRepo(pool), orgID, uuid.Nil, 10,
		utc("2026-10-25T00:30:00Z"), // 02:30 CEST (first pass)
		utc("2026-10-25T01:30:00Z"), // 02:30 CET (second pass)
		utc("2026-10-25T01:45:00Z"), // 02:45 CET
		utc("2026-10-25T22:45:00Z"), // 23:45 CET, last quarter of the 25th
		utc("2026-10-25T23:00:00Z"), // 00:00 CET on the 26th
	)

	day := time.Date(2026, 10, 25, 0, 0, 0, 0, berlin)
	next := time.Date(2026, 10, 26, 0, 0, 0, 0, berlin)
	hours, err := repo.ActivitySeries(ctx, ActivityOrg, orgID, GranularityHour, day, next, "Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	if len(hours) != 25 {
		t.Fatalf("hours on 25 October = %d, want 25", len(hours))
	}
	// Buckets 2 and 3 are both 02:00 local, an hour apart, kept separate.
	if hours[2].Start.In(berlin).Hour() != 2 || hours[3].Start.In(berlin).Hour() != 2 {
		t.Fatalf("buckets 2,3 = %v, %v; want the two 02:00 hours", hours[2].Start.In(berlin), hours[3].Start.In(berlin))
	}
	if hours[2].EmailsReceived != 1 || hours[3].EmailsReceived != 2 {
		t.Fatalf("02:00 CEST/CET = %d/%d, want 1/2", hours[2].EmailsReceived, hours[3].EmailsReceived)
	}
	if hours[24].EmailsReceived != 1 {
		t.Fatalf("23:00 bucket = %d, want 1", hours[24].EmailsReceived)
	}

	days, err := repo.ActivitySeries(ctx, ActivityOrg, orgID, GranularityDay, day, next.AddDate(0, 0, 1), "Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	if got := emailsOf(days); !equalInts(got, []int64{4, 1}) {
		t.Fatalf("days 25-26 = %v, want [4 1]", got)
	}
	if d := days[1].Start.Sub(days[0].Start); d != 25*time.Hour {
		t.Errorf("25 October lasts %v, want 25h", d)
	}

	// Peak hours fold both 02:00 hours into local hour 2.
	peaks, err := repo.ActivityPeakHours(ctx, ActivityOrg, orgID, day, next, "Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	if len(peaks) != 24 || peaks[2].Count != 3 || peaks[23].Count != 1 {
		t.Fatalf("peak hours = %+v", peaks)
	}
}

func TestIntegration_ActivitySeriesWeekAndMonth(t *testing.T) {
	pool := testPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	repo := NewAnalyticsRepo(pool)
	orgID := seedOrg(t, pool)
	addEmails(t, NewCounterRepo(pool), orgID, uuid.Nil, 10,
		utc("2026-01-01T12:00:00Z"), utc("2026-01-07T23:45:00Z"), // week 1 (Jan 1-7)
		utc("2026-01-08T00:00:00Z"), // week 2
		utc("2026-02-01T00:00:00Z"), // February
	)
	weeks, err := repo.ActivitySeries(ctx, ActivityOrg, orgID, GranularityWeek, utc("2026-01-01T00:00:00Z"), utc("2026-01-20T00:00:00Z"), "UTC")
	if err != nil {
		t.Fatal(err)
	}
	// Weeks are counted from the range start: Jan 1-7, 8-14, 15-19 (cut).
	if got := emailsOf(weeks); !equalInts(got, []int64{2, 1, 0}) {
		t.Fatalf("weeks = %v, want [2 1 0]", got)
	}
	if !weeks[1].Start.Equal(utc("2026-01-08T00:00:00Z")) {
		t.Fatalf("week 2 starts %v", weeks[1].Start)
	}
	months, err := repo.ActivitySeries(ctx, ActivityOrg, orgID, GranularityMonth, utc("2025-12-01T00:00:00Z"), utc("2026-03-01T00:00:00Z"), "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if got := emailsOf(months); !equalInts(got, []int64{0, 3, 1}) {
		t.Fatalf("months = %v, want [0 3 1]", got)
	}
}

func TestIntegration_ActivityEmptyRangeAndScope(t *testing.T) {
	pool := testPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	repo := NewAnalyticsRepo(pool)
	counters := NewCounterRepo(pool)
	orgA := seedOrg(t, pool)
	orgB := seedOrg(t, pool)
	teamA1 := seedTeam(t, pool, orgA)
	teamA2 := seedTeam(t, pool, orgA)

	at := utc("2026-04-10T09:00:00Z")
	addEmails(t, counters, orgA, teamA1, 100, at, at)
	addEmails(t, counters, orgA, teamA2, 100, at)
	addEmails(t, counters, orgB, uuid.Nil, 100, at, at, at, at)

	from, to := utc("2026-04-10T00:00:00Z"), utc("2026-04-11T00:00:00Z")
	check := func(owner ActivityOwner, id uuid.UUID, want int64) {
		t.Helper()
		cur, _, err := repo.ActivityTotals(ctx, owner, id, from, to, from.AddDate(0, 0, -1), from)
		if err != nil {
			t.Fatal(err)
		}
		if cur.EmailsReceived != want || cur.StorageBytes != want*100 {
			t.Fatalf("totals = %+v, want %d emails", cur, want)
		}
	}
	check(ActivityOrg, orgA, 3)
	check(ActivityOrg, orgB, 4)
	check(ActivityTeam, teamA1, 2)
	check(ActivityTeam, teamA2, 1)

	// An org with no activity gets every bucket, all zero.
	empty := seedOrg(t, pool)
	s, err := repo.ActivitySeries(ctx, ActivityOrg, empty, GranularityDay, utc("2026-04-01T00:00:00Z"), utc("2026-04-08T00:00:00Z"), "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if got := emailsOf(s); !equalInts(got, []int64{0, 0, 0, 0, 0, 0, 0}) {
		t.Fatalf("empty series = %v", got)
	}
	// An empty span returns no buckets rather than an error.
	if s, err := repo.ActivitySeries(ctx, ActivityOrg, empty, GranularityDay, from, from, "UTC"); err != nil || len(s) != 0 {
		t.Fatalf("zero-length span = %v, %v", s, err)
	}
	cur, prev, err := repo.ActivityTotals(ctx, ActivityOrg, empty, from, to, from.AddDate(0, 0, -1), from)
	if err != nil || cur != (ActivityTotals{}) || prev != (ActivityTotals{}) {
		t.Fatalf("empty totals = %+v %+v %v", cur, prev, err)
	}
}

func TestIntegration_ActivityTotalsPreviousWindow(t *testing.T) {
	pool := testPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	repo := NewAnalyticsRepo(pool)
	orgID := seedOrg(t, pool)
	addEmails(t, NewCounterRepo(pool), orgID, uuid.Nil, 50,
		utc("2026-02-21T23:45:00Z"), // before the previous window
		utc("2026-02-22T00:00:00Z"), // first quarter of the previous window
		utc("2026-02-28T23:45:00Z"), // last quarter of the previous window
		utc("2026-03-01T00:00:00Z"), // first quarter of the current window
		utc("2026-03-07T23:45:00Z"), // last quarter of the current window
		utc("2026-03-08T00:00:00Z"), // after it
	)
	cur, prev, err := repo.ActivityTotals(ctx, ActivityOrg, orgID,
		utc("2026-03-01T00:00:00Z"), utc("2026-03-08T00:00:00Z"),
		utc("2026-02-22T00:00:00Z"), utc("2026-03-01T00:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	if cur.EmailsReceived != 2 || prev.EmailsReceived != 2 || cur.StorageBytes != 100 {
		t.Fatalf("current %+v previous %+v, want 2 emails each", cur, prev)
	}
}

func TestIntegration_ActivitySeriesUnknownZone(t *testing.T) {
	pool := testPool(t)
	sweeplock.Shared(t, pool)
	repo := NewAnalyticsRepo(pool)
	orgID := seedOrg(t, pool)
	_, err := repo.ActivitySeries(context.Background(), ActivityOrg, orgID, GranularityDay,
		utc("2026-03-01T00:00:00Z"), utc("2026-03-02T00:00:00Z"), "Mars/Olympus_Mons")
	if !errors.Is(err, ErrUnknownTimeZone) {
		t.Fatalf("err = %v, want ErrUnknownTimeZone", err)
	}
}

// The migration's backfill keeps emails in their hour and puts the rest of
// a UTC day at noon. It ran on an empty database here, so the same SQL is
// replayed for a seeded org.
func TestIntegration_ActivityBackfillFromDailyStats(t *testing.T) {
	pool := testPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	orgID := seedOrg(t, pool)
	day := utc("2025-11-03T00:00:00Z")
	if _, err := pool.Exec(ctx, `INSERT INTO daily_email_stats (org_id, date, emails_received, inboxes_created, storage_bytes) VALUES ($1, $2, 5, 2, 900)`, orgID, day); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO hourly_email_stats (org_id, date, hour, emails_received) VALUES ($1, $2, 7, 3)`, orgID, day); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO org_activity_buckets (org_id, bucket_start, emails_received)
SELECT org_id, (date + make_interval(hours => hour)) AT TIME ZONE 'UTC', emails_received
FROM hourly_email_stats WHERE emails_received > 0 AND org_id = $1`, orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO org_activity_buckets (org_id, bucket_start, emails_received, inboxes_created, storage_bytes)
SELECT d.org_id, (d.date + INTERVAL '12 hours') AT TIME ZONE 'UTC',
       GREATEST(d.emails_received - COALESCE(h.emails, 0), 0), d.inboxes_created, d.storage_bytes
FROM daily_email_stats d
LEFT JOIN (SELECT org_id, date, SUM(emails_received) AS emails FROM hourly_email_stats GROUP BY org_id, date) h
  ON h.org_id = d.org_id AND h.date = d.date
WHERE d.org_id = $1 AND (d.emails_received > COALESCE(h.emails, 0) OR d.inboxes_created > 0 OR d.storage_bytes > 0)
ON CONFLICT (org_id, bucket_start) DO UPDATE SET
    emails_received = org_activity_buckets.emails_received + EXCLUDED.emails_received,
    inboxes_created = org_activity_buckets.inboxes_created + EXCLUDED.inboxes_created,
    storage_bytes   = org_activity_buckets.storage_bytes + EXCLUDED.storage_bytes`, orgID); err != nil {
		t.Fatal(err)
	}
	repo := NewAnalyticsRepo(pool)
	hours, err := repo.ActivitySeries(ctx, ActivityOrg, orgID, GranularityHour, day, day.Add(24*time.Hour), "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if hours[7].EmailsReceived != 3 || hours[12].EmailsReceived != 2 || hours[12].InboxesCreated != 2 || hours[12].StorageBytes != 900 {
		t.Fatalf("backfilled hours 7/12 = %+v / %+v", hours[7], hours[12])
	}
	// Noon UTC keeps the day intact in a zone eleven hours away.
	days, err := repo.ActivitySeries(ctx, ActivityOrg, orgID, GranularityDay,
		time.Date(2025, 11, 3, 0, 0, 0, 0, mustLoc(t, "Pacific/Pago_Pago")),
		time.Date(2025, 11, 4, 0, 0, 0, 0, mustLoc(t, "Pacific/Pago_Pago")), "Pacific/Pago_Pago")
	if err != nil {
		t.Fatal(err)
	}
	if len(days) != 1 || days[0].InboxesCreated != 2 {
		t.Fatalf("Pago Pago day = %+v", days)
	}
}
