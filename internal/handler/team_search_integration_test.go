package handler

import (
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

// withTeamRoutes points the env's router at the team list and the team
// member list.
func (e *listEnv) withTeamRoutes() {
	svc := service.NewTeamService(e.pool, postgres.NewTeamRepo(e.pool), postgres.NewOrgRepo(e.pool),
		postgres.NewUserRepo(e.pool), postgres.NewCounterRepo(e.pool), &config.Config{})
	h := NewTeamHandler(svc)
	r := chi.NewRouter()
	r.Get("/orgs/{orgId}/teams", h.ListTeams)
	r.Get("/orgs/{orgId}/teams/{teamId}/members", h.ListMembers)
	e.router = r
}

// The team list and the team member list take the same search as the user
// lists: at most domain.MaxSearchLength characters (longer is 400 with the
// same message), surrounding spaces ignored, and %, _ and \ matched
// literally.
func TestIntegration_TeamSearch_LimitAndWildcards(t *testing.T) {
	e := newListEnv(t)
	e.withTeamRoutes()
	short := e.org.String()[:8]
	for i, name := range []string{e.token + " 50% off", e.token + " 50x off", e.token + " a_b", e.token + " axb"} {
		hExec(t, e.pool, `INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,$3,$4,'{}'::jsonb)`,
			uuid.New(), e.org, name, "ts-"+short+"-"+string(rune('a'+i)))
	}
	for _, local := range []string{e.token + "_m", e.token + "ym", e.token + "%n", e.token + "abn"} {
		id := uuid.New()
		hExec(t, e.pool, `INSERT INTO users (id, email, display_name) VALUES ($1,$2,$3)`, id, local+"@corp.test", "Member")
		hExec(t, e.pool, `INSERT INTO org_memberships (user_id, org_id, role) VALUES ($1,$2,'member')`, id, e.org)
		hExec(t, e.pool, `INSERT INTO team_memberships (user_id, team_id, role) VALUES ($1,$2,'member')`, id, e.team)
	}
	teams := "/orgs/" + e.org.String() + "/teams"
	members := teams + "/" + e.team.String() + "/members"
	q := func(s string) string { return "?search=" + url.QueryEscape(s) }

	long := strings.Repeat("é", 201)
	for _, path := range []string{teams, members} {
		code, body := e.get(t, e.orgAdmin, path+q(long))
		if code != 400 || body["error"] != "search is at most 200 characters" {
			t.Fatalf("%s with 201 characters: %d %v", path, code, body)
		}
		if code, body := e.get(t, e.orgAdmin, path+q(long[:len(long)-2])); code != 200 || body["total"] != float64(0) {
			t.Fatalf("%s with 200 characters: %d %v", path, code, body)
		}
	}
	// Someone outside the organization is refused before the search is read.
	if code, _ := e.get(t, e.out, teams+q(long)); code != 403 {
		t.Fatalf("outsider: %d", code)
	}

	for _, c := range []struct {
		path, search string
		total        float64
	}{
		{teams, "50% off", 1},
		{teams, "a_b", 1},
		{teams, "  " + e.token + "  ", 4},
		{teams, e.token + "%", 0},
		{members, e.token + "_m", 1},
		{members, e.token + "%n", 1},
		{members, " " + e.token + " ", 4},
		{members, e.token + `\`, 0},
	} {
		if code, body := e.get(t, e.orgAdmin, c.path+q(c.search)); code != 200 || body["total"] != c.total {
			t.Errorf("%s search %q: %d total %v, want %v", c.path, c.search, code, body["total"], c.total)
		}
	}
}
