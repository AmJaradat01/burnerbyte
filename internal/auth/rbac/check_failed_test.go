package rbac

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// A lookup that fails (a timeout, a dropped connection) is not an answer
// about the caller's access. It must come back as ErrCheckFailed, carrying
// the cause, and never as a denial: denials are final for live sockets and
// answered with 403/404, while a failed check is retried or answered 500.
func TestChecksReportLookupFailuresAsCheckFailed(t *testing.T) {
	cache := newCheckCache(t)
	orgID, teamID := uuid.New(), uuid.New()
	dbDown := fmt.Errorf("get membership: %w", context.DeadlineExceeded)
	user := &auth.UserContext{UserID: uuid.New()}
	ctx := context.WithValue(context.Background(), auth.UserContextKey, user)
	req := makeRequest(user)

	member := &domain.TeamMembership{Role: "member"}
	viewer := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, ErrCheckFailed) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want ErrCheckFailed wrapping the cause", err)
		}
		for _, denial := range []error{ErrNotTeamMember, ErrNotOrgMember, ErrInsufficientTeam, ErrInsufficientOrg, ErrRankTooLow, ErrCannotGrantRole} {
			if errors.Is(err, denial) {
				t.Fatalf("err = %v also reads as the denial %v", err, denial)
			}
		}
	}

	t.Run("team lookup fails", func(t *testing.T) {
		c := NewChecker(&mockOrgMembershipRepo{err: postgres.ErrNotFound}, &mockTeamMembershipRepo{teamOrgErr: dbDown}, cache)
		viewer(t, c.RequireTeamPermissionCtx(ctx, orgID, teamID, "team.emails.view"))
	})
	t.Run("team membership lookup fails", func(t *testing.T) {
		c := NewChecker(&mockOrgMembershipRepo{err: postgres.ErrNotFound}, &mockTeamMembershipRepo{err: dbDown, teamOrgID: orgID}, cache)
		viewer(t, c.RequireTeamPermissionCtx(ctx, orgID, teamID, "team.emails.view"))
	})
	t.Run("org fallback fails and the team role does not grant it", func(t *testing.T) {
		c := NewChecker(&mockOrgMembershipRepo{err: dbDown}, &mockTeamMembershipRepo{membership: member, teamOrgID: orgID}, cache)
		viewer(t, c.RequireTeamPermissionCtx(ctx, orgID, teamID, "team.webhooks.manage"))
	})
	t.Run("org fallback fails but the team role grants it", func(t *testing.T) {
		c := NewChecker(&mockOrgMembershipRepo{err: dbDown}, &mockTeamMembershipRepo{membership: member, teamOrgID: orgID}, cache)
		if err := c.RequireTeamPermissionCtx(ctx, orgID, teamID, "team.emails.view"); err != nil {
			t.Fatalf("err = %v, want access", err)
		}
	})
	t.Run("org fallback fails and the caller is not on the team", func(t *testing.T) {
		c := NewChecker(&mockOrgMembershipRepo{err: dbDown}, &mockTeamMembershipRepo{err: postgres.ErrNotFound, teamOrgID: orgID}, cache)
		viewer(t, c.RequireTeamPermissionCtx(ctx, orgID, teamID, "team.emails.view"))
	})
	t.Run("org permission lookup fails", func(t *testing.T) {
		c := NewChecker(&mockOrgMembershipRepo{err: dbDown}, &mockTeamMembershipRepo{}, cache)
		viewer(t, c.RequireOrgPermission(req, orgID, "org.view"))
	})
	t.Run("org rank lookup fails", func(t *testing.T) {
		c := NewChecker(&mockOrgMembershipRepo{err: dbDown}, &mockTeamMembershipRepo{}, cache)
		viewer(t, c.RequireRankAbove(req, orgID, uuid.New()))
		viewer(t, c.RequireCanGrantOrgRole(req, orgID, "member"))
	})
	t.Run("team rank lookup fails", func(t *testing.T) {
		c := NewChecker(&mockOrgMembershipRepo{err: postgres.ErrNotFound}, &mockTeamMembershipRepo{err: dbDown, teamOrgID: orgID}, cache)
		viewer(t, c.RequireTeamRankAbove(req, orgID, teamID, uuid.New()))
		viewer(t, c.RequireCanGrantTeamRoleCtx(ctx, orgID, teamID, "member"))
	})
	t.Run("org override lookup fails for team rank", func(t *testing.T) {
		c := NewChecker(&mockOrgMembershipRepo{err: dbDown}, &mockTeamMembershipRepo{membership: member, teamOrgID: orgID}, cache)
		viewer(t, c.RequireTeamRankAbove(req, orgID, teamID, uuid.New()))
	})

	// Rows that do not exist are still denials, exactly as before.
	t.Run("not found stays a denial", func(t *testing.T) {
		c := NewChecker(&mockOrgMembershipRepo{err: postgres.ErrNotFound}, &mockTeamMembershipRepo{teamOrgErr: postgres.ErrNotFound}, cache)
		if err := c.RequireTeamPermissionCtx(ctx, orgID, teamID, "team.emails.view"); !errors.Is(err, ErrNotTeamMember) || errors.Is(err, ErrCheckFailed) {
			t.Fatalf("unknown team: %v", err)
		}
		c = NewChecker(&mockOrgMembershipRepo{err: postgres.ErrNotFound}, &mockTeamMembershipRepo{err: postgres.ErrNotFound, teamOrgID: orgID}, cache)
		if err := c.RequireTeamPermissionCtx(ctx, orgID, teamID, "team.emails.view"); !errors.Is(err, ErrNotTeamMember) {
			t.Fatalf("not a member: %v", err)
		}
		if err := c.RequireOrgPermission(req, orgID, "org.view"); !errors.Is(err, ErrNotOrgMember) {
			t.Fatalf("not an org member: %v", err)
		}
		if err := c.RequireTeamRankAbove(req, orgID, teamID, uuid.New()); !errors.Is(err, ErrNotTeamMember) {
			t.Fatalf("target not on the team: %v", err)
		}
		c = NewChecker(&mockOrgMembershipRepo{err: postgres.ErrNotFound}, &mockTeamMembershipRepo{membership: member, teamOrgID: orgID}, cache)
		if err := c.RequireTeamPermissionCtx(ctx, orgID, teamID, "team.webhooks.manage"); !errors.Is(err, ErrInsufficientTeam) {
			t.Fatalf("role without the permission: %v", err)
		}
	})
}

func newCheckCache(t *testing.T) *PermissionCache {
	t.Helper()
	cache, err := NewPermissionCache(context.Background(), &mockRolePermissionRepo{
		orgRoles: []Role{{Value: "admin", Rank: 2, Permissions: []string{"org.view"}}, {Value: "member", Rank: 1}},
		teamRoles: []Role{
			{Value: "lead", Rank: 2, Permissions: []string{"team.emails.view", "team.webhooks.manage"}},
			{Value: "member", Rank: 1, Permissions: []string{"team.emails.view"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return cache
}
