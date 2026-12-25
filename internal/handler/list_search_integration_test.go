package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

// listEnv is a router with the list endpoints whose search, filters and
// summaries run on the server, an organization with a team, and its people:
// a system admin who is not a member, an org admin, a member, and an outsider
// who belongs to another organization.
type listEnv struct {
	pool                            *pgxpool.Pool
	router                          http.Handler
	org, team                       uuid.UUID
	sysAdmin, orgAdmin, member, out uuid.UUID
	token                           string // in every seeded address
}

func newListEnv(t *testing.T) *listEnv {
	t.Helper()
	pool := handlerTestPool(t)
	e := &listEnv{pool: pool, org: uuid.New(), team: uuid.New(), token: "ls" + uuid.NewString()[:8]}
	short := e.org.String()[:8]
	other := uuid.New()
	hExec(t, pool, `INSERT INTO organizations (id, name, slug, settings) VALUES ($1,'List Org',$2,'{}'::jsonb), ($3,'Other Org',$4,'{}'::jsonb)`,
		e.org, "ls-"+short, other, "ls-o-"+short)
	hExec(t, pool, `INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,'Team',$3,'{}'::jsonb)`, e.team, e.org, "ls-t-"+short)
	newUser := func(label string, sysAdmin bool) uuid.UUID {
		id := uuid.New()
		hExec(t, pool, `INSERT INTO users (id, email, display_name, email_verified, is_system_admin) VALUES ($1,$2,$3,true,$4)`,
			id, fmt.Sprintf("%s-%s@corp.test", label, id.String()[:8]), label, sysAdmin)
		return id
	}
	e.sysAdmin, e.orgAdmin, e.member, e.out = newUser("sys", true), newUser("orgadmin", false), newUser("member", false), newUser("out", false)
	hExec(t, pool, `INSERT INTO org_memberships (user_id, org_id, role) VALUES ($1,$2,'admin'), ($3,$2,'member'), ($4,$5,'member')`,
		e.orgAdmin, e.org, e.member, e.out, other)

	cache, err := rbac.NewPermissionCache(context.Background(), roleSource{postgres.NewRoleRepo(pool)})
	if err != nil {
		t.Fatal(err)
	}
	prev := RBAC
	RBAC = rbac.NewChecker(postgres.NewOrgRepo(pool), postgres.NewTeamRepo(pool), cache)
	t.Cleanup(func() { RBAC = prev })

	cfg := &config.Config{JWT: config.JWTConfig{Secret: "test-secret-key-at-least-32-bytes-long!!", AccessTTL: time.Minute, RefreshTTL: time.Hour}}
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	authSvc := service.NewAuthService(pool, postgres.NewUserRepo(pool), postgres.NewSessionRepo(pool),
		nil, nil, nil, nil, nil, nil, nil,
		auth.NewTokenManager(cfg.JWT), auth.NewLockoutWithPolicy(rdb, cfg.LockoutPolicy), nil, cfg, nil, nil, nil)
	orgSvc := service.NewOrgService(pool, postgres.NewOrgRepo(pool), postgres.NewTeamRepo(pool), postgres.NewUserRepo(pool), nil, nil, "", 0)

	adminH := NewAdminHandler(nil, orgSvc, authSvc, nil, nil, nil, nil, nil, nil, cfg, pool, rdb, nil, nil)
	orgH := NewOrgHandler(orgSvc, authSvc, time.Minute)
	keyH := NewAPIKeyHandler(service.NewAPIKeyService(postgres.NewAPIKeyRepo(pool)))
	hookH := NewWebhookHandler(service.NewWebhookService(postgres.NewWebhookRepo(pool)))
	r := chi.NewRouter()
	r.With(auth.RequireSystemAdmin).Get("/admin/users", adminH.ListUsers)
	r.Get("/orgs/{orgId}/members", orgH.ListMembers)
	r.Get("/orgs/{orgId}/teams/{teamId}/api-keys", keyH.List)
	r.Get("/orgs/{orgId}/teams/{teamId}/webhooks", hookH.List)
	e.router = r
	return e
}

func (e *listEnv) get(t *testing.T, as uuid.UUID, path string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.UserContext{
		UserID: as, IsSystemAdmin: as == e.sysAdmin, AuthMethod: auth.AuthMethodJWT,
	}))
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body
}

// seedSearchable adds n users whose addresses hold the env's token, a minute
// apart (the first newest); the even ones join the org.
func (e *listEnv) seedSearchable(t *testing.T, n int) []uuid.UUID {
	t.Helper()
	var ids []uuid.UUID
	now := time.Now()
	for i := range n {
		id := uuid.New()
		hExec(t, e.pool, `INSERT INTO users (id, email, display_name, email_verified, created_at) VALUES ($1,$2,$3,$4,$5)`,
			id, fmt.Sprintf("%s-%02d@corp.test", e.token, i), fmt.Sprintf("Searchable %02d", i), i%4 != 0, now.Add(-time.Duration(i+1)*time.Minute))
		if i%2 == 0 {
			hExec(t, e.pool, `INSERT INTO org_memberships (user_id, org_id, role, created_at) VALUES ($1,$2,'member',$3)`,
				id, e.org, now.Add(time.Duration(i+1)*time.Second))
		}
		ids = append(ids, id)
	}
	return ids
}

func dataIDs(t *testing.T, body map[string]any, key string) []string {
	t.Helper()
	rows, _ := body["data"].([]any)
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i], _ = row.(map[string]any)[key].(string)
	}
	return out
}

// GET /admin/users searches and filters every platform user on the server:
// a match on the third page is found, total and total_pages count the
// matches, counts gives each filter's size, and each row carries the user's
// membership in the organization asked for.
func TestIntegration_AdminListUsers_ServerSideSearch(t *testing.T) {
	e := newListEnv(t)
	ids := e.seedSearchable(t, 45)
	q := "/admin/users?per_page=20&search=" + e.token

	if code, _ := e.get(t, e.orgAdmin, q); code != http.StatusForbidden {
		t.Fatalf("org admin: %d, want 403", code)
	}

	code, body := e.get(t, e.sysAdmin, q+"&page=3")
	if code != http.StatusOK {
		t.Fatalf("page 3: %d %v", code, body)
	}
	if body["total"] != float64(45) || body["total_pages"] != float64(3) {
		t.Fatalf("total %v, total_pages %v; want 45 and 3", body["total"], body["total_pages"])
	}
	got := dataIDs(t, body, "id")
	if len(got) != 5 || got[4] != ids[44].String() {
		t.Fatalf("page 3 rows: %v", got)
	}
	counts, _ := body["counts"].(map[string]any)
	if counts["unverified"] != float64(12) || counts["system_admins"] != float64(0) {
		t.Fatalf("counts: %v", counts)
	}
	if _, ok := counts["members"]; ok {
		t.Fatalf("member counts without org_id: %v", counts)
	}

	// The 45th user's own address, typed in full, finds them on page 1.
	code, body = e.get(t, e.sysAdmin, "/admin/users?per_page=20&search="+e.token+"-44%40corp.test")
	if got := dataIDs(t, body, "id"); code != 200 || len(got) != 1 || got[0] != ids[44].String() || body["total_pages"] != float64(1) {
		t.Fatalf("address search: %d %v", code, body)
	}

	withOrg := q + "&org_id=" + e.org.String()
	code, body = e.get(t, e.sysAdmin, withOrg+"&filter=members&page=2")
	if code != 200 || body["total"] != float64(23) || body["total_pages"] != float64(2) {
		t.Fatalf("members filter: %d total %v pages %v", code, body["total"], body["total_pages"])
	}
	counts, _ = body["counts"].(map[string]any)
	if counts["members"] != float64(23) || counts["non_members"] != float64(22) {
		t.Fatalf("member counts: %v", counts)
	}
	for _, row := range body["data"].([]any) {
		u := row.(map[string]any)
		if u["org_role"] != "member" || u["membership_id"] == nil || u["member_created_at"] == nil {
			t.Fatalf("member row without its membership: %v", u)
		}
	}
	code, body = e.get(t, e.sysAdmin, withOrg+"&filter=non_members")
	for _, row := range body["data"].([]any) {
		if _, ok := row.(map[string]any)["org_role"]; ok || code != 200 {
			t.Fatalf("non-member row with a role: %v", row)
		}
	}
	code, body = e.get(t, e.sysAdmin, q+"&filter=unverified")
	if code != 200 || body["total"] != float64(12) {
		t.Fatalf("unverified filter: %d %v", code, body["total"])
	}
	code, body = e.get(t, e.sysAdmin, "/admin/users?filter=system_admins&search="+e.token)
	if code != 200 || body["total"] != float64(0) {
		t.Fatalf("system admins filter: %d %v", code, body["total"])
	}

	// Without search the list is every user, as before.
	code, body = e.get(t, e.sysAdmin, "/admin/users?per_page=1")
	if code != 200 || body["total"].(float64) < 49 {
		t.Fatalf("unfiltered list: %d %v", code, body["total"])
	}
}

func TestIntegration_AdminListUsers_RefusesBadParameters(t *testing.T) {
	e := newListEnv(t)
	long := strings.Repeat("é", 201)
	for _, c := range []struct {
		query string
		code  int
	}{
		{"?search=" + long, 400},
		{"?search=" + long[:len(long)-2], 200}, // 200 characters
		{"?search=%20%20" + e.token + "%20", 200},
		{"?filter=everyone", 400},
		{"?filter=members", 400},
		{"?filter=non_members", 400},
		{"?org_id=nope", 400},
		{"?filter=all", 200},
		{"?filter=members&org_id=" + e.org.String(), 200},
		{"?search=%25", 200},
	} {
		if code, body := e.get(t, e.sysAdmin, "/admin/users"+c.query); code != c.code {
			t.Errorf("%s: %d, want %d (%v)", c.query, code, c.code, body)
		}
	}
	// Surrounding spaces are trimmed; % is matched literally.
	e.seedSearchable(t, 1)
	if _, body := e.get(t, e.sysAdmin, "/admin/users?search=%20"+e.token+"%20"); body["total"] != float64(1) {
		t.Fatalf("trimmed search: %v", body["total"])
	}
	if _, body := e.get(t, e.sysAdmin, "/admin/users?search="+e.token+"%25"); body["total"] != float64(0) {
		t.Fatalf("%% matched as a wildcard: %v", body["total"])
	}
}

// GET /orgs/{orgId}/members searches the organization's members on the
// server, under the same permission as the list: someone outside the
// organization is refused whatever the search, and a match of another
// organization is never returned.
func TestIntegration_OrgListMembers_ServerSideSearch(t *testing.T) {
	e := newListEnv(t)
	ids := e.seedSearchable(t, 45) // 23 join the org
	path := "/orgs/" + e.org.String() + "/members?per_page=10&search=" + e.token

	if code, _ := e.get(t, e.out, path); code != http.StatusForbidden && code != http.StatusNotFound {
		t.Fatalf("outsider: %d, want 403 or 404", code)
	}
	if code, _ := e.get(t, e.out, "/orgs/"+e.org.String()+"/members?search="+strings.Repeat("x", 201)); code != http.StatusForbidden && code != http.StatusNotFound {
		t.Fatalf("outsider with a long search: %d, want the permission refusal first", code)
	}
	if code, _ := e.get(t, e.member, "/orgs/"+e.org.String()+"/members?search="+strings.Repeat("x", 201)); code != http.StatusBadRequest {
		t.Fatalf("long search: %d, want 400", code)
	}

	code, body := e.get(t, e.member, path+"&page=3")
	if code != 200 || body["total"] != float64(23) || body["total_pages"] != float64(3) {
		t.Fatalf("page 3: %d %v", code, body)
	}
	got := dataIDs(t, body, "user_id")
	if len(got) != 3 || got[2] != ids[44].String() {
		t.Fatalf("page 3 members: %v", got)
	}
	// A matching user who is not a member is not listed.
	code, body = e.get(t, e.member, "/orgs/"+e.org.String()+"/members?search="+e.token+"-01")
	if code != 200 || body["total"] != float64(0) {
		t.Fatalf("non-member matched: %d %v", code, body["total"])
	}
	// The outsider's own organization is not searched either.
	code, body = e.get(t, e.member, "/orgs/"+e.org.String()+"/members?search=out-"+e.out.String()[:8])
	if code != 200 || body["total"] != float64(0) {
		t.Fatalf("another organization's member matched: %d %v", code, body["total"])
	}
}

// The API key and webhook lists carry a summary of the whole list, not of
// the page they return.
func TestIntegration_TeamLists_SummaryCoversEveryPage(t *testing.T) {
	e := newListEnv(t)
	base := "/orgs/" + e.org.String() + "/teams/" + e.team.String()
	past, future := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	for i, k := range []struct {
		active  bool
		expires *time.Time
		revoked bool
	}{
		{true, nil, false}, {true, &future, false}, {true, &past, false}, {false, nil, false}, {true, nil, true},
	} {
		var revokedAt *time.Time
		if k.revoked {
			revokedAt = &past
		}
		hExec(t, e.pool, `INSERT INTO api_keys (team_id, created_by, key_hash, key_prefix, name, scopes, is_active, expires_at, revoked_at)
		                  VALUES ($1,$2,$3,$4,$5,'[]'::jsonb,$6,$7,$8)`,
			e.team, e.orgAdmin, uuid.NewString(), fmt.Sprintf("bb_ls%d", i), fmt.Sprintf("key %d", i), k.active, k.expires, revokedAt)
	}
	if code, _ := e.get(t, e.out, base+"/api-keys"); code != http.StatusForbidden && code != http.StatusNotFound {
		t.Fatalf("outsider: %d", code)
	}
	code, body := e.get(t, e.orgAdmin, base+"/api-keys?per_page=1")
	sum, _ := body["summary"].(map[string]any)
	if code != 200 || body["total"] != float64(4) || len(body["data"].([]any)) != 1 || sum["active"] != float64(2) || sum["inactive"] != float64(2) {
		t.Fatalf("api keys: %d %v", code, body)
	}
	_, body = e.get(t, e.orgAdmin, base+"/api-keys?per_page=1&include_revoked=true")
	if sum, _ := body["summary"].(map[string]any); sum["active"] != float64(2) || sum["inactive"] != float64(3) {
		t.Fatalf("api keys with revoked: %v", body["summary"])
	}

	for _, h := range []struct {
		active     bool
		encrypted  bool
		streak     int
		autoReason *string
	}{
		{true, false, 0, nil}, {true, false, 2, nil}, {false, false, 0, ptr("failures")},
		{false, true, 0, ptr("failures")}, {true, true, 1, nil}, {false, false, 0, nil},
	} {
		hExec(t, e.pool, `INSERT INTO webhooks (team_id, created_by, url, secret, secret_encrypted, events, active, consecutive_failures, disabled_reason)
		                  VALUES ($1,$2,'https://hooks.example/x','whsec_plain',$3,'["email.received"]'::jsonb,$4,$5,$6)`,
			e.team, e.orgAdmin, h.encrypted, h.active, h.streak, h.autoReason)
	}
	code, body = e.get(t, e.orgAdmin, base+"/webhooks?per_page=2")
	sum, _ = body["summary"].(map[string]any)
	if code != 200 || body["total"] != float64(6) || len(body["data"].([]any)) != 2 {
		t.Fatalf("webhooks: %d %v", code, body)
	}
	want := map[string]float64{"active": 3, "failing": 2, "auto_disabled": 1, "secret_unavailable": 2}
	for k, v := range want {
		if sum[k] != v {
			t.Fatalf("webhook summary %s = %v, want %v (%v)", k, sum[k], v, sum)
		}
	}
}

func ptr[T any](v T) *T { return &v }
