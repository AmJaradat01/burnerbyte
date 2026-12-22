package rbac

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"pgregory.net/rapid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// seededRoles mirrors the shipped role seed: org and team scopes both have a
// "member" role with different permissions and ranks. Org owner/admin hold the
// team.* keys explicitly (migration 000053).
func seededRoles() *mockRolePermissionRepo {
	teamKeys := []string{"team.view", "team.members.view", "team.members.manage", "team.members.role",
		"team.inboxes.view", "team.inboxes.create", "team.webhooks.view", "team.domains.manage"}
	return &mockRolePermissionRepo{
		orgRoles: []Role{
			{Value: OrgOwner, Rank: 3, Permissions: append([]string{"org.view", "org.delete", "org.teams.manage", "org.members.role"}, teamKeys...)},
			{Value: OrgAdmin, Rank: 2, Permissions: append([]string{"org.view", "org.teams.manage", "org.members.role"}, teamKeys...)},
			{Value: OrgMember, Rank: 1, Permissions: []string{"org.view"}},
		},
		teamRoles: []Role{
			{Value: TeamLead, Rank: 2, Permissions: teamKeys},
			{Value: TeamMember, Rank: 5, Permissions: []string{"team.view", "team.inboxes.view", "team.inboxes.create"}},
		},
	}
}

func newSeededCache(t testing.TB) *PermissionCache {
	t.Helper()
	cache, err := NewPermissionCache(context.Background(), seededRoles())
	if err != nil {
		t.Fatalf("cache: %v", err)
	}
	return cache
}

// The org "member" and team "member" roles must stay distinct in the cache:
// loading team roles after org roles used to overwrite the org entry.
func TestCache_OrgMemberIsNotTeamMember(t *testing.T) {
	cache := newSeededCache(t)

	if cache.HasPermission(ScopeOrg, OrgMember, "team.view") {
		t.Fatal("org member must not inherit the team member's team.view")
	}
	if !cache.HasPermission(ScopeOrg, OrgMember, "org.view") {
		t.Fatal("org member lost its own org.view")
	}
	if !cache.HasPermission(ScopeTeam, TeamMember, "team.view") {
		t.Fatal("team member lost team.view")
	}
	if cache.HasPermission(ScopeTeam, TeamMember, "org.view") {
		t.Fatal("team member must not inherit the org member's org.view")
	}
	if got := cache.GetRank(ScopeOrg, OrgMember); got != 1 {
		t.Fatalf("org member rank = %d, want 1 (team member rank leaked)", got)
	}
	if got := cache.GetRank(ScopeTeam, TeamMember); got != 5 {
		t.Fatalf("team member rank = %d, want 5", got)
	}
	if cache.HasRole(ScopeTeam, OrgOwner) {
		t.Fatal("owner is not a team role")
	}
	if !cache.HasRole(ScopeOrg, OrgOwner) || !cache.HasRole(ScopeTeam, TeamLead) {
		t.Fatal("seeded roles missing")
	}
}

func TestValidRoleHelpersAreScoped(t *testing.T) {
	prev := DefaultCache()
	SetDefaultCache(newSeededCache(t))
	defer SetDefaultCache(prev)

	if ValidTeamRole(OrgOwner) || ValidTeamRole(OrgAdmin) {
		t.Fatal("org-only roles must not validate as team roles")
	}
	if ValidOrgRole(TeamLead) {
		t.Fatal("team-only role must not validate as an org role")
	}
	if !ValidOrgRole(OrgMember) || !ValidTeamRole(TeamMember) {
		t.Fatal("shared role name must validate in both scopes")
	}
}

func TestTeamPermissionKeysOnlyFromTeamRoles(t *testing.T) {
	cache := newSeededCache(t)
	for _, k := range cache.TeamPermissionKeys() {
		if len(k) < 5 || k[:5] != "team." {
			t.Fatalf("non-team key %q returned", k)
		}
	}
}

// An org member who is not in a team gets no access to it, whatever team key
// is asked for — the collision used to hand them the team member's keys on
// every team in the org.
func TestOrgMemberHasNoAccessToTeamsTheyAreNotIn(t *testing.T) {
	cache := newSeededCache(t)
	rapid.Check(t, func(rt *rapid.T) {
		userID, orgID, teamID := uuid.New(), uuid.New(), uuid.New()
		key := rapid.SampledFrom([]string{"team.view", "team.inboxes.view", "team.inboxes.create",
			"team.members.view", "team.webhooks.view"}).Draw(rt, "key")
		checker := NewChecker(
			&mockOrgMembershipRepo{membership: &domain.OrgMembership{UserID: userID, OrgID: orgID, Role: OrgMember}},
			&mockTeamMembershipRepo{err: postgres.ErrNotFound, teamOrgID: orgID},
			cache,
		)
		err := checker.RequireTeamPermission(makeRequest(&auth.UserContext{UserID: userID}), orgID, teamID, key)
		if !errors.Is(err, ErrNotTeamMember) {
			rt.Fatalf("org member reached a team they are not in for %q: err=%v", key, err)
		}
	})
}

// A team member's grants come from the TEAM role, never from the org role that
// shares its name.
func TestTeamMemberUsesTeamScopedPermissions(t *testing.T) {
	cache := newSeededCache(t)
	userID, orgID, teamID := uuid.New(), uuid.New(), uuid.New()
	checker := NewChecker(
		&mockOrgMembershipRepo{membership: &domain.OrgMembership{UserID: userID, OrgID: orgID, Role: OrgMember}},
		&mockTeamMembershipRepo{membership: &domain.TeamMembership{UserID: userID, TeamID: teamID, Role: TeamMember}, teamOrgID: orgID},
		cache,
	)
	r := makeRequest(&auth.UserContext{UserID: userID})
	if err := checker.RequireTeamPermission(r, orgID, teamID, "team.inboxes.create"); err != nil {
		t.Fatalf("team member should create inboxes: %v", err)
	}
	if err := checker.RequireTeamPermission(r, orgID, teamID, "team.members.manage"); !errors.Is(err, ErrInsufficientTeam) {
		t.Fatalf("team member must not manage members: %v", err)
	}
}

// A rank-2 org role that does NOT hold the team key gets nothing from rank.
func TestOrgFallbackRequiresExplicitKey(t *testing.T) {
	repo := &mockRolePermissionRepo{
		orgRoles: []Role{{Value: "auditor", Rank: 9, Permissions: []string{"org.view"}}},
	}
	cache, err := NewPermissionCache(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	userID, orgID, teamID := uuid.New(), uuid.New(), uuid.New()
	checker := NewChecker(
		&mockOrgMembershipRepo{membership: &domain.OrgMembership{UserID: userID, OrgID: orgID, Role: "auditor"}},
		&mockTeamMembershipRepo{err: postgres.ErrNotFound, teamOrgID: orgID},
		cache,
	)
	if err := checker.RequireTeamPermission(makeRequest(&auth.UserContext{UserID: userID}), orgID, teamID, "team.view"); err == nil {
		t.Fatal("high-rank org role without team.view must not be granted team.view")
	}
}

// ── Org role grants (escalation guard) ──

func TestRequireCanGrantOrgRole(t *testing.T) {
	cache := newSeededCache(t)
	orgID := uuid.New()
	cases := []struct {
		actorRole string
		newRole   string
		sysAdmin  bool
		ok        bool
	}{
		{OrgAdmin, OrgMember, false, true},
		{OrgAdmin, OrgAdmin, false, false},
		{OrgAdmin, OrgOwner, false, false},
		{OrgOwner, OrgAdmin, false, true},
		{OrgOwner, OrgOwner, false, true},
		{OrgMember, OrgMember, false, false},
		{"", OrgOwner, true, true},
	}
	for _, tc := range cases {
		actorID := uuid.New()
		orgRepo := &mockOrgMembershipRepoByUser{memberships: map[uuid.UUID]*domain.OrgMembership{}}
		if tc.actorRole != "" {
			orgRepo.memberships[actorID] = &domain.OrgMembership{UserID: actorID, OrgID: orgID, Role: tc.actorRole}
		}
		checker := NewChecker(orgRepo, &mockTeamMembershipRepo{}, cache)
		r := makeRequest(&auth.UserContext{UserID: actorID, IsSystemAdmin: tc.sysAdmin})
		err := checker.RequireCanGrantOrgRole(r, orgID, tc.newRole)
		if (err == nil) != tc.ok {
			t.Errorf("actor=%q grant %q sysadmin=%v: err=%v, want ok=%v", tc.actorRole, tc.newRole, tc.sysAdmin, err, tc.ok)
		}
	}
}

// ── Team rank checks with org override ──

type teamMembershipsByUser struct {
	byUser    map[uuid.UUID]*domain.TeamMembership
	teamOrgID uuid.UUID
}

func (m *teamMembershipsByUser) GetMembership(_ context.Context, userID, _ uuid.UUID) (*domain.TeamMembership, error) {
	if tm, ok := m.byUser[userID]; ok {
		return tm, nil
	}
	return nil, postgres.ErrNotFound
}

func (m *teamMembershipsByUser) GetTeamOrgID(_ context.Context, _ uuid.UUID) (uuid.UUID, error) {
	return m.teamOrgID, nil
}

func TestRequireTeamRankAbove(t *testing.T) {
	cache := newSeededCache(t)
	orgID, teamID := uuid.New(), uuid.New()
	lead, member, orgAdmin, orgOwnerLead, plainOrgMember := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()

	orgRepo := &mockOrgMembershipRepoByUser{memberships: map[uuid.UUID]*domain.OrgMembership{
		lead:           {UserID: lead, Role: OrgMember},
		member:         {UserID: member, Role: OrgMember},
		orgAdmin:       {UserID: orgAdmin, Role: OrgAdmin},
		orgOwnerLead:   {UserID: orgOwnerLead, Role: OrgOwner},
		plainOrgMember: {UserID: plainOrgMember, Role: OrgMember},
	}}
	teamRepo := &teamMembershipsByUser{teamOrgID: orgID, byUser: map[uuid.UUID]*domain.TeamMembership{
		lead:         {UserID: lead, Role: TeamLead},
		member:       {UserID: member, Role: TeamMember},
		orgOwnerLead: {UserID: orgOwnerLead, Role: TeamLead},
	}}
	// Make team member rank lower than lead for this test.
	cache.mu.Lock()
	cache.ranks[cacheKey(ScopeTeam, TeamMember)] = 1
	cache.mu.Unlock()
	checker := NewChecker(orgRepo, teamRepo, cache)

	check := func(actor, target uuid.UUID) error {
		return checker.RequireTeamRankAbove(makeRequest(&auth.UserContext{UserID: actor}), orgID, teamID, target)
	}

	if err := check(lead, member); err != nil {
		t.Errorf("lead over member: %v", err)
	}
	if err := check(member, lead); err == nil {
		t.Error("member must not modify lead")
	}
	// Org admin is not in the team but may manage it via org rank.
	if err := check(orgAdmin, member); err != nil {
		t.Errorf("org admin over team member: %v", err)
	}
	if err := check(orgAdmin, lead); err != nil {
		t.Errorf("org admin over a team lead who is an org member: %v", err)
	}
	// ...but not a team lead who outranks them in the org.
	if err := check(orgAdmin, orgOwnerLead); err == nil {
		t.Error("org admin must not modify an org owner")
	}
	// An org member outside the team has no override.
	if err := check(plainOrgMember, member); err == nil {
		t.Error("org member outside the team must not modify members")
	}
	// Target outside the team.
	if err := check(lead, plainOrgMember); !errors.Is(err, ErrNotTeamMember) {
		t.Errorf("target not in team: got %v, want ErrNotTeamMember", err)
	}
}

func TestRequireCanGrantTeamRole(t *testing.T) {
	cache := newSeededCache(t)
	orgID, teamID := uuid.New(), uuid.New()
	lead, member, orgAdmin, outsider := uuid.New(), uuid.New(), uuid.New(), uuid.New()

	orgRepo := &mockOrgMembershipRepoByUser{memberships: map[uuid.UUID]*domain.OrgMembership{
		lead:     {UserID: lead, Role: OrgMember},
		member:   {UserID: member, Role: OrgMember},
		orgAdmin: {UserID: orgAdmin, Role: OrgAdmin},
		outsider: {UserID: outsider, Role: OrgMember},
	}}
	teamRepo := &teamMembershipsByUser{teamOrgID: orgID, byUser: map[uuid.UUID]*domain.TeamMembership{
		lead:   {UserID: lead, Role: TeamLead},
		member: {UserID: member, Role: TeamMember},
	}}
	cache.mu.Lock()
	cache.ranks[cacheKey(ScopeTeam, TeamMember)] = 1
	cache.mu.Unlock()
	checker := NewChecker(orgRepo, teamRepo, cache)

	grant := func(actor uuid.UUID, role string) error {
		return checker.RequireCanGrantTeamRole(makeRequest(&auth.UserContext{UserID: actor}), orgID, teamID, role)
	}
	if err := grant(lead, TeamLead); err != nil {
		t.Errorf("lead granting lead: %v", err)
	}
	if err := grant(member, TeamMember); err != nil {
		t.Errorf("member granting member: %v", err)
	}
	if err := grant(member, TeamLead); !errors.Is(err, ErrCannotGrantRole) {
		t.Errorf("member granting lead: got %v, want ErrCannotGrantRole", err)
	}
	if err := grant(orgAdmin, TeamLead); err != nil {
		t.Errorf("org admin granting lead: %v", err)
	}
	if err := grant(outsider, TeamMember); err == nil {
		t.Error("org member outside the team granted a team role")
	}
	sysadmin := makeRequest(&auth.UserContext{UserID: uuid.New(), IsSystemAdmin: true})
	if err := checker.RequireCanGrantTeamRole(sysadmin, orgID, teamID, TeamLead); err != nil {
		t.Errorf("sysadmin: %v", err)
	}
}
