package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

// memberRoles answers GetMembership from a fixed map: a user not in it is
// not a member of any org.
type memberRoles map[uuid.UUID]string

func (m memberRoles) GetMembership(_ context.Context, userID, orgID uuid.UUID) (*domain.OrgMembership, error) {
	role, ok := m[userID]
	if !ok {
		return nil, errors.New("not a member")
	}
	return &domain.OrgMembership{UserID: userID, OrgID: orgID, Role: role}, nil
}

// GET /orgs/{orgId}/teams lists the caller's own teams for any member, also
// one whose custom org role lacks org.view. Before, such a member was sent to
// the teams page by the web app and got 403. Non-members are still refused.
func TestListTeams_MemberWithoutOrgView(t *testing.T) {
	pool := handlerTestPool(t)
	ctx := context.Background()
	prev := RBAC
	t.Cleanup(func() { RBAC = prev })

	orgID := uuid.New()
	short := orgID.String()[:8]
	mine, other := uuid.New(), uuid.New()
	member, outsider := uuid.New(), uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	exec(`INSERT INTO organizations (id, name, slug, settings) VALUES ($1, $2, $3, '{}'::jsonb)`, orgID, "Org "+short, "org-"+short)
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM organizations WHERE id = $1`, orgID) })
	for _, u := range []uuid.UUID{member, outsider} {
		exec(`INSERT INTO users (id, email, display_name, email_verified) VALUES ($1, $2, 'U', TRUE)`, u, "u-"+u.String()[:8]+"@corp.com")
		uid := u
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, uid) })
	}
	exec(`INSERT INTO teams (id, org_id, name, slug) VALUES ($1, $2, 'Mine', $3)`, mine, orgID, "mine-"+short)
	exec(`INSERT INTO teams (id, org_id, name, slug) VALUES ($1, $2, 'Other', $3)`, other, orgID, "other-"+short)
	exec(`INSERT INTO team_memberships (id, user_id, team_id, role) VALUES ($1, $2, $3, 'member')`, uuid.New(), member, mine)

	cache, err := rbac.NewPermissionCache(ctx, stubRoles{org: []rbac.Role{
		// A custom role that deliberately leaves out org.view.
		{Value: "contractor", Rank: 1, Permissions: []string{"org.members.view"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	RBAC = rbac.NewChecker(memberRoles{member: "contractor"}, nil, cache)

	svc := service.NewTeamService(pool, postgres.NewTeamRepo(pool), postgres.NewOrgRepo(pool), postgres.NewUserRepo(pool), nil, &config.Config{})
	h := NewTeamHandler(svc)
	list := func(uid uuid.UUID) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/orgs/"+orgID.String()+"/teams", nil)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("orgId", orgID.String())
		req = req.WithContext(context.WithValue(context.WithValue(req.Context(), chi.RouteCtxKey, rctx),
			auth.UserContextKey, &auth.UserContext{UserID: uid, AuthMethod: auth.AuthMethodJWT}))
		rec := httptest.NewRecorder()
		h.ListTeams(rec, req)
		return rec
	}

	rec := list(member)
	if rec.Code != http.StatusOK {
		t.Fatalf("member without org.view: status %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Data []struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Data) != 1 || body.Data[0].ID != mine {
		t.Fatalf("teams = %+v, want only the member's own team %s", body.Data, mine)
	}

	if rec := list(outsider); rec.Code != http.StatusForbidden {
		t.Fatalf("non-member: status %d, want 403", rec.Code)
	}
}
