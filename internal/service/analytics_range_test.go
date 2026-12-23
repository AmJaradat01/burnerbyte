package service

import (
	"strings"
	"testing"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

func mustLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestResolveRangePresets(t *testing.T) {
	berlin := mustLocation(t, "Europe/Berlin")
	// 14:20 CEST on Wednesday 15 July 2026.
	now := time.Date(2026, 7, 15, 14, 20, 30, 0, berlin)

	cases := []struct {
		preset             string
		from, to, prevFrom time.Time
		gran               string
		days               int
	}{
		{"24h", time.Date(2026, 7, 14, 15, 0, 0, 0, berlin), time.Date(2026, 7, 15, 15, 0, 0, 0, berlin), time.Date(2026, 7, 13, 15, 0, 0, 0, berlin), postgres.GranularityHour, 1},
		{"7d", time.Date(2026, 7, 9, 0, 0, 0, 0, berlin), time.Date(2026, 7, 16, 0, 0, 0, 0, berlin), time.Date(2026, 7, 2, 0, 0, 0, 0, berlin), postgres.GranularityDay, 7},
		{"30d", time.Date(2026, 6, 16, 0, 0, 0, 0, berlin), time.Date(2026, 7, 16, 0, 0, 0, 0, berlin), time.Date(2026, 5, 17, 0, 0, 0, 0, berlin), postgres.GranularityDay, 30},
		{"90d", time.Date(2026, 4, 17, 0, 0, 0, 0, berlin), time.Date(2026, 7, 16, 0, 0, 0, 0, berlin), time.Date(2026, 1, 17, 0, 0, 0, 0, berlin), postgres.GranularityDay, 90},
		{"12m", time.Date(2025, 8, 1, 0, 0, 0, 0, berlin), time.Date(2026, 8, 1, 0, 0, 0, 0, berlin), time.Date(2024, 8, 1, 0, 0, 0, 0, berlin), postgres.GranularityMonth, 365},
	}
	for _, c := range cases {
		t.Run(c.preset, func(t *testing.T) {
			r, err := ResolveRange(RangeQuery{Preset: c.preset, TZ: "Europe/Berlin"}, now, 0)
			if err != nil {
				t.Fatal(err)
			}
			if !r.From.Equal(c.from) || !r.To.Equal(c.to) || !r.PrevFrom.Equal(c.prevFrom) || !r.PrevTo.Equal(c.from) {
				t.Fatalf("got [%v, %v) prev from %v; want [%v, %v) prev from %v", r.From, r.To, r.PrevFrom, c.from, c.to, c.prevFrom)
			}
			if r.Granularity != c.gran || r.Days != c.days {
				t.Fatalf("granularity %s days %d, want %s %d", r.Granularity, r.Days, c.gran, c.days)
			}
			if !r.CurrentUntil().Equal(now) {
				t.Fatalf("current until %v, want now", r.CurrentUntil())
			}
		})
	}
}

func TestResolveRangeDefaultsToThirtyDaysUTC(t *testing.T) {
	now := time.Date(2026, 7, 15, 23, 30, 0, 0, time.UTC)
	r, err := ResolveRange(RangeQuery{}, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	if r.Preset != RangePreset30d || r.TZ != "UTC" || !r.From.Equal(time.Date(2026, 6, 16, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("default = %+v", r)
	}
	// Bare from/to imply a custom range.
	r, err = ResolveRange(RangeQuery{From: "2026-07-01", To: "2026-07-03"}, now, 0)
	if err != nil || r.Preset != RangePresetCustom {
		t.Fatalf("implicit custom = %+v, %v", r, err)
	}
}

func TestResolveRangeAcrossDST(t *testing.T) {
	berlin := mustLocation(t, "Europe/Berlin")
	// 7 days ending on the spring-forward day: the window is 7 calendar days
	// but 167 hours, and the previous window 168.
	now := time.Date(2026, 3, 29, 12, 0, 0, 0, berlin)
	r, err := ResolveRange(RangeQuery{Preset: "7d", TZ: "Europe/Berlin"}, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.To.Sub(r.From); got != 167*time.Hour {
		t.Fatalf("7d across spring forward = %v, want 167h", got)
	}
	if got := r.PrevTo.Sub(r.PrevFrom); got != 168*time.Hour {
		t.Fatalf("previous 7d = %v, want 168h", got)
	}
	if r.From.In(berlin).Hour() != 0 || r.PrevFrom.In(berlin).Hour() != 0 {
		t.Fatal("day ranges must start at local midnight")
	}

	// The 24h preset is 24 absolute hours even on a 25-hour day.
	now = time.Date(2026, 10, 25, 12, 10, 0, 0, berlin)
	r, err = ResolveRange(RangeQuery{Preset: "24h", TZ: "Europe/Berlin"}, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	if r.To.Sub(r.From) != 24*time.Hour || r.From.In(berlin).Minute() != 0 {
		t.Fatalf("24h = [%v, %v)", r.From, r.To)
	}
}

func TestResolveRangeHalfHourZoneHourStart(t *testing.T) {
	kolkata := mustLocation(t, "Asia/Kolkata")
	now := time.Date(2026, 7, 15, 9, 40, 0, 0, kolkata)
	r, err := ResolveRange(RangeQuery{Preset: "24h", TZ: "Asia/Kolkata"}, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !r.To.Equal(time.Date(2026, 7, 15, 10, 0, 0, 0, kolkata)) {
		t.Fatalf("24h ends %v, want 10:00 IST", r.To.In(kolkata))
	}
}

func TestResolveRangeCustom(t *testing.T) {
	berlin := mustLocation(t, "Europe/Berlin")
	now := time.Date(2026, 7, 15, 10, 0, 0, 0, berlin)

	cases := []struct {
		from, to string
		gran     string
		days     int
	}{
		{"2026-07-15", "2026-07-15", postgres.GranularityHour, 1},
		{"2026-07-14", "2026-07-15", postgres.GranularityHour, 2},
		{"2026-07-13", "2026-07-15", postgres.GranularityDay, 3},
		{"2026-04-15", "2026-07-15", postgres.GranularityDay, 92},
		{"2026-04-14", "2026-07-15", postgres.GranularityWeek, 93},
		{"2026-01-07", "2026-07-15", postgres.GranularityWeek, 190},
		{"2026-01-06", "2026-07-15", postgres.GranularityMonth, 191},
		{"2025-07-15", "2026-07-15", postgres.GranularityMonth, 366},
	}
	for _, c := range cases {
		r, err := ResolveRange(RangeQuery{Preset: "custom", From: c.from, To: c.to, TZ: "Europe/Berlin"}, now, 0)
		if err != nil {
			t.Fatalf("%s..%s: %v", c.from, c.to, err)
		}
		if r.Granularity != c.gran || r.Days != c.days {
			t.Errorf("%s..%s: %s/%d, want %s/%d", c.from, c.to, r.Granularity, r.Days, c.gran, c.days)
		}
	}

	// March 2026 in Berlin: 31 days, one of them 23 hours long; the previous
	// period is the 31 days before.
	r, err := ResolveRange(RangeQuery{Preset: "custom", From: "2026-03-01", To: "2026-03-31", TZ: "Europe/Berlin"}, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !r.From.Equal(time.Date(2026, 3, 1, 0, 0, 0, 0, berlin)) || !r.To.Equal(time.Date(2026, 4, 1, 0, 0, 0, 0, berlin)) {
		t.Fatalf("March = [%v, %v)", r.From, r.To)
	}
	if !r.PrevFrom.Equal(time.Date(2026, 1, 29, 0, 0, 0, 0, berlin)) {
		t.Fatalf("previous starts %v, want 29 January", r.PrevFrom)
	}
	// A finished range compares whole periods.
	if !r.CurrentUntil().Equal(r.To) || !r.ComparedUntil().Equal(r.PrevTo) {
		t.Fatalf("until %v compared %v", r.CurrentUntil(), r.ComparedUntil())
	}
}

func TestResolveRangeComparedUntil(t *testing.T) {
	now := time.Date(2026, 7, 15, 10, 5, 0, 0, time.UTC)
	r, err := ResolveRange(RangeQuery{Preset: "7d"}, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	// 6 days 10:05 into the range; the previous period is cut at the same
	// point, rounded up to the next quarter hour.
	want := time.Date(2026, 7, 8, 10, 15, 0, 0, time.UTC)
	if !r.ComparedUntil().Equal(want) {
		t.Fatalf("compared until %v, want %v", r.ComparedUntil(), want)
	}
}

func TestResolveRangeValidation(t *testing.T) {
	now := time.Date(2026, 7, 15, 10, 0, 0, 0, time.UTC)
	retention := 731 * 24 * time.Hour
	cases := []struct {
		name string
		q    RangeQuery
		want string
	}{
		{"unknown preset", RangeQuery{Preset: "14d"}, "range must be one of"},
		{"from with preset", RangeQuery{Preset: "7d", From: "2026-07-01"}, "only used with range=custom"},
		{"custom without to", RangeQuery{Preset: "custom", From: "2026-07-01"}, "needs both from and to"},
		{"bad date", RangeQuery{Preset: "custom", From: "2026-7-1", To: "2026-07-02"}, "from must be a date"},
		{"impossible date", RangeQuery{Preset: "custom", From: "2026-02-30", To: "2026-03-02"}, "from must be a date"},
		{"inverted", RangeQuery{Preset: "custom", From: "2026-07-10", To: "2026-07-01"}, "on or before to"},
		{"future", RangeQuery{Preset: "custom", From: "2026-07-10", To: "2026-07-16"}, "later than today"},
		{"too long", RangeQuery{Preset: "custom", From: "2025-07-13", To: "2026-07-14"}, "at most 366 days"},
		{"before retention", RangeQuery{Preset: "custom", From: "2024-07-01", To: "2024-07-31"}, "retention window"},
		{"tz injection", RangeQuery{TZ: "UTC'; DROP TABLE x;--"}, "IANA time zone"},
		{"tz unknown", RangeQuery{TZ: "Mars/Olympus_Mons"}, "unknown time zone"},
		{"tz local", RangeQuery{TZ: "Local"}, "IANA time zone"},
		{"tz path", RangeQuery{TZ: "../../etc/passwd"}, "IANA time zone"},
		{"tz too long", RangeQuery{TZ: "Europe/" + strings.Repeat("a", 64)}, "IANA time zone"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ResolveRange(c.q, now, retention)
			re, ok := IsRangeError(err)
			if !ok {
				t.Fatalf("err = %v, want a RangeError", err)
			}
			if !strings.Contains(re.Msg, c.want) {
				t.Fatalf("message %q does not mention %q", re.Msg, c.want)
			}
		})
	}

	// The first whole day inside the window is accepted.
	earliest := now.Add(-retention)
	first := time.Date(earliest.Year(), earliest.Month(), earliest.Day()+1, 0, 0, 0, 0, time.UTC)
	if _, err := ResolveRange(RangeQuery{Preset: "custom", From: first.Format("2006-01-02"), To: first.AddDate(0, 0, 3).Format("2006-01-02")}, now, retention); err != nil {
		t.Fatalf("first day in window: %v", err)
	}
	// Valid zones with three parts and signs.
	for _, tz := range []string{"America/Argentina/Buenos_Aires", "Etc/GMT+5", "UTC", "Asia/Kathmandu"} {
		if _, err := ResolveRange(RangeQuery{TZ: tz}, now, retention); err != nil {
			t.Errorf("%s: %v", tz, err)
		}
	}
}

func TestEffectiveActivityRetention(t *testing.T) {
	if EffectiveActivityRetention(0) != 0 {
		t.Fatal("0 must keep data forever")
	}
	if EffectiveActivityRetention(30*24*time.Hour) != MinActivityRetention {
		t.Fatal("a short window must be raised to the minimum")
	}
	if EffectiveActivityRetention(800*24*time.Hour) != 800*24*time.Hour {
		t.Fatal("a long window must be kept")
	}
}

func TestRangeMetrics(t *testing.T) {
	m := RangeMetrics(
		postgres.ActivityTotals{EmailsReceived: 150, InboxesCreated: 4, StorageBytes: 3000},
		postgres.ActivityTotals{EmailsReceived: 100, InboxesCreated: 0, StorageBytes: 3000},
	)
	byKey := map[string]int{}
	for i, x := range m {
		byKey[x.Key] = i
	}
	emails := m[byKey["emails_received"]]
	if emails.Change != "up" || emails.Delta != 50 || emails.DeltaPct == nil || *emails.DeltaPct != 50 || emails.HigherIsBetter == nil || !*emails.HigherIsBetter {
		t.Fatalf("emails = %+v", emails)
	}
	inboxes := m[byKey["inboxes_created"]]
	if inboxes.Change != "new" || inboxes.DeltaPct != nil || inboxes.Delta != 4 {
		t.Fatalf("inboxes from zero = %+v (want new, no percentage)", inboxes)
	}
	storage := m[byKey["storage_bytes"]]
	if storage.Change != "flat" || *storage.DeltaPct != 0 || storage.HigherIsBetter == nil || *storage.HigherIsBetter {
		t.Fatalf("storage = %+v", storage)
	}
	avg := m[byKey["avg_email_bytes"]]
	if avg.Current != 20 || avg.Previous != 30 || avg.Change != "down" || avg.HigherIsBetter != nil {
		t.Fatalf("avg size = %+v", avg)
	}
	if *avg.DeltaPct > -33.3 || *avg.DeltaPct < -33.4 {
		t.Fatalf("avg size pct = %v", *avg.DeltaPct)
	}

	zero := RangeMetrics(postgres.ActivityTotals{}, postgres.ActivityTotals{})
	for _, x := range zero {
		if x.Change != "flat" || x.DeltaPct == nil || *x.DeltaPct != 0 {
			t.Fatalf("zero/zero %s = %+v", x.Key, x)
		}
	}
}

func TestResolveRangeComparedUntilAcrossDST(t *testing.T) {
	berlin := mustLocation(t, "Europe/Berlin")
	// 7d on 2 April: the current window holds the 23-hour 29 March, the
	// previous one does not. 10:00 local maps to 10:00 local a week earlier.
	now := time.Date(2026, 4, 2, 10, 0, 0, 0, berlin)
	r, err := ResolveRange(RangeQuery{Preset: "7d", TZ: "Europe/Berlin"}, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 3, 26, 10, 0, 0, 0, berlin); !r.ComparedUntil().Equal(want) {
		t.Fatalf("compared until %v, want %v", r.ComparedUntil().In(berlin), want)
	}
}
