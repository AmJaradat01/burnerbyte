package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

// Endpoint tests for the password re-verification lockout (PUT
// /auth/me/password, DELETE /auth/me, DELETE /orgs/{id}) and the
// account-deletion guards (DELETE /auth/me, DELETE /admin/users/{id}).

const protectionMaxAttempts = 3

// newProtectedAuth builds an auth service and handler on the test database
// with a real lockout on miniredis (3 failures per IP).
func newProtectedAuth(t *testing.T, pool *pgxpool.Pool) (*service.AuthService, *AuthHandler) {
	t.Helper()
	cfg := &config.Config{JWT: config.JWTConfig{
		Secret:     "test-secret-key-at-least-32-bytes-long!!",
		AccessTTL:  15 * time.Minute,
		RefreshTTL: 7 * 24 * time.Hour,
	}}
	cfg.Defaults.AllowRegistration = true
	cfg.Password.BcryptCost = 4
	cfg.Lockout = config.LockoutConfig{MaxAttempts: protectionMaxAttempts, Duration: 15 * time.Minute}
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	svc := service.NewAuthService(
		pool, postgres.NewUserRepo(pool), postgres.NewSessionRepo(pool),
		nil, nil, nil, nil, nil, nil, nil,
		auth.NewTokenManager(cfg.JWT), auth.NewLockoutWithPolicy(rdb, cfg.LockoutPolicy), nil, cfg, nil, nil, nil,
	)
	return svc, NewAuthHandler(svc, nil, cfg, nil)
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return body
}

// assertLocked checks the lockout answer: 423, code "locked", retry_after in
// seconds matching the Retry-After header, and nothing but the generic
// message login gives.
func assertLocked(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusLocked {
		t.Fatalf("status = %d, want 423 (%s)", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	if body["code"] != "locked" {
		t.Fatalf("code = %v, want locked", body["code"])
	}
	ra, ok := body["retry_after"].(float64)
	if !ok || ra < 1 || ra > (15*time.Minute).Seconds() {
		t.Fatalf("retry_after = %v, want 1..900 seconds", body["retry_after"])
	}
	if h := rec.Header().Get("Retry-After"); h != strconv.Itoa(int(ra)) {
		t.Fatalf("Retry-After header = %q, want %v", h, ra)
	}
	if len(body) != 3 {
		t.Fatalf("locked answer carries extra fields: %v", body)
	}
}

func TestReauthLockout_Endpoints(t *testing.T) {
	pool := handlerTestPool(t)
	cases := []struct {
		name string
		// call sends one request with the given password and returns it.
		call      func(t *testing.T, h *AuthHandler, svc *service.AuthService, uid uuid.UUID, email, password string) *httptest.ResponseRecorder
		wrongCode int
	}{
		{"PUT /auth/me/password", func(t *testing.T, h *AuthHandler, _ *service.AuthService, uid uuid.UUID, email, password string) *httptest.ResponseRecorder {
			body, _ := json.Marshal(map[string]any{"current_password": password, "new_password": "NewStr0ng-Pass1!"})
			rec := httptest.NewRecorder()
			h.ChangePassword(rec, authReq(http.MethodPut, "/auth/me/password", body, uid, email))
			return rec
		}, http.StatusBadRequest},
		{"DELETE /auth/me", func(t *testing.T, h *AuthHandler, _ *service.AuthService, uid uuid.UUID, email, password string) *httptest.ResponseRecorder {
			body, _ := json.Marshal(map[string]any{"password": password})
			rec := httptest.NewRecorder()
			h.DeleteAccount(rec, authReq(http.MethodDelete, "/auth/me", body, uid, email))
			return rec
		}, http.StatusBadRequest},
		{"DELETE /orgs/{id}", func(t *testing.T, _ *AuthHandler, svc *service.AuthService, uid uuid.UUID, email, password string) *httptest.ResponseRecorder {
			body, _ := json.Marshal(map[string]any{"password": password})
			oh := &OrgHandler{deleter: &stubOrgDeleter{}, identity: svc, reauthWindow: 5 * time.Minute}
			req := authReq(http.MethodDelete, "/orgs/x", body, uid, email)
			orgID := uuid.New()
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("orgId", orgID.String())
			req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
			rec := httptest.NewRecorder()
			oh.DeleteOrg(rec, req)
			return rec
		}, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			installOwnerRBAC(t)
			cap := installCapture(t)
			svc, h := newProtectedAuth(t, pool)
			uid, email, password := registerUser(t, h)

			for i := 0; i < protectionMaxAttempts; i++ {
				if rec := tc.call(t, h, svc, uid, email, "wrong-password"); rec.Code != tc.wrongCode {
					t.Fatalf("wrong attempt %d: status %d, want %d (%s)", i, rec.Code, tc.wrongCode, rec.Body.String())
				}
			}
			// Locked: the right password is refused as well.
			assertLocked(t, tc.call(t, h, svc, uid, email, password))
			if cap.find("user.reauth_locked") == nil {
				t.Fatal("expected a user.reauth_locked audit entry")
			}

			// The same lock now refuses sign-in from this IP.
			loginBody, _ := json.Marshal(map[string]any{"email": email, "password": password})
			req := httptest.NewRequest(http.MethodPost, "/auth/login", bytes.NewReader(loginBody))
			req.RemoteAddr = "198.51.100.1:2000"
			rec := httptest.NewRecorder()
			h.Login(rec, req)
			assertLocked(t, rec)

			// Nothing was changed or deleted.
			var exists bool
			if err := pool.QueryRow(context.Background(), `SELECT EXISTS(SELECT 1 FROM users WHERE id = $1)`, uid).Scan(&exists); err != nil || !exists {
				t.Fatalf("account must survive a locked attempt (exists=%v, err=%v)", exists, err)
			}
		})
	}
}

// seedOwnedOrg makes uid the only owner of a new organization with one other
// member, and returns the org id.
func seedOwnedOrg(t *testing.T, pool *pgxpool.Pool, uid uuid.UUID) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	org := uuid.New()
	other := uuid.New()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name, slug, settings) VALUES ($1,$2,$3,'{}'::jsonb)`, []any{org, "Acme " + org.String()[:6], "acme-" + org.String()[:8]}},
		{`INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,'Other',false)`, []any{other, "o-" + other.String()[:8] + "@corp.com"}},
		{`INSERT INTO org_memberships (id, user_id, org_id, role) VALUES ($1,$2,$3,'owner')`, []any{uuid.New(), uid, org}},
		{`INSERT INTO org_memberships (id, user_id, org_id, role) VALUES ($1,$2,$3,'admin')`, []any{uuid.New(), other, org}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	return org
}

func assertDeletionBlocked(t *testing.T, rec *httptest.ResponseRecorder, orgID uuid.UUID) {
	t.Helper()
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (%s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Error    string `json:"error"`
		Code     string `json:"code"`
		Blockers struct {
			Orgs []struct {
				ID   uuid.UUID `json:"id"`
				Name string    `json:"name"`
			} `json:"orgs"`
			Teams           []any `json:"teams"`
			LastSystemAdmin bool  `json:"last_system_admin"`
		} `json:"blockers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != "account_deletion_blocked" || body.Error == "" {
		t.Fatalf("unexpected answer: %s", rec.Body.String())
	}
	if len(body.Blockers.Orgs) != 1 || body.Blockers.Orgs[0].ID != orgID || body.Blockers.Orgs[0].Name == "" {
		t.Fatalf("blockers.orgs = %+v, want org %s", body.Blockers.Orgs, orgID)
	}
	if body.Blockers.Teams == nil {
		t.Fatal("blockers.teams must be an array, not null")
	}
}

func TestDeleteAccount_LastOwnerIsRefused(t *testing.T) {
	pool := handlerTestPool(t)
	installCapture(t)
	_, h := newProtectedAuth(t, pool)
	uid, email, password := registerUser(t, h)
	org := seedOwnedOrg(t, pool, uid)

	body, _ := json.Marshal(map[string]any{"password": password})
	rec := httptest.NewRecorder()
	h.DeleteAccount(rec, authReq(http.MethodDelete, "/auth/me", body, uid, email))
	assertDeletionBlocked(t, rec, org)
}

func TestAdminDeleteUser_LastOwnerIsRefused(t *testing.T) {
	pool := handlerTestPool(t)
	cap := installCapture(t)
	svc, h := newProtectedAuth(t, pool)
	uid, _, _ := registerUser(t, h)
	org := seedOwnedOrg(t, pool, uid)
	admin := &AdminHandler{authSvc: svc}

	del := func(target uuid.UUID) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, "/admin/users/"+target.String(), nil)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("userId", target.String())
		ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
		ctx = context.WithValue(ctx, auth.UserContextKey, &auth.UserContext{UserID: uuid.New(), IsSystemAdmin: true})
		rec := httptest.NewRecorder()
		admin.DeleteUser(rec, req.WithContext(ctx))
		return rec
	}

	assertDeletionBlocked(t, del(uid), org)
	if cap.find("admin.user_deleted") != nil {
		t.Fatal("a refused deletion must not be audited as done")
	}

	if rec := del(uuid.New()); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown user: status %d, want 404", rec.Code)
	}

	// Once someone else owns the org, the deletion goes through.
	if _, err := pool.Exec(context.Background(), `UPDATE org_memberships SET role = 'owner' WHERE org_id = $1 AND user_id <> $2`, org, uid); err != nil {
		t.Fatal(err)
	}
	if rec := del(uid); rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204 (%s)", rec.Code, rec.Body.String())
	}
}
