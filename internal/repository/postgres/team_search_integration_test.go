package postgres

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
)

// The team list's name search and the team member search match %, _ and \
// literally, as the user lists do, in the org-wide list, the caller's own
// teams and the member list.
func TestIntegration_TeamSearch_EscapesWildcards(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewTeamRepo(pool)
	org := seedOrg(t, pool)
	token := "tw" + uuid.NewString()[:8]
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}

	caller := uuid.New()
	exec(`INSERT INTO users (id, email, display_name) VALUES ($1, $2, 'Caller')`, caller, token+"-caller@corp.test")
	exec(`INSERT INTO org_memberships (user_id, org_id, role) VALUES ($1, $2, 'member')`, caller, org)

	names := []string{token + " 50% off", token + " 50x off", token + " a_b", token + " axb", token + ` c\d`, token + " cd"}
	teams := map[string]uuid.UUID{}
	for i, name := range names {
		id := uuid.New()
		teams[name] = id
		exec(`INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1, $2, $3, $4, '{}'::jsonb)`,
			id, org, name, token+"-"+string(rune('a'+i)))
		exec(`INSERT INTO team_memberships (user_id, team_id, role) VALUES ($1, $2, 'member')`, caller, id)
	}

	teamNames := func(list []string) []string { slices.Sort(list); return list }
	for search, want := range map[string]string{
		"50% off": token + " 50% off",
		"a_b":     token + " a_b",
		`c\d`:     token + ` c\d`,
	} {
		all, total, err := repo.ListByOrg(ctx, org, ListTeamsOpts{Search: search, PerPage: 50})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, tm := range all {
			got = append(got, tm.Name)
		}
		if total != 1 || !slices.Equal(teamNames(got), []string{want}) {
			t.Fatalf("ListByOrg %q: total %d, got %q, want %q", search, total, got, want)
		}
		mine, total, err := repo.ListByUserMembership(ctx, org, caller, ListTeamsOpts{Search: search, PerPage: 50})
		if err != nil {
			t.Fatal(err)
		}
		if total != 1 || len(mine) != 1 || mine[0].Name != want {
			t.Fatalf("ListByUserMembership %q: total %d, rows %d", search, total, len(mine))
		}
	}
	// A plain substring still matches as before.
	if _, total, err := repo.ListByOrg(ctx, org, ListTeamsOpts{Search: token, PerPage: 50}); err != nil || total != len(names) {
		t.Fatalf("plain search: total %d, err %v", total, err)
	}

	team := teams[names[0]]
	for _, local := range []string{token + "_m", token + "ym", token + "%n", token + "abn", token + `\o`, token + "o"} {
		id := uuid.New()
		exec(`INSERT INTO users (id, email, display_name) VALUES ($1, $2, $3)`, id, local+"@corp.test", "Member "+local)
		exec(`INSERT INTO team_memberships (user_id, team_id, role) VALUES ($1, $2, 'member')`, id, team)
	}
	for search, want := range map[string]string{
		token + "_m": token + "_m@corp.test",
		token + "%n": token + "%n@corp.test",
		token + `\o`: token + `\o@corp.test`,
	} {
		rows, total, err := repo.ListMembersFiltered(ctx, team, ListMembersOpts{Search: search, PerPage: 50})
		if err != nil {
			t.Fatal(err)
		}
		if total != 1 || len(rows) != 1 || rows[0].Email != want {
			t.Fatalf("ListMembersFiltered %q: total %d, rows %d", search, total, len(rows))
		}
	}
}
