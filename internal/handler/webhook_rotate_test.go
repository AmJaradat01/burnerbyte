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

type stubTeamRepo struct {
	orgID uuid.UUID
	role  string
}

func (s stubTeamRepo) GetMembership(_ context.Context, userID, teamID uuid.UUID) (*domain.TeamMembership, error) {
	return &domain.TeamMembership{UserID: userID, TeamID: teamID, Role: s.role}, nil
}

func (s stubTeamRepo) GetTeamOrgID(context.Context, uuid.UUID) (uuid.UUID, error) {
	return s.orgID, nil
}

type teamRolesStub struct{ team []rbac.Role }

func (s teamRolesStub) ListRoles(_ context.Context, scope string) ([]rbac.Role, error) {
	if scope == rbac.ScopeTeam {
		return s.team, nil
	}
	return []rbac.Role{{Value: "member", Rank: 10}}, nil
}

func rotateRequest(orgID, teamID uuid.UUID, body string, uc *auth.UserContext) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/orgs/x/teams/y/webhooks/z/rotate-secret", strings.NewReader(body))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("orgId", orgID.String())
	rctx.URLParams.Add("teamId", teamID.String())
	rctx.URLParams.Add("webhookId", uuid.New().String())
	return req.WithContext(context.WithValue(context.WithValue(req.Context(), chi.RouteCtxKey, rctx), auth.UserContextKey, uc))
}

// Rotating a secret needs the permission that manages the webhook; viewing
// is not enough, and a bad overlap is refused before anything changes.
func TestRotateSecret_PermissionAndInput(t *testing.T) {
	prev := RBAC
	t.Cleanup(func() { RBAC = prev })
	orgID, teamID := uuid.New(), uuid.New()
	cache, err := rbac.NewPermissionCache(context.Background(), teamRolesStub{team: []rbac.Role{
		{Value: "viewer", Rank: 1, Permissions: []string{"team.webhooks.view"}},
		{Value: "lead", Rank: 2, Permissions: []string{"team.webhooks.view", "team.webhooks.manage"}},
	}})
	if err != nil {
		t.Fatal(err)
	}

	RBAC = rbac.NewChecker(stubOrgMembership{role: "member"}, stubTeamRepo{orgID: orgID, role: "viewer"}, cache)
	rec := httptest.NewRecorder()
	(&WebhookHandler{}).RotateSecret(rec, rotateRequest(orgID, teamID, "", &auth.UserContext{UserID: uuid.New(), AuthMethod: auth.AuthMethodJWT}))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer: status = %d, want 403 (%s)", rec.Code, rec.Body.String())
	}

	// An API key without the manage scope is refused too.
	rec = httptest.NewRecorder()
	(&WebhookHandler{}).RotateSecret(rec, rotateRequest(orgID, teamID, "", &auth.UserContext{
		UserID: uuid.New(), AuthMethod: auth.AuthMethodAPIKey, APIKeyTeamID: teamID, APIKeyScopes: []string{"team.webhooks.view"},
	}))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("api key: status = %d, want 403 (%s)", rec.Code, rec.Body.String())
	}

	RBAC = rbac.NewChecker(stubOrgMembership{role: "member"}, stubTeamRepo{orgID: orgID, role: "lead"}, cache)
	for _, body := range []string{`{"overlap":"forever"}`, `{"overlap":"30s"}`, `{"overlap":"200h"}`, `{"overlap":`} {
		rec = httptest.NewRecorder()
		// A nil service: invalid input must be refused before it is reached.
		(&WebhookHandler{}).RotateSecret(rec, rotateRequest(orgID, teamID, body, &auth.UserContext{UserID: uuid.New(), AuthMethod: auth.AuthMethodJWT}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body %s: status = %d, want 400 (%s)", body, rec.Code, rec.Body.String())
		}
	}
}
