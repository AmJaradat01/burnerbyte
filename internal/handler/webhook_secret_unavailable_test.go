package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	appcrypto "github.com/amjaradat01/burnerbyte/internal/crypto"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

func webhookRequest(method string, orgID, teamID, webhookID uuid.UUID, body string) *http.Request {
	req := httptest.NewRequest(method, "/orgs/x/teams/y/webhooks/z", strings.NewReader(body))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("orgId", orgID.String())
	rctx.URLParams.Add("teamId", teamID.String())
	rctx.URLParams.Add("webhookId", webhookID.String())
	uc := &auth.UserContext{UserID: uuid.New(), AuthMethod: auth.AuthMethodJWT}
	return req.WithContext(context.WithValue(context.WithValue(req.Context(), chi.RouteCtxKey, rctx), auth.UserContextKey, uc))
}

// A webhook whose secret is ciphertext that lost its encryption flag (a
// 000059 rollback and re-upgrade), on a server without ENCRYPTION_KEY, is
// reported as secret_unavailable and cannot be turned on: 409, telling the
// user to rotate the secret or configure the key. Rotating clears the state,
// and the webhook can then be enabled.
func TestWebhook_SecretUnavailable_RefusesEnableUntilRotated(t *testing.T) {
	pool := handlerTestPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	prev := RBAC
	t.Cleanup(func() { RBAC = prev })

	orgID, teamID, userID := uuid.New(), uuid.New(), uuid.New()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name, slug, settings) VALUES ($1,$2,$3,'{}'::jsonb)`, []any{orgID, "W " + orgID.String()[:8], "w-" + orgID.String()[:8]}},
		{`INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,'W',true)`, []any{userID, "wsu-" + userID.String()[:8] + "@x.test"}},
		{`INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,'T',$3,'{}'::jsonb)`, []any{teamID, orgID, "t-" + teamID.String()[:8]}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM organizations WHERE id = $1`, orgID) })

	enc, err := appcrypto.NewEncryptor(strings.Repeat("3c", 32))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := enc.Encrypt(strings.Repeat("9f", 32))
	if err != nil {
		t.Fatal(err)
	}
	hookID := uuid.New()
	// As 000059 down left it (deactivated with a reason), and the next up
	// with v1.27.1 or earlier (flag gone).
	if _, err := pool.Exec(ctx,
		`INSERT INTO webhooks (id, team_id, created_by, url, secret, secret_encrypted, events, active, disabled_reason, disabled_at)
		 VALUES ($1,$2,$3,'https://example.test/h',$4,FALSE,'["email.received"]'::jsonb,FALSE,'signing secret is encrypted and this release cannot read it',NOW())`,
		hookID, teamID, userID, sealed); err != nil {
		t.Fatal(err)
	}

	cache, err := rbac.NewPermissionCache(ctx, teamRolesStub{team: []rbac.Role{
		{Value: "lead", Rank: 2, Permissions: []string{"team.webhooks.view", "team.webhooks.manage"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	RBAC = rbac.NewChecker(stubOrgMembership{role: "member"}, stubTeamRepo{orgID: orgID, role: "lead"}, cache)
	// No encryptor: the server has no ENCRYPTION_KEY.
	h := NewWebhookHandler(service.NewWebhookService(postgres.NewWebhookRepo(pool)))

	decode := func(rec *httptest.ResponseRecorder) domain.Webhook {
		t.Helper()
		var wh domain.Webhook
		if err := json.Unmarshal(rec.Body.Bytes(), &wh); err != nil {
			t.Fatalf("decode %s: %v", rec.Body.String(), err)
		}
		return wh
	}

	rec := httptest.NewRecorder()
	h.List(rec, webhookRequest(http.MethodGet, orgID, teamID, hookID, ""))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"secret_unavailable":true`) {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.Update(rec, webhookRequest(http.MethodPatch, orgID, teamID, hookID, `{"active":true}`))
	if rec.Code != http.StatusConflict {
		t.Fatalf("enable: status = %d, want 409 (%s)", rec.Code, rec.Body.String())
	}
	for _, want := range []string{"rotate", "ENCRYPTION_KEY"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("409 body does not mention %q: %s", want, rec.Body.String())
		}
	}
	var active bool
	if err := pool.QueryRow(ctx, `SELECT active FROM webhooks WHERE id = $1`, hookID).Scan(&active); err != nil || active {
		t.Fatalf("webhook was enabled anyway (active=%v, %v)", active, err)
	}

	// Other edits still go through.
	rec = httptest.NewRecorder()
	h.Update(rec, webhookRequest(http.MethodPatch, orgID, teamID, hookID, `{"events":["inbox.created"]}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("edit events: %d %s", rec.Code, rec.Body.String())
	}

	// An overlap is refused: the old secret cannot sign.
	rec = httptest.NewRecorder()
	h.RotateSecret(rec, webhookRequest(http.MethodPost, orgID, teamID, hookID, `{"overlap":"24h"}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("rotate with overlap: status = %d, want 400 (%s)", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.RotateSecret(rec, webhookRequest(http.MethodPost, orgID, teamID, hookID, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate: %d %s", rec.Code, rec.Body.String())
	}
	rotated := decode(rec)
	if rotated.SecretUnavailable || len(rotated.Secret) != postgres.WebhookSecretLen {
		t.Fatalf("after rotation: unavailable=%v secret len=%d", rotated.SecretUnavailable, len(rotated.Secret))
	}

	rec = httptest.NewRecorder()
	h.Update(rec, webhookRequest(http.MethodPatch, orgID, teamID, hookID, `{"active":true}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("enable after rotation: %d %s", rec.Code, rec.Body.String())
	}
	if wh := decode(rec); !wh.Active || wh.SecretUnavailable || wh.DisabledReason != nil || wh.Secret != "" {
		t.Fatalf("after enabling: %+v", wh)
	}
}
