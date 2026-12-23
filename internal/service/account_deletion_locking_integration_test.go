package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// DB-backed tests for the lock order of account deletion against the other
// paths that remove a user's memberships and expire their inboxes, and for
// the deletion guard reading the user's roles under lock.

func isDeadlock(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "40P01" ||
		err != nil && strings.Contains(err.Error(), "deadlock")
}

// Deleting an account while the same user is deactivated in an org or
// removed from a team used to deadlock: deletion expired the user's inboxes
// and then deleted their memberships (cascade), the others did the reverse.
// Both now take the per-user access lock first.
func TestAccountDeletion_NoDeadlockWithMemberRemovalIntegration(t *testing.T) {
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
	}
	const rounds = 25
	for name, remove := range removers {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			for i := 0; i < rounds; i++ {
				fx := seedInboxFixture(t, pool)
				// A lead who stays, so removing the user is never refused.
				seedTeamMember(t, pool, fx.team, newUser(t, pool), rbac.TeamLead)
				for j := 0; j < 3; j++ {
					seedInbox(t, pool, fx.assignment, fx.domainID, fx.user, fx.domainName)
				}

				start := make(chan struct{})
				var wg sync.WaitGroup
				var delErr, remErr error
				wg.Add(2)
				go func() {
					defer wg.Done()
					<-start
					delErr = f.svc.DeleteUser(ctx, fx.user)
				}()
				go func() {
					defer wg.Done()
					<-start
					remErr = remove(ctx, fx.org, fx.team, fx.user)
				}()
				close(start)
				wg.Wait()

				if isDeadlock(delErr) || isDeadlock(remErr) {
					t.Fatalf("round %d: deadlock: delete=%v remove=%v", i, delErr, remErr)
				}
				if delErr != nil {
					t.Fatalf("round %d: delete: %v", i, delErr)
				}
				// The removal either ran first or found the user gone.
				if remErr != nil && !errors.Is(remErr, postgres.ErrNotFound) {
					t.Fatalf("round %d: remove: %v", i, remErr)
				}
				if userExists(t, pool, fx.user) {
					t.Fatalf("round %d: account still exists", i)
				}
				if n := count(t, pool, `SELECT COUNT(*) FROM inboxes WHERE domain_id = $1 AND is_active AND expires_at > NOW()`, fx.domainID); n != 0 {
					t.Fatalf("round %d: %d inboxes still active", i, n)
				}
			}
		})
	}
}

// The guard locks are chosen from an unlocked read of the user's roles. A
// promotion that commits after that read used to go unnoticed: the deletion
// went ahead without the promoted org's owner lock, so the org could be left
// without an owner. The roles are now read again from the locked rows, and a
// role gained in between restarts the deletion with the right locks.
func TestAccountDeletion_RereadsRolesUnderLockIntegration(t *testing.T) {
	pool := svcTestPool(t)
	f := newDeletionFixture(t, pool)
	ctx := context.Background()

	uid := newUser(t, pool)
	prevOwner := newUser(t, pool)
	org := seedOrg2(t, pool)
	seedOrgMember(t, pool, org, uid, rbac.OrgMember)
	seedOrgMember(t, pool, org, prevOwner, rbac.OrgOwner)

	// Ownership is handed to uid in a transaction that is still open when
	// the deletion reads uid's roles.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `UPDATE org_memberships SET role = 'owner' WHERE org_id = $1 AND user_id = $2`, org, uid); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE org_memberships SET role = 'member' WHERE org_id = $1 AND user_id = $2`, org, prevOwner); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- f.svc.DeleteUser(ctx, uid) }()
	waitForLockWaiter(t, pool, done)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	b := blockedBy(t, <-done)
	if len(b.Orgs) != 1 || b.Orgs[0].ID != org {
		t.Fatalf("blockers = %+v, want org %s (uid is now its only owner)", b, org)
	}
	if !userExists(t, pool, uid) {
		t.Fatal("the account was deleted and the org left without an owner")
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM org_memberships WHERE org_id = $1 AND role = 'owner'`, org); n != 1 {
		t.Fatalf("org has %d owners, want 1", n)
	}
}

// The same for the system-admin flag.
func TestAccountDeletion_RereadsAdminFlagUnderLockIntegration(t *testing.T) {
	pool := svcTestPool(t)
	// isolateSystemAdmins demotes every system admin in the database, and the
	// last-admin rule counts them all: no other test may hold or make one.
	sweeplock.Exclusive(t, pool)
	isolateSystemAdmins(t, pool)
	f := newDeletionFixture(t, pool)
	ctx := context.Background()

	uid := newUser(t, pool)
	prevAdmin := newUser(t, pool)
	mustExec(t, pool, `UPDATE users SET is_system_admin = TRUE WHERE id = $1`, prevAdmin)

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `UPDATE users SET is_system_admin = TRUE WHERE id = $1`, uid); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET is_system_admin = FALSE WHERE id = $1`, prevAdmin); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- f.svc.DeleteUser(ctx, uid) }()
	waitForLockWaiter(t, pool, done)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if b := blockedBy(t, <-done); !b.LastSystemAdmin {
		t.Fatalf("blockers = %+v, want last_system_admin", b)
	}
	if !userExists(t, pool, uid) {
		t.Fatal("the last system admin was deleted")
	}
}
