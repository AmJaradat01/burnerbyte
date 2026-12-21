package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
)

// enforce_sso answers for the caller's own organizations: it used to report
// whichever organization came first on the instance, to everyone.
func TestSSOStatus_EnforceSSOIsAboutTheCaller(t *testing.T) {
	pool := handlerTestPool(t)
	h, cfg := newAuthTestHandler(t, pool)
	h.sso = auth.NewSSOManager(cfg, nil)
	ctx := context.Background()

	enforcedUser, _, _ := registerUser(t, h)
	otherUser, _, _ := registerUser(t, h)
	orgID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO organizations (id, name, slug, settings) VALUES ($1, 'Enforced', $2, '{"enforce_sso": true}')`,
		orgID, "enforced-"+orgID.String()[:8]); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM organizations WHERE id = $1`, orgID) })
	if _, err := pool.Exec(ctx, `INSERT INTO org_memberships (user_id, org_id, role) VALUES ($1, $2, 'member')`, enforcedUser, orgID); err != nil {
		t.Fatal(err)
	}

	status := func(uc *auth.UserContext) bool {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/auth/sso-status", nil)
		if uc != nil {
			req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, uc))
		}
		rec := httptest.NewRecorder()
		h.SSOStatus(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d", rec.Code)
		}
		var body struct {
			EnforceSSO bool `json:"enforce_sso"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.EnforceSSO
	}

	if !status(&auth.UserContext{UserID: enforcedUser, AuthMethod: auth.AuthMethodJWT}) {
		t.Fatal("member of an enforcing org must see enforce_sso")
	}
	if status(&auth.UserContext{UserID: otherUser, AuthMethod: auth.AuthMethodJWT}) {
		t.Fatal("another org's policy leaked to an unrelated user")
	}
	if status(nil) {
		t.Fatal("anonymous visitors have no organization to answer for")
	}
}
