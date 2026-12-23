package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// ActivityOwner selects the rollup a range query reads: an org's or a team's
// 15-minute activity buckets.
type ActivityOwner int

const (
	ActivityOrg ActivityOwner = iota
	ActivityTeam
)

func (o ActivityOwner) table() (table, idColumn string) {
	if o == ActivityTeam {
		return "team_activity_buckets", "team_id"
	}
	return "org_activity_buckets", "org_id"
}

// Granularities of an activity series.
const (
	GranularityHour  = "hour"
	GranularityDay   = "day"
	GranularityWeek  = "week"
	GranularityMonth = "month"
)

// ErrUnknownTimeZone is returned when PostgreSQL does not know the time zone
// a range query was given.
var ErrUnknownTimeZone = errors.New("unknown time zone")

// ActivityTotals are the summed metrics of a span of activity buckets.
type ActivityTotals struct {
	EmailsReceived int64
	InboxesCreated int64
	StorageBytes   int64
}

// ActivityPoint is one bucket of an activity series. Start is the instant the
// bucket begins in the requested zone (local midnight for a day, and so on).
type ActivityPoint struct {
	Start time.Time
	ActivityTotals
}

// seriesKey is, per granularity, the expression that maps a row's
// bucket_start to the key of the series bucket it belongs to, and the
// generate_series call that lists every key of [$2, $3) so empty buckets
// still appear. $4 is the IANA zone.
//
//   - hour: keys are instants. A local hour begins when the local minute is
//     0, so subtracting the local minute from a quarter-hour bucket gives the
//     instant its local hour began. Both hours of a DST fall-back stay apart
//     and the skipped spring-forward hour never appears, because the keys are
//     absolute instants an hour apart.
//   - day, month: keys are local wall-clock timestamps from date_trunc on
//     bucket_start AT TIME ZONE $4, listed on the local calendar (a DST day is
//     still one bucket of 23 or 25 hours), and turned back into instants with
//     AT TIME ZONE on output.
//   - week: seven local days counted from the start of the range, so a range
//     and its previous period are cut into the same number of weeks.
var seriesKey = map[string]struct{ key, keys, out string }{
	GranularityHour: {
		key:  `bucket_start - make_interval(mins => EXTRACT(MINUTE FROM bucket_start AT TIME ZONE $4::text)::int)`,
		keys: `generate_series($2::timestamptz, $3::timestamptz - INTERVAL '1 microsecond', INTERVAL '1 hour')`,
		out:  `g.k`,
	},
	GranularityDay: {
		key:  `date_trunc('day', bucket_start AT TIME ZONE $4::text)`,
		keys: `generate_series(date_trunc('day', $2::timestamptz AT TIME ZONE $4::text), ($3::timestamptz AT TIME ZONE $4::text) - INTERVAL '1 microsecond', INTERVAL '1 day')`,
		out:  `g.k AT TIME ZONE $4::text`,
	},
	GranularityWeek: {
		key:  `($2::timestamptz AT TIME ZONE $4::text) + floor(EXTRACT(EPOCH FROM (bucket_start AT TIME ZONE $4::text) - ($2::timestamptz AT TIME ZONE $4::text)) / 604800)::int * INTERVAL '7 days'`,
		keys: `generate_series($2::timestamptz AT TIME ZONE $4::text, ($3::timestamptz AT TIME ZONE $4::text) - INTERVAL '1 microsecond', INTERVAL '7 days')`,
		out:  `g.k AT TIME ZONE $4::text`,
	},
	GranularityMonth: {
		key:  `date_trunc('month', bucket_start AT TIME ZONE $4::text)`,
		keys: `generate_series(date_trunc('month', $2::timestamptz AT TIME ZONE $4::text), ($3::timestamptz AT TIME ZONE $4::text) - INTERVAL '1 microsecond', INTERVAL '1 month')`,
		out:  `g.k AT TIME ZONE $4::text`,
	},
}

func activitySeriesSQL(owner ActivityOwner, granularity string) (string, error) {
	k, ok := seriesKey[granularity]
	if !ok {
		return "", fmt.Errorf("unknown granularity %q", granularity)
	}
	table, idCol := owner.table()
	return fmt.Sprintf(`WITH agg AS (
  SELECT %[3]s AS k,
         SUM(emails_received)::bigint AS emails,
         SUM(inboxes_created)::bigint AS inboxes,
         SUM(storage_bytes)::bigint AS storage
  FROM %[1]s
  WHERE %[2]s = $1 AND bucket_start >= $2 AND bucket_start < $3
  GROUP BY 1
)
SELECT %[5]s, COALESCE(a.emails, 0), COALESCE(a.inboxes, 0), COALESCE(a.storage, 0)
FROM %[4]s AS g(k)
LEFT JOIN agg a ON a.k = g.k
ORDER BY g.k`, table, idCol, k.key, k.keys, k.out), nil
}

// ActivitySeries returns the owner's activity in [from, to) bucketed by
// granularity in the IANA zone tz, one point per bucket including empty
// ones. from must begin a bucket in tz (a local hour for "hour", local
// midnight otherwise); a bucket cut short by to holds only what is before to.
func (r *AnalyticsRepo) ActivitySeries(ctx context.Context, owner ActivityOwner, id uuid.UUID, granularity string, from, to time.Time, tz string) ([]ActivityPoint, error) {
	q, err := activitySeriesSQL(owner, granularity)
	if err != nil {
		return nil, err
	}
	points := []ActivityPoint{}
	if !from.Before(to) {
		return points, nil
	}
	rows, err := r.db.Query(ctx, q, id, from, to, tz)
	if err != nil {
		return nil, mapTimeZoneError(err)
	}
	defer rows.Close()
	for rows.Next() {
		var p ActivityPoint
		if err := rows.Scan(&p.Start, &p.EmailsReceived, &p.InboxesCreated, &p.StorageBytes); err != nil {
			return nil, err
		}
		points = append(points, p)
	}
	if err := rows.Err(); err != nil {
		return nil, mapTimeZoneError(err)
	}
	return points, nil
}

// ActivityTotals sums the owner's activity in two windows, [curFrom, curTo)
// and [prevFrom, prevTo), in one scan of the span they cover.
func (r *AnalyticsRepo) ActivityTotals(ctx context.Context, owner ActivityOwner, id uuid.UUID, curFrom, curTo, prevFrom, prevTo time.Time) (current, previous ActivityTotals, err error) {
	table, idCol := owner.table()
	lo, hi := curFrom, curTo
	if prevFrom.Before(lo) {
		lo = prevFrom
	}
	if prevTo.After(hi) {
		hi = prevTo
	}
	q := fmt.Sprintf(`SELECT
  COALESCE(SUM(emails_received) FILTER (WHERE bucket_start >= $2 AND bucket_start < $3), 0)::bigint,
  COALESCE(SUM(inboxes_created) FILTER (WHERE bucket_start >= $2 AND bucket_start < $3), 0)::bigint,
  COALESCE(SUM(storage_bytes)   FILTER (WHERE bucket_start >= $2 AND bucket_start < $3), 0)::bigint,
  COALESCE(SUM(emails_received) FILTER (WHERE bucket_start >= $4 AND bucket_start < $5), 0)::bigint,
  COALESCE(SUM(inboxes_created) FILTER (WHERE bucket_start >= $4 AND bucket_start < $5), 0)::bigint,
  COALESCE(SUM(storage_bytes)   FILTER (WHERE bucket_start >= $4 AND bucket_start < $5), 0)::bigint
FROM %s
WHERE %s = $1 AND bucket_start >= $6 AND bucket_start < $7`, table, idCol)
	err = r.db.QueryRow(ctx, q, id, curFrom, curTo, prevFrom, prevTo, lo, hi).Scan(
		&current.EmailsReceived, &current.InboxesCreated, &current.StorageBytes,
		&previous.EmailsReceived, &previous.InboxesCreated, &previous.StorageBytes)
	return current, previous, err
}

// ActivityPeakHours returns the emails received in [from, to) per local hour
// of the day (0-23) in tz, all 24 hours present.
func (r *AnalyticsRepo) ActivityPeakHours(ctx context.Context, owner ActivityOwner, id uuid.UUID, from, to time.Time, tz string) ([]domain.HourlyPoint, error) {
	table, idCol := owner.table()
	q := fmt.Sprintf(`SELECT EXTRACT(HOUR FROM bucket_start AT TIME ZONE $4::text)::int, SUM(emails_received)::bigint
FROM %s
WHERE %s = $1 AND bucket_start >= $2 AND bucket_start < $3
GROUP BY 1`, table, idCol)
	rows, err := r.db.Query(ctx, q, id, from, to, tz)
	if err != nil {
		return nil, mapTimeZoneError(err)
	}
	defer rows.Close()
	points := make([]domain.HourlyPoint, 24)
	for i := range points {
		points[i].Hour = i
	}
	for rows.Next() {
		var h int
		var c int64
		if err := rows.Scan(&h, &c); err != nil {
			return nil, err
		}
		if h >= 0 && h < 24 {
			points[h].Count = c
		}
	}
	if err := rows.Err(); err != nil {
		return nil, mapTimeZoneError(err)
	}
	return points, nil
}

// mapTimeZoneError turns PostgreSQL's "time zone not recognized" (22023,
// invalid_parameter_value) into ErrUnknownTimeZone. The handler validates the
// zone against Go's database first; this covers a zone the two disagree on.
func mapTimeZoneError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "22023" {
		return fmt.Errorf("%w: %s", ErrUnknownTimeZone, pgErr.Message)
	}
	return err
}
