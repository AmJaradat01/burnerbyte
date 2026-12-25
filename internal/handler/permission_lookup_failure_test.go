package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// failAfterOrgMembership answers the first ok lookups with role and fails
// every later one, as a database that times out mid-request would.
type failAfterOrgMembership struct {
	role  string
	ok    int32
	calls atomic.Int32
}

func (f *failAfterOrgMembership) GetMembership(_ context.Context, userID, orgID uuid.UUID) (*domain.OrgMembership, error) {
	if f.calls.Add(1) > f.ok {
		return nil, context.DeadlineExceeded
	}
	return &domain.OrgMembership{UserID: userID, OrgID: orgID, Role: f.role}, nil
}

func installFlakyAdminRBAC(t *testing.T, okLookups int32, orgID uuid.UUID) {
	t.Helper()
	prev := RBAC
	t.Cleanup(func() { RBAC = prev })
	cache, err := rbac.NewPermissionCache(context.Background(), stubRoles{org: []rbac.Role{
		{Value: "admin", Rank: 2, Permissions: []string{"org.view", "org.teams.manage", "org.domains.manage", "team.domains.manage", "team.settings.manage"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	RBAC = rbac.NewChecker(&failAfterOrgMembership{role: "admin", ok: okLookups}, stubTeamRepo{orgID: orgID}, cache)
}

func orgRouteReq(method, target, body string, params map[string]string) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	rctx := chi.NewRouteContext()
	for k, v := range params {
		rctx.URLParams.Add(k, v)
	}
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
	ctx = context.WithValue(ctx, auth.UserContextKey, &auth.UserContext{UserID: uuid.New(), Email: "a@corp.com"})
	return req.WithContext(ctx)
}

// An org admin whose permission lookup fails gets 500, not 200 with only the
// teams they belong to.
func TestListTeams_PermissionLookupFailureIs500(t *testing.T) {
	orgID := uuid.New()
	installFlakyAdminRBAC(t, 1, orgID) // the membership check passes, the permission lookup fails
	rec := httptest.NewRecorder()
	(&TeamHandler{}).ListTeams(rec, orgRouteReq(http.MethodGet, "/orgs/x/teams", "", map[string]string{"orgId": orgID.String()}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500 (%s)", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "deadline") {
		t.Fatalf("cause leaked: %s", rec.Body.String())
	}
}

// An org admin's assignment update is not downgraded to a team-level one
// (and refused) when the org permission lookup fails: it answers 500.
func TestUpdateAssignment_PermissionLookupFailureIs500(t *testing.T) {
	orgID, teamID := uuid.New(), uuid.New()
	installFlakyAdminRBAC(t, 1, orgID) // the team check passes, the org-level lookup fails
	rec := httptest.NewRecorder()
	(&DomainAssignmentHandler{}).UpdateAssignment(rec, orgRouteReq(http.MethodPatch, "/orgs/x/teams/y/domains/z",
		`{"access_level":"full"}`, map[string]string{"orgId": orgID.String(), "teamId": teamID.String(), "domainId": uuid.NewString()}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500 (%s)", rec.Code, rec.Body.String())
	}
}

// A team's attachments_enabled needs org.domains.manage. When that lookup
// fails the update answers 500 instead of refusing an org admin's change.
func TestUpdateTeam_AttachmentsPermissionLookupFailureIs500(t *testing.T) {
	orgID, teamID := uuid.New(), uuid.New()
	installFlakyAdminRBAC(t, 1, orgID) // the team check passes, the org-level lookup fails
	rec := httptest.NewRecorder()
	(&TeamHandler{}).UpdateTeam(rec, orgRouteReq(http.MethodPatch, "/orgs/x/teams/y",
		`{"settings":{"attachments_enabled":"disabled"}}`, map[string]string{"orgId": orgID.String(), "teamId": teamID.String()}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500 (%s)", rec.Code, rec.Body.String())
	}
}

func TestOrgPermission_ThreeWays(t *testing.T) {
	orgID := uuid.New()
	req := orgRouteReq(http.MethodGet, "/", "", nil)

	installFlakyAdminRBAC(t, 1, orgID)
	if ok, err := RBAC.OrgPermission(req, orgID, "org.teams.manage"); !ok || err != nil {
		t.Fatalf("granted: %v, %v", ok, err)
	}
	if ok, err := RBAC.OrgPermission(req, orgID, "org.teams.manage"); ok || !errors.Is(err, rbac.ErrCheckFailed) {
		t.Fatalf("failed lookup: %v, %v; want ErrCheckFailed", ok, err)
	}

	installFlakyAdminRBAC(t, 100, orgID)
	if ok, err := RBAC.OrgPermission(req, orgID, "org.delete"); ok || err != nil {
		t.Fatalf("denied: %v, %v; want false, nil", ok, err)
	}
}
