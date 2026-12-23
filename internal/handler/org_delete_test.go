package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

// stubIdentity applies AuthService.ConfirmIdentity's rule to a fixed account:
// with a password it must match; without one the session must be the
// recently authenticated one.
type stubIdentity struct {
	password     string // "" = account without a password
	recentSessID uuid.UUID
	gotSession   uuid.UUID
	calls        int
}

func (s *stubIdentity) ConfirmIdentity(_ context.Context, _, sessionID uuid.UUID, password, _ string) error {
	s.calls++
	s.gotSession = sessionID
	if s.password != "" {
		switch {
		case password == "":
			return service.ErrPasswordRequired
		case password != s.password:
			return service.ErrIncorrectPassword
		}
		return nil
	}
	if sessionID == uuid.Nil || sessionID != s.recentSessID {
		return service.ErrReauthRequired
	}
	return nil
}

type stubOrgDeleter struct {
	deleted []uuid.UUID
	err     error
}

func (s *stubOrgDeleter) GetOrg(_ context.Context, id uuid.UUID) (*domain.Organization, error) {
	return &domain.Organization{ID: id, Name: "Acme"}, nil
}

func (s *stubOrgDeleter) DeleteOrg(_ context.Context, id uuid.UUID) error {
	if s.err != nil {
		return s.err
	}
	s.deleted = append(s.deleted, id)
	return nil
}

func installOwnerRBAC(t *testing.T) {
	t.Helper()
	prev := RBAC
	t.Cleanup(func() { RBAC = prev })
	cache, err := rbac.NewPermissionCache(context.Background(), stubRoles{org: []rbac.Role{
		{Value: "owner", Rank: 1, Permissions: []string{"org.delete"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	RBAC = rbac.NewChecker(stubOrgMembership{role: "owner"}, nil, cache)
}

func deleteOrgReq(orgID uuid.UUID, body string, uc *auth.UserContext) *http.Request {
	req := httptest.NewRequest(http.MethodDelete, "/orgs/"+orgID.String(), strings.NewReader(body))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("orgId", orgID.String())
	return req.WithContext(context.WithValue(context.WithValue(req.Context(), chi.RouteCtxKey, rctx), auth.UserContextKey, uc))
}

func TestDeleteOrg_ConfirmsIdentity(t *testing.T) {
	installCapture(t)
	installOwnerRBAC(t)
	session := uuid.New()
	jwtUser := func(sid uuid.UUID) *auth.UserContext {
		return &auth.UserContext{UserID: uuid.New(), AuthMethod: auth.AuthMethodJWT, SessionID: sid}
	}

	cases := []struct {
		name       string
		identity   *stubIdentity
		uc         *auth.UserContext
		body       string
		wantStatus int
		wantCode   string
		wantDelete bool
	}{
		{"password user, right password", &stubIdentity{password: "pw"}, jwtUser(session), `{"password":"pw"}`, http.StatusNoContent, "", true},
		{"password user, wrong password", &stubIdentity{password: "pw"}, jwtUser(session), `{"password":"nope"}`, http.StatusForbidden, "forbidden", false},
		{"password user, missing password", &stubIdentity{password: "pw"}, jwtUser(session), `{}`, http.StatusBadRequest, "validation_error", false},
		{"passwordless user, recent sign-in", &stubIdentity{recentSessID: session}, jwtUser(session), `{}`, http.StatusNoContent, "", true},
		{"passwordless user, no recent sign-in", &stubIdentity{recentSessID: uuid.New()}, jwtUser(session), `{}`, http.StatusForbidden, "reauth_required", false},
		{"passwordless user, password typed does not help", &stubIdentity{recentSessID: uuid.New()}, jwtUser(session), `{"password":"x"}`, http.StatusForbidden, "reauth_required", false},
		{"API key", &stubIdentity{password: "pw"}, &auth.UserContext{UserID: uuid.New(), AuthMethod: auth.AuthMethodAPIKey, APIKeyScopes: []string{"org.delete"}}, `{"password":"pw"}`, http.StatusForbidden, "forbidden", false},
		{"malformed body", &stubIdentity{password: "pw"}, jwtUser(session), `{`, http.StatusBadRequest, "validation_error", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			deleter := &stubOrgDeleter{}
			h := &OrgHandler{deleter: deleter, identity: tc.identity, reauthWindow: 5 * time.Minute}
			orgID := uuid.New()
			rec := httptest.NewRecorder()
			h.DeleteOrg(rec, deleteOrgReq(orgID, tc.body, tc.uc))

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if (len(deleter.deleted) == 1) != tc.wantDelete {
				t.Fatalf("deleted = %v, want delete %v", deleter.deleted, tc.wantDelete)
			}
			if tc.wantCode != "" {
				var body map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
				if body["code"] != tc.wantCode {
					t.Fatalf("code = %v, want %s", body["code"], tc.wantCode)
				}
				if tc.wantCode == "reauth_required" && body["max_age_seconds"] != float64(300) {
					t.Fatalf("max_age_seconds = %v, want 300", body["max_age_seconds"])
				}
			}
			if tc.uc.IsAPIKey() && tc.identity.calls != 0 {
				t.Fatal("an API key must be refused before identity is checked")
			}
			if !tc.uc.IsAPIKey() && tc.body != `{` && tc.identity.gotSession != tc.uc.SessionID {
				t.Fatalf("identity checked against session %s, want the caller's %s", tc.identity.gotSession, tc.uc.SessionID)
			}
		})
	}
}
