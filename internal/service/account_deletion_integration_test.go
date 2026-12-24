package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	redisrepo "github.com/amjaradat01/burnerbyte/internal/repository/redis"
	"github.com/amjaradat01/burnerbyte/internal/smtp"
	"github.com/amjaradat01/burnerbyte/internal/testutil/ownertest"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// DB-backed tests for the account-deletion guards (last owner, last team
// lead, last system admin) and for what deletion does to the account's
// inboxes. Both entry points are covered: DeleteAccount (self) and
// DeleteUser (system admin).

type deletionFixture struct {
	svc     *AuthService
	keys    *redisrepo.InboxRepo
	router  *smtp.Router
	revoked *fakeRevocations
}

func newDeletionFixture(t *testing.T, pool *pgxpool.Pool) *deletionFixture {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	keys := redisrepo.NewInboxRepo(rdb)

	cfg := testJWTConfig()
	cfg.Password.BcryptCost = 4
	svc := NewAuthService(pool, postgres.NewUserRepo(pool), postgres.NewSessionRepo(pool),
		nil, postgres.NewEmailVerificationRepo(pool), nil, nil, nil, nil, nil,
		auth.NewTokenManager(cfg.JWT), nil, nil, cfg, nil, nil, nil)
	rev := &fakeRevocations{}
	svc.revocationCache = rev
	svc.SetInboxKeyDeleter(keys)
	return &deletionFixture{
		svc: svc, keys: keys, revoked: rev,
		router: smtp.NewRouter(postgres.NewDomainRepo(pool), keys, postgres.NewInboxRepo(pool)),
	}
}

// liveInbox seeds an active inbox for userID with its Redis delivery key, as
// inbox creation leaves it.
func (f *deletionFixture) liveInbox(t *testing.T, pool *pgxpool.Pool, userID uuid.UUID) (uuid.UUID, string) {
	t.Helper()
	org := seedOrg2(t, pool)
	team := seedTeam(t, pool, org, false)
	domID, domName := seedDomain(t, pool, org, true)
	assignment := seedAssignment(t, pool, team, domID, "full")
	id, addr := seedInbox(t, pool, assignment, domID, userID, domName)
	if err := f.keys.Set(context.Background(), addr, id.String(), time.Hour); err != nil {
		t.Fatal(err)
	}
	return id, addr
}

func blockedBy(t *testing.T, err error) AccountDeletionBlockers {
	t.Helper()
	var blocked *AccountDeletionBlockedError
	if !errors.As(err, &blocked) {
		t.Fatalf("want AccountDeletionBlockedError, got %v", err)
	}
	return blocked.Blockers
}

// isolateSystemAdmins clears every existing system-admin flag for the length
// of the test, so the "last system admin" count is the test's own; the flags
// are restored afterwards. The platform owner is demoted too, past the rule
// that keeps it an admin, so the count is right whoever owns the platform.
func isolateSystemAdmins(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ownertest.DemoteAll(t, pool)
}

func TestAccountDeletion_LastOwnerIntegration(t *testing.T) {
	pool := svcTestPool(t)
	f := newDeletionFixture(t, pool)
	ctx := context.Background()

	for name, del := range map[string]func(uid, sid uuid.UUID, email string) error{
		"self": func(uid, sid uuid.UUID, email string) error {
			return f.svc.DeleteAccount(ctx, uid, sid, domain.DeleteAccountInput{ConfirmEmail: email}, "203.0.113.5")
		},
		"admin": func(uid, _ uuid.UUID, _ string) error { return f.svc.DeleteUser(ctx, uid) },
	} {
		t.Run(name, func(t *testing.T) {
			uid, sid, email := seedSSOOnlyUser(t, pool, ago(time.Minute))
			org := seedOrg2(t, pool)
			seedOrgMember(t, pool, org, uid, rbac.OrgOwner)
			seedOrgMember(t, pool, org, newUser(t, pool), rbac.OrgAdmin)
			inboxID, addr := f.liveInbox(t, pool, uid)

			b := blockedBy(t, del(uid, sid, email))
			if len(b.Orgs) != 1 || b.Orgs[0].ID != org || len(b.Teams) != 0 || b.LastSystemAdmin {
				t.Fatalf("blockers = %+v, want just org %s", b, org)
			}
			if !userExists(t, pool, uid) {
				t.Fatal("a refused deletion must not delete the account")
			}
			if !inboxActive(t, pool, inboxID) {
				t.Fatal("a refused deletion must leave the inboxes alone")
			}
			if _, err := f.router.CanAccept(ctx, addr); err != nil {
				t.Fatalf("a refused deletion must keep delivery: %v", err)
			}

			// With a second owner the deletion goes through.
			seedOrgMember(t, pool, org, newUser(t, pool), rbac.OrgOwner)
			if err := del(uid, sid, email); err != nil {
				t.Fatalf("delete with another owner: %v", err)
			}
			if userExists(t, pool, uid) {
				t.Fatal("account still exists")
			}
			if !f.revoked.marked(uid) {
				t.Fatal("the deleted account's access tokens must be revoked")
			}
		})
	}
}

func TestAccountDeletion_LastTeamLeadIntegration(t *testing.T) {
	pool := svcTestPool(t)
	f := newDeletionFixture(t, pool)
	ctx := context.Background()

	uid := newUser(t, pool)
	org := seedOrg2(t, pool)
	seedOrgMember(t, pool, org, uid, rbac.OrgMember)
	team := seedTeam(t, pool, org, false)
	seedTeamMember(t, pool, team, uid, rbac.TeamLead)
	seedTeamMember(t, pool, team, newUser(t, pool), rbac.TeamMember)
	// A team the user co-leads does not block.
	shared := seedTeam(t, pool, org, false)
	seedTeamMember(t, pool, shared, uid, rbac.TeamLead)
	seedTeamMember(t, pool, shared, newUser(t, pool), rbac.TeamLead)

	b := blockedBy(t, f.svc.DeleteUser(ctx, uid))
	if len(b.Teams) != 1 || b.Teams[0].ID != team || b.Teams[0].OrgID != org || b.Teams[0].OrgName == "" || len(b.Orgs) != 0 {
		t.Fatalf("blockers = %+v, want just team %s", b, team)
	}

	mustExec(t, pool, `UPDATE team_memberships SET role = 'lead' WHERE team_id = $1 AND user_id <> $2`, team, uid)
	if err := f.svc.DeleteUser(ctx, uid); err != nil {
		t.Fatalf("delete after handing over the lead: %v", err)
	}
	if userExists(t, pool, uid) {
		t.Fatal("account still exists")
	}
}

func TestAccountDeletion_LastSystemAdminIntegration(t *testing.T) {
	pool := svcTestPool(t)
	// isolateSystemAdmins demotes every system admin in the database, and the
	// last-admin rule counts them all: no other test may hold or make one.
	sweeplock.Exclusive(t, pool)
	isolateSystemAdmins(t, pool)
	f := newDeletionFixture(t, pool)
	ctx := context.Background()

	uid, sid, email := seedSSOOnlyUser(t, pool, ago(time.Minute))
	mustExec(t, pool, `UPDATE users SET is_system_admin = TRUE WHERE id = $1`, uid)

	b := blockedBy(t, f.svc.DeleteAccount(ctx, uid, sid, domain.DeleteAccountInput{ConfirmEmail: email}, "203.0.113.5"))
	if !b.LastSystemAdmin || len(b.Orgs) != 0 || len(b.Teams) != 0 {
		t.Fatalf("blockers = %+v, want last_system_admin", b)
	}

	// Demoting the only admin is refused under the same rule.
	no := false
	if _, err := f.svc.AdminUpdateUser(ctx, uid, AdminUserUpdate{IsSystemAdmin: &no}); !errors.Is(err, ErrLastSystemAdmin) {
		t.Fatalf("demote last admin: want ErrLastSystemAdmin, got %v", err)
	}

	other := newUser(t, pool)
	mustExec(t, pool, `UPDATE users SET is_system_admin = TRUE WHERE id = $1`, other)
	if err := f.svc.DeleteAccount(ctx, uid, sid, domain.DeleteAccountInput{ConfirmEmail: email}, "203.0.113.5"); err != nil {
		t.Fatalf("delete with another admin: %v", err)
	}
	// other is now the last admin: demoting them is refused too.
	if _, err := f.svc.AdminUpdateUser(ctx, other, AdminUserUpdate{IsSystemAdmin: &no}); !errors.Is(err, ErrLastSystemAdmin) {
		t.Fatalf("demote new last admin: want ErrLastSystemAdmin, got %v", err)
	}
}

func TestAccountDeletion_ReportsEveryBlockerIntegration(t *testing.T) {
	pool := svcTestPool(t)
	// isolateSystemAdmins demotes every system admin in the database, and the
	// last-admin rule counts them all: no other test may hold or make one.
	sweeplock.Exclusive(t, pool)
	isolateSystemAdmins(t, pool)
	f := newDeletionFixture(t, pool)

	uid := newUser(t, pool)
	mustExec(t, pool, `UPDATE users SET is_system_admin = TRUE WHERE id = $1`, uid)
	org := seedOrg2(t, pool)
	seedOrgMember(t, pool, org, uid, rbac.OrgOwner)
	team := seedTeam(t, pool, org, false)
	seedTeamMember(t, pool, team, uid, rbac.TeamLead)

	err := f.svc.DeleteUser(context.Background(), uid)
	b := blockedBy(t, err)
	if len(b.Orgs) != 1 || len(b.Teams) != 1 || !b.LastSystemAdmin {
		t.Fatalf("blockers = %+v, want an org, a team and the admin role", b)
	}
	msg := err.Error()
	for _, want := range []string{"transfer ownership", "make another member lead", "make another user a system admin"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message %q does not say %q", msg, want)
		}
	}
}

// The deleted account's inboxes stop receiving: they are expired (so the
// cleanup worker emits inbox.expired and removes them) and their Redis
// delivery keys are dropped, so SMTP refuses new mail at once. Other users'
// inboxes are untouched.
func TestAccountDeletion_InboxesStopReceivingIntegration(t *testing.T) {
	pool := svcTestPool(t)
	sweeplock.Exclusive(t, pool)
	f := newDeletionFixture(t, pool)
	ctx := context.Background()

	for name, del := range map[string]func(uid, sid uuid.UUID, email string) error{
		"self": func(uid, sid uuid.UUID, email string) error {
			return f.svc.DeleteAccount(ctx, uid, sid, domain.DeleteAccountInput{ConfirmEmail: email}, "203.0.113.5")
		},
		"admin": func(uid, _ uuid.UUID, _ string) error { return f.svc.DeleteUser(ctx, uid) },
	} {
		t.Run(name, func(t *testing.T) {
			uid, sid, email := seedSSOOnlyUser(t, pool, ago(time.Minute))
			in1, addr1 := f.liveInbox(t, pool, uid)
			in2, addr2 := f.liveInbox(t, pool, uid)
			otherInbox, otherAddr := f.liveInbox(t, pool, newUser(t, pool))
			for _, a := range []string{addr1, addr2} {
				if _, err := f.router.CanAccept(ctx, a); err != nil {
					t.Fatalf("precondition: %s should accept mail: %v", a, err)
				}
			}

			if err := del(uid, sid, email); err != nil {
				t.Fatalf("delete: %v", err)
			}

			for _, a := range []string{addr1, addr2} {
				if v, err := f.keys.Get(ctx, a); err != nil || v != "" {
					t.Fatalf("delivery key for %s still present (%q, %v)", a, v, err)
				}
				if _, err := f.router.CanAccept(ctx, a); err == nil {
					t.Fatalf("%s still accepts mail after the account was deleted", a)
				}
			}
			for _, id := range []uuid.UUID{in1, in2} {
				if inboxActive(t, pool, id) {
					t.Fatalf("inbox %s still active", id)
				}
			}
			// The cleanup worker picks the rows up, with the creator cleared.
			expired, err := postgres.NewInboxRepo(pool).DeleteExpiredBatch(ctx, 100000)
			if err != nil {
				t.Fatalf("delete expired batch: %v", err)
			}
			seen := map[uuid.UUID]bool{}
			for _, ib := range expired {
				if ib.ID == in1 || ib.ID == in2 {
					seen[ib.ID] = true
					if ib.CreatedBy != uuid.Nil {
						t.Fatalf("created_by = %s, want cleared", ib.CreatedBy)
					}
				}
			}
			if !seen[in1] || !seen[in2] {
				t.Fatalf("expired inboxes not handed to the cleanup worker: %v", seen)
			}

			if !inboxActive(t, pool, otherInbox) {
				t.Fatal("another user's inbox was expired")
			}
			if _, err := f.router.CanAccept(ctx, otherAddr); err != nil {
				t.Fatalf("another user's inbox stopped receiving: %v", err)
			}
		})
	}
}

func TestAccountDeletion_UnknownUserIntegration(t *testing.T) {
	pool := svcTestPool(t)
	f := newDeletionFixture(t, pool)
	if err := f.svc.DeleteUser(context.Background(), uuid.New()); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

// The platform owner can be neither deleted nor demoted until the owner role
// is handed to another system admin; then both work.
func TestAccountDeletion_PlatformOwnerIntegration(t *testing.T) {
	pool := svcTestPool(t)
	// The owner and the system-admin count are global.
	sweeplock.Exclusive(t, pool)
	isolateSystemAdmins(t, pool)
	f := newDeletionFixture(t, pool)
	ctx := context.Background()

	owner, other := newUser(t, pool), newUser(t, pool)
	mustExec(t, pool, `UPDATE users SET is_system_admin = TRUE WHERE id = ANY($1)`, []uuid.UUID{owner, other})
	// After the users: restoring the owner runs before they are deleted.
	ownertest.Preserve(t, pool)
	ownertest.Set(t, pool, owner)

	err := f.svc.DeleteUser(ctx, owner)
	if b := blockedBy(t, err); !b.PlatformOwner || b.LastSystemAdmin {
		t.Fatalf("blockers = %+v, want only the owner role", b)
	}
	if !strings.Contains(err.Error(), "transfer the platform owner role") {
		t.Fatalf("message %q", err)
	}
	no := false
	if _, err := f.svc.AdminUpdateUser(ctx, owner, AdminUserUpdate{IsSystemAdmin: &no}); !errors.Is(err, ErrPlatformOwner) {
		t.Fatalf("demoting the owner: %v", err)
	}
	if !userExists(t, pool, owner) {
		t.Fatal("the owner was deleted")
	}

	if err := postgres.NewPlatformOwnerRepo(pool).Transfer(ctx, owner, other); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AdminUpdateUser(ctx, owner, AdminUserUpdate{IsSystemAdmin: &no}); err != nil {
		t.Fatalf("demoting the previous owner: %v", err)
	}
	if err := f.svc.DeleteUser(ctx, owner); err != nil {
		t.Fatalf("deleting the previous owner: %v", err)
	}
}
