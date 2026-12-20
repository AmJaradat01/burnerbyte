package rbac

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/domain"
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
