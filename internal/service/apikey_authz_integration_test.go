package service

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

type apiKeyAuthzFixture struct {
	org, team           uuid.UUID
	owner, lead, member uuid.UUID
	svc                 *APIKeyService
	pool                *pgxpool.Pool
}

// newAPIKeyAuthzFixture seeds an org owner (team permissions through the org
// role), a team lead and a team member, and the key service wired to the
// production RBAC checker.
func newAPIKeyAuthzFixture(t *testing.T) *apiKeyAuthzFixture {
	t.Helper()
	pool := svcTestPool(t)
	f := &apiKeyAuthzFixture{pool: pool, org: seedOrg2(t, pool)}
	f.team = seedTeam(t, pool, f.org, false)
	f.owner, f.lead, f.member = newUser(t, pool), newUser(t, pool), newUser(t, pool)
	seedOrgMember(t, pool, f.org, f.owner, "owner")
	seedOrgMember(t, pool, f.org, f.lead, "member")
	seedOrgMember(t, pool, f.org, f.member, "member")
	seedTeamMember(t, pool, f.team, f.lead, "lead")
	seedTeamMember(t, pool, f.team, f.member, "member")
	f.newSvc()
	return f
}

// newSvc rebuilds the service with a freshly loaded permission cache.
func (f *apiKeyAuthzFixture) newSvc() {
	checker, cache := dbChecker(f.pool)
	f.svc = NewAPIKeyService(postgres.NewAPIKeyRepo(f.pool), WithScopesProvider(cache.TeamPermissionKeys))
	f.svc.SetTeamPermissionChecker(checker)
}

func (f *apiKeyAuthzFixture) create(t *testing.T, ctx context.Context, user uuid.UUID, scopes ...string) *domain.APIKey {
	t.Helper()
	k, err := f.svc.Generate(ctx, f.org, f.team, user, domain.CreateAPIKeyInput{Name: "k", Scopes: scopes})
	if err != nil {
		t.Fatalf("create %v: %v", scopes, err)
	}
	return k
}

// keyAuth is the context of a request authenticated with an API key of
// creator holding scopes.
func (f *apiKeyAuthzFixture) keyAuth(creator uuid.UUID, scopes ...string) context.Context {
	return context.WithValue(context.Background(), auth.UserContextKey, &auth.UserContext{
		UserID: creator, AuthMethod: auth.AuthMethodAPIKey, APIKeyID: uuid.New(), APIKeyTeamID: f.team, APIKeyScopes: scopes,
	})
}

func wantForbidden(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("%s: want forbidden, got %v", what, err)
	}
}

// The reproduced takeover: a team lead rewrote and rotated the owner's key
// and received a credential acting as the owner.
func TestIntegration_APIKey_OnlyCreatorUpdatesOrRotates(t *testing.T) {
	f := newAPIKeyAuthzFixture(t)
	ownerKey := f.create(t, asUser(f.owner), f.owner, "team.inboxes.view", "team.emails.view")
	leadCtx := asUser(f.lead)

	if _, err := f.svc.Rotate(leadCtx, f.org, f.team, ownerKey.ID, f.lead); err != nil {
		wantForbidden(t, "lead rotates owner's key", err)
	} else {
		t.Fatal("lead rotated the owner's key")
	}
	all := []string{"team.inboxes.view", "team.emails.view", "team.apikeys.manage"}
	_, err := f.svc.Update(leadCtx, f.org, f.team, ownerKey.ID, f.lead, domain.UpdateAPIKeyInput{Scopes: all})
	wantForbidden(t, "lead rewrites owner's scopes", err)
	ips := []string{}
	_, err = f.svc.Update(leadCtx, f.org, f.team, ownerKey.ID, f.lead, domain.UpdateAPIKeyInput{AllowedIPs: &ips})
	wantForbidden(t, "lead clears owner's IP allowlist", err)
	name := "mine"
	_, err = f.svc.Update(leadCtx, f.org, f.team, ownerKey.ID, f.lead, domain.UpdateAPIKeyInput{Name: &name})
	wantForbidden(t, "lead renames owner's key", err)
	enable := true
	_, err = f.svc.Update(leadCtx, f.org, f.team, ownerKey.ID, f.lead, domain.UpdateAPIKeyInput{IsActive: &enable})
	wantForbidden(t, "lead enables owner's key", err)

	// A manager may still switch someone else's key off.
	disable := false
	got, err := f.svc.Update(leadCtx, f.org, f.team, ownerKey.ID, f.lead, domain.UpdateAPIKeyInput{IsActive: &disable})
	if err != nil || got.IsActive {
		t.Fatalf("lead disables owner's key: %v", err)
	}

	// The creator keeps full control.
	if _, err := f.svc.Update(asUser(f.owner), f.org, f.team, ownerKey.ID, f.owner, domain.UpdateAPIKeyInput{IsActive: &enable, Name: &name}); err != nil {
		t.Fatalf("owner updates own key: %v", err)
	}
	rotated, err := f.svc.Rotate(asUser(f.owner), f.org, f.team, ownerKey.ID, f.owner)
	if err != nil || rotated.RawKey == "" {
		t.Fatalf("owner rotates own key: %v", err)
	}
}

// Revocation: managers revoke any key, creators always revoke their own, and
// nobody else revokes anything.
func TestIntegration_APIKey_Revoke(t *testing.T) {
	f := newAPIKeyAuthzFixture(t)
	ownerKey := f.create(t, asUser(f.owner), f.owner, "team.inboxes.view")
	memberKey := f.create(t, asUser(f.member), f.member, "team.inboxes.view")
	otherMemberKey := f.create(t, asUser(f.member), f.member, "team.inboxes.view")

	wantForbidden(t, "member revokes owner's key", f.svc.Revoke(asUser(f.member), f.team, ownerKey.ID, f.member, false))
	if err := f.svc.Revoke(asUser(f.member), f.team, memberKey.ID, f.member, false); err != nil {
		t.Fatalf("creator without manage revokes own key: %v", err)
	}
	if err := f.svc.Revoke(asUser(f.lead), f.team, otherMemberKey.ID, f.lead, true); err != nil {
		t.Fatalf("manager revokes another's key: %v", err)
	}
	if err := f.svc.Revoke(asUser(f.lead), uuid.New(), ownerKey.ID, f.lead, true); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("key from another team: %v", err)
	}
}

// A key never carries a scope its creator does not hold.
func TestIntegration_APIKey_ScopesCappedAtCreator(t *testing.T) {
	f := newAPIKeyAuthzFixture(t)
	_, err := f.svc.Generate(asUser(f.member), f.org, f.team, f.member,
		domain.CreateAPIKeyInput{Name: "k", Scopes: []string{"team.inboxes.view", "team.webhooks.manage"}})
	wantForbidden(t, "member mints webhooks.manage", err)

	k := f.create(t, asUser(f.member), f.member, "team.inboxes.view")
	_, err = f.svc.Update(asUser(f.member), f.org, f.team, k.ID, f.member,
		domain.UpdateAPIKeyInput{Scopes: []string{"team.webhooks.manage"}})
	wantForbidden(t, "member widens own key", err)

	// A lead mints a wide key, is then demoted: rotating or editing it is
	// refused while it still carries a scope the creator lost.
	wide := f.create(t, asUser(f.lead), f.lead, "team.inboxes.view", "team.webhooks.manage")
	mustExec(t, f.pool, `UPDATE team_memberships SET role='member' WHERE team_id=$1 AND user_id=$2`, f.team, f.lead)
	_, err = f.svc.Rotate(asUser(f.lead), f.org, f.team, wide.ID, f.lead)
	wantForbidden(t, "demoted creator rotates over-scoped key", err)
	name := "x"
	_, err = f.svc.Update(asUser(f.lead), f.org, f.team, wide.ID, f.lead, domain.UpdateAPIKeyInput{Name: &name})
	wantForbidden(t, "demoted creator edits over-scoped key", err)
	// Narrowing it to what they still hold is allowed.
	if _, err := f.svc.Update(asUser(f.lead), f.org, f.team, wide.ID, f.lead,
		domain.UpdateAPIKeyInput{Scopes: []string{"team.inboxes.view"}}); err != nil {
		t.Fatalf("narrowing own key: %v", err)
	}
}

// A request made with an API key can never create, widen or rotate a key
// beyond its own scopes.
func TestIntegration_APIKey_KeyAuthCappedAtOwnScopes(t *testing.T) {
	f := newAPIKeyAuthzFixture(t)
	rotation := f.keyAuth(f.lead, "team.apikeys.manage")

	_, err := f.svc.Generate(rotation, f.org, f.team, f.lead,
		domain.CreateAPIKeyInput{Name: "k", Scopes: []string{"team.apikeys.manage", "team.emails.view"}})
	wantForbidden(t, "key mints a wider key", err)
	if _, err := f.svc.Generate(rotation, f.org, f.team, f.lead,
		domain.CreateAPIKeyInput{Name: "k", Scopes: []string{"team.apikeys.manage"}}); err != nil {
		t.Fatalf("key mints an equal key: %v", err)
	}

	self := f.create(t, asUser(f.lead), f.lead, "team.apikeys.manage")
	_, err = f.svc.Update(rotation, f.org, f.team, self.ID, f.lead,
		domain.UpdateAPIKeyInput{Scopes: []string{"team.apikeys.manage", "team.members.view"}})
	wantForbidden(t, "key widens itself", err)

	wider := f.create(t, asUser(f.lead), f.lead, "team.emails.view")
	_, err = f.svc.Rotate(rotation, f.org, f.team, wider.ID, f.lead)
	wantForbidden(t, "key rotates a wider sibling", err)
}
