package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
)

// guardRouter mounts a representative slice of the real route table behind
// APIKeyRouteGuard, with an injected UserContext standing in for the auth
// middleware.
func guardRouter(uc *auth.UserContext) http.Handler {
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	r := chi.NewRouter()
	r.Route("/api/v1", func(r chi.Router) {
		r.Group(func(r chi.Router) {
			r.Use(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					next.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, uc)))
				})
			})
			r.Use(APIKeyRouteGuard)
			r.Get("/auth/me", ok)
			r.Get("/auth/sessions", ok)
			r.Get("/orgs", ok)
			r.Get("/orgs/{orgId}/members", ok)
			r.Get("/orgs/{orgId}/teams/{teamId}", ok)
			r.Get("/orgs/{orgId}/teams/{teamId}/inboxes", ok)
			r.Post("/orgs/{orgId}/teams/{teamId}/transfer", ok)
			r.Get("/inboxes", ok)
			r.Post("/inboxes", ok)
			r.Get("/inboxes/{inboxId}/emails", ok)
			r.Get("/emails/{emailId}/attachments/{attachmentId}", ok)
			r.Get("/notifications", ok)
			r.Post("/ws/ticket", ok)
			r.Get("/admin/users", ok)
		})
	})
	return r
}

func TestAPIKeyRouteGuard(t *testing.T) {
	keyTeam := uuid.New()
	org := uuid.New()
	key := &auth.UserContext{UserID: uuid.New(), AuthMethod: auth.AuthMethodAPIKey, APIKeyScopes: []string{"team.inboxes.view"}, APIKeyTeamID: keyTeam}

	cases := []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/api/v1/auth/me", http.StatusOK},
		{http.MethodGet, "/api/v1/orgs/" + org.String() + "/teams/" + keyTeam.String() + "/inboxes", http.StatusOK},
		{http.MethodGet, "/api/v1/orgs/" + org.String() + "/teams/" + keyTeam.String(), http.StatusOK},
		{http.MethodGet, "/api/v1/inboxes", http.StatusOK},
		{http.MethodPost, "/api/v1/inboxes", http.StatusOK},
		{http.MethodGet, "/api/v1/inboxes/" + uuid.NewString() + "/emails", http.StatusOK},
		{http.MethodGet, "/api/v1/emails/" + uuid.NewString() + "/attachments/" + uuid.NewString(), http.StatusOK},

		// Another team's routes.
		{http.MethodGet, "/api/v1/orgs/" + org.String() + "/teams/" + uuid.NewString() + "/inboxes", http.StatusForbidden},
		// Team administration and everything outside the team surface.
		{http.MethodPost, "/api/v1/orgs/" + org.String() + "/teams/" + keyTeam.String() + "/transfer", http.StatusForbidden},
		{http.MethodGet, "/api/v1/orgs", http.StatusForbidden},
		{http.MethodGet, "/api/v1/orgs/" + org.String() + "/members", http.StatusForbidden},
		{http.MethodGet, "/api/v1/auth/sessions", http.StatusForbidden},
		{http.MethodGet, "/api/v1/notifications", http.StatusForbidden},
		{http.MethodPost, "/api/v1/ws/ticket", http.StatusForbidden},
		{http.MethodGet, "/api/v1/admin/users", http.StatusForbidden},
	}
	h := guardRouter(key)
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.want {
			t.Errorf("%s %s: status %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}

	// Interactive sessions are never filtered by the guard.
	session := guardRouter(&auth.UserContext{UserID: uuid.New(), AuthMethod: auth.AuthMethodJWT})
	for _, p := range []string{"/api/v1/orgs", "/api/v1/notifications", "/api/v1/admin/users"} {
		rec := httptest.NewRecorder()
		session.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("session GET %s: %d", p, rec.Code)
		}
	}
}

// checkOrgPermission refuses API keys before any scope or RBAC evaluation.
func TestCheckOrgPermission_RejectsAPIKeys(t *testing.T) {
	prev := RBAC
	t.Cleanup(func() { RBAC = prev })
	// Nil repositories: reaching the membership lookup would panic, so the
	// key has to be refused before RBAC is consulted. The key even holds an
	// org.* string as a scope, which denyByScope alone would have accepted.
	RBAC = rbac.NewChecker(nil, nil, nil)
	rec := httptest.NewRecorder()
	req := reqWithScopes([]string{"org.domains.manage"})
	if !checkOrgPermission(rec, req, uuid.New(), "org.domains.manage") {
		t.Fatal("API key passed an org permission check")
	}
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}
