package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/database"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

type AnalyticsRepo struct {
	db database.DBTX
}

func NewAnalyticsRepo(db database.DBTX) *AnalyticsRepo {
	return &AnalyticsRepo{db: db}
}

func (r *AnalyticsRepo) GetOrgStats(ctx context.Context, orgID uuid.UUID) (*domain.OrgStats, error) {
	stats := &domain.OrgStats{}

	// Persistent counters (survive email deletion)
	_ = r.db.QueryRow(ctx,
		`SELECT COALESCE(total_emails_received, 0), COALESCE(total_inboxes_created, 0), COALESCE(total_storage_bytes, 0)
		 FROM org_analytics_counters WHERE org_id = $1`, orgID).
		Scan(&stats.TotalEmailsReceived, &stats.TotalInboxesCreated, &stats.TotalStorageBytes)

	// Use persistent counters for TotalEmails and StorageUsedBytes
	stats.TotalEmails = stats.TotalEmailsReceived
	stats.StorageUsedBytes = stats.TotalStorageBytes

	// Live entity counts (these reflect current state, not historical)
	if err := r.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM inboxes i JOIN domain_assignments da ON i.domain_assignment_id = da.id
		 JOIN domains d ON da.domain_id = d.id WHERE d.org_id = $1 AND i.is_active = TRUE`, orgID).Scan(&stats.ActiveInboxes); err != nil {
		return nil, err
	}

	if err := r.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM inboxes i JOIN domain_assignments da ON i.domain_assignment_id = da.id
		 JOIN domains d ON da.domain_id = d.id WHERE d.org_id = $1`, orgID).Scan(&stats.TotalInboxes); err != nil {
		return nil, err
	}

	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM domains WHERE org_id = $1`, orgID).Scan(&stats.TotalDomains); err != nil {
		return nil, err
	}
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM teams WHERE org_id = $1`, orgID).Scan(&stats.TotalTeams); err != nil {
		return nil, err
	}
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM org_memberships WHERE org_id = $1`, orgID).Scan(&stats.TotalMembers); err != nil {
		return nil, err
	}

	// Top sender domains from persistent table (survives email deletion)
	rows, err := r.db.Query(ctx,
		`SELECT sender_domain, SUM(emails_received) AS cnt
		 FROM daily_sender_domain_stats
		 WHERE org_id = $1
		 GROUP BY sender_domain ORDER BY cnt DESC LIMIT 5`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var sd domain.SenderDomain
		if err := rows.Scan(&sd.Domain, &sd.Count); err != nil {
			return nil, err
		}
		stats.TopSenderDomains = append(stats.TopSenderDomains, sd)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return stats, nil
}

func (r *AnalyticsRepo) GetTeamStats(ctx context.Context, teamID uuid.UUID) (*domain.TeamStats, error) {
	stats := &domain.TeamStats{}

	// Use persistent counter for TotalEmails (survives email deletion)
	_ = r.db.QueryRow(ctx,
		`SELECT COALESCE(total_emails_received, 0)
		 FROM team_analytics_counters WHERE team_id = $1`, teamID).
		Scan(&stats.TotalEmails)

	// Live entity counts
	if err := r.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM inboxes i JOIN domain_assignments da ON i.domain_assignment_id = da.id
		 WHERE da.team_id = $1 AND i.is_active = TRUE`, teamID).Scan(&stats.ActiveInboxes); err != nil {
		return nil, err
	}

	if err := r.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM inboxes i JOIN domain_assignments da ON i.domain_assignment_id = da.id
		 WHERE da.team_id = $1`, teamID).Scan(&stats.TotalInboxes); err != nil {
		return nil, err
	}

	if err := r.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM team_memberships WHERE team_id = $1`, teamID).Scan(&stats.TotalMembers); err != nil {
		return nil, err
	}

	return stats, nil
}

// systemStatsSQL reads every system-wide count in one statement (one round
// trip and one snapshot, so the numbers agree with each other). Emails and
// storage are the cumulative counters, which survive the emails table being
// cleaned up as inboxes expire; inboxes created is the same per-org counter
// the org dashboard reads, summed. The filtered counts are answered by
// partial indexes: active inboxes by idx_inboxes_expires (is_active), live
// sessions by idx_sessions_expires (NOT revoked); API keys are a small table
// read in full.
const systemStatsSQL = `SELECT
	(SELECT COUNT(*) FROM users),
	(SELECT COUNT(*) FROM teams),
	(SELECT COUNT(*) FROM domains),
	c.emails,
	(SELECT COUNT(*) FROM inboxes),
	(SELECT COUNT(*) FROM inboxes WHERE is_active = TRUE AND expires_at > NOW()),
	(SELECT COUNT(*) FROM sessions WHERE revoked = FALSE AND expires_at > NOW()),
	c.inboxes_created,
	c.storage,
	(SELECT COUNT(*) FROM webhooks),
	(SELECT COUNT(*) FROM api_keys WHERE expires_at IS NULL OR expires_at > NOW())
  FROM (SELECT COALESCE(SUM(total_emails_received), 0) AS emails,
               COALESCE(SUM(total_inboxes_created), 0) AS inboxes_created,
               COALESCE(SUM(total_storage_bytes), 0) AS storage
          FROM org_analytics_counters) c`

// GetSystemStats returns the platform-wide counts of the admin dashboard.
func (r *AnalyticsRepo) GetSystemStats(ctx context.Context) (*domain.SystemStats, error) {
	stats := &domain.SystemStats{}
	err := r.db.QueryRow(ctx, systemStatsSQL).Scan(
		&stats.TotalUsers, &stats.TotalTeams, &stats.TotalDomains, &stats.TotalEmails,
		&stats.TotalInboxes, &stats.ActiveInboxes, &stats.TotalSessions, &stats.TotalInboxesCreated,
		&stats.StorageUsedBytes, &stats.TotalWebhooks, &stats.TotalAPIKeys)
	if err != nil {
		return nil, fmt.Errorf("system stats: %w", err)
	}
	return stats, nil
}

// GetOrgEmailsPerDay reads from persistent daily_email_stats (survives email deletion).
func (r *AnalyticsRepo) GetOrgEmailsPerDay(ctx context.Context, orgID uuid.UUID, days ...int) ([]domain.TimeSeriesPoint, error) {
	d := 30
	if len(days) > 0 && days[0] > 0 {
		d = days[0]
	}
	rows, err := r.db.Query(ctx,
		`SELECT d::date, COALESCE(sub.emails_received, 0) FROM generate_series(
		  (NOW() - make_interval(days => $2))::date, NOW()::date, '1 day'::interval
		) d LEFT JOIN (
		  SELECT date, emails_received FROM daily_email_stats
		  WHERE org_id = $1 AND date >= (NOW() - make_interval(days => $2))::date
		) sub ON d::date = sub.date ORDER BY d`, orgID, d)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var points []domain.TimeSeriesPoint
	for rows.Next() {
		var p domain.TimeSeriesPoint
		var date time.Time
		if err := rows.Scan(&date, &p.Count); err != nil {
			return nil, err
		}
		p.Date = date.Format("2006-01-02")
		points = append(points, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return points, nil
}

// GetOrgInboxesPerDay reads from persistent daily_email_stats (survives inbox deletion).
func (r *AnalyticsRepo) GetOrgInboxesPerDay(ctx context.Context, orgID uuid.UUID, days ...int) ([]domain.TimeSeriesPoint, error) {
	d := 30
	if len(days) > 0 && days[0] > 0 {
		d = days[0]
	}
	rows, err := r.db.Query(ctx,
		`SELECT d::date, COALESCE(sub.inboxes_created, 0) FROM generate_series(
		  (NOW() - make_interval(days => $2))::date, NOW()::date, '1 day'::interval
		) d LEFT JOIN (
		  SELECT date, inboxes_created FROM daily_email_stats
		  WHERE org_id = $1 AND date >= (NOW() - make_interval(days => $2))::date
		) sub ON d::date = sub.date ORDER BY d`, orgID, d)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var points []domain.TimeSeriesPoint
	for rows.Next() {
		var p domain.TimeSeriesPoint
		var date time.Time
		if err := rows.Scan(&date, &p.Count); err != nil {
			return nil, err
		}
		p.Date = date.Format("2006-01-02")
		points = append(points, p)
	}
	return points, rows.Err()
}

// GetOrgPeakHours reads from persistent hourly_email_stats (survives email deletion).
func (r *AnalyticsRepo) GetOrgPeakHours(ctx context.Context, orgID uuid.UUID, days ...int) ([]domain.HourlyPoint, error) {
	d := 30
	if len(days) > 0 && days[0] > 0 {
		d = days[0]
	}
	rows, err := r.db.Query(ctx,
		`SELECT hour, SUM(emails_received) AS cnt
		 FROM hourly_email_stats
		 WHERE org_id = $1 AND date >= (NOW() - make_interval(days => $2))::date
		 GROUP BY hour ORDER BY hour`, orgID, d)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hourMap := make(map[int]int64)
	for rows.Next() {
		var h int
		var c int64
		if err := rows.Scan(&h, &c); err != nil {
			return nil, err
		}
		hourMap[h] = c
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	points := make([]domain.HourlyPoint, 24)
	for i := 0; i < 24; i++ {
		points[i] = domain.HourlyPoint{Hour: i, Count: hourMap[i]}
	}
	return points, nil
}

// GetOrgDomainBreakdown reads from persistent daily_domain_email_stats (survives email deletion).
func (r *AnalyticsRepo) GetOrgDomainBreakdown(ctx context.Context, orgID uuid.UUID) ([]domain.DomainBreakdown, error) {
	rows, err := r.db.Query(ctx,
		`SELECT domain_name, SUM(emails_received) AS cnt
		 FROM daily_domain_email_stats
		 WHERE org_id = $1
		 GROUP BY domain_name ORDER BY cnt DESC`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var results []domain.DomainBreakdown
	for rows.Next() {
		var db domain.DomainBreakdown
		if err := rows.Scan(&db.Domain, &db.Count); err != nil {
			return nil, err
		}
		results = append(results, db)
	}
	return results, rows.Err()
}

// GetOrgStoragePerDay reads from persistent daily_email_stats.storage_bytes (survives email deletion).
func (r *AnalyticsRepo) GetOrgStoragePerDay(ctx context.Context, orgID uuid.UUID, days ...int) ([]domain.StoragePoint, error) {
	d := 30
	if len(days) > 0 && days[0] > 0 {
		d = days[0]
	}
	rows, err := r.db.Query(ctx,
		`SELECT d::date, COALESCE(sub.storage_bytes, 0) FROM generate_series(
		  (NOW() - make_interval(days => $2))::date, NOW()::date, '1 day'::interval
		) d LEFT JOIN (
		  SELECT date, storage_bytes FROM daily_email_stats
		  WHERE org_id = $1 AND date >= (NOW() - make_interval(days => $2))::date
		) sub ON d::date = sub.date ORDER BY d`, orgID, d)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var points []domain.StoragePoint
	for rows.Next() {
		var p domain.StoragePoint
		var date time.Time
		if err := rows.Scan(&date, &p.StorageBytes); err != nil {
			return nil, err
		}
		p.Date = date.Format("2006-01-02")
		points = append(points, p)
	}
	return points, rows.Err()
}

// GetTeamInboxesPerDay reads from persistent daily_team_email_stats (survives inbox deletion).
func (r *AnalyticsRepo) GetTeamInboxesPerDay(ctx context.Context, teamID uuid.UUID, days ...int) ([]domain.TimeSeriesPoint, error) {
	d := 30
	if len(days) > 0 && days[0] > 0 {
		d = days[0]
	}
	rows, err := r.db.Query(ctx,
		`SELECT d::date, COALESCE(sub.inboxes_created, 0) FROM generate_series(
		  (NOW() - make_interval(days => $2))::date, NOW()::date, '1 day'::interval
		) d LEFT JOIN (
		  SELECT date, inboxes_created FROM daily_team_email_stats
		  WHERE team_id = $1 AND date >= (NOW() - make_interval(days => $2))::date
		) sub ON d::date = sub.date ORDER BY d`, teamID, d)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var points []domain.TimeSeriesPoint
	for rows.Next() {
		var p domain.TimeSeriesPoint
		var date time.Time
		if err := rows.Scan(&date, &p.Count); err != nil {
			return nil, err
		}
		p.Date = date.Format("2006-01-02")
		points = append(points, p)
	}
	return points, rows.Err()
}

// GetTeamStoragePerDay reads from persistent daily_team_email_stats (survives email deletion).
func (r *AnalyticsRepo) GetTeamStoragePerDay(ctx context.Context, teamID uuid.UUID, days ...int) ([]domain.StoragePoint, error) {
	d := 30
	if len(days) > 0 && days[0] > 0 {
		d = days[0]
	}
	rows, err := r.db.Query(ctx,
		`SELECT d::date, COALESCE(sub.storage_bytes, 0) FROM generate_series(
		  (NOW() - make_interval(days => $2))::date, NOW()::date, '1 day'::interval
		) d LEFT JOIN (
		  SELECT date, storage_bytes FROM daily_team_email_stats
		  WHERE team_id = $1 AND date >= (NOW() - make_interval(days => $2))::date
		) sub ON d::date = sub.date ORDER BY d`, teamID, d)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var points []domain.StoragePoint
	for rows.Next() {
		var p domain.StoragePoint
		var date time.Time
		if err := rows.Scan(&date, &p.StorageBytes); err != nil {
			return nil, err
		}
		p.Date = date.Format("2006-01-02")
		points = append(points, p)
	}
	return points, rows.Err()
}

// GetOrgDomainTimeSeries returns daily email counts for a specific receiving domain.
func (r *AnalyticsRepo) GetOrgDomainTimeSeries(ctx context.Context, orgID uuid.UUID, domainName string, days ...int) ([]domain.TimeSeriesPoint, error) {
	d := 30
	if len(days) > 0 && days[0] > 0 {
		d = days[0]
	}
	rows, err := r.db.Query(ctx,
		`SELECT d::date, COALESCE(sub.emails_received, 0) FROM generate_series(
		  (NOW() - make_interval(days => $3))::date, NOW()::date, '1 day'::interval
		) d LEFT JOIN (
		  SELECT date, emails_received FROM daily_domain_email_stats
		  WHERE org_id = $1 AND domain_name = $2 AND date >= (NOW() - make_interval(days => $3))::date
		) sub ON d::date = sub.date ORDER BY d`, orgID, domainName, d)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var points []domain.TimeSeriesPoint
	for rows.Next() {
		var p domain.TimeSeriesPoint
		var date time.Time
		if err := rows.Scan(&date, &p.Count); err != nil {
			return nil, err
		}
		p.Date = date.Format("2006-01-02")
		points = append(points, p)
	}
	return points, rows.Err()
}

// OrgHasDomain checks if a domain name belongs to the specified organization.
func (r *AnalyticsRepo) OrgHasDomain(ctx context.Context, orgID uuid.UUID, domainName string) (bool, error) {
	var exists bool
	err := r.db.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM daily_domain_email_stats WHERE org_id = $1 AND domain_name = $2 LIMIT 1)`,
		orgID, domainName).Scan(&exists)
	return exists, err
}

// GetTeamEmailsPerDay reads from persistent daily_team_email_stats (survives email deletion).
func (r *AnalyticsRepo) GetTeamEmailsPerDay(ctx context.Context, teamID uuid.UUID, days ...int) ([]domain.TimeSeriesPoint, error) {
	d := 30
	if len(days) > 0 && days[0] > 0 {
		d = days[0]
	}
	rows, err := r.db.Query(ctx,
		`SELECT d::date, COALESCE(sub.emails_received, 0) FROM generate_series(
		  (NOW() - make_interval(days => $2))::date, NOW()::date, '1 day'::interval
		) d LEFT JOIN (
		  SELECT date, emails_received FROM daily_team_email_stats
		  WHERE team_id = $1 AND date >= (NOW() - make_interval(days => $2))::date
		) sub ON d::date = sub.date ORDER BY d`, teamID, d)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var points []domain.TimeSeriesPoint
	for rows.Next() {
		var p domain.TimeSeriesPoint
		var date time.Time
		if err := rows.Scan(&date, &p.Count); err != nil {
			return nil, err
		}
		p.Date = date.Format("2006-01-02")
		points = append(points, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return points, nil
}
