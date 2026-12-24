package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
	appcrypto "github.com/amjaradat01/burnerbyte/internal/crypto"
	mw "github.com/amjaradat01/burnerbyte/internal/middleware"
	"github.com/amjaradat01/burnerbyte/internal/netguard"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
	"github.com/amjaradat01/burnerbyte/internal/storage"
	"github.com/amjaradat01/burnerbyte/internal/testutil/ownertest"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// sentMail is one email a test mailer was asked to send.
type sentMail struct {
	to, subject, template string
	data                  map[string]string
}

// recordingMailer captures the storage alerts instead of sending them.
type recordingMailer struct {
	mu   sync.Mutex
	sent []sentMail
}

func (m *recordingMailer) SendAsync(_, to, subject, templateName string, data any) {
	d, _ := data.(map[string]string)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, sentMail{to: to, subject: subject, template: templateName, data: d})
}

func (m *recordingMailer) take() []sentMail {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.sent
	m.sent = nil
	return out
}

const testEncryptionKey = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"

// newStorageAdminService builds the storage service against the test
// database with the application's real SSRF guard (guard nil) or the one
// given.
func newStorageAdminService(t *testing.T, pool *pgxpool.Pool, cfg *config.Config, guard service.EndpointGuard, ml service.StorageAlertMailer) *service.StorageAdminService {
	t.Helper()
	enc, err := appcrypto.NewEncryptor(testEncryptionKey)
	if err != nil {
		t.Fatal(err)
	}
	repo := postgres.NewStorageProviderRepo(pool, enc)
	if guard == nil {
		g, err := netguard.NewGuard(nil)
		if err != nil {
			t.Fatal(err)
		}
		guard = g
	}
	root := t.TempDir()
	src := service.NewStorageProviderSource(repo, func() config.MinIOConfig { return cfg.MinIO }, root)
	return service.NewStorageAdminService(repo, postgres.NewPlatformOwnerRepo(pool), postgres.NewUserRepo(pool), src, guard, nil, ml)
}

// storageRig is a router with the storage admin endpoints and three signed-in
// accounts: the platform owner, another system admin, and a plain member.
type storageRig struct {
	t        *testing.T
	pool     *pgxpool.Pool
	router   http.Handler
	mail     *recordingMailer
	svc      *service.StorageAdminService
	identity IdentityConfirmer

	owner, admin, member rigUser
}

type rigUser struct {
	id, session     uuid.UUID
	email, password string
	systemAdmin     bool
}

func newStorageRig(t *testing.T) *storageRig {
	t.Helper()
	pool := handlerTestPool(t)
	// The owner and the active provider are global.
	sweeplock.Exclusive(t, pool)
	ownertest.Preserve(t, pool)
	restoreActiveProvider(t, pool)

	cfg := &config.Config{JWT: config.JWTConfig{
		Secret: "test-secret-key-at-least-32-bytes-long!!", AccessTTL: 15 * time.Minute, RefreshTTL: 7 * 24 * time.Hour,
	}}
	cfg.Defaults.AllowRegistration = true
	cfg.Password.BcryptCost = 4
	cfg.Lockout = config.LockoutConfig{MaxAttempts: 50, Duration: 15 * time.Minute}
	cfg.Security.ReauthMaxFailures = 3
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	authSvc := service.NewAuthService(pool, postgres.NewUserRepo(pool), postgres.NewSessionRepo(pool),
		nil, nil, nil, nil, nil, nil, nil,
		auth.NewTokenManager(cfg.JWT), auth.NewLockoutWithPolicy(rdb, cfg.LockoutPolicy), nil, cfg, nil, nil, nil)
	authH := NewAuthHandler(authSvc, nil, cfg, nil)

	rig := &storageRig{t: t, pool: pool, mail: &recordingMailer{}, identity: authSvc}
	rig.svc = newStorageAdminService(t, pool, cfg, nil, rig.mail)
	newUser := func(admin bool) rigUser {
		id, email, password := registerUser(t, authH)
		var sid uuid.UUID
		if err := pool.QueryRow(context.Background(),
			`SELECT id FROM sessions WHERE user_id = $1 AND revoked = FALSE LIMIT 1`, id).Scan(&sid); err != nil {
			t.Fatal(err)
		}
		if admin {
			if _, err := pool.Exec(context.Background(), `UPDATE users SET is_system_admin = TRUE WHERE id = $1`, id); err != nil {
				t.Fatal(err)
			}
		}
		return rigUser{id: id, session: sid, email: email, password: password, systemAdmin: admin}
	}
	rig.owner, rig.admin, rig.member = newUser(true), newUser(true), newUser(false)
	ownertest.Set(t, pool, rig.owner.id)

	h := NewStorageAdminHandler(rig.svc, postgres.NewUserRepo(pool), authSvc, 5*time.Minute)
	r := chi.NewRouter()
	r.Use(auth.RequireSystemAdmin)
	h.Routes(r, mw.NewRateLimiter(config.RateLimitConfig{}))
	rig.router = r
	return rig
}

// restoreActiveProvider puts the provider that is active now back when the
// test ends, and removes the providers the test added.
func restoreActiveProvider(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	var active uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM storage_providers WHERE is_active`).Scan(&active); err != nil {
		t.Fatal(err)
	}
	var existing []uuid.UUID
	rows, err := pool.Query(ctx, `SELECT id FROM storage_providers`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id uuid.UUID
		_ = rows.Scan(&id)
		existing = append(existing, id)
	}
	rows.Close()
	t.Cleanup(func() {
		ctx := context.Background()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Error(err)
			return
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		// Two statements: the unique index allows one active row at any
		// moment, and the deferred trigger checks there is one at commit.
		_, _ = tx.Exec(ctx, `UPDATE storage_providers SET is_active = FALSE WHERE is_active AND id <> $1`, active)
		_, _ = tx.Exec(ctx, `UPDATE storage_providers SET is_active = TRUE WHERE id = $1`, active)
		_, _ = tx.Exec(ctx, `DELETE FROM storage_deletion_queue WHERE provider_id <> ALL($1)`, existing)
		_, _ = tx.Exec(ctx, `DELETE FROM storage_providers WHERE id <> ALL($1)`, existing)
		if err := tx.Commit(ctx); err != nil {
			t.Errorf("restore storage providers: %v", err)
		}
	})
}

func (rig *storageRig) do(u rigUser, method, path string, body any) *httptest.ResponseRecorder {
	rig.t.Helper()
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.RemoteAddr = "198.51.100.7:4000"
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.UserContext{
		UserID: u.id, Email: u.email, IsSystemAdmin: u.systemAdmin, SessionID: u.session, AuthMethod: auth.AuthMethodJWT,
	}))
	rec := httptest.NewRecorder()
	rig.router.ServeHTTP(rec, req)
	return rec
}

func expect(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) map[string]any {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body.String())
	}
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if code != "" && body["code"] != code {
		t.Fatalf("code %v, want %s: %s", body["code"], code, rec.Body.String())
	}
	return body
}

func localProvider(t *testing.T, name string) map[string]any {
	return map[string]any{"kind": "local", "name": name, "config": map[string]any{"path": t.TempDir()}}
}

func withPassword(body map[string]any, password string) map[string]any {
	out := map[string]any{"password": password}
	for k, v := range body {
		out[k] = v
	}
	return out
}

func TestIntegration_StorageAdmin_OwnerOnly(t *testing.T) {
	rig := newStorageRig(t)
	cap := installCapture(t)
	ctx := context.Background()

	t.Run("members cannot read", func(t *testing.T) {
		expect(t, rig.do(rig.member, http.MethodGet, "/admin/storage/providers", nil), http.StatusForbidden, "")
	})

	t.Run("other system admins read but change nothing", func(t *testing.T) {
		body := expect(t, rig.do(rig.admin, http.MethodGet, "/admin/storage/providers", nil), http.StatusOK, "")
		if list, _ := body["providers"].([]any); len(list) == 0 {
			t.Fatalf("no providers listed: %v", body)
		}
		expect(t, rig.do(rig.admin, http.MethodGet, "/admin/storage/usage", nil), http.StatusOK, "")
		owner := expect(t, rig.do(rig.admin, http.MethodGet, "/admin/storage/owner", nil), http.StatusOK, "")
		if owner["you_are_owner"] != false {
			t.Fatalf("owner = %v", owner)
		}
		boot := "/admin/storage/providers/" + postgres.BootstrapStorageProviderID.String()
		for _, c := range []struct {
			method, path string
			body         any
		}{
			{http.MethodPost, "/admin/storage/providers", withPassword(localProvider(t, "A"), rig.admin.password)},
			{http.MethodPost, "/admin/storage/providers/test", localProvider(t, "A")},
			{http.MethodPost, boot + "/test", nil},
			{http.MethodPatch, boot, map[string]any{"name": "Renamed", "password": rig.admin.password}},
			{http.MethodPost, boot + "/activate", map[string]any{"confirm": "x", "password": rig.admin.password}},
			{http.MethodDelete, boot, map[string]any{"confirm": "x", "password": rig.admin.password}},
			{http.MethodPost, "/admin/storage/owner/transfer", map[string]any{"user_id": rig.admin.id, "confirm": rig.admin.email, "password": rig.admin.password}},
		} {
			expect(t, rig.do(rig.admin, c.method, c.path, c.body), http.StatusForbidden, "not_platform_owner")
		}
	})

	var created map[string]any
	t.Run("create re-verifies the owner", func(t *testing.T) {
		in := localProvider(t, "Archive disk "+uuid.NewString()[:6])
		expect(t, rig.do(rig.owner, http.MethodPost, "/admin/storage/providers", in), http.StatusBadRequest, "password_required")
		expect(t, rig.do(rig.owner, http.MethodPost, "/admin/storage/providers", withPassword(in, "wrong-password")), http.StatusForbidden, "")
		if cap.count("admin.storage_provider_created") != 0 || len(rig.mail.take()) != 0 {
			t.Fatal("a refused create was audited or alerted")
		}
		body := expect(t, rig.do(rig.owner, http.MethodPost, "/admin/storage/providers", withPassword(in, rig.owner.password)), http.StatusCreated, "")
		created, _ = body["provider"].(map[string]any)
		test, _ := body["test"].(map[string]any)
		if created["active"] != false || test["ok"] != true {
			t.Fatalf("created %v, test %v", created, test)
		}
		if a := cap.find("admin.storage_provider_created"); a == nil || a.resourceName != in["name"] {
			t.Fatalf("audit: %+v", a)
		}
		mails := rig.mail.take()
		if len(mails) != 1 || mails[0].to != rig.owner.email || mails[0].template != "storage_changed.html" || mails[0].data["Action"] != "added" {
			t.Fatalf("alert: %+v", mails)
		}
	})
	createdID := created["id"].(string)
	createdName := created["name"].(string)

	t.Run("a failing connection test saves nothing", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "not-a-directory")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		in := map[string]any{"kind": "local", "name": "Broken", "config": map[string]any{"path": file}}
		before := countProviders(t, rig.pool)
		body := expect(t, rig.do(rig.owner, http.MethodPost, "/admin/storage/providers", withPassword(in, rig.owner.password)), http.StatusUnprocessableEntity, "storage_test_failed")
		if test, _ := body["test"].(map[string]any); test["ok"] != false {
			t.Fatalf("test result: %v", body)
		}
		if countProviders(t, rig.pool) != before {
			t.Fatal("a provider whose test failed was saved")
		}
		expect(t, rig.do(rig.owner, http.MethodPost, "/admin/storage/providers",
			withPassword(map[string]any{"kind": "local", "name": "Kernel", "config": map[string]any{"path": "/proc/self"}}, rig.owner.password)),
			http.StatusBadRequest, "invalid_settings")
	})

	t.Run("activate needs the name typed back", func(t *testing.T) {
		path := "/admin/storage/providers/" + createdID + "/activate"
		expect(t, rig.do(rig.owner, http.MethodPost, path, map[string]any{"confirm": "wrong", "password": rig.owner.password}), http.StatusBadRequest, "confirmation_mismatch")
		expect(t, rig.do(rig.owner, http.MethodPost, path, map[string]any{"confirm": createdName}), http.StatusBadRequest, "password_required")
		body := expect(t, rig.do(rig.owner, http.MethodPost, path, map[string]any{"confirm": createdName, "password": rig.owner.password}), http.StatusOK, "")
		if p, _ := body["provider"].(map[string]any); p["active"] != true {
			t.Fatalf("not active: %v", body)
		}
		var active string
		_ = rig.pool.QueryRow(ctx, `SELECT id::text FROM storage_providers WHERE is_active`).Scan(&active)
		if active != createdID {
			t.Fatalf("active provider in the database: %s", active)
		}
		if cap.count("admin.storage_provider_activated") != 1 {
			t.Fatal("activation not audited")
		}
		if mails := rig.mail.take(); len(mails) != 1 || mails[0].data["Action"] != "activated" {
			t.Fatalf("alert: %+v", mails)
		}
	})

	t.Run("remove refuses the active provider and one that holds files", func(t *testing.T) {
		path := "/admin/storage/providers/" + createdID
		expect(t, rig.do(rig.owner, http.MethodDelete, path, map[string]any{"confirm": createdName, "password": rig.owner.password}), http.StatusConflict, "provider_active")
		// Back to the bootstrap provider; then a file waiting for deletion
		// on the created one still blocks its removal, with the count.
		var bootName string
		_ = rig.pool.QueryRow(ctx, `SELECT name FROM storage_providers WHERE id = $1`, postgres.BootstrapStorageProviderID).Scan(&bootName)
		expect(t, rig.do(rig.owner, http.MethodPost, "/admin/storage/providers/"+postgres.BootstrapStorageProviderID.String()+"/activate",
			map[string]any{"confirm": bootName, "password": rig.owner.password}), http.StatusOK, "")
		if _, err := rig.pool.Exec(ctx, `INSERT INTO storage_deletion_queue (provider_id, storage_key) VALUES ($1, 'attachments/x/y/z')`, createdID); err != nil {
			t.Fatal(err)
		}
		body := expect(t, rig.do(rig.owner, http.MethodDelete, path, map[string]any{"confirm": createdName, "password": rig.owner.password}), http.StatusConflict, "provider_in_use")
		if body["pending_deletion"] != float64(1) {
			t.Fatalf("counts: %v", body)
		}
		if _, err := rig.pool.Exec(ctx, `DELETE FROM storage_deletion_queue WHERE provider_id = $1`, createdID); err != nil {
			t.Fatal(err)
		}
		rig.mail.take()
		expect(t, rig.do(rig.owner, http.MethodDelete, path, map[string]any{"confirm": "nope", "password": rig.owner.password}), http.StatusBadRequest, "confirmation_mismatch")
		if rec := rig.do(rig.owner, http.MethodDelete, path, map[string]any{"confirm": createdName, "password": rig.owner.password}); rec.Code != http.StatusNoContent {
			t.Fatalf("remove: %d %s", rec.Code, rec.Body.String())
		}
		if cap.count("admin.storage_provider_removed") != 1 {
			t.Fatal("removal not audited")
		}
		if mails := rig.mail.take(); len(mails) != 1 || mails[0].data["Action"] != "removed" {
			t.Fatalf("alert: %+v", mails)
		}
		expect(t, rig.do(rig.owner, http.MethodGet, path, nil), http.StatusNotFound, "")
	})

	t.Run("transfer ownership", func(t *testing.T) {
		path := "/admin/storage/owner/transfer"
		expect(t, rig.do(rig.owner, http.MethodPost, path, map[string]any{"user_id": rig.member.id, "confirm": rig.member.email, "password": rig.owner.password}),
			http.StatusBadRequest, "not_system_admin")
		expect(t, rig.do(rig.owner, http.MethodPost, path, map[string]any{"user_id": rig.admin.id, "confirm": "someone@else.test", "password": rig.owner.password}),
			http.StatusBadRequest, "confirmation_mismatch")
		expect(t, rig.do(rig.owner, http.MethodPost, path, map[string]any{"user_id": rig.admin.id, "confirm": rig.admin.email, "password": "wrong-password"}),
			http.StatusForbidden, "")
		rig.mail.take()
		body := expect(t, rig.do(rig.owner, http.MethodPost, path, map[string]any{"user_id": rig.admin.id, "confirm": strings.ToUpper(rig.admin.email), "password": rig.owner.password}),
			http.StatusOK, "")
		if o, _ := body["owner"].(map[string]any); o["user_id"] != rig.admin.id.String() || o["assigned_via"] != "transfer" {
			t.Fatalf("owner after transfer: %v", body)
		}
		a := cap.find("admin.platform_owner_transferred")
		if a == nil || a.meta["previous_owner_id"] != rig.owner.id.String() || a.meta["new_owner_id"] != rig.admin.id.String() {
			t.Fatalf("audit: %+v", a)
		}
		mails := rig.mail.take()
		got := map[string]string{}
		for _, m := range mails {
			if m.template != "owner_transferred.html" {
				t.Fatalf("mail %+v", m)
			}
			got[m.to] = m.data["Role"]
		}
		if len(mails) != 2 || got[rig.owner.email] != "previous" || got[rig.admin.email] != "new" {
			t.Fatalf("transfer emails: %+v", mails)
		}
		// The roles have swapped.
		expect(t, rig.do(rig.owner, http.MethodPost, "/admin/storage/providers/test", localProvider(t, "x")), http.StatusForbidden, "not_platform_owner")
		expect(t, rig.do(rig.admin, http.MethodPost, "/admin/storage/providers/test", localProvider(t, "x")), http.StatusOK, "")
		// The new owner can no longer be demoted or deleted.
		if _, err := rig.pool.Exec(ctx, `UPDATE users SET is_system_admin = FALSE WHERE id = $1`, rig.admin.id); err == nil {
			t.Fatal("the database let the owner be demoted")
		}
	})
}

// Every endpoint a provider connects to is checked against the SSRF guard
// when it is saved or tested: loopback and the cloud metadata service are
// refused, by address and by name, for every kind.
func TestIntegration_StorageAdmin_RefusesInternalEndpoints(t *testing.T) {
	rig := newStorageRig(t)
	before := countProviders(t, rig.pool)
	cases := []map[string]any{
		{"kind": "minio", "name": "m", "config": map[string]any{"endpoint": "127.0.0.1:9000", "bucket": "bbb", "access_key_id": "a"}, "secret": map[string]any{"secret_access_key": "s"}},
		{"kind": "minio", "name": "m", "config": map[string]any{"endpoint": "localhost:9000", "bucket": "bbb", "access_key_id": "a"}, "secret": map[string]any{"secret_access_key": "s"}},
		{"kind": "s3", "name": "s", "config": map[string]any{"endpoint": "http://169.254.169.254", "region": "us-east-1", "bucket": "bbb", "access_key_id": "a"}, "secret": map[string]any{"secret_access_key": "s"}},
		{"kind": "s3", "name": "s", "config": map[string]any{"endpoint": "http://[::1]:9000", "region": "us-east-1", "bucket": "bbb", "access_key_id": "a"}, "secret": map[string]any{"secret_access_key": "s"}},
		{"kind": "r2", "name": "r", "config": map[string]any{"account_id": "0123456789abcdef0123456789abcdef", "endpoint": "http://127.0.0.1:9000", "bucket": "bbb", "access_key_id": "a"}, "secret": map[string]any{"secret_access_key": "s"}},
		{"kind": "azure", "name": "a", "config": map[string]any{"auth_mode": "connection_string", "bucket": "mail"},
			"secret": map[string]any{"connection_string": "AccountName=dev;AccountKey=a2V5;BlobEndpoint=http://169.254.169.254/dev;"}},
		{"kind": "azure", "name": "a", "config": map[string]any{"auth_mode": "shared_key", "account_name": "dev", "endpoint": "http://127.0.0.1:10000/dev", "bucket": "mail"},
			"secret": map[string]any{"account_key": "a2V5"}},
		{"kind": "gcs", "name": "g", "config": map[string]any{"auth_mode": "none", "endpoint": "http://127.0.0.1:4443", "bucket": "bbb"}},
		{"kind": "gcs", "name": "g", "config": map[string]any{"auth_mode": "none", "endpoint": "http://169.254.169.254", "bucket": "bbb"}},
		{"kind": "gcs", "name": "g", "config": map[string]any{"auth_mode": "none", "endpoint": "http://localhost:4443", "bucket": "bbb"}},
	}
	for _, in := range cases {
		expect(t, rig.do(rig.owner, http.MethodPost, "/admin/storage/providers/test", in), http.StatusBadRequest, "endpoint_blocked")
		expect(t, rig.do(rig.owner, http.MethodPost, "/admin/storage/providers", withPassword(in, rig.owner.password)), http.StatusBadRequest, "endpoint_blocked")
	}
	if countProviders(t, rig.pool) != before {
		t.Fatal("a provider with an internal endpoint was saved")
	}
}

// Credentials are stored encrypted and never come back: the API shows only
// which secret fields are set.
func TestIntegration_StorageAdmin_SecretsNeverReturned(t *testing.T) {
	rig := newStorageRig(t)
	ctx := context.Background()
	const secret = "wJalrXUtnFEMI-K7MDENG-bPxRfiCYEXAMPLEKEY"
	const sas = "sv=2024-05-04&ss=b&sig=QWxhZGRpbjpvcGVuIHNlc2FtZQ%3D%3D"
	enc, _ := appcrypto.NewEncryptor(testEncryptionKey)
	repo := postgres.NewStorageProviderRepo(rig.pool, enc)
	ids := []uuid.UUID{}
	for _, row := range []*postgres.StorageProviderRow{
		{Kind: "s3", Name: "Secret S3 " + uuid.NewString()[:6], Config: json.RawMessage(`{"bucket":"bbb","region":"eu-west-1","auth_mode":"access_key","access_key_id":"AKIAEXAMPLE"}`),
			Secret: json.RawMessage(`{"secret_access_key":"` + secret + `","session_token":"tok-` + secret + `"}`)},
		{Kind: "azure", Name: "Secret Azure " + uuid.NewString()[:6], Config: json.RawMessage(`{"bucket":"mail","account_name":"acct","auth_mode":"sas"}`),
			Secret: json.RawMessage(`{"sas_token":"` + sas + `"}`)},
	} {
		if err := repo.Create(ctx, row, time.Now(), "ok"); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, row.ID)
	}
	var stored string
	if err := rig.pool.QueryRow(ctx, `SELECT string_agg(secret_encrypted, '|') FROM storage_providers WHERE id = ANY($1)`, ids).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, secret) || strings.Contains(stored, "sig=") {
		t.Fatal("a secret is stored in plain text")
	}
	for _, u := range []rigUser{rig.owner, rig.admin} {
		for _, path := range []string{"/admin/storage/providers", "/admin/storage/providers/" + ids[0].String(), "/admin/storage/providers/" + ids[1].String(), "/admin/storage/usage"} {
			rec := rig.do(u, http.MethodGet, path, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s: %d", path, rec.Code)
			}
			if s := rec.Body.String(); strings.Contains(s, secret) || strings.Contains(s, "QWxhZGRpbjpvcGVuIHNlc2FtZQ") {
				t.Fatalf("%s returned a secret: %s", path, s)
			}
		}
	}
	body := expect(t, rig.do(rig.owner, http.MethodGet, "/admin/storage/providers/"+ids[0].String(), nil), http.StatusOK, "")
	set, _ := body["secret_set"].([]any)
	if len(set) != 2 || set[0] != "secret_access_key" || set[1] != "session_token" {
		t.Fatalf("secret_set = %v", body["secret_set"])
	}
	if cfg, _ := body["config"].(map[string]any); cfg["access_key_id"] != "AKIAEXAMPLE" {
		t.Fatalf("non-secret settings are shown: %v", cfg)
	}
	// Without an encryption key, a credential is refused rather than stored
	// in plain text.
	if err := postgres.NewStorageProviderRepo(rig.pool, nil).Create(ctx, &postgres.StorageProviderRow{
		Kind: "s3", Name: "Plain " + uuid.NewString()[:6], Config: json.RawMessage(`{"bucket":"bbb"}`), Secret: json.RawMessage(`{"secret_access_key":"x"}`),
	}, time.Now(), "ok"); err == nil || !strings.Contains(err.Error(), "encryption") {
		t.Fatalf("a secret without an encryption key: %v", err)
	}
}

// Wrong passwords count against the session's re-verification limit, as for
// the other sensitive actions: the limit-th wrong one signs the session out.
func TestIntegration_StorageAdmin_ReauthLimit(t *testing.T) {
	rig := newStorageRig(t)
	cap := installCapture(t)
	in := withPassword(localProvider(t, "Limit "+uuid.NewString()[:6]), "wrong-password")
	for i := 0; i < 2; i++ {
		expect(t, rig.do(rig.owner, http.MethodPost, "/admin/storage/providers", in), http.StatusForbidden, "")
	}
	expect(t, rig.do(rig.owner, http.MethodPost, "/admin/storage/providers", in), http.StatusUnauthorized, "session_revoked_reauth")
	if a := cap.find("user.reauth_session_revoked"); a == nil || a.meta["action"] != "storage_provider_create" {
		t.Fatalf("audit: %+v", a)
	}
	in["password"] = rig.owner.password
	expect(t, rig.do(rig.owner, http.MethodPost, "/admin/storage/providers", in), http.StatusUnauthorized, "session_revoked_reauth")
}

func countProviders(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM storage_providers`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// emulatorGuard lets the emulator tests reach their loopback emulators; the
// application's guard (tested above) never does.
type emulatorGuard struct{}

func (emulatorGuard) ResolveSafe(ctx context.Context, host string) ([]net.IP, error) {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	out := make([]net.IP, len(addrs))
	for i, a := range addrs {
		out[i] = a.IP
	}
	return out, nil
}

func (emulatorGuard) DialContext(timeout time.Duration) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return (&net.Dialer{Timeout: timeout}).DialContext
}

// The owner's whole flow against a real S3 server (MinIO built from
// deploy/minio, as CI runs it): add a provider with a credential, activate
// it, store an attachment on it through the registry the api and smtpd use,
// download it through a signed link, change the provider without resending
// the credential, and see a change of bucket refused while it holds files.
func TestIntegration_StorageAdmin_EndToEndOnS3(t *testing.T) {
	ep := os.Getenv("TEST_STORAGE_S3_ENDPOINT")
	if ep == "" {
		t.Skip("TEST_STORAGE_S3_ENDPOINT not set (the storage-providers CI job sets it)")
	}
	rig := newStorageRig(t)
	ctx := context.Background()
	cfg := &config.Config{}
	rig.svc = newStorageAdminService(t, rig.pool, cfg, emulatorGuard{}, rig.mail)
	h := NewStorageAdminHandler(rig.svc, postgres.NewUserRepo(rig.pool), rig.identity, 5*time.Minute)
	r := chi.NewRouter()
	r.Use(auth.RequireSystemAdmin)
	h.Routes(r, mw.NewRateLimiter(config.RateLimitConfig{}))
	rig.router = r

	secret := os.Getenv("TEST_STORAGE_S3_SECRET_KEY")
	name := "MinIO e2e " + uuid.NewString()[:6]
	bucket := "bb-e2e-" + strings.ToLower(uuid.NewString()[:8])
	in := map[string]any{"kind": "s3", "name": name, "password": rig.owner.password,
		"config": map[string]any{"endpoint": "http://" + ep, "region": "us-east-1", "addressing": "path", "bucket": bucket,
			"auth_mode": "access_key", "access_key_id": os.Getenv("TEST_STORAGE_S3_ACCESS_KEY"), "create_bucket": true},
		"secret": map[string]any{"secret_access_key": secret}}
	body := expect(t, rig.do(rig.owner, http.MethodPost, "/admin/storage/providers", in), http.StatusCreated, "")
	p := body["provider"].(map[string]any)
	id := uuid.MustParse(p["id"].(string))
	if strings.Contains(rig.do(rig.owner, http.MethodGet, "/admin/storage/providers", nil).Body.String(), secret) {
		t.Fatal("the credential came back")
	}
	expect(t, rig.do(rig.owner, http.MethodPost, "/admin/storage/providers/"+id.String()+"/activate",
		map[string]any{"confirm": name, "password": rig.owner.password}), http.StatusOK, "")

	// The registry the processes run, loaded from the database.
	enc, _ := appcrypto.NewEncryptor(testEncryptionKey)
	src := service.NewStorageProviderSource(postgres.NewStorageProviderRepo(rig.pool, enc), func() config.MinIOConfig { return cfg.MinIO }, t.TempDir())
	mgr := storage.NewManager(src, emulatorGuard{}.DialContext(5*time.Second))
	if err := mgr.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	activeID, active, err := mgr.Active()
	if err != nil || activeID != id {
		t.Fatalf("active provider %s, %v", activeID, err)
	}
	key := "attachments/" + uuid.NewString() + "/" + uuid.NewString() + "/report.pdf"
	if err := active.Put(ctx, key, strings.NewReader("%PDF-1.7 e2e"), 12, "application/pdf"); err != nil {
		t.Fatal(err)
	}
	link, err := active.SignedURL(ctx, key, time.Minute, "report.pdf")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(got) != "%PDF-1.7 e2e" {
		t.Fatalf("signed download: %d %q", resp.StatusCode, got)
	}

	// Rename and re-save the settings without resending the credential: the
	// stored one is kept and the connection test passes with it.
	upd := expect(t, rig.do(rig.owner, http.MethodPatch, "/admin/storage/providers/"+id.String(), map[string]any{
		"password": rig.owner.password, "name": name + " (renamed)",
		"config": map[string]any{"endpoint": "http://" + ep, "region": "us-east-1", "addressing": "path", "bucket": bucket,
			"auth_mode": "access_key", "access_key_id": os.Getenv("TEST_STORAGE_S3_ACCESS_KEY")},
	}), http.StatusOK, "")
	if test, _ := upd["test"].(map[string]any); test["ok"] != true {
		t.Fatalf("update test: %v", upd)
	}
	// A file on it makes its bucket fixed.
	insertAttachmentOn(t, rig.pool, id, key)
	expect(t, rig.do(rig.owner, http.MethodPatch, "/admin/storage/providers/"+id.String(), map[string]any{
		"password": rig.owner.password,
		"config": map[string]any{"endpoint": "http://" + ep, "region": "us-east-1", "addressing": "path", "bucket": bucket + "-other",
			"auth_mode": "access_key", "access_key_id": os.Getenv("TEST_STORAGE_S3_ACCESS_KEY"), "create_bucket": true},
	}), http.StatusConflict, "provider_in_use")
	usage := expect(t, rig.do(rig.admin, http.MethodGet, "/admin/storage/usage", nil), http.StatusOK, "")
	found := false
	for _, u := range usage["providers"].([]any) {
		u := u.(map[string]any)
		if u["id"] == id.String() {
			found = u["objects"] == float64(1) && u["bytes"] == float64(12)
		}
	}
	if !found {
		t.Fatalf("usage: %v", usage)
	}
}

// insertAttachmentOn stores an attachment row for an object on provider,
// with the email and inbox it needs; the test's cleanup removes them.
func insertAttachmentOn(t *testing.T, pool *pgxpool.Pool, provider uuid.UUID, key string) {
	t.Helper()
	ctx := context.Background()
	org, team, dom, asg, inbox, user, email := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name, slug, settings) VALUES ($1,$2,$3,'{}'::jsonb)`, []any{org, "SP " + org.String()[:8], "sp-" + org.String()[:8]}},
		{`INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,'U',true)`, []any{user, "sp-" + user.String()[:8] + "@x.test"}},
		{`INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,'T',$3,'{}'::jsonb)`, []any{team, org, "t-" + team.String()[:8]}},
		{`INSERT INTO domains (id, org_id, domain_name) VALUES ($1,$2,$3)`, []any{dom, org, "sp-" + dom.String()[:8] + ".test"}},
		{`INSERT INTO domain_assignments (id, team_id, domain_id, access_level, settings) VALUES ($1,$2,$3,'full','{}'::jsonb)`, []any{asg, team, dom}},
		{`INSERT INTO inboxes (id, domain_assignment_id, domain_id, created_by, address, full_address, is_active, expires_at)
		  VALUES ($1,$2,$3,$4,$5,$6,true, NOW() + interval '1 hour')`, []any{inbox, asg, dom, user, "b-" + inbox.String()[:8], "b-" + inbox.String()[:8] + "@x.test"}},
		{`INSERT INTO emails (id, inbox_id, from_address, to_address, expires_at) VALUES ($1,$2,'a@b.test','c@d.test', NOW() + interval '1 hour')`, []any{email, inbox}},
		{`INSERT INTO attachments (id, email_id, filename, content_type, size_bytes, storage_key, provider_id) VALUES ($1,$2,'report.pdf','application/pdf',12,$3,$4)`,
			[]any{uuid.New(), email, key, provider}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = pool.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, org)
		_, _ = pool.Exec(ctx, `DELETE FROM storage_deletion_queue WHERE provider_id = $1`, provider)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, user)
	})
}

// An edit is tested before it is saved without the credential being typed
// again: with provider_id, the empty secret fields take the saved provider's
// stored values. The stored secret reaches the provider (here, a server that
// refuses the connection) but never the response.
func TestIntegration_StorageAdmin_TestEditKeepsStoredSecret(t *testing.T) {
	rig := newStorageRig(t)
	cap := installCapture(t)
	ctx := context.Background()
	rig.svc = newStorageAdminService(t, rig.pool, &config.Config{}, emulatorGuard{}, rig.mail)
	h := NewStorageAdminHandler(rig.svc, postgres.NewUserRepo(rig.pool), rig.identity, 5*time.Minute)
	r := chi.NewRouter()
	r.Use(auth.RequireSystemAdmin)
	h.Routes(r, mw.NewRateLimiter(config.RateLimitConfig{}))
	rig.router = r

	// A port nothing listens on: every connection is refused.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := ln.Addr().String()
	_ = ln.Close()

	const secret = "kept-secret-0123456789abcdef"
	enc, _ := appcrypto.NewEncryptor(testEncryptionKey)
	row := &postgres.StorageProviderRow{Kind: "minio", Name: "Kept " + uuid.NewString()[:6],
		Config: json.RawMessage(`{"endpoint":"` + endpoint + `","bucket":"kept","auth_mode":"access_key","access_key_id":"AKIAKEPT"}`),
		Secret: json.RawMessage(`{"secret_access_key":"` + secret + `"}`)}
	if err := postgres.NewStorageProviderRepo(rig.pool, enc).Create(ctx, row, time.Now(), "ok"); err != nil {
		t.Fatal(err)
	}
	edit := map[string]any{"kind": "minio", "name": row.Name,
		"config": map[string]any{"endpoint": endpoint, "bucket": "kept-two", "access_key_id": "AKIAKEPT"}}

	// Without provider_id the empty secret is missing.
	expect(t, rig.do(rig.owner, http.MethodPost, "/admin/storage/providers/test", edit), http.StatusBadRequest, "invalid_settings")

	// With it, the stored secret is used: the settings are valid and the
	// test reaches the server (which refuses), and nothing secret returns.
	edit["provider_id"] = row.ID.String()
	rec := rig.do(rig.owner, http.MethodPost, "/admin/storage/providers/test", edit)
	body := expect(t, rec, http.StatusOK, "")
	if body["ok"] != false {
		t.Fatalf("a refused connection passed: %s", rec.Body.String())
	}
	if steps, _ := body["steps"].([]any); len(steps) == 0 {
		t.Fatalf("no steps: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatal("the stored secret was returned")
	}
	a := cap.find("admin.storage_provider_tested")
	if a == nil || a.meta["provider_id"] != row.ID.String() || a.meta["saved"] != false {
		t.Fatalf("audit: %+v", a)
	}

	// Another system admin cannot, and an unknown provider is not found.
	expect(t, rig.do(rig.admin, http.MethodPost, "/admin/storage/providers/test", edit), http.StatusForbidden, "not_platform_owner")
	edit["provider_id"] = uuid.NewString()
	expect(t, rig.do(rig.owner, http.MethodPost, "/admin/storage/providers/test", edit), http.StatusNotFound, "")
}

// The owner picks the new owner from the other system admins.
func TestIntegration_StorageAdmin_OwnerCandidates(t *testing.T) {
	rig := newStorageRig(t)
	body := expect(t, rig.do(rig.owner, http.MethodGet, "/admin/storage/owner/candidates", nil), http.StatusOK, "")
	list, _ := body["candidates"].([]any)
	var sawAdmin bool
	for _, c := range list {
		m := c.(map[string]any)
		switch m["user_id"] {
		case rig.owner.id.String():
			t.Fatal("the owner is listed as a candidate")
		case rig.member.id.String():
			t.Fatal("a member who is not a system admin is listed")
		case rig.admin.id.String():
			sawAdmin = m["email"] == rig.admin.email
		}
	}
	if !sawAdmin {
		t.Fatalf("the other system admin is missing: %v", list)
	}
	expect(t, rig.do(rig.admin, http.MethodGet, "/admin/storage/owner/candidates", nil), http.StatusForbidden, "not_platform_owner")
	expect(t, rig.do(rig.member, http.MethodGet, "/admin/storage/owner/candidates", nil), http.StatusForbidden, "")
}
