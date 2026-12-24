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

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/audit"
	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

// roleSource adapts postgres.RoleRepo to the RBAC cache, as cmd/api does.
type roleSource struct{ repo *postgres.RoleRepo }

func (a roleSource) ListRoles(ctx context.Context, scope string) ([]rbac.Role, error) {
	pgRoles, err := a.repo.ListRoles(ctx, scope)
	if err != nil {
		return nil, err
	}
	roles := make([]rbac.Role, len(pgRoles))
	for i, r := range pgRoles {
		roles[i] = rbac.Role{Value: r.Value, Rank: r.Rank, Permissions: r.Permissions}
	}
	return roles, nil
}

type nopInboxKeys struct{}

func (nopInboxKeys) Set(context.Context, string, string, time.Duration) error { return nil }
func (nopInboxKeys) Delete(context.Context, string) error                     { return nil }

// bulkEnv is a member of one team (built-in member role) with one inbox
// holding three emails, served by the real services over the test database.
type bulkEnv struct {
	pool          *pgxpool.Pool
	router        http.Handler
	org, user     uuid.UUID
	team, domain  uuid.UUID
	inbox         uuid.UUID
	address       string
	emails        []uuid.UUID
	inboxSvc      *service.InboxService
	emailSvc      *service.EmailService
	otherUserInbx uuid.UUID
	checker       *rbac.Checker
}

func hExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

func newBulkEnv(t *testing.T) *bulkEnv {
	t.Helper()
	pool := handlerTestPool(t)
	e := &bulkEnv{pool: pool, org: uuid.New(), user: uuid.New(), team: uuid.New(), domain: uuid.New(), inbox: uuid.New()}
	other := uuid.New()
	short := e.org.String()[:8]
	dname := "bh-" + short + ".example.com"
	assign := uuid.New()
	hExec(t, pool, `INSERT INTO organizations (id, name, slug, settings) VALUES ($1,$2,$3,'{}'::jsonb)`, e.org, "Org "+short, "bh-"+short)
	for _, u := range []uuid.UUID{e.user, other} {
		hExec(t, pool, `INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,'U',true)`, u, "bh-"+u.String()[:10]+"@corp.com")
		hExec(t, pool, `INSERT INTO org_memberships (id, user_id, org_id, role) VALUES ($1,$2,$3,'member')`, uuid.New(), u, e.org)
	}
	hExec(t, pool, `INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,'Team',$3,'{}'::jsonb)`, e.team, e.org, "bh-t-"+short)
	for _, u := range []uuid.UUID{e.user, other} {
		hExec(t, pool, `INSERT INTO team_memberships (id, user_id, team_id, role) VALUES ($1,$2,$3,'member')`, uuid.New(), u, e.team)
	}
	hExec(t, pool, `INSERT INTO domains (id, org_id, domain_name, mx_verified, txt_verified) VALUES ($1,$2,$3,true,true)`, e.domain, e.org, dname)
	hExec(t, pool, `INSERT INTO domain_assignments (id, team_id, domain_id, access_level, settings) VALUES ($1,$2,$3,'full','{}'::jsonb)`, assign, e.team, e.domain)
	e.address = "box-" + short + "@" + dname
	hExec(t, pool, `INSERT INTO inboxes (id, domain_assignment_id, domain_id, created_by, address, full_address, is_active, expires_at)
	                VALUES ($1,$2,$3,$4,$5,$6,TRUE,$7)`, e.inbox, assign, e.domain, e.user, "box-"+short, e.address, time.Now().Add(time.Hour))
	e.otherUserInbx = uuid.New()
	hExec(t, pool, `INSERT INTO inboxes (id, domain_assignment_id, domain_id, created_by, address, full_address, is_active, expires_at)
	                VALUES ($1,$2,$3,$4,$5,$6,TRUE,$7)`, e.otherUserInbx, assign, e.domain, other, "other-"+short, "other-"+short+"@"+dname, time.Now().Add(time.Hour))
	for i := range 3 {
		id := uuid.New()
		hExec(t, pool, `INSERT INTO emails (id, inbox_id, from_address, to_address, subject, body_text, raw_headers, has_attachments, received_at, expires_at)
		                VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
			id, e.inbox, fmt.Sprintf("s%d@sender.example", i), e.address, fmt.Sprintf("Order %d shipped", i),
			fmt.Sprintf("Tracking number TRK-%d-50%% done", i), map[string]string{"From": fmt.Sprintf("Shop %d <s%d@sender.example>", i, i)},
			i == 0, time.Now().Add(-time.Duration(i)*time.Hour), time.Now().Add(time.Hour))
		e.emails = append(e.emails, id)
	}

	cache, err := rbac.NewPermissionCache(context.Background(), roleSource{postgres.NewRoleRepo(pool)})
	if err != nil {
		t.Fatal(err)
	}
	checker := rbac.NewChecker(postgres.NewOrgRepo(pool), postgres.NewTeamRepo(pool), cache)
	e.checker = checker
	inboxRepo := postgres.NewInboxRepo(pool)
	e.inboxSvc = service.NewInboxService(pool, inboxRepo, nopInboxKeys{}, postgres.NewDomainAssignmentRepo(pool),
		postgres.NewDomainRepo(pool), postgres.NewOrgRepo(pool), postgres.NewTeamRepo(pool), nil,
		&config.Config{Defaults: config.DefaultsConfig{DefaultInboxTTL: 10 * time.Minute, MaxInboxTTL: 24 * time.Hour}})
	e.inboxSvc.SetTeamPermissionChecker(checker)
	e.emailSvc = service.NewEmailService(postgres.NewEmailRepo(pool), inboxRepo, nil, nil)
	e.emailSvc.SetTeamPermissionChecker(checker)

	bh := NewBulkHandler(e.inboxSvc, e.emailSvc)
	ih := NewInboxHandler(e.inboxSvc)
	eh := NewEmailHandler(e.emailSvc, nil, e.inboxSvc)
	r := chi.NewRouter()
	r.Post("/inboxes/bulk", bh.BulkInboxes)
	r.Post("/emails/bulk", bh.BulkEmails)
	r.Get("/inboxes", ih.ListMyInboxes)
	r.Get("/inboxes/{inboxId}/emails", eh.ListEmails)
	assignSvc := service.NewDomainAssignmentService(pool, postgres.NewDomainAssignmentRepo(pool), postgres.NewDomainRepo(pool),
		postgres.NewOrgRepo(pool), postgres.NewTeamRepo(pool), inboxRepo, nopInboxKeys{}, config.DefaultsConfig{})
	ah := NewDomainAssignmentHandler(assignSvc, inboxRepo, nil)
	r.Post("/orgs/{orgId}/domains/bulk-assign", ah.BulkAssign)
	r.Post("/orgs/{orgId}/domains/bulk-unassign", ah.BulkUnassign)
	e.router = r
	return e
}

func (e *bulkEnv) do(t *testing.T, uc *auth.UserContext, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, uc))
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, req)
	return w
}

func (e *bulkEnv) session() *auth.UserContext {
	return &auth.UserContext{UserID: e.user, AuthMethod: auth.AuthMethodJWT}
}

func idsJSON(ids ...uuid.UUID) string {
	b, _ := json.Marshal(ids)
	return string(b)
}

// Malformed or oversized bulk requests are 400 and change nothing.
func TestBulkHandler_RejectsBadRequests(t *testing.T) {
	e := newBulkEnv(t)
	many := make([]uuid.UUID, 0, 101)
	for range 101 {
		many = append(many, uuid.New())
	}
	cases := []struct{ path, body, want string }{
		{"/emails/bulk", `not json`, "invalid request body"},
		{"/emails/bulk", `{"action":"delete","ids":[]}`, "ids is required"},
		{"/emails/bulk", `{"action":"delete","ids":["nope"]}`, "invalid request body"},
		{"/emails/bulk", `{"action":"delete","ids":` + idsJSON(many...) + `}`, "at most 100"},
		{"/emails/bulk", `{"action":"archive","ids":` + idsJSON(e.emails[0]) + `}`, "invalid action"},
		{"/inboxes/bulk", `{"action":"rename","ids":` + idsJSON(e.inbox) + `}`, "invalid action"},
		{"/inboxes/bulk", `{"action":"delete","ids":` + idsJSON(many...) + `}`, "at most 100"},
		{"/inboxes/bulk", `{"action":"extend","ids":` + idsJSON(e.inbox) + `,"duration":"later"}`, "invalid duration"},
		{"/emails/bulk", `{"action":"delete","ids":["` + uuid.Nil.String() + `"]}`, "invalid id"},
	}
	for _, c := range cases {
		w := e.do(t, e.session(), http.MethodPost, c.path, c.body)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s %s: %d %s, want 400 %q", c.path, c.body[:min(len(c.body), 40)], w.Code, w.Body.String(), c.want)
		}
	}
	var n int
	_ = e.pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM emails WHERE inbox_id = $1`, e.inbox).Scan(&n)
	if n != 3 {
		t.Fatalf("emails left: %d", n)
	}
}

// An API key needs the scope of the action it asks for.
func TestBulkHandler_APIKeyScopes(t *testing.T) {
	e := newBulkEnv(t)
	key := &auth.UserContext{UserID: e.user, AuthMethod: auth.AuthMethodAPIKey, APIKeyTeamID: e.team,
		APIKeyScopes: []string{"team.inboxes.view", "team.emails.view"}}
	for _, c := range []struct{ path, body string }{
		{"/emails/bulk", `{"action":"delete","ids":` + idsJSON(e.emails[0]) + `}`},
		{"/inboxes/bulk", `{"action":"delete","ids":` + idsJSON(e.inbox) + `}`},
		{"/inboxes/bulk", `{"action":"mark_read","ids":` + idsJSON(e.inbox) + `}`},
	} {
		if w := e.do(t, key, http.MethodPost, c.path, c.body); w.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d, want 403", c.path, c.body, w.Code)
		}
	}
}

// A bulk delete audits each email like the single delete, under the inbox's
// org and with bulk: true, and reports every id; the real recorder writes the
// rows.
func TestBulkHandler_EmailDeleteAudited(t *testing.T) {
	e := newBulkEnv(t)
	cap := installCapture(t)
	unknown := uuid.New()
	w := e.do(t, e.session(), http.MethodPost, "/emails/bulk",
		`{"action":"delete","ids":`+idsJSON(e.emails[0], e.emails[1], unknown)+`}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var res domain.BulkResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.OK != 2 || res.NotFound != 1 || res.Results[2].ID != unknown || res.Results[2].Status != domain.BulkNotFound {
		t.Fatalf("result: %+v", res)
	}
	if cap.count("email.deleted") != 2 {
		t.Fatalf("audited %d email.deleted, want 2", cap.count("email.deleted"))
	}
	entry := cap.find("email.deleted")
	if entry.meta["bulk"] != true || entry.meta["inbox_address"] != e.address || entry.resourceName != e.address || entry.meta["subject"] != nil {
		t.Fatalf("audit entry: %+v", entry)
	}

	// The same through the real recorder lands in audit_logs, without the
	// subject.
	Audit = audit.NewRecorder(service.NewAuditService(postgres.NewAuditRepo(e.pool)))
	w = e.do(t, e.session(), http.MethodPost, "/emails/bulk", `{"action":"mark_read","ids":`+idsJSON(e.emails[2])+`}`)
	if w.Code != http.StatusOK {
		t.Fatalf("mark_read: %d", w.Code)
	}
	w = e.do(t, e.session(), http.MethodPost, "/inboxes/bulk", `{"action":"delete","ids":`+idsJSON(e.inbox, e.otherUserInbx)+`}`)
	if w.Code != http.StatusOK {
		t.Fatalf("inbox delete: %d", w.Code)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || res.OK != 1 || res.NotFound != 1 {
		t.Fatalf("inbox delete result: %+v %v", res, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		var marked, deleted int
		_ = e.pool.QueryRow(context.Background(),
			`SELECT COUNT(*) FILTER (WHERE action = 'email.bulk_marked' AND metadata->>'bulk' = 'true' AND (metadata->>'count')::int = 1),
			        COUNT(*) FILTER (WHERE action = 'inbox.deleted' AND resource_id = $2 AND metadata->>'bulk' = 'true')
			   FROM audit_logs WHERE org_id = $1`, e.org, e.inbox).Scan(&marked, &deleted)
		if marked == 1 && deleted == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("audit_logs: bulk_marked=%d inbox.deleted=%d", marked, deleted)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// The list endpoints read their filters from the query string and reject
// values they do not understand.
func TestBulkHandler_ListFilters(t *testing.T) {
	e := newBulkEnv(t)
	type page struct {
		Data  []domain.EmailSummary `json:"data"`
		Total int                   `json:"total"`
	}
	get := func(path string) (int, page) {
		w := e.do(t, e.session(), http.MethodGet, path, "")
		var p page
		_ = json.Unmarshal(w.Body.Bytes(), &p)
		return w.Code, p
	}
	base := "/inboxes/" + e.inbox.String() + "/emails"
	for _, c := range []struct {
		query string
		total int
	}{
		{"", 3},
		{"?q=order+1", 1},
		{"?q=50%25", 3},  // literal % in the body of all three
		{"?q=TRK-2", 1},  // body
		{"?q=shop+2", 1}, // From display name
		{"?has_attachments=true", 1},
		{"?read=false", 3},
		{"?read=true", 0},
		{"?received_from=" + time.Now().Add(-90*time.Minute).UTC().Format(time.RFC3339), 2},
		{"?received_before=" + time.Now().Add(-90*time.Minute).UTC().Format(time.RFC3339), 1},
		{"?sort=oldest&q=order", 3},
	} {
		code, p := get(base + c.query)
		if code != http.StatusOK || p.Total != c.total {
			t.Errorf("%s: %d total %d, want %d", c.query, code, p.Total, c.total)
		}
	}
	_, p := get(base + "?sort=oldest")
	if len(p.Data) != 3 || p.Data[0].ID != e.emails[2] || p.Data[0].FromName != "Shop 2" {
		t.Fatalf("oldest first: %+v", p.Data)
	}
	for _, bad := range []string{"?read=maybe", "?has_attachments=2", "?received_from=yesterday", "?sort=size", "?q=" + strings.Repeat("a", 201)} {
		if code, _ := get(base + bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", bad, code)
		}
	}
	for _, c := range []struct {
		query string
		code  int
	}{
		{"?status=expiring", 200}, {"?status=all&sort=last_email_desc&has_unread=true", 200},
		{"?domain_id=" + e.domain.String(), 200}, {"?team_id=" + e.team.String(), 200},
		{"?status=gone", 400}, {"?sort=name", 400}, {"?domain_id=x", 400}, {"?has_unread=yes", 400},
	} {
		w := e.do(t, e.session(), http.MethodGet, "/inboxes"+c.query, "")
		if w.Code != c.code {
			t.Errorf("/inboxes%s: %d, want %d (%s)", c.query, w.Code, c.code, w.Body.String())
		}
	}
	w := e.do(t, e.session(), http.MethodGet, "/inboxes?has_unread=true&domain_id="+e.domain.String(), "")
	var ib struct {
		Data []domain.Inbox `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &ib)
	if len(ib.Data) != 1 || ib.Data[0].ID != e.inbox || ib.Data[0].UnreadCount != 3 || ib.Data[0].LastEmailAt == nil {
		t.Fatalf("inbox list: %s", w.Body.String())
	}
}

// Bulk domain assignment needs org.domains.manage, validates its body and
// audits each change like the single routes.
func TestBulkHandler_DomainAssign(t *testing.T) {
	e := newBulkEnv(t)
	prev := RBAC
	RBAC = e.checker
	t.Cleanup(func() { RBAC = prev })
	cap := installCapture(t)
	admin := uuid.New()
	hExec(t, e.pool, `INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,'A',true)`, admin, "bha-"+admin.String()[:10]+"@corp.com")
	hExec(t, e.pool, `INSERT INTO org_memberships (id, user_id, org_id, role) VALUES ($1,$2,$3,'admin')`, uuid.New(), admin, e.org)
	team2 := uuid.New()
	hExec(t, e.pool, `INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,'Second',$3,'{}'::jsonb)`, team2, e.org, "bh2-"+team2.String()[:8])
	asAdmin := &auth.UserContext{UserID: admin, AuthMethod: auth.AuthMethodJWT}
	path := "/orgs/" + e.org.String() + "/domains/"

	body := `{"team_id":"` + team2.String() + `","domain_ids":` + idsJSON(e.domain, uuid.New()) + `}`
	if w := e.do(t, e.session(), http.MethodPost, path+"bulk-assign", body); w.Code != http.StatusForbidden {
		t.Fatalf("member: %d, want 403", w.Code)
	}
	many := make([]uuid.UUID, 51)
	for i := range many {
		many[i] = uuid.New()
	}
	for _, bad := range []string{`{"domain_ids":` + idsJSON(e.domain) + `}`, `{"team_id":"` + team2.String() + `","domain_ids":[]}`,
		`{"team_id":"` + team2.String() + `","domain_ids":` + idsJSON(many...) + `}`} {
		if w := e.do(t, asAdmin, http.MethodPost, path+"bulk-assign", bad); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", bad, w.Code)
		}
	}
	w := e.do(t, asAdmin, http.MethodPost, path+"bulk-assign", body)
	var res domain.BulkResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code != 200 || res.OK != 1 || res.NotFound != 1 {
		t.Fatalf("assign: %d %s", w.Code, w.Body.String())
	}
	if a := cap.find("domain.assigned"); a == nil || a.meta["bulk"] != true || a.meta["team_id"] != team2.String() {
		t.Fatalf("audit: %+v", a)
	}
	w = e.do(t, asAdmin, http.MethodPost, path+"bulk-unassign", `{"team_id":"`+team2.String()+`","domain_ids":`+idsJSON(e.domain)+`}`)
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || res.OK != 1 {
		t.Fatalf("unassign: %d %s", w.Code, w.Body.String())
	}
	if cap.count("domain.unassigned") != 1 {
		t.Fatal("unassign not audited")
	}
}
