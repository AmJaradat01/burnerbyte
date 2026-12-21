package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

type stubOrgMembership struct{ role string }

func (s stubOrgMembership) GetMembership(_ context.Context, userID, orgID uuid.UUID) (*domain.OrgMembership, error) {
	return &domain.OrgMembership{UserID: userID, OrgID: orgID, Role: s.role}, nil
}

type stubRoles struct{ org []rbac.Role }

func (s stubRoles) ListRoles(_ context.Context, scope string) ([]rbac.Role, error) {
	if scope == rbac.ScopeOrg {
		return s.org, nil
	}
	return nil, nil
}

// A role that may create teams but not manage domains cannot assign domains
// by naming them in the create request; POST .../teams/{teamId}/domains
// already required org.domains.manage.
func TestCreateTeam_DomainsRequireDomainsManage(t *testing.T) {
	prev := RBAC
	t.Cleanup(func() { RBAC = prev })
	cache, err := rbac.NewPermissionCache(context.Background(), stubRoles{org: []rbac.Role{
		{Value: "creator", Rank: 1, Permissions: []string{"org.teams.create"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	RBAC = rbac.NewChecker(stubOrgMembership{role: "creator"}, nil, cache)

	orgID := uuid.New()
	body := `{"name":"Ops","domains":[{"domain_id":"` + uuid.New().String() + `","access_level":"full"}]}`
	req := httptest.NewRequest(http.MethodPost, "/orgs/"+orgID.String()+"/teams", strings.NewReader(body))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("orgId", orgID.String())
	req = req.WithContext(context.WithValue(context.WithValue(req.Context(), chi.RouteCtxKey, rctx),
		auth.UserContextKey, &auth.UserContext{UserID: uuid.New(), AuthMethod: auth.AuthMethodJWT}))
	rec := httptest.NewRecorder()

	// A nil service: the request must be refused before it is reached.
	(&TeamHandler{}).CreateTeam(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
}
