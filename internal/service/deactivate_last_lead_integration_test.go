package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// Deactivating a member refuses, with a conflict (409), to leave a team of
// the org without a lead, as removing them from the team does.
func TestDeactivateUser_LastLeadGuardIntegration(t *testing.T) {
	pool := svcTestPool(t)
	f := newDeletionFixture(t, pool)
	orgSvc := newOrgSvcDB(pool)
	orgSvc.SetMemberAccessDeps(postgres.NewInboxRepo(pool), f.keys, nil, nil)
	ctx := context.Background()

	fx := seedInboxFixture(t, pool)
	lead := newUser(t, pool)
	seedOrgMember(t, pool, fx.org, lead, rbac.OrgMember)
	seedTeamMember(t, pool, fx.team, lead, rbac.TeamLead)
	mustExec(t, pool, `UPDATE teams SET name = 'Platform' WHERE id = $1`, fx.team)

	_, err := orgSvc.DeactivateUser(ctx, fx.org, lead)
	if !errors.Is(err, postgres.ErrConflict) || !strings.Contains(err.Error(), "last lead of Platform") {
		t.Fatalf("deactivating the only lead: %v, want a conflict naming the team", err)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM team_memberships WHERE team_id = $1 AND role = 'lead'`, fx.team); n != 1 {
		t.Fatalf("%d leads left, want 1", n)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM org_memberships WHERE org_id = $1 AND user_id = $2`, fx.org, lead); n != 1 {
		t.Fatal("the refused deactivation removed the membership")
	}

	// With a second lead, either can go.
	other := newUser(t, pool)
	seedOrgMember(t, pool, fx.org, other, rbac.OrgMember)
	seedTeamMember(t, pool, fx.team, other, rbac.TeamLead)
	if _, err := orgSvc.DeactivateUser(ctx, fx.org, lead); err != nil {
		t.Fatalf("deactivating one of two leads: %v", err)
	}
	if _, err := orgSvc.DeactivateUser(ctx, fx.org, other); !errors.Is(err, postgres.ErrConflict) {
		t.Fatalf("deactivating the remaining lead: %v, want a conflict", err)
	}
}

// Two leads deactivated at once, or one deactivated while the other is
// removed from the team: one succeeds and the team keeps a lead.
func TestDeactivateUser_ConcurrentLeadsKeepOneIntegration(t *testing.T) {
	pool := svcTestPool(t)
	f := newDeletionFixture(t, pool)
	orgSvc := newOrgSvcDB(pool)
	orgSvc.SetMemberAccessDeps(postgres.NewInboxRepo(pool), f.keys, nil, nil)
	teamSvc := NewTeamService(pool, postgres.NewTeamRepo(pool), postgres.NewOrgRepo(pool), postgres.NewUserRepo(pool), nil, testCfg())
	teamSvc.SetInboxDeps(postgres.NewInboxRepo(pool), f.keys)

	others := map[string]func(ctx context.Context, fx inboxFixture, b string) error{
		"deactivate": func(ctx context.Context, fx inboxFixture, _ string) error {
			_, err := orgSvc.DeactivateUser(ctx, fx.org, fx.user)
			return err
		},
		"remove from team": func(ctx context.Context, fx inboxFixture, _ string) error {
			return teamSvc.RemoveMember(ctx, fx.team, fx.user)
		},
	}
	for name, other := range others {
		t.Run(name, func(t *testing.T) {
			for round := 0; round < 15; round++ {
				fx := seedInboxFixture(t, pool)
				mustExec(t, pool, `UPDATE team_memberships SET role = 'lead' WHERE team_id = $1 AND user_id = $2`, fx.team, fx.user)
				second := newUser(t, pool)
				seedOrgMember(t, pool, fx.org, second, rbac.OrgMember)
				seedTeamMember(t, pool, fx.team, second, rbac.TeamLead)

				ctx := context.Background()
				start := make(chan struct{})
				var wg sync.WaitGroup
				var errA, errB error
				wg.Add(2)
				go func() {
					defer wg.Done()
					<-start
					_, errA = orgSvc.DeactivateUser(ctx, fx.org, second)
				}()
				go func() {
					defer wg.Done()
					<-start
					errB = other(ctx, fx, "")
				}()
				close(start)
				wg.Wait()

				if (errA == nil) == (errB == nil) {
					t.Fatalf("round %d: want exactly one to succeed, got %v and %v", round, errA, errB)
				}
				if n := count(t, pool, `SELECT COUNT(*) FROM team_memberships WHERE team_id = $1 AND role = 'lead'`, fx.team); n != 1 {
					t.Fatalf("round %d: %d leads left, want 1", round, n)
				}
			}
		})
	}
}
