package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// DB-backed tests for the global lock order of the operations that delete or
// cascade over rows linked to users (see scope_locking.go), run concurrently
// with the per-user operations they share those rows with.

// raceRounds runs op and other concurrently, rounds times, each on a fresh
// fixture from seed, and fails on a deadlock or an error other than the
// ones accepted for other (which may find its target already gone).
func raceRounds(t *testing.T, rounds int, seed func() inboxFixture,
	op func(ctx context.Context, fx inboxFixture) error,
	other func(ctx context.Context, fx inboxFixture) error,
	check func(t *testing.T, i int, fx inboxFixture),
) {
	t.Helper()
	ctx := context.Background()
	for i := 0; i < rounds; i++ {
		fx := seed()
		start := make(chan struct{})
		var wg sync.WaitGroup
		var opErr, otherErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			opErr = op(ctx, fx)
		}()
		go func() {
			defer wg.Done()
			<-start
			otherErr = other(ctx, fx)
		}()
		close(start)
		wg.Wait()

		if isDeadlock(opErr) || isDeadlock(otherErr) {
			t.Fatalf("round %d: deadlock: %v / %v", i, opErr, otherErr)
		}
		if opErr != nil {
			t.Fatalf("round %d: %v", i, opErr)
		}
		// The other operation ran first or found its target gone. Bulk
		// removal on a deleted team counts no leads left and refuses with
		// its last-lead message.
		if otherErr != nil && !errors.Is(otherErr, postgres.ErrNotFound) &&
			!strings.Contains(otherErr.Error(), "zero leads") {
			t.Fatalf("round %d: concurrent operation: %v", i, otherErr)
		}
		check(t, i, fx)
	}
}

// Deleting an organization cascades over its memberships, teams, domains,
// assignments and inboxes while member deactivation and removal, account
// deletion and team deletion in the same org touch those rows in their own
// order. All take the per-user access locks first now.
func TestDeleteOrg_NoDeadlockWithMemberAndTeamChangesIntegration(t *testing.T) {
	pool := svcTestPool(t)
	f := newDeletionFixture(t, pool)
	orgSvc := newOrgSvcDB(pool)
	orgSvc.SetMemberAccessDeps(postgres.NewInboxRepo(pool), f.keys, nil, nil)
	teamSvc := NewTeamService(pool, postgres.NewTeamRepo(pool), postgres.NewOrgRepo(pool), postgres.NewUserRepo(pool), nil, testCfg())
	teamSvc.SetInboxDeps(postgres.NewInboxRepo(pool), f.keys)

	others := map[string]func(ctx context.Context, fx inboxFixture) error{
		"deactivate in org": func(ctx context.Context, fx inboxFixture) error {
			_, err := orgSvc.DeactivateUser(ctx, fx.org, fx.user)
			return err
		},
		"remove from team": func(ctx context.Context, fx inboxFixture) error {
			return teamSvc.RemoveMember(ctx, fx.team, fx.user)
		},
		"bulk remove from team": func(ctx context.Context, fx inboxFixture) error {
			_, err := teamSvc.BulkRemoveMembers(ctx, fx.team, []uuid.UUID{fx.user})
			return err
		},
		"delete account": func(ctx context.Context, fx inboxFixture) error {
			return f.svc.DeleteUser(ctx, fx.user)
		},
		"delete team": func(ctx context.Context, fx inboxFixture) error {
			return teamSvc.DeleteTeam(ctx, fx.org, fx.team)
		},
	}
	seed := func() inboxFixture {
		fx := seedInboxFixture(t, pool)
		owner := newUser(t, pool)
		seedOrgMember(t, pool, fx.org, owner, rbac.OrgOwner)
		seedTeamMember(t, pool, fx.team, owner, rbac.TeamLead)
		// A second team on the same domain, so the org delete spans more
		// than the team the other operation touches.
		team2 := seedTeam(t, pool, fx.org, false)
		a2 := seedAssignment(t, pool, team2, fx.domainID, "full")
		seedTeamMember(t, pool, team2, fx.user, rbac.TeamMember)
		for j := 0; j < 3; j++ {
			seedInbox(t, pool, fx.assignment, fx.domainID, fx.user, fx.domainName)
			seedInbox(t, pool, fx.assignment, fx.domainID, owner, fx.domainName)
			seedInbox(t, pool, a2, fx.domainID, fx.user, fx.domainName)
		}
		return fx
	}
	for name, other := range others {
		t.Run(name, func(t *testing.T) {
			raceRounds(t, 25, seed,
				func(ctx context.Context, fx inboxFixture) error { return orgSvc.DeleteOrg(ctx, fx.org) },
				other,
				func(t *testing.T, i int, fx inboxFixture) {
					if n := count(t, pool, `SELECT COUNT(*) FROM organizations WHERE id = $1`, fx.org); n != 0 {
						t.Fatalf("round %d: org still exists", i)
					}
					if n := count(t, pool, `SELECT COUNT(*) FROM inboxes WHERE domain_id = $1`, fx.domainID); n != 0 {
						t.Fatalf("round %d: %d inboxes left", i, n)
					}
				})
		})
	}
}
