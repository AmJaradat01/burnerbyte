package handler

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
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
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

type rangeRoles struct{}

func (rangeRoles) ListRoles(_ context.Context, scope string) ([]rbac.Role, error) {
	if scope == rbac.ScopeOrg {
		return []rbac.Role{
			{Value: "analyst", Rank: 2, Permissions: []string{"org.analytics.view"}},
			{Value: "member", Rank: 1, Permissions: []string{"org.inboxes.view"}},
		}, nil
	}
	return []rbac.Role{
		{Value: "team_analyst", Rank: 2, Permissions: []string{"team.analytics.view"}},
		{Value: "team_member", Rank: 1, Permissions: []string{"team.inboxes.view"}},
	}, nil
}

// rangeTeams resolves team membership and team -> org for the range tests.
type rangeTeams struct {
	orgOf map[uuid.UUID]uuid.UUID
	role  string
}

func (s rangeTeams) GetMembership(_ context.Context, userID, teamID uuid.UUID) (*domain.TeamMembership, error) {
	if s.role == "" {
		return nil, errors.New("not found")
	}
	return &domain.TeamMembership{UserID: userID, TeamID: teamID, Role: s.role}, nil
}

func (s rangeTeams) GetTeamOrgID(_ context.Context, teamID uuid.UUID) (uuid.UUID, error) {
	if o, ok := s.orgOf[teamID]; ok {
		return o, nil
	}
	return uuid.Nil, errors.New("not found")
}

func useRangeRBAC(t *testing.T, orgRole string, teams rangeTeams) {
	t.Helper()
	prev := RBAC
	t.Cleanup(func() { RBAC = prev })
	cache, err := rbac.NewPermissionCache(context.Background(), rangeRoles{})
	if err != nil {
		t.Fatal(err)
	}
	RBAC = rbac.NewChecker(stubOrgMembership{role: orgRole}, teams, cache)
}

func rangeRequest(path string, params map[string]string, uc *auth.UserContext) *http.Request {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rctx := chi.NewRouteContext()
	for k, v := range params {
		rctx.URLParams.Add(k, v)
	}
	if uc == nil {
		uc = &auth.UserContext{UserID: uuid.New(), AuthMethod: auth.AuthMethodJWT}
	}
	return req.WithContext(context.WithValue(context.WithValue(req.Context(), chi.RouteCtxKey, rctx), auth.UserContextKey, uc))
}

// The handler's clock is 10:00 UTC on 15 July 2026 in these tests.
func newRangeHandler(svc *service.AnalyticsService, retention time.Duration) *AnalyticsHandler {
	h := NewAnalyticsHandler(svc, 30, func() time.Duration { return retention })
	h.now = func() time.Time { return time.Date(2026, 7, 15, 10, 0, 0, 0, time.UTC) }
	return h
}

func TestOrgRange_Validation(t *testing.T) {
	useRangeRBAC(t, "analyst", rangeTeams{})
	// A nil service: every case must be refused before it is reached.
	h := newRangeHandler(nil, 731*24*time.Hour)
	orgID := uuid.New().String()
	cases := []struct {
		query, want string
	}{
		{"range=14d", "range must be one of"},
		{"range=7d&from=2026-07-01", "only used with range=custom"},
		{"range=custom&from=2026-07-01", "needs both from and to"},
		{"range=custom&from=01/07/2026&to=2026-07-02", "from must be a date"},
		{"range=custom&from=2026-07-10&to=2026-07-01", "on or before to"},
		{"range=custom&from=2026-07-10&to=2026-07-20", "later than today"},
		{"range=custom&from=2025-01-01&to=2026-07-01", "at most 366 days"},
		{"range=custom&from=2024-01-01&to=2024-01-31", "retention window"},
		{"tz=Not/AZone", "unknown time zone"},
		{"tz=UTC%27%3B%20SELECT%201", "IANA time zone"},
		{"tz=Local", "IANA time zone"},
	}
	for _, c := range cases {
		t.Run(c.query, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.OrgRange(rec, rangeRequest("/orgs/"+orgID+"/analytics/range?"+c.query, map[string]string{"orgId": orgID}, nil))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status %d, want 400 (%s)", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), c.want) {
				t.Fatalf("body %s does not mention %q", rec.Body.String(), c.want)
			}
		})
	}

	rec := httptest.NewRecorder()
	h.OrgRange(rec, rangeRequest("/orgs/x/analytics/range", map[string]string{"orgId": "x"}, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad org id: %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.OrgRangeExport(rec, rangeRequest("/orgs/"+orgID+"/analytics/range/export?format=json", map[string]string{"orgId": orgID}, nil))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "format must be csv") {
		t.Fatalf("export format json: %d %s", rec.Code, rec.Body.String())
	}
}

func TestOrgRange_Permissions(t *testing.T) {
	orgID := uuid.New()
	params := map[string]string{"orgId": orgID.String()}
	h := newRangeHandler(nil, 0)

	// A role without org.analytics.view.
	useRangeRBAC(t, "member", rangeTeams{})
	for name, fn := range map[string]http.HandlerFunc{"view": h.OrgRange, "export": h.OrgRangeExport} {
		rec := httptest.NewRecorder()
		fn(rec, rangeRequest("/orgs/"+orgID.String()+"/analytics/range", params, nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s without permission: %d, want 403", name, rec.Code)
		}
	}

	// API keys never reach org-level analytics, whatever their scopes.
	useRangeRBAC(t, "analyst", rangeTeams{})
	key := &auth.UserContext{UserID: uuid.New(), AuthMethod: auth.AuthMethodAPIKey, APIKeyTeamID: uuid.New(), APIKeyScopes: []string{"org.analytics.view"}}
	rec := httptest.NewRecorder()
	h.OrgRange(rec, rangeRequest("/orgs/"+orgID.String()+"/analytics/range", params, key))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("API key on org range: %d, want 403", rec.Code)
	}
}

func TestTeamRange_Permissions(t *testing.T) {
	orgID, otherOrg, teamID := uuid.New(), uuid.New(), uuid.New()
	h := newRangeHandler(nil, 0)
	params := map[string]string{"orgId": orgID.String(), "teamId": teamID.String()}

	// A team member whose team role lacks team.analytics.view.
	useRangeRBAC(t, "member", rangeTeams{orgOf: map[uuid.UUID]uuid.UUID{teamID: orgID}, role: "team_member"})
	rec := httptest.NewRecorder()
	h.TeamRange(rec, rangeRequest("/", params, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("team member without analytics: %d, want 403", rec.Code)
	}

	// A team of another org cannot be reached through this org's route.
	useRangeRBAC(t, "analyst", rangeTeams{orgOf: map[uuid.UUID]uuid.UUID{teamID: otherOrg}, role: "team_analyst"})
	rec = httptest.NewRecorder()
	h.TeamRangeExport(rec, rangeRequest("/", params, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-org team: %d, want 403", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.TeamRange(rec, rangeRequest("/", map[string]string{"orgId": orgID.String(), "teamId": "nope"}, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad team id: %d", rec.Code)
	}
}

func TestIntegration_RangeHandlers(t *testing.T) {
	pool := handlerTestPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	orgID, teamID := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO organizations (id, name, slug, settings) VALUES ($1, 'Range', $2, '{}'::jsonb)`, orgID, "range-"+orgID.String()[:8]); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO teams (id, org_id, name, slug) VALUES ($1, $2, 'Ops', $3)`, teamID, orgID, "ops-"+teamID.String()[:8]); err != nil {
		t.Fatal(err)
	}
	counters := postgres.NewCounterRepo(pool)
	for _, at := range []string{"2026-07-14T21:30:00Z", "2026-07-14T22:30:00Z", "2026-07-08T09:00:00Z"} {
		ts, _ := time.Parse(time.RFC3339, at)
		if err := counters.AddActivity(ctx, ts, orgID, teamID, 1, 0, 2048); err != nil {
			t.Fatal(err)
		}
	}
	svc := service.NewAnalyticsService(postgres.NewAnalyticsRepo(pool))
	h := newRangeHandler(svc, 731*24*time.Hour)
	useRangeRBAC(t, "analyst", rangeTeams{orgOf: map[uuid.UUID]uuid.UUID{teamID: orgID}, role: "team_analyst"})

	orgParams := map[string]string{"orgId": orgID.String()}
	rec := httptest.NewRecorder()
	h.OrgRange(rec, rangeRequest("/?range=7d&tz=Europe/Berlin", orgParams, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var out domain.ActivityRange
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	// 21:30 UTC is 23:30 on the 14th in Berlin, 22:30 UTC is 00:30 on the 15th.
	if len(out.Series) != 7 || out.Series[5].EmailsReceived != 1 || out.Series[6].EmailsReceived != 1 {
		t.Fatalf("series = %+v", out.Series)
	}
	if out.Range.Timezone != "Europe/Berlin" || out.Limits.MaxDays != 366 || out.Limits.Earliest == nil {
		t.Fatalf("range %+v limits %+v", out.Range, out.Limits)
	}
	if !strings.Contains(rec.Body.String(), `"from":"2026-07-09T00:00:00+02:00"`) {
		t.Fatalf("range.from is not local midnight with its offset: %s", rec.Body.String())
	}
	if out.Metrics[0].Key != "emails_received" || out.Metrics[0].Current != 2 || out.Metrics[0].Previous != 1 || out.Metrics[0].Change != "up" {
		t.Fatalf("emails metric = %+v", out.Metrics[0])
	}

	// Team route, custom range in UTC.
	rec = httptest.NewRecorder()
	h.TeamRange(rec, rangeRequest("/?range=custom&from=2026-07-14&to=2026-07-14", map[string]string{"orgId": orgID.String(), "teamId": teamID.String()}, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("team status %d: %s", rec.Code, rec.Body.String())
	}
	out = domain.ActivityRange{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Scope != "team" || out.Range.Granularity != "hour" || len(out.Series) != 24 || out.Series[21].EmailsReceived != 1 || out.Series[22].EmailsReceived != 1 {
		t.Fatalf("team custom = %+v", out.Range)
	}

	// CSV export of the visible range.
	rec = httptest.NewRecorder()
	h.OrgRangeExport(rec, rangeRequest("/?range=7d&tz=Europe/Berlin&format=csv", orgParams, nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/csv" {
		t.Fatalf("export %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != `attachment; filename="analytics_org_20260709_20260715.csv"` {
		t.Fatalf("content disposition %q", cd)
	}
	rows, err := csv.NewReader(rec.Body).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 8 || rows[0][0] != "bucket_start" || rows[0][4] != "previous_bucket_start" {
		t.Fatalf("csv rows = %v", rows)
	}
	if rows[1][0] != "2026-07-09T00:00:00+02:00" || rows[1][4] != "2026-07-02T00:00:00+02:00" || rows[7][1] != "1" || rows[7][3] != "2048" {
		t.Fatalf("csv body = %v", rows)
	}
}
