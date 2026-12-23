package handler

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
)

// An API key is issued for one team and carries team.* scopes. It resolves to
// the user who created it, so on its own the authenticated route group would
// let a key reach anything that user can — org administration, notifications,
// the session list, other teams. APIKeyRouteGuard is the allowlist of routes
// a key may call at all; the handlers then apply the key's scopes and the
// services apply its team binding.

// teamRoutePrefix is the chi pattern prefix of every team-scoped route.
const teamRoutePrefix = "/orgs/{orgId}/teams/{teamId}"

// apiKeyRoutes are the non-team routes (pattern relative to /api/v1, method)
// an API key may call. Team routes are matched by prefix separately.
var apiKeyRoutes = map[string]map[string]bool{
	"/auth/me":                  {http.MethodGet: true},
	"/my/domains":               {http.MethodGet: true},
	"/inboxes":                  {http.MethodGet: true, http.MethodPost: true},
	"/inboxes/bulk":             {http.MethodPost: true},
	"/emails/bulk":              {http.MethodPost: true},
	"/inboxes/{inboxId}":        {http.MethodGet: true, http.MethodDelete: true},
	"/inboxes/{inboxId}/extend": {http.MethodPost: true},
	"/inboxes/{inboxId}/emails": {http.MethodGet: true},
	"/inboxes/{inboxId}/emails/mark-all-read":              {http.MethodPost: true},
	"/emails/{emailId}":                                    {http.MethodGet: true, http.MethodPatch: true, http.MethodDelete: true},
	"/emails/{emailId}/attachments/{attachmentId}":         {http.MethodGet: true},
	"/emails/{emailId}/attachments/{attachmentId}/content": {http.MethodGet: true},
	"/files":                {http.MethodGet: true},
	"/ws/inboxes/{inboxId}": {http.MethodGet: true},
}

// apiKeyTeamRouteDenied are team-prefixed routes that remain closed to keys:
// they administer the team itself rather than operate within it.
var apiKeyTeamRouteDenied = map[string]bool{
	teamRoutePrefix + "/transfer": true,
	teamRoutePrefix + "/archive":  true,
	teamRoutePrefix + "/restore":  true,
	teamRoutePrefix + "/leave":    true,
}

// APIKeyRouteGuard rejects API-key requests to routes outside the allowlist,
// and team routes for any team other than the key's own. It is a no-op for
// every other kind of authentication. Mount it after the auth middleware.
func APIKeyRouteGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uc := auth.GetUser(r.Context())
		if !uc.IsAPIKey() {
			next.ServeHTTP(w, r)
			return
		}
		pattern := apiRoutePattern(r)
		if !apiKeyRouteAllowed(r, pattern, uc.APIKeyTeamID) {
			writeError(w, http.StatusForbidden, "this endpoint cannot be accessed with an API key")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func apiKeyRouteAllowed(r *http.Request, pattern string, keyTeam uuid.UUID) bool {
	if pattern == "" {
		return false
	}
	if pattern == teamRoutePrefix || strings.HasPrefix(pattern, teamRoutePrefix+"/") {
		if apiKeyTeamRouteDenied[pattern] {
			return false
		}
		teamID, err := uuid.Parse(chi.URLParam(r, "teamId"))
		return err == nil && teamID == keyTeam
	}
	methods, ok := apiKeyRoutes[pattern]
	return ok && methods[r.Method]
}

// apiRoutePattern returns the matched chi route pattern relative to /api/v1.
func apiRoutePattern(r *http.Request) string {
	rctx := chi.RouteContext(r.Context())
	if rctx == nil {
		return ""
	}
	p := rctx.RoutePattern()
	if i := strings.Index(p, "/api/v1/"); i >= 0 {
		p = p[i+len("/api/v1"):]
	}
	return strings.TrimSuffix(p, "/")
}
