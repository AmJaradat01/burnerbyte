package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// Range presets of the analytics range view.
const (
	RangePreset24h    = "24h"
	RangePreset7d     = "7d"
	RangePreset30d    = "30d"
	RangePreset90d    = "90d"
	RangePreset12m    = "12m"
	RangePresetCustom = "custom"
)

// DefaultRangePreset is used when a request names no range.
const DefaultRangePreset = RangePreset30d

// rollupGrain is the bucket size of org_activity_buckets/team_activity_buckets.
const rollupGrain = 15 * time.Minute

// RangeQuery is an analytics range request as the client sends it. From and
// To are local calendar dates (YYYY-MM-DD, both included) and only apply to
// the custom preset; TZ is an IANA zone name.
type RangeQuery struct {
	Preset string
	From   string
	To     string
	TZ     string
}

// RangeError is a request the range view cannot serve; its message is safe
// to return to the client.
type RangeError struct{ Msg string }

func (e *RangeError) Error() string { return e.Msg }

func rangeErr(format string, args ...any) error {
	return &RangeError{Msg: fmt.Sprintf(format, args...)}
}

// ResolvedRange is a RangeQuery turned into instants. The current period is
// [From, To) and the previous one [PrevFrom, PrevTo), with PrevTo == From.
type ResolvedRange struct {
	Preset      string
	TZ          string
	Location    *time.Location
	From        time.Time
	To          time.Time
	PrevFrom    time.Time
	PrevTo      time.Time
	Granularity string
	Days        int
	Now         time.Time
	// Earliest is the start of the retention window (zero when data is kept
	// forever).
	Earliest time.Time

	// The step from a current instant to the matching previous one: a
	// calendar step in Location (years, months, days) or, for 24h, a fixed
	// duration.
	shiftYears, shiftMonths, shiftDays int
	shiftDuration                      time.Duration
}

// toPrevious maps an instant of the current period to the same point of the
// previous one: the same local wall-clock time a calendar period earlier,
// so DST days in either period do not move it.
func (r ResolvedRange) toPrevious(t time.Time) time.Time {
	if r.shiftDuration != 0 {
		return t.Add(-r.shiftDuration)
	}
	return t.In(r.Location).AddDate(-r.shiftYears, -r.shiftMonths, -r.shiftDays)
}

// CurrentUntil is where the current period's data ends: now, or To when the
// range is over.
func (r ResolvedRange) CurrentUntil() time.Time {
	if r.Now.Before(r.To) {
		return r.Now
	}
	return r.To
}

// ComparedUntil is how far into the previous period its totals run: as far
// as the current period has run (the whole period once the range is over),
// rounded up to the rollup's 15-minute grain (the current period's last
// bucket is counted while it fills), and never past PrevTo.
func (r ResolvedRange) ComparedUntil() time.Time {
	until := r.CurrentUntil()
	if !until.Before(r.To) {
		return r.PrevTo
	}
	end := r.toPrevious(until)
	if t := end.Truncate(rollupGrain); t.Before(end) {
		end = t.Add(rollupGrain)
	}
	if end.After(r.PrevTo) {
		return r.PrevTo
	}
	return end
}

// tzName accepts IANA names such as "UTC", "Europe/Berlin",
// "America/Argentina/Buenos_Aires" or "Etc/GMT+5".
var tzName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+){0,2}$`)

// LoadRangeLocation validates an IANA time zone name; an empty name is UTC.
func LoadRangeLocation(name string) (*time.Location, string, error) {
	if name == "" {
		return time.UTC, "UTC", nil
	}
	if len(name) > 64 || !tzName.MatchString(name) || name == "Local" {
		return nil, "", rangeErr("tz must be an IANA time zone name such as Europe/Berlin")
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, "", rangeErr("unknown time zone %q", name)
	}
	return loc, name, nil
}

func parseRangeDate(field, v string, loc *time.Location) (time.Time, error) {
	d, err := time.ParseInLocation("2006-01-02", v, loc)
	if err != nil {
		return time.Time{}, rangeErr("%s must be a date in the form YYYY-MM-DD", field)
	}
	return d, nil
}

// midnight is local midnight of the calendar day y-m-d in loc; time.Date
// normalises out-of-range days and months, so day arithmetic follows the
// calendar across DST changes.
func midnight(y int, m time.Month, d int, loc *time.Location) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

// customGranularity picks the bucket size for a custom range of n calendar
// days: hourly up to two days, daily up to about three months, weekly up to
// about six months, then monthly.
func customGranularity(days int) string {
	switch {
	case days <= 2:
		return postgres.GranularityHour
	case days <= 92:
		return postgres.GranularityDay
	case days <= 190:
		return postgres.GranularityWeek
	default:
		return postgres.GranularityMonth
	}
}

// ResolveRange validates q and turns it into instants in q's zone at now.
// retention is the effective retention window (0 = unlimited); a custom
// range must lie inside it and end no later than today.
func ResolveRange(q RangeQuery, now time.Time, retention time.Duration) (ResolvedRange, error) {
	loc, tz, err := LoadRangeLocation(q.TZ)
	if err != nil {
		return ResolvedRange{}, err
	}
	preset := q.Preset
	if preset == "" {
		preset = DefaultRangePreset
		if q.From != "" || q.To != "" {
			preset = RangePresetCustom
		}
	}
	if preset != RangePresetCustom && (q.From != "" || q.To != "") {
		return ResolvedRange{}, rangeErr("from and to are only used with range=custom")
	}

	r := ResolvedRange{Preset: preset, TZ: tz, Location: loc, Now: now}
	if retention > 0 {
		r.Earliest = now.Add(-retention)
	}
	local := now.In(loc)
	y, m, d := local.Date()

	switch preset {
	case RangePreset24h:
		hourStart := now.Add(-(time.Duration(local.Minute())*time.Minute +
			time.Duration(local.Second())*time.Second + time.Duration(local.Nanosecond())))
		r.To = hourStart.Add(time.Hour)
		r.From = r.To.Add(-24 * time.Hour)
		r.PrevFrom = r.From.Add(-24 * time.Hour)
		r.shiftDuration = 24 * time.Hour
		r.Granularity = postgres.GranularityHour
		r.Days = 1
	case RangePreset7d, RangePreset30d, RangePreset90d:
		n := map[string]int{RangePreset7d: 7, RangePreset30d: 30, RangePreset90d: 90}[preset]
		r.To = midnight(y, m, d+1, loc)
		r.From = midnight(y, m, d+1-n, loc)
		r.PrevFrom = midnight(y, m, d+1-2*n, loc)
		r.shiftDays = n
		r.Granularity = postgres.GranularityDay
		r.Days = n
	case RangePreset12m:
		r.To = midnight(y, m+1, 1, loc)
		r.From = midnight(y, m-11, 1, loc)
		r.PrevFrom = midnight(y, m-23, 1, loc)
		r.shiftYears = 1
		r.Granularity = postgres.GranularityMonth
		r.Days = int(math.Round(r.To.Sub(r.From).Hours() / 24))
	case RangePresetCustom:
		if q.From == "" || q.To == "" {
			return ResolvedRange{}, rangeErr("range=custom needs both from and to")
		}
		from, err := parseRangeDate("from", q.From, loc)
		if err != nil {
			return ResolvedRange{}, err
		}
		to, err := parseRangeDate("to", q.To, loc)
		if err != nil {
			return ResolvedRange{}, err
		}
		if to.Before(from) {
			return ResolvedRange{}, rangeErr("from must be on or before to")
		}
		today := midnight(y, m, d, loc)
		if to.After(today) {
			return ResolvedRange{}, rangeErr("to cannot be later than today (%s)", today.Format("2006-01-02"))
		}
		fy, fm, fd := from.Date()
		ty, tm, td := to.Date()
		// Calendar days between the two dates, both included. Counting on
		// UTC dates keeps a 23- or 25-hour DST day a single day.
		days := int(time.Date(ty, tm, td, 0, 0, 0, 0, time.UTC).Sub(time.Date(fy, fm, fd, 0, 0, 0, 0, time.UTC)).Hours()/24) + 1
		if days > MaxRangeDays {
			return ResolvedRange{}, rangeErr("a range can span at most %d days", MaxRangeDays)
		}
		r.From = midnight(fy, fm, fd, loc)
		r.To = midnight(ty, tm, td+1, loc)
		r.PrevFrom = midnight(fy, fm, fd-days, loc)
		r.shiftDays = days
		r.Granularity = customGranularity(days)
		r.Days = days
		if !r.Earliest.IsZero() {
			ey, em, ed := r.Earliest.In(loc).Date()
			// The first whole local day inside the window.
			first := midnight(ey, em, ed, loc)
			if first.Before(r.Earliest) {
				first = midnight(ey, em, ed+1, loc)
			}
			if r.From.Before(first) {
				return ResolvedRange{}, rangeErr("from cannot be earlier than %s, the start of the analytics retention window", first.Format("2006-01-02"))
			}
		}
	default:
		return ResolvedRange{}, rangeErr("range must be one of 24h, 7d, 30d, 90d, 12m or custom")
	}
	r.PrevTo = r.From
	return r, nil
}

// higher-is-better flags of the range metrics.
var (
	betterUp   = func() *bool { b := true; return &b }()
	betterDown = func() *bool { b := false; return &b }()
)

// compareMetric builds a KPI from its current and previous values.
func compareMetric(key string, current, previous int64, higherIsBetter *bool) domain.ActivityMetric {
	m := domain.ActivityMetric{Key: key, Current: current, Previous: previous, Delta: current - previous, HigherIsBetter: higherIsBetter}
	switch {
	case previous == 0 && current == 0:
		zero := 0.0
		m.DeltaPct = &zero
		m.Change = "flat"
	case previous == 0:
		// No base to compare against: a percentage would be infinite.
		m.Change = "new"
	default:
		pct := float64(current-previous) / float64(previous) * 100
		m.DeltaPct = &pct
		switch {
		case current > previous:
			m.Change = "up"
		case current < previous:
			m.Change = "down"
		default:
			m.Change = "flat"
		}
	}
	return m
}

func avgSize(t postgres.ActivityTotals) int64 {
	if t.EmailsReceived == 0 {
		return 0
	}
	return int64(math.Round(float64(t.StorageBytes) / float64(t.EmailsReceived)))
}

// RangeMetrics are the KPIs of the range view, in display order.
func RangeMetrics(cur, prev postgres.ActivityTotals) []domain.ActivityMetric {
	return []domain.ActivityMetric{
		compareMetric("emails_received", cur.EmailsReceived, prev.EmailsReceived, betterUp),
		compareMetric("inboxes_created", cur.InboxesCreated, prev.InboxesCreated, betterUp),
		// Storage is what the retained mail costs: growth is the worse way.
		compareMetric("storage_bytes", cur.StorageBytes, prev.StorageBytes, betterDown),
		// The average message size says nothing good or bad by itself.
		compareMetric("avg_email_bytes", avgSize(cur), avgSize(prev), nil),
	}
}

func seriesItems(points []postgres.ActivityPoint, loc *time.Location) []domain.ActivitySeriesItem {
	out := make([]domain.ActivitySeriesItem, len(points))
	for i, p := range points {
		out[i] = domain.ActivitySeriesItem{
			Start:          p.Start.In(loc),
			EmailsReceived: p.EmailsReceived,
			InboxesCreated: p.InboxesCreated,
			StorageBytes:   p.StorageBytes,
		}
	}
	return out
}

// ErrUnknownTimeZone is returned by ActivityRange when the database does not
// know the requested zone.
var ErrUnknownTimeZone = postgres.ErrUnknownTimeZone

// ActivityRange assembles the range view of an org (owner ActivityOrg) or a
// team (ActivityTeam): the series of r bucketed in r's zone, the previous
// period's series, both periods' totals with their deltas, and the emails
// per local hour of the day.
func (s *AnalyticsService) ActivityRange(ctx context.Context, owner postgres.ActivityOwner, id uuid.UUID, r ResolvedRange) (*domain.ActivityRange, error) {
	until := r.CurrentUntil()
	compared := r.ComparedUntil()

	cur, err := s.repo.ActivitySeries(ctx, owner, id, r.Granularity, r.From, until, r.TZ)
	if err != nil {
		return nil, err
	}
	prev, err := s.repo.ActivitySeries(ctx, owner, id, r.Granularity, r.PrevFrom, r.PrevTo, r.TZ)
	if err != nil {
		return nil, err
	}
	curTot, prevTot, err := s.repo.ActivityTotals(ctx, owner, id, r.From, until, r.PrevFrom, compared)
	if err != nil {
		return nil, err
	}
	peaks, err := s.repo.ActivityPeakHours(ctx, owner, id, r.From, until, r.TZ)
	if err != nil {
		return nil, err
	}

	scope := "org"
	if owner == postgres.ActivityTeam {
		scope = "team"
	}
	out := &domain.ActivityRange{
		Scope: scope,
		Range: domain.ActivityWindow{
			Preset:       r.Preset,
			From:         r.From.In(r.Location),
			To:           r.To.In(r.Location),
			CurrentUntil: until.In(r.Location),
			Timezone:     r.TZ,
			Granularity:  r.Granularity,
			Days:         r.Days,
		},
		Previous: domain.ActivityComparison{
			From:          r.PrevFrom.In(r.Location),
			To:            r.PrevTo.In(r.Location),
			ComparedUntil: compared.In(r.Location),
			Partial:       !r.Earliest.IsZero() && r.PrevFrom.Before(r.Earliest),
		},
		Limits:         domain.ActivityRangeLimits{MaxDays: MaxRangeDays},
		Metrics:        RangeMetrics(curTot, prevTot),
		Series:         seriesItems(cur, r.Location),
		PreviousSeries: seriesItems(prev, r.Location),
		PeakHours:      peaks,
	}
	if !r.Earliest.IsZero() {
		e := r.Earliest.In(r.Location)
		out.Limits.Earliest = &e
	}
	return out, nil
}

// IsRangeError reports whether err is a client error of the range view.
func IsRangeError(err error) (*RangeError, bool) {
	var re *RangeError
	if errors.As(err, &re) {
		return re, true
	}
	return nil, false
}
