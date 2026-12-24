package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/database"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// The counter statements, shared by the methods below and by
// QueueEmailReceived.
const (
	counterIncrementEmailSQL = `INSERT INTO org_analytics_counters (org_id, total_emails_received, total_storage_bytes, updated_at)
		 VALUES ($1, 1, $2, NOW())
		 ON CONFLICT (org_id) DO UPDATE SET
		   total_emails_received = org_analytics_counters.total_emails_received + 1,
		   total_storage_bytes = org_analytics_counters.total_storage_bytes + $2,
		   updated_at = NOW()`
	counterDailyStatSQL = `INSERT INTO daily_email_stats (org_id, date, emails_received, inboxes_created, storage_bytes)
		 VALUES ($1, NOW()::date, $2, $3, $4)
		 ON CONFLICT (org_id, date) DO UPDATE SET
		   emails_received = daily_email_stats.emails_received + $2,
		   inboxes_created = daily_email_stats.inboxes_created + $3,
		   storage_bytes = daily_email_stats.storage_bytes + $4`
	counterHourlyStatSQL = `INSERT INTO hourly_email_stats (org_id, date, hour, emails_received)
		 VALUES ($1, NOW()::date, $2, 1)
		 ON CONFLICT (org_id, date, hour) DO UPDATE SET
		   emails_received = hourly_email_stats.emails_received + 1`
	counterDomainStatSQL = `INSERT INTO daily_domain_email_stats (org_id, date, domain_name, emails_received)
		 VALUES ($1, NOW()::date, $2, 1)
		 ON CONFLICT (org_id, date, domain_name) DO UPDATE SET
		   emails_received = daily_domain_email_stats.emails_received + 1`
	counterSenderDomainStatSQL = `INSERT INTO daily_sender_domain_stats (org_id, date, sender_domain, emails_received)
		 VALUES ($1, NOW()::date, $2, 1)
		 ON CONFLICT (org_id, date, sender_domain) DO UPDATE SET
		   emails_received = daily_sender_domain_stats.emails_received + 1`
	counterDailyTeamStatSQL = `INSERT INTO daily_team_email_stats (team_id, date, emails_received, inboxes_created, storage_bytes)
		 VALUES ($1, NOW()::date, $2, $3, $4)
		 ON CONFLICT (team_id, date) DO UPDATE SET
		   emails_received = daily_team_email_stats.emails_received + $2,
		   inboxes_created = daily_team_email_stats.inboxes_created + $3,
		   storage_bytes = daily_team_email_stats.storage_bytes + $4`
	counterIncrementTeamEmailSQL = `INSERT INTO team_analytics_counters (team_id, total_emails_received, total_storage_bytes, updated_at)
		 VALUES ($1, 1, $2, NOW())
		 ON CONFLICT (team_id) DO UPDATE SET
		   total_emails_received = team_analytics_counters.total_emails_received + 1,
		   total_storage_bytes = team_analytics_counters.total_storage_bytes + $2,
		   updated_at = NOW()`
	counterOrgActivitySQL = `INSERT INTO org_activity_buckets (org_id, bucket_start, emails_received, inboxes_created, storage_bytes)
		 VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (org_id, bucket_start) DO UPDATE SET
		   emails_received = org_activity_buckets.emails_received + EXCLUDED.emails_received,
		   inboxes_created = org_activity_buckets.inboxes_created + EXCLUDED.inboxes_created,
		   storage_bytes = org_activity_buckets.storage_bytes + EXCLUDED.storage_bytes`
	counterTeamActivitySQL = `INSERT INTO team_activity_buckets (team_id, bucket_start, emails_received, inboxes_created, storage_bytes)
		 VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (team_id, bucket_start) DO UPDATE SET
		   emails_received = team_activity_buckets.emails_received + EXCLUDED.emails_received,
		   inboxes_created = team_activity_buckets.inboxes_created + EXCLUDED.inboxes_created,
		   storage_bytes = team_activity_buckets.storage_bytes + EXCLUDED.storage_bytes`
)

type CounterRepo struct {
	db database.DBTX
}

func NewCounterRepo(db database.DBTX) *CounterRepo {
	return &CounterRepo{db: db}
}

func (r *CounterRepo) IncrementEmail(ctx context.Context, orgID uuid.UUID, sizeBytes int64) error {
	_, err := r.db.Exec(ctx, counterIncrementEmailSQL, orgID, sizeBytes)
	return err
}

func (r *CounterRepo) IncrementInbox(ctx context.Context, orgID uuid.UUID) error {
	_, err := r.db.Exec(ctx,
		`INSERT INTO org_analytics_counters (org_id, total_inboxes_created, updated_at)
		 VALUES ($1, 1, NOW())
		 ON CONFLICT (org_id) DO UPDATE SET
		   total_inboxes_created = org_analytics_counters.total_inboxes_created + 1,
		   updated_at = NOW()`, orgID)
	return err
}

func (r *CounterRepo) GetCounters(ctx context.Context, orgID uuid.UUID) (*domain.OrgCounters, error) {
	c := &domain.OrgCounters{}
	err := r.db.QueryRow(ctx,
		`SELECT total_emails_received, total_inboxes_created, total_storage_bytes
		 FROM org_analytics_counters WHERE org_id = $1`, orgID).
		Scan(&c.TotalEmailsReceived, &c.TotalInboxesCreated, &c.TotalStorageBytes)
	if err != nil {
		return c, nil // return zeroes if no row
	}
	return c, nil
}

func (r *CounterRepo) UpsertDailyStat(ctx context.Context, orgID uuid.UUID, emailsReceived, inboxesCreated int, storageBytes int64) error {
	_, err := r.db.Exec(ctx, counterDailyStatSQL, orgID, emailsReceived, inboxesCreated, storageBytes)
	return err
}

func (r *CounterRepo) GetDailyStats(ctx context.Context, orgID uuid.UUID, days int) ([]domain.DailyStat, error) {
	rows, err := r.db.Query(ctx,
		`SELECT date, emails_received, inboxes_created, storage_bytes
		 FROM daily_email_stats
		 WHERE org_id = $1 AND date >= NOW()::date - make_interval(days => $2)
		 ORDER BY date`, orgID, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var stats []domain.DailyStat
	for rows.Next() {
		var s domain.DailyStat
		var d time.Time
		if err := rows.Scan(&d, &s.EmailsReceived, &s.InboxesCreated, &s.StorageBytes); err != nil {
			return nil, err
		}
		s.Date = d.Format("2006-01-02")
		stats = append(stats, s)
	}
	return stats, rows.Err()
}

func (r *CounterRepo) UpsertHourlyStat(ctx context.Context, orgID uuid.UUID, hour int) error {
	_, err := r.db.Exec(ctx, counterHourlyStatSQL, orgID, hour)
	return err
}

func (r *CounterRepo) UpsertDomainStat(ctx context.Context, orgID uuid.UUID, domainName string) error {
	_, err := r.db.Exec(ctx, counterDomainStatSQL, orgID, domainName)
	return err
}

func (r *CounterRepo) UpsertSenderDomainStat(ctx context.Context, orgID uuid.UUID, senderDomain string) error {
	_, err := r.db.Exec(ctx, counterSenderDomainStatSQL, orgID, senderDomain)
	return err
}

func (r *CounterRepo) UpsertDailyTeamStat(ctx context.Context, teamID uuid.UUID, emailsReceived, inboxesCreated int, storageBytes int64) error {
	_, err := r.db.Exec(ctx, counterDailyTeamStatSQL, teamID, emailsReceived, inboxesCreated, storageBytes)
	return err
}

func (r *CounterRepo) IncrementTeamEmail(ctx context.Context, teamID uuid.UUID, sizeBytes int64) error {
	_, err := r.db.Exec(ctx, counterIncrementTeamEmailSQL, teamID, sizeBytes)
	return err
}

func (r *CounterRepo) IncrementTeamInbox(ctx context.Context, teamID uuid.UUID) error {
	_, err := r.db.Exec(ctx,
		`INSERT INTO team_analytics_counters (team_id, total_inboxes_created, updated_at)
		 VALUES ($1, 1, NOW())
		 ON CONFLICT (team_id) DO UPDATE SET
		   total_inboxes_created = team_analytics_counters.total_inboxes_created + 1,
		   updated_at = NOW()`, teamID)
	return err
}

func (r *CounterRepo) GetTeamCounters(ctx context.Context, teamID uuid.UUID) (int64, error) {
	var totalEmails int64
	err := r.db.QueryRow(ctx,
		`SELECT COALESCE(total_emails_received, 0) FROM team_analytics_counters WHERE team_id = $1`, teamID).
		Scan(&totalEmails)
	if err != nil {
		return 0, nil // return zero if no row
	}
	return totalEmails, nil
}

// ActivityBucket is the 15-minute bucket of org_activity_buckets and
// team_activity_buckets that holds the instant t.
func ActivityBucket(t time.Time) time.Time {
	return t.UTC().Truncate(15 * time.Minute)
}

// AddActivity adds to the org's 15-minute activity bucket that holds at and,
// when teamID is set, to the team's. These rollups back the analytics range
// view, which re-buckets them in the viewer's time zone.
func (r *CounterRepo) AddActivity(ctx context.Context, at time.Time, orgID, teamID uuid.UUID, emailsReceived, inboxesCreated int, storageBytes int64) error {
	bucket := ActivityBucket(at)
	if _, err := r.db.Exec(ctx, counterOrgActivitySQL,
		orgID, bucket, emailsReceived, inboxesCreated, storageBytes); err != nil {
		return err
	}
	if teamID == uuid.Nil {
		return nil
	}
	_, err := r.db.Exec(ctx, counterTeamActivitySQL,
		teamID, bucket, emailsReceived, inboxesCreated, storageBytes)
	return err
}

// PurgeActivityOlderThan deletes org and team activity buckets that start
// before cutoff and returns how many rows went.
func (r *CounterRepo) PurgeActivityOlderThan(ctx context.Context, cutoff time.Time) (int64, error) {
	var total int64
	for _, q := range []string{
		`DELETE FROM org_activity_buckets WHERE bucket_start < $1`,
		`DELETE FROM team_activity_buckets WHERE bucket_start < $1`,
	} {
		tag, err := r.db.Exec(ctx, q, cutoff)
		if err != nil {
			return total, err
		}
		total += tag.RowsAffected()
	}
	return total, nil
}

// EmailReceivedCounts is what one stored email adds to the analytics
// counters and rollups.
type EmailReceivedCounts struct {
	OrgID        uuid.UUID
	TeamID       uuid.UUID // uuid.Nil for an inbox outside any team
	SizeBytes    int64
	Hour         int    // hour of day for hourly_email_stats; < 0 skips it
	DomainName   string // receiving domain; empty skips the domain stat
	SenderDomain string // sender's domain; empty skips the sender stat
}

// EmailReceivedWithEmail is the record of one received email's counts
// (email_count_deltas) as a side write of the email (see
// EmailRepo.CreateWithAttachmentsAnd): it commits with the email, so every
// stored email is counted exactly once. FoldEmailCounts applies the records
// to the counters and rollups.
func (r *CounterRepo) EmailReceivedWithEmail(c EmailReceivedCounts) EmailSideWrite {
	var team *uuid.UUID
	if c.TeamID != uuid.Nil {
		team = &c.TeamID
	}
	return EmailSideWrite{
		Query: `INSERT INTO email_count_deltas (org_id, team_id, size_bytes, hour, domain_name, sender_domain)
			SELECT $1::uuid, $2::uuid, $3::bigint, $4::int, $5::text, $6::text FROM stored`,
		Args: []any{c.OrgID, team, c.SizeBytes, c.Hour, c.DomainName, c.SenderDomain},
	}
}

// foldEmailCountsSQL takes up to $1 count records (skipping those another
// fold holds) and adds them to every counter and rollup in one statement,
// so a record is applied exactly once: it is deleted by the statement that
// applies it. Each upsert groups by its key, in key order, so one statement
// touches each row once and concurrent folds lock rows in the same order.
// The day and hour columns follow the old per-email updates: the day is the
// database's current date when the email was stored, the hour the one the
// email arrived in.
//
// It commits without waiting for its WAL flush (synchronous_commit off for
// its transaction): a fold lost in a crash loses the deletion of its records
// with it, so they are folded again, and the mail path's commits do not
// queue behind its flush.
const foldEmailCountsSQL = `
WITH async AS (SELECT set_config('synchronous_commit', 'off', true) AS v),
taken AS (
  SELECT id FROM email_count_deltas
   WHERE (SELECT v FROM async) IS NOT NULL
   ORDER BY id LIMIT $1 FOR UPDATE SKIP LOCKED
),
d AS (
  DELETE FROM email_count_deltas x USING taken WHERE x.id = taken.id
  RETURNING x.org_id, x.team_id, x.counted_at, x.size_bytes, x.hour, x.domain_name, x.sender_domain
),
org_total AS (
  INSERT INTO org_analytics_counters (org_id, total_emails_received, total_storage_bytes, updated_at)
  SELECT org_id, COUNT(*), SUM(size_bytes)::bigint, NOW() FROM d GROUP BY org_id ORDER BY org_id
  ON CONFLICT (org_id) DO UPDATE SET
    total_emails_received = org_analytics_counters.total_emails_received + EXCLUDED.total_emails_received,
    total_storage_bytes = org_analytics_counters.total_storage_bytes + EXCLUDED.total_storage_bytes,
    updated_at = NOW()
),
org_daily AS (
  INSERT INTO daily_email_stats (org_id, date, emails_received, inboxes_created, storage_bytes)
  SELECT org_id, counted_at::date, COUNT(*)::int, 0, SUM(size_bytes)::bigint FROM d GROUP BY 1, 2 ORDER BY 1, 2
  ON CONFLICT (org_id, date) DO UPDATE SET
    emails_received = daily_email_stats.emails_received + EXCLUDED.emails_received,
    storage_bytes = daily_email_stats.storage_bytes + EXCLUDED.storage_bytes
),
org_activity AS (
  INSERT INTO org_activity_buckets (org_id, bucket_start, emails_received, inboxes_created, storage_bytes)
  SELECT org_id, to_timestamp(floor(extract(epoch FROM counted_at) / 900) * 900), COUNT(*)::int, 0, SUM(size_bytes)::bigint
    FROM d GROUP BY 1, 2 ORDER BY 1, 2
  ON CONFLICT (org_id, bucket_start) DO UPDATE SET
    emails_received = org_activity_buckets.emails_received + EXCLUDED.emails_received,
    storage_bytes = org_activity_buckets.storage_bytes + EXCLUDED.storage_bytes
),
org_hourly AS (
  INSERT INTO hourly_email_stats (org_id, date, hour, emails_received)
  SELECT org_id, counted_at::date, hour, COUNT(*)::int FROM d WHERE hour >= 0 GROUP BY 1, 2, 3 ORDER BY 1, 2, 3
  ON CONFLICT (org_id, date, hour) DO UPDATE SET
    emails_received = hourly_email_stats.emails_received + EXCLUDED.emails_received
),
org_domain AS (
  INSERT INTO daily_domain_email_stats (org_id, date, domain_name, emails_received)
  SELECT org_id, counted_at::date, domain_name, COUNT(*)::int FROM d WHERE domain_name <> '' GROUP BY 1, 2, 3 ORDER BY 1, 2, 3
  ON CONFLICT (org_id, date, domain_name) DO UPDATE SET
    emails_received = daily_domain_email_stats.emails_received + EXCLUDED.emails_received
),
org_sender AS (
  INSERT INTO daily_sender_domain_stats (org_id, date, sender_domain, emails_received)
  SELECT org_id, counted_at::date, sender_domain, COUNT(*)::int FROM d WHERE sender_domain <> '' GROUP BY 1, 2, 3 ORDER BY 1, 2, 3
  ON CONFLICT (org_id, date, sender_domain) DO UPDATE SET
    emails_received = daily_sender_domain_stats.emails_received + EXCLUDED.emails_received
),
team_total AS (
  INSERT INTO team_analytics_counters (team_id, total_emails_received, total_storage_bytes, updated_at)
  SELECT team_id, COUNT(*), SUM(size_bytes)::bigint, NOW() FROM d WHERE team_id IS NOT NULL GROUP BY team_id ORDER BY team_id
  ON CONFLICT (team_id) DO UPDATE SET
    total_emails_received = team_analytics_counters.total_emails_received + EXCLUDED.total_emails_received,
    total_storage_bytes = team_analytics_counters.total_storage_bytes + EXCLUDED.total_storage_bytes,
    updated_at = NOW()
),
team_daily AS (
  INSERT INTO daily_team_email_stats (team_id, date, emails_received, inboxes_created, storage_bytes)
  SELECT team_id, counted_at::date, COUNT(*)::int, 0, SUM(size_bytes)::bigint FROM d WHERE team_id IS NOT NULL GROUP BY 1, 2 ORDER BY 1, 2
  ON CONFLICT (team_id, date) DO UPDATE SET
    emails_received = daily_team_email_stats.emails_received + EXCLUDED.emails_received,
    storage_bytes = daily_team_email_stats.storage_bytes + EXCLUDED.storage_bytes
),
team_activity AS (
  INSERT INTO team_activity_buckets (team_id, bucket_start, emails_received, inboxes_created, storage_bytes)
  SELECT team_id, to_timestamp(floor(extract(epoch FROM counted_at) / 900) * 900), COUNT(*)::int, 0, SUM(size_bytes)::bigint
    FROM d WHERE team_id IS NOT NULL GROUP BY 1, 2 ORDER BY 1, 2
  ON CONFLICT (team_id, bucket_start) DO UPDATE SET
    emails_received = team_activity_buckets.emails_received + EXCLUDED.emails_received,
    storage_bytes = team_activity_buckets.storage_bytes + EXCLUDED.storage_bytes
)
SELECT COUNT(*) FROM d`

// FoldEmailCounts applies up to limit recorded email counts (see
// QueueEmailReceived) to the counters and rollups and returns how many it
// applied. Folds may run concurrently (several smtpd replicas): each takes
// records the others do not hold.
func (r *CounterRepo) FoldEmailCounts(ctx context.Context, limit int) (int, error) {
	var n int
	err := RetryConflicts(ctx, func(ctx context.Context) error {
		return r.db.QueryRow(ctx, foldEmailCountsSQL, limit).Scan(&n)
	})
	if err != nil {
		return 0, fmt.Errorf("fold email counts: %w", err)
	}
	return n, nil
}
