package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

// ListUserTeamRoles must return exactly the caller's memberships in the given
// org, with the role held in each and archived teams included, and nothing
// from other orgs or other users.
func TestIntegration_ListUserTeamRoles(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewTeamRepo(pool)
	orgID := seedOrg(t, pool)
	otherOrg := seedOrg(t, pool)

	me := uuid.New()
	someoneElse := uuid.New()
	teamA, teamB, teamArchived, teamOther, teamNotMine := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	for _, u := range []uuid.UUID{me, someoneElse} {
		exec(`INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,'U',true)`, u, "tr-"+u.String()[:8]+"@x.test")
	}
	team := func(id, org uuid.UUID, name string, archived bool) {
		exec(`INSERT INTO teams (id, org_id, name, slug, settings, is_archived) VALUES ($1,$2,$3,$4,'{}'::jsonb,$5)`,
			id, org, name, name+"-"+id.String()[:8], archived)
	}
	team(teamA, orgID, "alpha", false)
	team(teamB, orgID, "bravo", false)
	team(teamArchived, orgID, "charlie", true)
	team(teamOther, otherOrg, "delta", false)
	team(teamNotMine, orgID, "echo", false)
	member := func(user, team uuid.UUID, role string) {
		exec(`INSERT INTO team_memberships (id, user_id, team_id, role) VALUES ($1,$2,$3,$4)`, uuid.New(), user, team, role)
	}
	member(me, teamA, "lead")
	member(me, teamB, "member")
	member(me, teamArchived, "lead")
	member(me, teamOther, "lead")
	member(someoneElse, teamNotMine, "lead")

	got, err := repo.ListUserTeamRoles(ctx, orgID, me)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		id       uuid.UUID
		role     string
		archived bool
	}{{teamA, "lead", false}, {teamB, "member", false}, {teamArchived, "lead", true}}
	if len(got) != len(want) {
		t.Fatalf("got %d memberships, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].TeamID != w.id || got[i].Role != w.role || got[i].IsArchived != w.archived {
			t.Fatalf("membership %d = %+v, want team %s role %s archived %v", i, got[i], w.id, w.role, w.archived)
		}
	}

	none, err := repo.ListUserTeamRoles(ctx, orgID, uuid.New())
	if err != nil {
		t.Fatal(err)
	}
	if none == nil || len(none) != 0 {
		t.Fatalf("a non-member must get an empty (non-nil) list, got %#v", none)
	}
}
