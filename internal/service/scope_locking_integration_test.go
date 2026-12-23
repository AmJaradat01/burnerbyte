package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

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

// Deleting an organization with 20,000+ users once failed with "out of
// shared memory" (SQLSTATE 53200): it took one advisory lock per member and
// per audit-log actor. The access locks are striped now, so the delete takes
// at most postgres.UserAccessBuckets of them however large the org is.
func TestDeleteOrg_LargeOrgTakesBoundedLocksIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("seeds 25,000 users")
	}
	pool := svcTestPool(t)
	f := newDeletionFixture(t, pool)
	orgSvc := newOrgSvcDB(pool)
	orgSvc.SetMemberAccessDeps(postgres.NewInboxRepo(pool), f.keys, nil, nil)
	ctx := context.Background()

	const members, historical = 20001, 5000
	fx := seedInboxFixture(t, pool)
	// Members, and past users who only appear in the audit log.
	mustExec(t, pool, `
		WITH u AS (
			INSERT INTO users (id, email, display_name, email_verified)
			SELECT gen_random_uuid(), 'big-' || gen_random_uuid() || '@corp.com', 'Big', false
			  FROM generate_series(1, $2::int)
			RETURNING id)
		INSERT INTO org_memberships (id, user_id, org_id, role)
		SELECT gen_random_uuid(), id, $1, 'member' FROM u`, fx.org, members)
	mustExec(t, pool, `
		WITH u AS (
			INSERT INTO users (id, email, display_name, email_verified)
			SELECT gen_random_uuid(), 'old-' || gen_random_uuid() || '@corp.com', 'Old', false
			  FROM generate_series(1, $2::int)
			RETURNING id)
		INSERT INTO audit_logs (org_id, actor_id, action, resource_type, resource_id)
		SELECT $1, id, 'member.removed', 'user', id FROM u`, fx.org, historical)
	t.Cleanup(func() {
		mustExec(t, pool, `DELETE FROM users WHERE email LIKE 'big-%@corp.com' OR email LIKE 'old-%@corp.com'`)
	})

	users, err := postgres.ScopeUserIDs(ctx, pool, postgres.RowScope{OrgID: fx.org})
	if err != nil {
		t.Fatal(err)
	}
	if len(users) < members+historical {
		t.Fatalf("scope lists %d users, want at least %d", len(users), members+historical)
	}

	var advisory int
	scopeLockedHook = func(ctx context.Context, tx pgx.Tx) {
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM pg_locks
			 WHERE locktype = 'advisory' AND pid = pg_backend_pid()`).Scan(&advisory); err != nil {
			t.Errorf("count locks: %v", err)
		}
	}
	t.Cleanup(func() { scopeLockedHook = nil })

	if err := orgSvc.DeleteOrg(ctx, fx.org); err != nil {
		t.Fatalf("delete org with %d users: %v", len(users), err)
	}
	// The access buckets, plus the owners guard lock.
	if advisory == 0 || advisory > postgres.UserAccessBuckets+1 {
		t.Fatalf("delete held %d advisory locks, want 1..%d", advisory, postgres.UserAccessBuckets+1)
	}
	t.Logf("%d users in scope, %d advisory locks held", len(users), advisory)
	if n := count(t, pool, `SELECT COUNT(*) FROM organizations WHERE id = $1`, fx.org); n != 0 {
		t.Fatal("org still exists")
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM org_memberships WHERE org_id = $1`, fx.org); n != 0 {
		t.Fatalf("%d memberships left", n)
	}
}

// The bucket function is what every path must agree on: it is stable, in
// range, and spreads ids across the buckets.
func TestUserAccessBuckets(t *testing.T) {
	id := uuid.MustParse("6f1c1b8e-4a4c-4c39-9a53-1f6f1b2a3c4d")
	if a, b := postgres.UserAccessBucket(id), postgres.UserAccessBucket(id); a != b {
		t.Fatal("bucket is not stable")
	}
	hits := make(map[int32]int)
	ids := make([]uuid.UUID, 50000)
	for i := range ids {
		ids[i] = uuid.New()
		b := postgres.UserAccessBucket(ids[i])
		if b < 0 || b >= postgres.UserAccessBuckets {
			t.Fatalf("bucket %d out of range", b)
		}
		hits[b]++
	}
	if len(hits) != postgres.UserAccessBuckets {
		t.Fatalf("50,000 ids hit %d of %d buckets", len(hits), postgres.UserAccessBuckets)
	}
	got := postgres.UserAccessBucketsOf(ids)
	if len(got) != postgres.UserAccessBuckets {
		t.Fatalf("UserAccessBucketsOf returned %d buckets", len(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i] <= got[i-1] {
			t.Fatal("buckets are not strictly ascending")
		}
	}
}

// Giving up after scopeLockAttempts stale attempts is reported as
// ErrConcurrentChanges, which handlers answer 409.
func TestWithScopeRetry_GivesUpWithConcurrentChanges(t *testing.T) {
	attempts := 0
	err := withScopeRetry(func() error { attempts++; return errScopeUsersStale })
	if !errors.Is(err, ErrConcurrentChanges) {
		t.Fatalf("err = %v, want ErrConcurrentChanges", err)
	}
	if attempts != scopeLockAttempts {
		t.Fatalf("%d attempts, want %d", attempts, scopeLockAttempts)
	}
}
