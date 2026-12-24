package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// ErrLastSystemAdmin refuses a change that would leave the platform without
// a system admin.
var ErrLastSystemAdmin = errors.New("cannot remove the last system admin")

// ErrPlatformOwner refuses removing the platform owner's system-admin role:
// the owner role must be transferred to another system admin first.
var ErrPlatformOwner = errors.New("this user is the platform owner: transfer the owner role to another system admin first")

// AccountDeletionBlockers lists what must be handed over before an account
// can be deleted: organizations it is the last owner of, teams it is the
// last lead of, whether it is the last system admin, and whether it is the
// platform owner.
type AccountDeletionBlockers struct {
	Orgs            []postgres.AccountOrgRef  `json:"orgs"`
	Teams           []postgres.AccountTeamRef `json:"teams"`
	LastSystemAdmin bool                      `json:"last_system_admin"`
	PlatformOwner   bool                      `json:"platform_owner"`
}

// Empty reports whether nothing blocks the deletion.
func (b AccountDeletionBlockers) Empty() bool {
	return len(b.Orgs) == 0 && len(b.Teams) == 0 && !b.LastSystemAdmin && !b.PlatformOwner
}

// AccountDeletionBlockedError refuses an account deletion that would leave
// an organization without an owner, a team without a lead or the platform
// without a system admin. The same rules apply when a member is demoted or
// removed (ChangeRole, DeactivateUser, LeaveTeam, RemoveMember).
type AccountDeletionBlockedError struct {
	Blockers AccountDeletionBlockers
}

func (e *AccountDeletionBlockedError) Error() string {
	var parts []string
	if n := len(e.Blockers.Orgs); n > 0 {
		names := make([]string, 0, n)
		for _, o := range e.Blockers.Orgs {
			names = append(names, o.Name)
		}
		parts = append(parts, fmt.Sprintf("transfer ownership of %s (or delete %s)",
			strings.Join(names, ", "), plural(n, "the organization", "those organizations")))
	}
	if n := len(e.Blockers.Teams); n > 0 {
		names := make([]string, 0, n)
		for _, t := range e.Blockers.Teams {
			names = append(names, t.Name+" ("+t.OrgName+")")
		}
		parts = append(parts, fmt.Sprintf("make another member lead of %s (or delete %s)",
			strings.Join(names, ", "), plural(n, "the team", "those teams")))
	}
	if e.Blockers.LastSystemAdmin {
		parts = append(parts, "make another user a system admin")
	}
	if e.Blockers.PlatformOwner {
		parts = append(parts, "transfer the platform owner role to another system admin")
	}
	return "this account cannot be deleted yet: " + strings.Join(parts, "; ") + " first"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// SetInboxKeyDeleter wires the Redis address-key store, so deleting an
// account also drops the delivery keys of the inboxes it expires and SMTP
// stops accepting mail for them at once.
func (s *AuthService) SetInboxKeyDeleter(d RedisInboxDeleter) {
	s.inboxKeys = d
}

// deleteUserAccount deletes an account after the checks that removing a
// member already makes, in one transaction:
//
//   - it refuses (*AccountDeletionBlockedError) while the user is the last
//     owner of an organization, the last lead of a team or the last system
//     admin, under the same advisory locks ChangeRole, LeaveTeam,
//     RemoveMember and DeactivateUser take, so a concurrent demotion cannot
//     slip between the check and the delete;
//   - it expires every active inbox the user created. The rows are left to
//     the cleanup worker, which emits inbox.expired (webhook, audit) and
//     removes their mail as for any other expiry; their Redis address keys are
//     dropped after commit, so SMTP refuses new mail for them at once instead
//     of storing it for an account nobody can sign in to. It takes the
//     inbox-quota lock CreateInbox holds, so an inbox created concurrently
//     is expired too rather than left active with its key.
//
// The lock order is documented on deleteUserAccountTx.
//
// Self-deletion (DeleteAccount) and a system admin's deletion (DeleteUser)
// both go through here.
func (s *AuthService) deleteUserAccount(ctx context.Context, userID uuid.UUID) error {
	var addresses []string
	var err error
	for attempt := 1; ; attempt++ {
		addresses, err = s.deleteUserAccountTx(ctx, userID)
		if !errors.Is(err, errDeletionLocksStale) {
			break
		}
		if attempt == deletionLockAttempts {
			return concurrentChanges("the account's roles kept changing while it was being deleted; try again")
		}
	}
	if err != nil {
		return err
	}

	if s.inboxKeys != nil {
		for _, a := range addresses {
			if err := s.inboxKeys.Delete(ctx, a); err != nil {
				slog.Error("redis: failed to delete inbox address key", "address", a, "error", err)
			}
		}
	} else if len(addresses) > 0 {
		slog.Warn("account deleted without an inbox key store; SMTP accepts mail for its inboxes until their keys expire",
			"user_id", userID, "inboxes", len(addresses))
	}
	// The sessions went with the user row; reject its live access tokens now
	// rather than at their expiry.
	if s.revocationCache != nil {
		s.revocationCache.MarkRevoked(ctx, userID)
	}
	// Close the account's live sockets and drop its cached access now too.
	s.accessChanged(ctx, auth.AccessChange{UserID: userID})
	return nil
}

// errDeletionLocksStale reports that the account gained a role whose guard
// lock deleteUserAccountTx did not take; the transaction is retried.
var errDeletionLocksStale = errors.New("account roles changed while taking the deletion locks")

// deletionLockAttempts bounds the retries for errDeletionLocksStale. Each
// retry needs a concurrent promotion of the user, so a second attempt
// practically always succeeds.
const deletionLockAttempts = 5

// deleteUserAccountTx is one attempt at deleting the account. Locks are
// taken in a fixed order shared with the other paths that touch the same
// rows:
//
//  1. the guard locks (system admins, then the orgs the user owns, then the
//     teams the user leads, each by id), chosen from an unlocked read;
//  2. LockUserAccess, which DeactivateUser and team member removal also take
//     before deleting memberships and expiring inboxes. Without it this
//     path (inboxes, then memberships through the user cascade) and those
//     (memberships, then inboxes) could deadlock;
//  3. LockInboxQuotaUser, which every inbox create by the user holds until
//     it commits with its routing key written, so an inbox created
//     concurrently is expired below rather than left active with its key;
//  4. the user row and every membership row, FOR UPDATE. The roles are read
//     again from those rows. A role gained since step 1 (a concurrent
//     promotion) means a guard lock is missing: the attempt rolls back and
//     starts over (errDeletionLocksStale). With the rows locked no further
//     promotion or demotion of the user can happen before commit, so the
//     blocker checks below hold until then.
func (s *AuthService) deleteUserAccountTx(ctx context.Context, userID uuid.UUID) ([]string, error) {
	var addresses []string
	// The writers that are not on this lock order (background cleanups,
	// the expired-invite cleanup of InviteMember) never wait for a lock
	// this transaction holds, or take LockUserAccess first; a deadlock or
	// serialization failure all the same runs the attempt again.
	err := withTxRetry(ctx, s.pool, func(tx pgx.Tx) error {
		addresses = nil
		users := s.userRepo.WithTx(tx)

		user, err := users.GetByID(ctx, userID)
		if err != nil {
			return err
		}
		lockedAdmins := user.IsSystemAdmin
		if lockedAdmins {
			if err := postgres.AdvisoryXactLockKey(ctx, tx, postgres.LockSystemAdmins, "all"); err != nil {
				return err
			}
		}
		ownedOrgs, err := users.OrgIDsWithRole(ctx, userID, rbac.OrgOwner)
		if err != nil {
			return err
		}
		lockedOrgs := make(map[uuid.UUID]bool, len(ownedOrgs))
		for _, id := range ownedOrgs {
			if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockOrgOwners, id); err != nil {
				return err
			}
			lockedOrgs[id] = true
		}
		ledTeams, err := users.TeamIDsWithRole(ctx, userID, rbac.TeamLead)
		if err != nil {
			return err
		}
		lockedTeams := make(map[uuid.UUID]bool, len(ledTeams))
		for _, id := range ledTeams {
			if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockTeamLeads, id); err != nil {
				return err
			}
			lockedTeams[id] = true
		}

		if err := lockUserAccess(ctx, tx, userID); err != nil {
			return err
		}
		if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockInboxQuotaUser, userID); err != nil {
			return err
		}

		rows, err := users.LockAccountAccessRows(ctx, userID)
		if err != nil {
			return err
		}
		if rows.IsSystemAdmin && !lockedAdmins {
			return errDeletionLocksStale
		}
		for id, role := range rows.OrgRoles {
			if role == rbac.OrgOwner && !lockedOrgs[id] {
				return errDeletionLocksStale
			}
		}
		for id, role := range rows.TeamRoles {
			if role == rbac.TeamLead && !lockedTeams[id] {
				return errDeletionLocksStale
			}
		}

		var blockers AccountDeletionBlockers
		if blockers.Orgs, err = users.OrgsWhereSoleHolder(ctx, userID, rbac.OrgOwner); err != nil {
			return err
		}
		if blockers.Teams, err = users.TeamsWhereSoleHolder(ctx, userID, rbac.TeamLead); err != nil {
			return err
		}
		if rows.IsSystemAdmin {
			n, err := users.CountSystemAdmins(ctx)
			if err != nil {
				return err
			}
			blockers.LastSystemAdmin = n <= 1
			// Under the system-admin lock, which ownership transfers take
			// too.
			if blockers.PlatformOwner, err = postgres.NewPlatformOwnerRepo(tx).IsOwner(ctx, userID); err != nil {
				return err
			}
		}
		if !blockers.Empty() {
			return &AccountDeletionBlockedError{Blockers: blockers}
		}

		if addresses, err = postgres.NewInboxRepo(tx).ExpireAllForUser(ctx, userID); err != nil {
			return fmt.Errorf("expire inboxes: %w", err)
		}
		return users.Delete(ctx, userID)
	})
	return addresses, err
}

// guardSystemAdminRemoval takes the system-admin lock inside tx and returns
// ErrLastSystemAdmin when user is the only system admin, or ErrPlatformOwner
// when user is the platform owner (the database refuses that too). Called before a
// change that clears the flag, under the lock deleteUserAccount takes.
func (s *AuthService) guardSystemAdminRemoval(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	if err := postgres.AdvisoryXactLockKey(ctx, tx, postgres.LockSystemAdmins, "all"); err != nil {
		return err
	}
	users := s.userRepo.WithTx(tx)
	user, err := users.GetByID(ctx, userID)
	if err != nil {
		return err
	}
	if !user.IsSystemAdmin {
		return nil
	}
	n, err := users.CountSystemAdmins(ctx)
	if err != nil {
		return err
	}
	if n <= 1 {
		return ErrLastSystemAdmin
	}
	owner, err := postgres.NewPlatformOwnerRepo(tx).IsOwner(ctx, userID)
	if err != nil {
		return err
	}
	if owner {
		return ErrPlatformOwner
	}
	return nil
}
