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

// Deleting a team removes its memberships and inboxes by cascade, in the
// order Postgres runs the cascades, while deactivating a member, removing
// them from the team or deleting their account touch the same membership and
// inbox rows in their own order. The team delete now takes the per-user
// access lock of every user with rows on the team first, like the others,
// so the two queue instead of deadlocking.
func TestDeleteTeam_NoDeadlockWithMemberRemovalIntegration(t *testing.T) {
	pool := svcTestPool(t)
	f := newDeletionFixture(t, pool)
	orgSvc := newOrgSvcDB(pool)
	orgSvc.SetMemberAccessDeps(postgres.NewInboxRepo(pool), f.keys, nil, nil)
	teamSvc := NewTeamService(pool, postgres.NewTeamRepo(pool), postgres.NewOrgRepo(pool), postgres.NewUserRepo(pool), nil, testCfg())
	teamSvc.SetInboxDeps(postgres.NewInboxRepo(pool), f.keys)

	removers := map[string]func(ctx context.Context, org, team, uid uuid.UUID) error{
		"deactivate in org": func(ctx context.Context, org, _, uid uuid.UUID) error {
			_, err := orgSvc.DeactivateUser(ctx, org, uid)
			return err
		},
		"remove from team": func(ctx context.Context, _, team, uid uuid.UUID) error {
			return teamSvc.RemoveMember(ctx, team, uid)
		},
		"bulk remove from team": func(ctx context.Context, _, team, uid uuid.UUID) error {
			_, err := teamSvc.BulkRemoveMembers(ctx, team, []uuid.UUID{uid})
			return err
		},
		"delete account": func(ctx context.Context, _, _, uid uuid.UUID) error {
			return f.svc.DeleteUser(ctx, uid)
		},
	}
	const rounds = 25
	for name, remove := range removers {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			for i := 0; i < rounds; i++ {
				fx := seedInboxFixture(t, pool)
				other := newUser(t, pool)
				seedOrgMember(t, pool, fx.org, other, rbac.OrgMember)
				seedTeamMember(t, pool, fx.team, other, rbac.TeamLead)
				for j := 0; j < 3; j++ {
					seedInbox(t, pool, fx.assignment, fx.domainID, fx.user, fx.domainName)
					seedInbox(t, pool, fx.assignment, fx.domainID, other, fx.domainName)
				}

				start := make(chan struct{})
				var wg sync.WaitGroup
				var delErr, remErr error
				wg.Add(2)
				go func() {
					defer wg.Done()
					<-start
					delErr = teamSvc.DeleteTeam(ctx, fx.org, fx.team)
				}()
				go func() {
					defer wg.Done()
					<-start
					remErr = remove(ctx, fx.org, fx.team, fx.user)
				}()
				close(start)
				wg.Wait()

				if isDeadlock(delErr) || isDeadlock(remErr) {
					t.Fatalf("round %d: deadlock: delete team=%v remove=%v", i, delErr, remErr)
				}
				if delErr != nil {
					t.Fatalf("round %d: delete team: %v", i, delErr)
				}
				// The removal either ran first or found the team (or the
				// membership) gone. Bulk removal on a deleted team counts
				// no leads left and refuses with its last-lead message.
				if remErr != nil && !errors.Is(remErr, postgres.ErrNotFound) &&
					!strings.Contains(remErr.Error(), "zero leads") {
					t.Fatalf("round %d: remove: %v", i, remErr)
				}
				if n := count(t, pool, `SELECT COUNT(*) FROM teams WHERE id = $1`, fx.team); n != 0 {
					t.Fatalf("round %d: team still exists", i)
				}
				if n := count(t, pool, `SELECT COUNT(*) FROM inboxes WHERE domain_id = $1`, fx.domainID); n != 0 {
					t.Fatalf("round %d: %d inboxes left on the team's domain", i, n)
				}
			}
		})
	}
}

// A user who gains rows on the team after the delete listed its users (here:
// joins it) makes the delete start over with that user's lock as well, and
// the team is still deleted.
func TestDeleteTeam_RelistsUsersUnderLockIntegration(t *testing.T) {
	pool := svcTestPool(t)
	f := newDeletionFixture(t, pool)
	teamSvc := NewTeamService(pool, postgres.NewTeamRepo(pool), postgres.NewOrgRepo(pool), postgres.NewUserRepo(pool), nil, testCfg())
	teamSvc.SetInboxDeps(postgres.NewInboxRepo(pool), f.keys)
	ctx := context.Background()

	fx := seedInboxFixture(t, pool)
	// The joiner's access bucket must not already be held by the delete's
	// first pass, or the joiner is covered and no restart is needed (see
	// TestDeleteTeam_JoinerInHeldBucketIntegration).
	scopeUsers, err := postgres.ScopeUserIDs(ctx, pool, postgres.RowScope{TeamIDs: []uuid.UUID{fx.team}})
	if err != nil {
		t.Fatal(err)
	}
	joiner := seedUserOutsideBuckets(t, pool, postgres.UserAccessBucketsOf(scopeUsers))
	seedOrgMember(t, pool, fx.org, joiner, rbac.OrgMember)

	// The join is in a transaction that holds the user-access lock of an
	// existing member, so the delete lists the users, then waits for that
	// lock while the join commits.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := postgres.LockUsersAccess(ctx, tx, fx.user); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO team_memberships (id, user_id, team_id, role) VALUES ($1, $2, $3, 'member')`, uuid.New(), joiner, fx.team); err != nil {
		t.Fatal(err)
	}

	var stale int
	scopeAttemptHook = func(err error) {
		if errors.Is(err, errScopeUsersStale) {
			stale++
		}
	}
	t.Cleanup(func() { scopeAttemptHook = nil })

	done := make(chan error, 1)
	go func() { done <- teamSvc.DeleteTeam(ctx, fx.org, fx.team) }()
	waitForLockWaiter(t, pool, done)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("delete team: %v", err)
	}
	if stale != 1 {
		t.Fatalf("stale attempts = %d, want 1 (the joiner was not locked on the first pass)", stale)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM team_memberships WHERE team_id = $1`, fx.team); n != 0 {
		t.Fatalf("%d memberships left", n)
	}
}

// A joiner whose access bucket the delete already holds is covered by it:
// the delete does not start over, and still removes the joiner's rows.
func TestDeleteTeam_JoinerInHeldBucketIntegration(t *testing.T) {
	pool := svcTestPool(t)
	f := newDeletionFixture(t, pool)
	teamSvc := NewTeamService(pool, postgres.NewTeamRepo(pool), postgres.NewOrgRepo(pool), postgres.NewUserRepo(pool), nil, testCfg())
	teamSvc.SetInboxDeps(postgres.NewInboxRepo(pool), f.keys)
	ctx := context.Background()

	fx := seedInboxFixture(t, pool)
	joiner := seedUserInBucket(t, pool, postgres.UserAccessBucket(fx.user))
	seedOrgMember(t, pool, fx.org, joiner, rbac.OrgMember)

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := postgres.LockUsersAccess(ctx, tx, fx.user); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO team_memberships (id, user_id, team_id, role) VALUES ($1, $2, $3, 'member')`, uuid.New(), joiner, fx.team); err != nil {
		t.Fatal(err)
	}

	var stale int
	scopeAttemptHook = func(err error) {
		if errors.Is(err, errScopeUsersStale) {
			stale++
		}
	}
	t.Cleanup(func() { scopeAttemptHook = nil })

	done := make(chan error, 1)
	go func() { done <- teamSvc.DeleteTeam(ctx, fx.org, fx.team) }()
	waitForLockWaiter(t, pool, done)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("delete team: %v", err)
	}
	if stale != 0 {
		t.Fatalf("stale attempts = %d, want 0 (the joiner's bucket was already held)", stale)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM team_memberships WHERE team_id = $1`, fx.team); n != 0 {
		t.Fatalf("%d memberships left", n)
	}
}
