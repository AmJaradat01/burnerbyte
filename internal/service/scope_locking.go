package service

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// Operations that delete or cascade over rows linked to users (deleting an
// org, team or domain, unassigning or transferring a domain, transferring a
// team) take their locks in the same global order as account deletion and
// member removal (see postgres.LockUserAccess):
//
//  1. their guard locks (org owners, team leads, per-org limits);
//  2. LockUserAccess for every user with rows in the scope, in id order;
//  3. the inbox-quota locks, if they take any;
//  4. the scope's rows (postgres.LockScopeRows: org, teams, domains,
//     assignments, inboxes).
//
// The users are listed before anything is locked, so lockScope lists them
// again once the rows are held. A user who gained rows in between (joined a
// team, created an inbox) is not covered by step 2, and taking their lock
// now would break the order: the attempt fails with errScopeUsersStale and
// withScopeRetry starts the transaction over with the larger set.

// Writers that are not on this order stay out of its way in one of two
// ways. The expired-invite cleanup of InviteMember and BulkInviteMembers
// takes LockUserAccess of the invites' senders before deleting them. The
// background deletes (expired inboxes, sessions, reset and verification
// tokens, API keys and invites, audit and delivery-log retention) never
// wait for a lock: they lock their rows FOR UPDATE SKIP LOCKED and leave
// what another transaction holds for their next run. On top of that, the
// transactions involved run again after a deadlock or serialization failure
// (postgres.InTx, withTxRetry).

// errScopeUsersStale reports that the scope's users changed between listing
// them and locking the scope's rows.
var errScopeUsersStale = errors.New("users with rows in the scope changed while taking the locks")

// scopeLockAttempts bounds the retries for errScopeUsersStale.
const scopeLockAttempts = 5

// scopeAttemptHook, when set (tests only), sees the result of every attempt
// withScopeRetry makes.
var scopeAttemptHook func(err error)

// lockScope runs steps 2 to 4 above inside tx. quota, if not nil, takes the
// operation's inbox-quota locks between the user and the row locks. Returns
// postgres.ErrNotFound if a named org, team, domain or assignment is gone.
func lockScope(ctx context.Context, tx pgx.Tx, scope postgres.RowScope, quota func() error) error {
	users, err := postgres.ScopeUserIDs(ctx, tx, scope)
	if err != nil {
		return err
	}
	if err := lockUserAccess(ctx, tx, users...); err != nil {
		return err
	}
	if quota != nil {
		if err := quota(); err != nil {
			return err
		}
	}
	if err := postgres.LockScopeRows(ctx, tx, scope); err != nil {
		return err
	}
	now, err := postgres.ScopeUserIDs(ctx, tx, scope)
	if err != nil {
		return err
	}
	for _, u := range now {
		if !slices.Contains(users, u) {
			return errScopeUsersStale
		}
	}
	return nil
}

// withScopeRetry runs attempt (one transaction that calls lockScope) until
// it does not fail with errScopeUsersStale, at most scopeLockAttempts times.
func withScopeRetry(attempt func() error) error {
	for i := 1; ; i++ {
		err := attempt()
		if scopeAttemptHook != nil {
			scopeAttemptHook(err)
		}
		if !errors.Is(err, errScopeUsersStale) {
			return err
		}
		if i == scopeLockAttempts {
			return errors.New("the data being deleted kept changing; try again")
		}
	}
}
