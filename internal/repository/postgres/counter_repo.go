package postgres

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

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
	At           time.Time // when it arrived: its activity bucket
	Hour         int       // hour of day for hourly_email_stats; < 0 skips it
	DomainName   string    // receiving domain; empty skips the domain stat
	SenderDomain string    // sender's domain; empty skips the sender stat
}

// QueueEmailReceived adds to b every counter update for one received email:
// the org's (and team's) totals, daily, hourly, receiving and sending domain
// stats and activity buckets. Run in the email's own transaction, the
// counts are exactly once per stored email. They were updated by the api's
// realtime subscriber, once per api replica and not at all when the event
// was lost.
func (r *CounterRepo) QueueEmailReceived(b *pgx.Batch, c EmailReceivedCounts) {
	b.Queue(counterIncrementEmailSQL, c.OrgID, c.SizeBytes)
	b.Queue(counterDailyStatSQL, c.OrgID, 1, 0, c.SizeBytes)
	b.Queue(counterOrgActivitySQL, c.OrgID, ActivityBucket(c.At), 1, 0, c.SizeBytes)
	if c.Hour >= 0 {
		b.Queue(counterHourlyStatSQL, c.OrgID, c.Hour)
	}
	if c.DomainName != "" {
		b.Queue(counterDomainStatSQL, c.OrgID, c.DomainName)
	}
	if c.SenderDomain != "" {
		b.Queue(counterSenderDomainStatSQL, c.OrgID, c.SenderDomain)
	}
	if c.TeamID != uuid.Nil {
		b.Queue(counterTeamActivitySQL, c.TeamID, ActivityBucket(c.At), 1, 0, c.SizeBytes)
		b.Queue(counterIncrementTeamEmailSQL, c.TeamID, c.SizeBytes)
		b.Queue(counterDailyTeamStatSQL, c.TeamID, 1, 0, c.SizeBytes)
	}
}
