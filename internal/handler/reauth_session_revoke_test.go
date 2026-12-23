package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

// Endpoint tests for security.reauth_max_failures: wrong passwords in a row
// on one session while confirming a password change, account deletion or
// org deletion end that session with 401 session_revoked_reauth.

func TestReauthSessionRevoke_Endpoints(t *testing.T) {
	pool := handlerTestPool(t)
	newSvc := func(t *testing.T) (*service.AuthService, *AuthHandler) {
		cfg := &config.Config{JWT: config.JWTConfig{
			Secret:     "test-secret-key-at-least-32-bytes-long!!",
			AccessTTL:  15 * time.Minute,
			RefreshTTL: 7 * 24 * time.Hour,
		}}
		cfg.Defaults.AllowRegistration = true
		cfg.Password.BcryptCost = 4
		// The per-IP lockout stays out of the way: only the per-session
		// limit (2) is under test.
		cfg.Lockout = config.LockoutConfig{MaxAttempts: 50, Duration: 15 * time.Minute}
		cfg.Security.ReauthMaxFailures = 2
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
	sessionReq := func(method, target string, body []byte, uid, sid uuid.UUID, email string) *http.Request {
		req := authReq(method, target, body, uid, email)
		uc := auth.GetUser(req.Context())
		uc.SessionID = sid
		return req
	}

	cases := []struct {
		name, action string
		call         func(h *AuthHandler, svc *service.AuthService, uid, sid uuid.UUID, email, password string) *httptest.ResponseRecorder
		wrongCode    int
	}{
		{"PUT /auth/me/password", "password_change", func(h *AuthHandler, _ *service.AuthService, uid, sid uuid.UUID, email, password string) *httptest.ResponseRecorder {
			body, _ := json.Marshal(map[string]any{"current_password": password, "new_password": "NewStr0ng-Pass1!"})
			rec := httptest.NewRecorder()
			h.ChangePassword(rec, sessionReq(http.MethodPut, "/auth/me/password", body, uid, sid, email))
			return rec
		}, http.StatusBadRequest},
		{"DELETE /auth/me", "account_delete", func(h *AuthHandler, _ *service.AuthService, uid, sid uuid.UUID, email, password string) *httptest.ResponseRecorder {
			body, _ := json.Marshal(map[string]any{"password": password})
			rec := httptest.NewRecorder()
			h.DeleteAccount(rec, sessionReq(http.MethodDelete, "/auth/me", body, uid, sid, email))
			return rec
		}, http.StatusBadRequest},
		{"DELETE /orgs/{id}", "org_delete", func(_ *AuthHandler, svc *service.AuthService, uid, sid uuid.UUID, email, password string) *httptest.ResponseRecorder {
			body, _ := json.Marshal(map[string]any{"password": password})
			oh := &OrgHandler{deleter: &stubOrgDeleter{}, identity: svc, reauthWindow: 5 * time.Minute}
			req := sessionReq(http.MethodDelete, "/orgs/x", body, uid, sid, email)
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("orgId", uuid.New().String())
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
			svc, h := newSvc(t)
			uid, email, password := registerUser(t, h)
			var sid uuid.UUID
			if err := pool.QueryRow(context.Background(),
				`SELECT id FROM sessions WHERE user_id = $1 AND revoked = FALSE LIMIT 1`, uid).Scan(&sid); err != nil {
				t.Fatalf("session from registration: %v", err)
			}

			if rec := tc.call(h, svc, uid, sid, email, "wrong-password"); rec.Code != tc.wrongCode {
				t.Fatalf("first wrong attempt: status %d, want %d (%s)", rec.Code, tc.wrongCode, rec.Body.String())
			}
			rec := tc.call(h, svc, uid, sid, email, "wrong-password")
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("second wrong attempt: status %d, want 401 (%s)", rec.Code, rec.Body.String())
			}
			if body := decodeBody(t, rec); body["code"] != "session_revoked_reauth" {
				t.Fatalf("code = %v, want session_revoked_reauth", body["code"])
			}
			var revoked bool
			if err := pool.QueryRow(context.Background(), `SELECT revoked FROM sessions WHERE id = $1`, sid).Scan(&revoked); err != nil || !revoked {
				t.Fatalf("session revoked = %v (err %v), want true", revoked, err)
			}
			ca := cap.find("user.reauth_session_revoked")
			if ca == nil {
				t.Fatal("expected a user.reauth_session_revoked audit entry")
			}
			if ca.meta["action"] != tc.action || ca.meta["session_id"] != sid.String() {
				t.Fatalf("audit metadata = %v", ca.meta)
			}
			// Later attempts on the revoked session, wrong or right, are
			// refused with the same answer and are not audited again.
			for _, pw := range []string{"wrong-password", password} {
				rec := tc.call(h, svc, uid, sid, email, pw)
				if rec.Code != http.StatusUnauthorized || decodeBody(t, rec)["code"] != "session_revoked_reauth" {
					t.Fatalf("attempt after revocation: status %d (%s), want 401 session_revoked_reauth", rec.Code, rec.Body.String())
				}
			}
			if n := cap.count("user.reauth_session_revoked"); n != 1 {
				t.Fatalf("%d user.reauth_session_revoked entries, want 1", n)
			}
			var exists bool
			if err := pool.QueryRow(context.Background(), `SELECT EXISTS(SELECT 1 FROM users WHERE id = $1)`, uid).Scan(&exists); err != nil || !exists {
				t.Fatalf("account must survive (exists=%v, err=%v)", exists, err)
			}
		})
	}
}
