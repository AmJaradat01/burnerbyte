package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

// The inbox picker defaults to the first /my/domains entry. It used to be
// ordered by domain and then team name, so a user in several teams landed
// on whichever team sorted first alphabetically. The team the user joined
// first now leads, then the user's other teams, each by domain name.
func TestIntegration_ListByUserOrdersByMembershipAge(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewDomainAssignmentRepo(pool)

	org := seedOrg(t, pool)
	user := uuid.New()
	short := user.String()[:8]
	home, other := uuid.New(), uuid.New()
	shared, extra := uuid.New(), uuid.New()
	sharedName, extraName := "b-"+short+".example.com", "a-"+short+".example.com"
	now := time.Now()

	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,'U',true)`, []any{user, "order-" + short + "@example.com"}},
		// "Zeta" is the user's own team; "Alpha" sorts first by name.
		{`INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,'Zeta',$3,'{}'::jsonb)`, []any{home, org, "zeta-" + short}},
		{`INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,'Alpha',$3,'{}'::jsonb)`, []any{other, org, "alpha-" + short}},
		{`INSERT INTO team_memberships (user_id, team_id, role, created_at) VALUES ($1,$2,'member',$3)`, []any{user, home, now.Add(-48 * time.Hour)}},
		{`INSERT INTO team_memberships (user_id, team_id, role, created_at) VALUES ($1,$2,'member',$3)`, []any{user, other, now}},
		{`INSERT INTO domains (id, org_id, domain_name, mx_verified) VALUES ($1,$2,$3,TRUE)`, []any{shared, org, sharedName}},
		{`INSERT INTO domains (id, org_id, domain_name, mx_verified) VALUES ($1,$2,$3,TRUE)`, []any{extra, org, extraName}},
		{`INSERT INTO domain_assignments (team_id, domain_id, access_level, settings) VALUES ($1,$2,'full','{}'::jsonb)`, []any{other, shared}},
		{`INSERT INTO domain_assignments (team_id, domain_id, access_level, settings) VALUES ($1,$2,'full','{}'::jsonb)`, []any{other, extra}},
		{`INSERT INTO domain_assignments (team_id, domain_id, access_level, settings) VALUES ($1,$2,'full','{}'::jsonb)`, []any{home, shared}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, user) })

	rows, err := repo.ListByUser(ctx, user, nil)
	if err != nil {
		t.Fatal(err)
	}
	type entry struct{ team, domain string }
	want := []entry{{"Zeta", sharedName}, {"Alpha", extraName}, {"Alpha", sharedName}}
	if len(rows) != len(want) {
		t.Fatalf("got %d entries, want %d", len(rows), len(want))
	}
	for i, r := range rows {
		got := entry{r.TeamName, r.DomainName}
		if got != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got, want[i])
		}
	}
}
