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

// AccountDeletionBlockers lists what must be handed over before an account
// can be deleted: organizations it is the last owner of, teams it is the
// last lead of, and whether it is the last system admin.
type AccountDeletionBlockers struct {
	Orgs            []postgres.AccountOrgRef  `json:"orgs"`
	Teams           []postgres.AccountTeamRef `json:"teams"`
	LastSystemAdmin bool                      `json:"last_system_admin"`
}

// Empty reports whether nothing blocks the deletion.
func (b AccountDeletionBlockers) Empty() bool {
	return len(b.Orgs) == 0 && len(b.Teams) == 0 && !b.LastSystemAdmin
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
// Self-deletion (DeleteAccount) and a system admin's deletion (DeleteUser)
// both go through here.
func (s *AuthService) deleteUserAccount(ctx context.Context, userID uuid.UUID) error {
	var addresses []string
	err := withTx(ctx, s.pool, func(tx pgx.Tx) error {
		users := s.userRepo.WithTx(tx)

		// Lock every guarded group the user belongs to, in a fixed order
		// (system admins, then orgs, then teams, each by id).
		user, err := users.GetByID(ctx, userID)
		if err != nil {
			return err
		}
		if user.IsSystemAdmin {
			if err := postgres.AdvisoryXactLockKey(ctx, tx, postgres.LockSystemAdmins, "all"); err != nil {
				return err
			}
		}
		ownedOrgs, err := users.OrgIDsWithRole(ctx, userID, rbac.OrgOwner)
		if err != nil {
			return err
		}
		for _, id := range ownedOrgs {
			if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockOrgOwners, id); err != nil {
				return err
			}
		}
		ledTeams, err := users.TeamIDsWithRole(ctx, userID, rbac.TeamLead)
		if err != nil {
			return err
		}
		for _, id := range ledTeams {
			if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockTeamLeads, id); err != nil {
				return err
			}
		}

		var blockers AccountDeletionBlockers
		if blockers.Orgs, err = users.OrgsWhereSoleHolder(ctx, userID, rbac.OrgOwner); err != nil {
			return err
		}
		if blockers.Teams, err = users.TeamsWhereSoleHolder(ctx, userID, rbac.TeamLead); err != nil {
			return err
		}
		if user.IsSystemAdmin {
			n, err := users.CountSystemAdmins(ctx)
			if err != nil {
				return err
			}
			blockers.LastSystemAdmin = n <= 1
		}
		if !blockers.Empty() {
			return &AccountDeletionBlockedError{Blockers: blockers}
		}

		// The inbox-quota lock every create by this user takes and holds
		// until it commits, routing key written: a create in flight finishes
		// first and its inbox is expired below, key included; a later one
		// fails once the user row is gone.
		if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockInboxQuotaUser, userID); err != nil {
			return err
		}
		if addresses, err = postgres.NewInboxRepo(tx).ExpireAllForUser(ctx, userID); err != nil {
			return fmt.Errorf("expire inboxes: %w", err)
		}
		return users.Delete(ctx, userID)
	})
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

// guardSystemAdminRemoval takes the system-admin lock inside tx and returns
// ErrLastSystemAdmin when user is the only system admin. Called before a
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
	return nil
}
