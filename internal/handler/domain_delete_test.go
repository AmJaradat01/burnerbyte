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
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

// installDomainManagerRBAC makes every caller an org member whose role holds
// org.domains.manage in whatever org the request names.
func installDomainManagerRBAC(t *testing.T) {
	t.Helper()
	prev := RBAC
	t.Cleanup(func() { RBAC = prev })
	cache, err := rbac.NewPermissionCache(context.Background(), stubRoles{org: []rbac.Role{
		{Value: "manager", Rank: 1, Permissions: []string{"org.domains.manage"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	RBAC = rbac.NewChecker(stubOrgMembership{role: "manager"}, nil, cache)
}

func deleteDomainReq(orgID, domainID uuid.UUID, force bool) *http.Request {
	target := "/orgs/" + orgID.String() + "/domains/" + domainID.String()
	if force {
		target += "?force=true"
	}
	req := httptest.NewRequest(http.MethodDelete, target, nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("orgId", orgID.String())
	rctx.URLParams.Add("domainId", domainID.String())
	uc := &auth.UserContext{UserID: uuid.New(), AuthMethod: auth.AuthMethodJWT}
	return req.WithContext(context.WithValue(context.WithValue(req.Context(), chi.RouteCtxKey, rctx), auth.UserContextKey, uc))
}

// seedDomainWithInbox creates an org with a verified domain carrying one
// active inbox, and removes the org when the test ends.
func seedDomainWithInbox(t *testing.T, pool *pgxpool.Pool) (orgID, domainID uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	orgID, domainID = uuid.New(), uuid.New()
	teamID, assignmentID, userID := uuid.New(), uuid.New(), uuid.New()
	short := orgID.String()[:8]
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	exec(`INSERT INTO organizations (id, name, slug, settings) VALUES ($1, $2, $3, '{}'::jsonb)`, orgID, "Org "+short, "org-"+short)
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM organizations WHERE id = $1`, orgID) })
	exec(`INSERT INTO users (id, email, display_name, email_verified) VALUES ($1, $2, 'U', TRUE)`, userID, "u-"+short+"@corp.com")
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID) })
	exec(`INSERT INTO teams (id, org_id, name, slug) VALUES ($1, $2, 'T', $3)`, teamID, orgID, "t-"+short)
	name := "d-" + short + ".example.com"
	exec(`INSERT INTO domains (id, org_id, domain_name, mx_verified, txt_verified) VALUES ($1, $2, $3, TRUE, TRUE)`, domainID, orgID, name)
	exec(`INSERT INTO domain_assignments (id, team_id, domain_id, access_level, settings) VALUES ($1, $2, $3, 'full', '{}'::jsonb)`, assignmentID, teamID, domainID)
	exec(`INSERT INTO inboxes (id, domain_assignment_id, domain_id, created_by, address, full_address, is_active, expires_at)
	      VALUES ($1, $2, $3, $4, 'box', $5, TRUE, $6)`, uuid.New(), assignmentID, domainID, userID, "box@"+name, time.Now().Add(time.Hour))
	return orgID, domainID
}

// DELETE /orgs/{orgId}/domains/{domainId} binds the domain to the org first:
// another org's domain and an unknown id are both 404, and the other org's
// active-inbox count is never revealed. Before, the first answered 409 with
// active_inboxes and the second 500.
func TestDeleteDomain_TenancyAndUnknownID(t *testing.T) {
	pool := handlerTestPool(t)
	installDomainManagerRBAC(t)
	inboxRepo := postgres.NewInboxRepo(pool)
	svc := service.NewDomainService(pool, postgres.NewDomainRepo(pool), postgres.NewOrgRepo(pool), inboxRepo, nil, nil, nil)
	h := NewDomainHandler(svc, inboxRepo, "mx.example.com")

	victimOrg, victimDomain := seedDomainWithInbox(t, pool)
	attackerOrg, _ := seedDomainWithInbox(t, pool)

	for name, tc := range map[string]struct {
		org, domain uuid.UUID
		force       bool
	}{
		"foreign domain":         {attackerOrg, victimDomain, false},
		"foreign domain (force)": {attackerOrg, victimDomain, true},
		"unknown domain":         {attackerOrg, uuid.New(), false},
		"unknown domain (force)": {attackerOrg, uuid.New(), true},
		"unknown org and domain": {uuid.New(), uuid.New(), false},
	} {
		rec := httptest.NewRecorder()
		h.DeleteDomain(rec, deleteDomainReq(tc.org, tc.domain, tc.force))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404 (body %s)", name, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "active_inboxes") {
			t.Errorf("%s: response leaks the active-inbox count: %s", name, rec.Body.String())
		}
	}
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM domains WHERE id = $1`, victimDomain).Scan(&n); err != nil || n != 1 {
		t.Fatalf("victim domain was touched: count=%d err=%v", n, err)
	}

	// The owning org still gets the conflict, and force deletes.
	rec := httptest.NewRecorder()
	h.DeleteDomain(rec, deleteDomainReq(victimOrg, victimDomain, false))
	if rec.Code != http.StatusConflict {
		t.Fatalf("own domain with inboxes: status = %d, want 409", rec.Code)
	}
	var body struct {
		ActiveInboxes int `json:"active_inboxes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.ActiveInboxes != 1 {
		t.Fatalf("own domain conflict body = %s (%v)", rec.Body.String(), err)
	}
	rec = httptest.NewRecorder()
	h.DeleteDomain(rec, deleteDomainReq(victimOrg, victimDomain, true))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("own domain with force: status = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}
}
