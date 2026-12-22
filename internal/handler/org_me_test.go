package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// membershipByUser answers GetMembership from a fixed map, ErrNotFound otherwise.
type membershipByUser map[uuid.UUID]string

func (m membershipByUser) GetMembership(_ context.Context, userID, orgID uuid.UUID) (*domain.OrgMembership, error) {
	role, ok := m[userID]
	if !ok {
		return nil, postgres.ErrNotFound
	}
	return &domain.OrgMembership{ID: uuid.New(), UserID: userID, OrgID: orgID, Role: role}, nil
}

func installAuditorRBAC(t *testing.T, members membershipByUser) {
	t.Helper()
	prev := RBAC
	t.Cleanup(func() { RBAC = prev })
	cache, err := rbac.NewPermissionCache(context.Background(), stubRoles{org: []rbac.Role{
		// A custom role that can read audit logs and analytics but holds
		// neither org.members.view nor org.view.
		{Value: "auditor", Rank: 15, Permissions: []string{"org.audit.view", "org.analytics.view"}},
		{Value: "member", Rank: 10, Permissions: []string{"org.view", "org.members.view"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	RBAC = rbac.NewChecker(members, nil, cache)
}

func myMembershipRequest(orgID uuid.UUID, uc *auth.UserContext) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/orgs/"+orgID.String()+"/members/me", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("orgId", orgID.String())
	return req.WithContext(context.WithValue(context.WithValue(req.Context(), chi.RouteCtxKey, rctx),
		auth.UserContextKey, uc))
}

// A custom role without org.members.view still reads its own membership,
// with the permissions its role holds, so the UI gates on the real role
// instead of falling back to another one.
func TestGetMyMembership_CustomRoleWithoutMembersView(t *testing.T) {
	userID := uuid.New()
	installAuditorRBAC(t, membershipByUser{userID: "auditor"})
	orgID := uuid.New()

	rec := httptest.NewRecorder()
	// A nil service: the handler must not need it.
	(&OrgHandler{}).GetMyMembership(rec, myMembershipRequest(orgID, &auth.UserContext{UserID: userID, AuthMethod: auth.AuthMethodJWT}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var got struct {
		Role        string   `json:"role"`
		OrgID       string   `json:"org_id"`
		UserID      string   `json:"user_id"`
		Permissions []string `json:"permissions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Role != "auditor" || got.OrgID != orgID.String() || got.UserID != userID.String() {
		t.Fatalf("membership = %+v", got)
	}
	if want := []string{"org.analytics.view", "org.audit.view"}; !reflect.DeepEqual(got.Permissions, want) {
		t.Fatalf("permissions = %v, want %v", got.Permissions, want)
	}
}

func TestGetMyMembership_NonMemberRefused(t *testing.T) {
	installAuditorRBAC(t, membershipByUser{})
	rec := httptest.NewRecorder()
	(&OrgHandler{}).GetMyMembership(rec, myMembershipRequest(uuid.New(), &auth.UserContext{UserID: uuid.New(), AuthMethod: auth.AuthMethodJWT}))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
}

func TestGetMyMembership_SystemAdminNonMemberNotFound(t *testing.T) {
	installAuditorRBAC(t, membershipByUser{})
	rec := httptest.NewRecorder()
	(&OrgHandler{}).GetMyMembership(rec, myMembershipRequest(uuid.New(), &auth.UserContext{UserID: uuid.New(), AuthMethod: auth.AuthMethodJWT, IsSystemAdmin: true}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
}

func TestGetMyMembership_APIKeyRefused(t *testing.T) {
	userID := uuid.New()
	installAuditorRBAC(t, membershipByUser{userID: "member"})
	rec := httptest.NewRecorder()
	(&OrgHandler{}).GetMyMembership(rec, myMembershipRequest(uuid.New(), &auth.UserContext{UserID: userID, AuthMethod: auth.AuthMethodAPIKey}))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
}
