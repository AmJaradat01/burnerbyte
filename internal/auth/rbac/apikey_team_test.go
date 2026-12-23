package rbac

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// An API key is bound to the team it was issued for. Its creator here is an
// org admin (implicit access to every team in the org) and a lead of the
// other team, so before the binding the key could act on any team as long as
// its scopes matched.
func TestRequireTeamPermission_APIKeyBoundToItsTeam(t *testing.T) {
	orgID := uuid.New()
	keyTeam := uuid.New()
	otherTeam := uuid.New()

	cache, err := NewPermissionCache(context.Background(), &mockRolePermissionRepo{
		orgRoles:  []Role{{Value: "admin", Rank: 2, Permissions: []string{"org.teams.view"}}},
		teamRoles: []Role{{Value: "lead", Rank: 2, Permissions: []string{"team.inboxes.view"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	checker := NewChecker(
		&mockOrgMembershipRepo{membership: &domain.OrgMembership{Role: "admin"}},
		&mockTeamMembershipRepo{membership: &domain.TeamMembership{Role: "lead"}, teamOrgID: orgID},
		cache,
	)

	key := &auth.UserContext{
		UserID:       uuid.New(),
		AuthMethod:   auth.AuthMethodAPIKey,
		APIKeyScopes: []string{"team.inboxes.view"},
		APIKeyTeamID: keyTeam,
	}

	if err := checker.RequireTeamPermission(makeRequest(key), orgID, keyTeam, "team.inboxes.view"); err != nil {
		t.Fatalf("key must be allowed on its own team: %v", err)
	}
	if err := checker.RequireTeamPermission(makeRequest(key), orgID, otherTeam, "team.inboxes.view"); !errors.Is(err, ErrAPIKeyWrongTeam) {
		t.Fatalf("key used on another team: got %v, want ErrAPIKeyWrongTeam", err)
	}

	// The same creator through an interactive session keeps org-admin reach.
	session := &auth.UserContext{UserID: key.UserID, AuthMethod: auth.AuthMethodJWT}
	if err := checker.RequireTeamPermission(makeRequest(session), orgID, otherTeam, "team.inboxes.view"); err != nil {
		t.Fatalf("session access must be unchanged: %v", err)
	}
}

// An API key acts with the intersection of its scopes and its creator's
// current team role, on every check: a scope the creator has lost stops
// working through the key, and the key never exceeds its own scopes even
// where the creator's role would allow more.
func TestRequireTeamPermissionCtx_APIKeyScopesAndCreatorRole(t *testing.T) {
	orgID, teamID := uuid.New(), uuid.New()
	cache, err := NewPermissionCache(context.Background(), &mockRolePermissionRepo{
		orgRoles: []Role{{Value: "member", Rank: 1}},
		teamRoles: []Role{
			{Value: "lead", Rank: 2, Permissions: []string{"team.emails.view", "team.webhooks.manage"}},
			{Value: "member", Rank: 1, Permissions: []string{"team.emails.view"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	teamRepo := &mockTeamMembershipRepo{membership: &domain.TeamMembership{Role: "lead"}, teamOrgID: orgID}
	checker := NewChecker(&mockOrgMembershipRepo{membership: &domain.OrgMembership{Role: "member"}}, teamRepo, cache)
	ctx := context.WithValue(context.Background(), auth.UserContextKey, &auth.UserContext{
		UserID: uuid.New(), AuthMethod: auth.AuthMethodAPIKey, APIKeyTeamID: teamID,
		APIKeyScopes: []string{"team.webhooks.manage"},
	})

	if err := checker.RequireTeamPermissionCtx(ctx, orgID, teamID, "team.webhooks.manage"); err != nil {
		t.Fatalf("scope held by key and creator: %v", err)
	}
	if err := checker.RequireTeamPermissionCtx(ctx, orgID, teamID, "team.emails.view"); !errors.Is(err, ErrAPIKeyScope) {
		t.Fatalf("creator holds it but the key does not: got %v", err)
	}
	teamRepo.membership = &domain.TeamMembership{Role: "member"}
	if err := checker.RequireTeamPermissionCtx(ctx, orgID, teamID, "team.webhooks.manage"); !errors.Is(err, ErrInsufficientTeam) {
		t.Fatalf("creator demoted after minting: got %v", err)
	}
}

func TestTeamInOrg(t *testing.T) {
	orgID := uuid.New()
	ctx := context.Background()
	checker := NewChecker(&mockOrgMembershipRepo{}, &mockTeamMembershipRepo{teamOrgID: orgID}, nil)
	if in, err := checker.TeamInOrg(ctx, orgID, uuid.New()); !in || err != nil {
		t.Fatalf("team in its org: %v, %v", in, err)
	}
	if in, err := checker.TeamInOrg(ctx, uuid.New(), uuid.New()); in || err != nil {
		t.Fatalf("team in another org: %v, %v", in, err)
	}
	gone := NewChecker(&mockOrgMembershipRepo{}, &mockTeamMembershipRepo{teamOrgErr: postgres.ErrNotFound}, nil)
	if in, err := gone.TeamInOrg(ctx, orgID, uuid.New()); in || err != nil {
		t.Fatalf("missing team: %v, %v", in, err)
	}
	// A failed lookup is not "outside the org".
	broken := NewChecker(&mockOrgMembershipRepo{}, &mockTeamMembershipRepo{teamOrgErr: errors.New("db down")}, nil)
	if in, err := broken.TeamInOrg(ctx, orgID, uuid.New()); in || !errors.Is(err, ErrCheckFailed) {
		t.Fatalf("failed lookup: %v, %v; want ErrCheckFailed", in, err)
	}
}
