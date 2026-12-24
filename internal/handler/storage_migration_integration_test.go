package handler

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
	appcrypto "github.com/amjaradat01/burnerbyte/internal/crypto"
	mw "github.com/amjaradat01/burnerbyte/internal/middleware"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
	"github.com/amjaradat01/burnerbyte/internal/storage"
	"github.com/amjaradat01/burnerbyte/internal/worker"
)

// recordingAuditor captures the audit entries the move worker records.
type recordingAuditor struct {
	mu      sync.Mutex
	actions []string
}

func (a *recordingAuditor) Record(_ context.Context, _ uuid.UUID, _ *uuid.UUID, action, _ string, _ uuid.UUID, _ any, _ string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.actions = append(a.actions, action)
}

func (a *recordingAuditor) has(action string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, x := range a.actions {
		if x == action {
			return true
		}
	}
	return false
}

type moveRig struct {
	*storageRig
	svc      *service.StorageMigrationService
	mgr      *storage.Manager
	repo     *postgres.StorageMigrationRepo
	auditor  *recordingAuditor
	inboxID  uuid.UUID
	orgID    uuid.UUID
	jobs     []uuid.UUID
	jobsMu   sync.Mutex
	stopWork func()
}

func newMoveRig(t *testing.T) *moveRig {
	t.Helper()
	rig := newStorageRig(t)
	ctx := context.Background()
	if _, err := rig.pool.Exec(ctx, `UPDATE storage_migration_jobs SET state = 'cancelled', finished_at = NOW()
	  WHERE state IN ('queued', 'running', 'paused', 'cancelling')`); err != nil {
		t.Fatal(err)
	}
	enc, err := appcrypto.NewEncryptor(testEncryptionKey)
	if err != nil {
		t.Fatal(err)
	}
	src := service.NewStorageProviderSource(postgres.NewStorageProviderRepo(rig.pool, enc), func() config.MinIOConfig { return config.MinIOConfig{} }, t.TempDir())
	mgr := storage.NewManager(src, nil)
	repo := postgres.NewStorageMigrationRepo(rig.pool)
	svc := service.NewStorageMigrationService(repo, postgres.NewStorageInventoryRepo(rig.pool), rig.svc, mgr, 2)
	auditor := &recordingAuditor{}
	svc.SetAuditor(auditor)
	adminH := NewStorageAdminHandler(rig.svc, postgres.NewUserRepo(rig.pool), rig.identity, 5*time.Minute)
	r := chi.NewRouter()
	r.Use(auth.RequireSystemAdmin)
	rl := mw.NewRateLimiter(config.RateLimitConfig{})
	adminH.Routes(r, rl)
	NewStorageMigrationHandler(svc, adminH).Routes(r, rl)
	rig.router = r
	m := &moveRig{storageRig: rig, svc: svc, mgr: mgr, repo: repo, auditor: auditor}

	tag := uuid.NewString()[:8]
	var teamID, domainID, assignID uuid.UUID
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(rig.pool.QueryRow(ctx, `INSERT INTO organizations (name, slug) VALUES ($1, $1) RETURNING id`, "Move org "+tag).Scan(&m.orgID))
	must(rig.pool.QueryRow(ctx, `INSERT INTO teams (org_id, name, slug) VALUES ($1, 'T', 't') RETURNING id`, m.orgID).Scan(&teamID))
	must(rig.pool.QueryRow(ctx, `INSERT INTO domains (org_id, domain_name) VALUES ($1, $2) RETURNING id`, m.orgID, "mv"+tag+".test").Scan(&domainID))
	must(rig.pool.QueryRow(ctx, `INSERT INTO domain_assignments (team_id, domain_id, access_level) VALUES ($1, $2, 'full') RETURNING id`, teamID, domainID).Scan(&assignID))
	must(rig.pool.QueryRow(ctx, `INSERT INTO inboxes (domain_assignment_id, domain_id, address, full_address, expires_at)
	  VALUES ($1, $2, 'box', $3, NOW() + interval '1 day') RETURNING id`, assignID, domainID, "box@mv"+tag+".test").Scan(&m.inboxID))
	t.Cleanup(func() {
		if m.stopWork != nil {
			m.stopWork()
		}
		ctx := context.Background()
		_, _ = rig.pool.Exec(ctx, `DELETE FROM emails WHERE inbox_id = $1`, m.inboxID)
		_, _ = rig.pool.Exec(ctx, `DELETE FROM inboxes WHERE id = $1`, m.inboxID)
		_, _ = rig.pool.Exec(ctx, `DELETE FROM domain_assignments WHERE id = $1`, assignID)
		_, _ = rig.pool.Exec(ctx, `DELETE FROM domains WHERE id = $1`, domainID)
		_, _ = rig.pool.Exec(ctx, `DELETE FROM teams WHERE id = $1`, teamID)
		_, _ = rig.pool.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, m.orgID)
		m.jobsMu.Lock()
		_, _ = rig.pool.Exec(ctx, `DELETE FROM storage_migration_jobs WHERE id = ANY($1)`, m.jobs)
		m.jobsMu.Unlock()
	})
	return m
}

func (m *moveRig) track(id string) {
	m.jobsMu.Lock()
	defer m.jobsMu.Unlock()
	m.jobs = append(m.jobs, uuid.MustParse(id))
}

// addProvider adds a local-disk provider through the API and loads it.
func (m *moveRig) addProvider(name string) (uuid.UUID, string) {
	m.t.Helper()
	name = name + " " + uuid.NewString()[:6]
	body := expect(m.t, m.do(m.owner, http.MethodPost, "/admin/storage/providers", withPassword(localProvider(m.t, name), m.owner.password)), http.StatusCreated, "")
	p := body["provider"].(map[string]any)
	if err := m.mgr.Reload(context.Background()); err != nil {
		m.t.Fatal(err)
	}
	return uuid.MustParse(p["id"].(string)), name
}

// addFile stores a file on pid with its email and attachment rows.
func (m *moveRig) addFile(pid uuid.UUID, filename, contentType string, size int, subject string) uuid.UUID {
	m.t.Helper()
	ctx := context.Background()
	var emailID uuid.UUID
	if err := m.pool.QueryRow(ctx, `INSERT INTO emails (inbox_id, from_address, to_address, subject, body_text, has_attachments, expires_at)
	  VALUES ($1, 'alice@example.com', 'box@example.test', $2, 'secret body text', TRUE, NOW() + interval '1 day') RETURNING id`, m.inboxID, subject).Scan(&emailID); err != nil {
		m.t.Fatal(err)
	}
	id := uuid.New()
	key := fmt.Sprintf("attachments/%s/%s/%s", emailID, id, filename)
	p, err := m.mgr.Provider(pid)
	if err != nil {
		m.t.Fatal(err)
	}
	if err := p.Put(ctx, key, bytes.NewReader(bytes.Repeat([]byte("x"), size)), int64(size), contentType); err != nil {
		m.t.Fatal(err)
	}
	if _, err := m.pool.Exec(ctx, `INSERT INTO attachments (id, email_id, filename, content_type, size_bytes, storage_key, provider_id)
	  VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, emailID, filename, contentType, size, key, pid); err != nil {
		m.t.Fatal(err)
	}
	return id
}

func (m *moveRig) getJSON(u rigUser, path string, want int) map[string]any {
	m.t.Helper()
	return expect(m.t, m.do(u, http.MethodGet, path, nil), want, "")
}

func entryIDs(body map[string]any) []string {
	var out []string
	list, _ := body["entries"].([]any)
	for _, e := range list {
		out = append(out, e.(map[string]any)["id"].(string))
	}
	return out
}

func TestIntegration_StorageMigration_API(t *testing.T) {
	m := newMoveRig(t)
	cap := installCapture(t)
	a, _ := m.addProvider("Old disk")
	b, bName := m.addProvider("New disk")
	m.mail.take()

	report := m.addFile(a, "report.pdf", "application/pdf", 3000, "Quarterly report")
	photo := m.addFile(a, "photo.png", "image/png", 5000, "Holiday")
	notes := m.addFile(a, "notes.txt", "text/plain; charset=utf-8", 1000, "Notes")
	archive := m.addFile(a, "logs.zip", "application/zip", 7000, "Logs")
	onA := "provider_id=" + a.String()

	t.Run("every system admin reads the stored files; members do not", func(t *testing.T) {
		expect(t, m.do(m.member, http.MethodGet, "/admin/storage/files", nil), http.StatusForbidden, "")
		body := m.getJSON(m.admin, "/admin/storage/files?"+onA, http.StatusOK)
		if ids := entryIDs(body); len(ids) != 4 {
			t.Fatalf("entries: %v", ids)
		}
		e := body["entries"].([]any)[0].(map[string]any)
		for _, k := range []string{"org_id", "org_name", "inbox_id", "inbox_address", "email_subject", "email_sender", "type_group", "kind",
			"filename", "content_type", "size_bytes", "created_at", "provider_id"} {
			if _, ok := e[k]; !ok {
				t.Fatalf("entry without %s: %v", k, e)
			}
		}
		if _, ok := e["body_text"]; ok {
			t.Fatal("an entry carries the email body")
		}
		if e["kind"] != "attachment" || e["org_name"] == "" || e["email_sender"] != "alice@example.com" {
			t.Fatalf("entry: %v", e)
		}
	})

	t.Run("filters, sort, pages and totals", func(t *testing.T) {
		one := func(q string, want ...uuid.UUID) {
			t.Helper()
			got := entryIDs(m.getJSON(m.admin, "/admin/storage/files?"+onA+"&"+q, http.StatusOK))
			if len(got) != len(want) {
				t.Fatalf("%s: %v, want %v", q, got, want)
			}
			for i := range want {
				if got[i] != want[i].String() {
					t.Fatalf("%s: %v, want %v", q, got, want)
				}
			}
		}
		one("type=image", photo)
		one("type=text", notes)
		one("type=archive,pdf&sort=size_desc", archive, report)
		one("content_type=text/plain", notes)
		one("q=PHOTO", photo)
		one("min_size=4000&sort=size_asc", photo, archive)
		one("max_size=1000", notes)
		one("org_id="+m.orgID.String()+"&inbox_id="+m.inboxID.String()+"&sort=size_desc", archive, photo, report, notes)
		one("older_than_days=1")
		one("newer_than_days=1&sort=size_asc", notes, report, photo, archive)
		one("created_from="+url.QueryEscape(time.Now().Add(-time.Hour).Format(time.RFC3339))+"&sort=size_asc", notes, report, photo, archive)
		one("created_to=" + time.Now().Add(-48*time.Hour).Format("2006-01-02"))

		// Keyset pages: two pages of two, no repeats, then the end.
		p1 := m.getJSON(m.admin, "/admin/storage/files?"+onA+"&sort=size_desc&limit=2", http.StatusOK)
		cur, _ := p1["next_cursor"].(string)
		if cur == "" || len(entryIDs(p1)) != 2 {
			t.Fatalf("page 1: %v", p1)
		}
		p2 := m.getJSON(m.admin, "/admin/storage/files?"+onA+"&sort=size_desc&limit=2&cursor="+url.QueryEscape(cur), http.StatusOK)
		if ids := entryIDs(p2); len(ids) != 2 || ids[0] != report.String() || ids[1] != notes.String() || p2["next_cursor"] != nil {
			t.Fatalf("page 2: %v", p2)
		}
		expect(t, m.do(m.admin, http.MethodGet, "/admin/storage/files?sort=created_desc&cursor="+url.QueryEscape(cur), nil), http.StatusBadRequest, "invalid_migration")
		expect(t, m.do(m.admin, http.MethodGet, "/admin/storage/files?type=bogus", nil), http.StatusBadRequest, "invalid_migration")

		tot := m.getJSON(m.admin, "/admin/storage/files/totals?"+onA, http.StatusOK)
		if tot["count"] != float64(4) || tot["bytes"] != float64(16000) {
			t.Fatalf("totals: %v", tot)
		}
		tot = m.getJSON(m.admin, "/admin/storage/files/totals?"+onA+"&type=image,archive", http.StatusOK)
		if tot["count"] != float64(2) || tot["bytes"] != float64(12000) {
			t.Fatalf("filtered totals: %v", tot)
		}
		orgs := m.getJSON(m.admin, "/admin/storage/files/orgs", http.StatusOK)
		if list, _ := orgs["orgs"].([]any); len(list) == 0 {
			t.Fatalf("orgs: %v", orgs)
		}
		inb := m.getJSON(m.admin, "/admin/storage/files/inboxes?q=box@mv&org_id="+m.orgID.String(), http.StatusOK)
		if list, _ := inb["inboxes"].([]any); len(list) != 1 {
			t.Fatalf("inboxes: %v", inb)
		}
	})

	start := map[string]any{
		"mode": "move", "target_provider_id": b,
		"selection":       map[string]any{"filter": map[string]any{"provider_ids": []uuid.UUID{a}, "type_groups": []string{"image", "pdf", "archive"}}},
		"source_deletion": map[string]any{"mode": "delayed", "days": 7},
		"confirm":         bName,
	}

	t.Run("only the owner starts or controls a move", func(t *testing.T) {
		expect(t, m.do(m.member, http.MethodPost, "/admin/storage/migrations", withPassword(start, m.member.password)), http.StatusForbidden, "")
		expect(t, m.do(m.admin, http.MethodPost, "/admin/storage/migrations", withPassword(start, m.admin.password)), http.StatusForbidden, "not_platform_owner")
		if cap.count("admin.storage_migration_started") != 0 || len(m.mail.take()) != 0 {
			t.Fatal("a refused start was audited or emailed")
		}
	})

	t.Run("start needs the target's name typed back and the owner's password", func(t *testing.T) {
		bad := withPassword(start, m.owner.password)
		bad["confirm"] = "New disk"
		expect(t, m.do(m.owner, http.MethodPost, "/admin/storage/migrations", bad), http.StatusBadRequest, "confirmation_mismatch")
		expect(t, m.do(m.owner, http.MethodPost, "/admin/storage/migrations", start), http.StatusBadRequest, "password_required")
		expect(t, m.do(m.owner, http.MethodPost, "/admin/storage/migrations", withPassword(start, "wrong-password")), http.StatusForbidden, "")
		invalid := withPassword(start, m.owner.password)
		invalid["source_deletion"] = map[string]any{"mode": "delayed"}
		expect(t, m.do(m.owner, http.MethodPost, "/admin/storage/migrations", invalid), http.StatusBadRequest, "invalid_migration")
		if cap.count("admin.storage_migration_started") != 0 || len(m.mail.take()) != 0 {
			t.Fatal("a refused start was audited or emailed")
		}
	})

	var jobID string
	t.Run("start", func(t *testing.T) {
		body := expect(t, m.do(m.owner, http.MethodPost, "/admin/storage/migrations", withPassword(start, m.owner.password)), http.StatusCreated, "")
		job := body["migration"].(map[string]any)
		jobID = job["id"].(string)
		m.track(jobID)
		if job["state"] != "queued" || job["selection_kind"] != "filter" || job["source_deletion"] != "delayed" || job["target_provider_name"] != bName {
			t.Fatalf("job: %v", job)
		}
		if test, _ := body["test"].(map[string]any); test["ok"] != true {
			t.Fatalf("target test: %v", body["test"])
		}
		if a := cap.find("admin.storage_migration_started"); a == nil || a.resourceName != bName || a.meta["job_id"] != jobID {
			t.Fatalf("audit: %+v", a)
		}
		mails := m.mail.take()
		if len(mails) != 1 || mails[0].to != m.owner.email || mails[0].template != "storage_migration.html" || mails[0].data["Action"] != "started" {
			t.Fatalf("alert: %+v", mails)
		}
		expect(t, m.do(m.owner, http.MethodPost, "/admin/storage/migrations", withPassword(start, m.owner.password)), http.StatusConflict, "migration_active")
		list := m.getJSON(m.admin, "/admin/storage/migrations", http.StatusOK)
		if act, _ := list["active"].(map[string]any); act["id"] != jobID {
			t.Fatalf("active: %v", list["active"])
		}
	})

	t.Run("progress answers 304 while unchanged", func(t *testing.T) {
		rec := m.do(m.admin, http.MethodGet, "/admin/storage/migrations/"+jobID, nil)
		etag := rec.Header().Get("ETag")
		if rec.Code != http.StatusOK || etag == "" {
			t.Fatalf("%d %q", rec.Code, etag)
		}
		r2 := doWithHeader(m.storageRig, m.admin, http.MethodGet, "/admin/storage/migrations/"+jobID, "If-None-Match", etag)
		if r2.Code != http.StatusNotModified {
			t.Fatalf("revalidation: %d", r2.Code)
		}
	})

	control := func(u rigUser, action, confirm string, status int, code string) map[string]any {
		t.Helper()
		return expect(t, m.do(u, http.MethodPost, "/admin/storage/migrations/"+jobID+"/"+action,
			map[string]any{"confirm": confirm, "password": u.password}), status, code)
	}

	t.Run("pause and resume, each re-verified, confirmed, audited and emailed", func(t *testing.T) {
		control(m.admin, "pause", "pause", http.StatusForbidden, "not_platform_owner")
		control(m.owner, "pause", "stop", http.StatusBadRequest, "confirmation_mismatch")
		expect(t, m.do(m.owner, http.MethodPost, "/admin/storage/migrations/"+jobID+"/pause", map[string]any{"confirm": "pause"}), http.StatusBadRequest, "password_required")
		body := control(m.owner, "pause", "PAUSE", http.StatusOK, "")
		if body["migration"].(map[string]any)["state"] != "paused" {
			t.Fatalf("pause: %v", body)
		}
		control(m.owner, "pause", "pause", http.StatusConflict, "migration_state")
		body = control(m.owner, "resume", "resume", http.StatusOK, "")
		if body["migration"].(map[string]any)["state"] != "queued" {
			t.Fatalf("resume: %v", body)
		}
		if cap.count("admin.storage_migration_paused") != 1 || cap.count("admin.storage_migration_resumed") != 1 {
			t.Fatal("pause/resume not audited")
		}
		mails := m.mail.take()
		if len(mails) != 2 || mails[0].data["Action"] != "paused" || mails[1].data["Action"] != "resumed" {
			t.Fatalf("alerts: %+v", mails)
		}
		control(m.owner, "explode", "explode", http.StatusNotFound, "")
	})

	t.Run("the worker moves the files and reports the outcome", func(t *testing.T) {
		r := worker.NewStorageMigrationRunner(m.repo, m.mgr, m.svc, worker.StorageMigrationConfig{PollInterval: 30 * time.Millisecond})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); r.Run(ctx) }()
		m.stopWork = func() { cancel(); <-done }
		deadline := time.Now().Add(30 * time.Second)
		var job map[string]any
		for time.Now().Before(deadline) {
			job = m.getJSON(m.admin, "/admin/storage/migrations/"+jobID, http.StatusOK)["job"].(map[string]any)
			if job["state"] == "completed" {
				break
			}
			time.Sleep(30 * time.Millisecond)
		}
		m.stopWork()
		m.stopWork = nil
		if job["state"] != "completed" || job["moved_items"] != float64(3) || job["moved_bytes"] != float64(15000) {
			t.Fatalf("job: %v", job)
		}
		// notes.txt did not match the type filter and stays.
		files := m.getJSON(m.admin, "/admin/storage/files?provider_id="+b.String(), http.StatusOK)
		if len(entryIDs(files)) != 3 {
			t.Fatalf("on the target: %v", files)
		}
		if ids := entryIDs(m.getJSON(m.admin, "/admin/storage/files?"+onA, http.StatusOK)); len(ids) != 1 || ids[0] != notes.String() {
			t.Fatalf("left on the source: %v", ids)
		}
		if !m.auditor.has("admin.storage_migration_finished") {
			t.Fatal("finish not audited")
		}
		mails := m.mail.take()
		if len(mails) != 1 || mails[0].data["Action"] != "completed" || mails[0].template != "storage_migration.html" {
			t.Fatalf("finish alert: %+v", mails)
		}
		items := m.getJSON(m.admin, "/admin/storage/migrations/"+jobID+"/items?state=moved", http.StatusOK)
		if list, _ := items["items"].([]any); len(list) != 3 || list[0].(map[string]any)["checksum_sha256"] == "" {
			t.Fatalf("moved items: %v", items)
		}
		expect(t, m.do(m.admin, http.MethodGet, "/admin/storage/migrations/"+jobID+"/items?state=bogus", nil), http.StatusBadRequest, "invalid_migration")
		control(m.owner, "retry", "retry", http.StatusConflict, "migration_state")
	})

	t.Run("new files only switches the active provider and moves nothing", func(t *testing.T) {
		body := expect(t, m.do(m.owner, http.MethodPost, "/admin/storage/migrations", map[string]any{
			"mode": "new_files_only", "target_provider_id": b, "confirm": bName, "password": m.owner.password,
		}), http.StatusCreated, "")
		job := body["migration"].(map[string]any)
		m.track(job["id"].(string))
		if job["mode"] != "new_files_only" || job["state"] != "completed" || job["activated_target"] != true || job["total_items"] != float64(0) {
			t.Fatalf("job: %v", job)
		}
		var active uuid.UUID
		_ = m.pool.QueryRow(context.Background(), `SELECT id FROM storage_providers WHERE is_active`).Scan(&active)
		if active != b {
			t.Fatalf("active provider: %s", active)
		}
		if cap.count("admin.storage_migration_new_files_only") != 1 || cap.count("admin.storage_provider_activated") != 1 {
			t.Fatal("not audited")
		}
		// The same activation entry and email as Activate on the providers
		// list, and no move email: nothing moves.
		act := cap.find("admin.storage_provider_activated")
		if act.resourceID != b || act.meta["previous_active"] == "" || act.meta["previous_active"] == bName ||
			act.meta["via"] != "new_files_only" || act.meta["job_id"] != job["id"] {
			t.Fatalf("activation audit: %+v", act)
		}
		mails := m.mail.take()
		if len(mails) != 1 || mails[0].to != m.owner.email || mails[0].data["Action"] != "activated" {
			t.Fatalf("alerts: %+v", mails)
		}
		if ids := entryIDs(m.getJSON(m.admin, "/admin/storage/files?"+onA, http.StatusOK)); len(ids) != 1 {
			t.Fatal("new files only moved a file")
		}
	})
}

func doWithHeader(rig *storageRig, u rigUser, method, path, key, value string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = "198.51.100.7:4000"
	req.Header.Set(key, value)
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.UserContext{
		UserID: u.id, Email: u.email, IsSystemAdmin: u.systemAdmin, SessionID: u.session, AuthMethod: auth.AuthMethodJWT,
	}))
	rec := httptest.NewRecorder()
	rig.router.ServeHTTP(rec, req)
	return rec
}
