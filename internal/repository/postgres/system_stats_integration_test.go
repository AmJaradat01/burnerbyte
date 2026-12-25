package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The single statement GetSystemStats runs returns exactly what the twelve
// separate counts it replaced returned, read in the same snapshot. The
// fixture adds a row on each side of every filter (an inactive and an
// expired inbox, a revoked and an expired session, an expired and a
// never-expiring API key), so a filter that was dropped or inverted shows.
func TestIntegration_SystemStatsMatchesSeparateCounts(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	orgID := seedOrg(t, pool)
	teamID := seedTeam(t, pool, orgID)
	userID, domID, asgID := uuid.New(), uuid.New(), uuid.New()
	now := time.Now()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users (id, email, display_name) VALUES ($1, $2, 'Stats')`, []any{userID, "stats-" + userID.String()[:8] + "@stats.test"}},
		{`INSERT INTO domains (id, org_id, domain_name) VALUES ($1, $2, $3)`, []any{domID, orgID, "stats-" + domID.String()[:8] + ".example.com"}},
		{`INSERT INTO domain_assignments (id, team_id, domain_id, access_level) VALUES ($1, $2, $3, 'full')`, []any{asgID, teamID, domID}},
		{`INSERT INTO inboxes (domain_assignment_id, domain_id, created_by, address, full_address, is_active, expires_at)
		  VALUES ($1, $2, $3, 'a1', $4, TRUE, $5), ($1, $2, $3, 'a2', $6, FALSE, $5), ($1, $2, $3, 'a3', $7, TRUE, $8)`,
			[]any{asgID, domID, userID, "a1@" + domID.String(), now.Add(time.Hour), "a2@" + domID.String(), "a3@" + domID.String(), now.Add(-time.Hour)}},
		{`INSERT INTO sessions (user_id, refresh_token_hash, token_family, expires_at, revoked)
		  VALUES ($1, $2, gen_random_uuid(), $3, FALSE), ($1, $4, gen_random_uuid(), $3, TRUE), ($1, $5, gen_random_uuid(), $6, FALSE)`,
			[]any{userID, "h1-" + userID.String(), now.Add(time.Hour), "h2-" + userID.String(), "h3-" + userID.String(), now.Add(-time.Hour)}},
		{`INSERT INTO api_keys (team_id, created_by, key_hash, key_prefix, name, scopes, expires_at)
		  VALUES ($1, $2, $3, 'bb_s1', 'k1', '[]', NULL), ($1, $2, $4, 'bb_s2', 'k2', '[]', $5), ($1, $2, $6, 'bb_s3', 'k3', '[]', $7)`,
			[]any{teamID, userID, "k1-" + userID.String(), "k2-" + userID.String(), now.Add(time.Hour), "k3-" + userID.String(), now.Add(-time.Hour)}},
		{`INSERT INTO webhooks (team_id, url, secret, events) VALUES ($1, 'https://hooks.stats.test/', 's', '[]')`, []any{teamID}},
		{`INSERT INTO org_analytics_counters (org_id, total_emails_received, total_inboxes_created, total_storage_bytes)
		  VALUES ($1, 7, 3, 9000)`, []any{orgID}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v\n%s", err, q.sql)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM organizations WHERE id = $1`, orgID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
	})

	// Other tests change the shared tables meanwhile: read both versions in
	// one repeatable-read snapshot.
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	got, err := NewAnalyticsRepo(tx).GetSystemStats(ctx)
	if err != nil {
		t.Fatalf("GetSystemStats: %v", err)
	}
	// The queries GetSystemStats ran one by one until 1.30.0.
	old := map[string]string{
		"total_users":           `SELECT COUNT(*) FROM users`,
		"total_teams":           `SELECT COUNT(*) FROM teams`,
		"total_domains":         `SELECT COUNT(*) FROM domains`,
		"total_emails":          `SELECT COALESCE(SUM(total_emails_received), 0) FROM org_analytics_counters`,
		"total_inboxes":         `SELECT COUNT(*) FROM inboxes`,
		"active_inboxes":        `SELECT COUNT(*) FROM inboxes WHERE is_active = TRUE AND expires_at > NOW()`,
		"total_sessions":        `SELECT COUNT(*) FROM sessions WHERE revoked = FALSE AND expires_at > NOW()`,
		"total_inboxes_created": `SELECT COALESCE(SUM(total_inboxes_created), 0) FROM org_analytics_counters`,
		"storage_used_bytes":    `SELECT COALESCE(SUM(total_storage_bytes), 0) FROM org_analytics_counters`,
		"total_webhooks":        `SELECT COUNT(*) FROM webhooks`,
		"total_api_keys":        `SELECT COUNT(*) FROM api_keys WHERE (expires_at IS NULL OR expires_at > NOW())`,
	}
	gotBy := map[string]int64{
		"total_users": got.TotalUsers, "total_teams": got.TotalTeams, "total_domains": got.TotalDomains,
		"total_emails": got.TotalEmails, "total_inboxes": got.TotalInboxes, "active_inboxes": got.ActiveInboxes,
		"total_sessions": got.TotalSessions, "total_inboxes_created": got.TotalInboxesCreated,
		"storage_used_bytes": got.StorageUsedBytes, "total_webhooks": got.TotalWebhooks, "total_api_keys": got.TotalAPIKeys,
	}
	for name, q := range old {
		var want int64
		if err := tx.QueryRow(ctx, q).Scan(&want); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if gotBy[name] != want {
			t.Errorf("%s = %d, the separate count gives %d", name, gotBy[name], want)
		}
	}
	// The fixture is counted on the right side of each filter.
	for _, c := range []struct {
		name string
		sql  string
		arg  uuid.UUID
		want int
	}{
		{"active inboxes", `SELECT COUNT(*) FROM inboxes WHERE domain_id = $1 AND is_active = TRUE AND expires_at > NOW()`, domID, 1},
		{"live sessions", `SELECT COUNT(*) FROM sessions WHERE user_id = $1 AND revoked = FALSE AND expires_at > NOW()`, userID, 1},
		{"API keys", `SELECT COUNT(*) FROM api_keys WHERE created_by = $1 AND (expires_at IS NULL OR expires_at > NOW())`, userID, 2},
	} {
		var n int
		if err := tx.QueryRow(ctx, c.sql, c.arg).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != c.want {
			t.Errorf("fixture %s: %d, want %d", c.name, n, c.want)
		}
	}
}

// A failing statement is an error: there is no fallback that counts every
// email instead.
func TestIntegration_SystemStatsErrorIsAnError(t *testing.T) {
	pool := testPool(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewAnalyticsRepo(pool).GetSystemStats(ctx); err == nil {
		t.Fatal("GetSystemStats with a cancelled context returned no error")
	}
}
