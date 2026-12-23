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
//  2. LockUserAccess for every user with rows in the scope: the buckets of
//     those users, in ascending order (postgres.LockUsersAccess), so at most
//     postgres.UserAccessBuckets locks however large the scope;
//  3. the inbox-quota locks, if they take any;
//  4. the scope's rows (postgres.LockScopeRows: org, teams, domains,
//     assignments, inboxes).
//
// The users are listed before anything is locked, so lockScope lists them
// again once the rows are held. A user who gained rows in between (joined a
// team, created an inbox) and whose bucket is not held is not covered by
// step 2, and taking their lock now would break the order: the attempt
// fails with errScopeUsersStale and withScopeRetry starts the transaction
// over with the larger set.
//
// The audit-log actors of an org are in the set on purpose. Deleting an
// org does not delete its audit rows: a BEFORE DELETE trigger rewrites
// their metadata and the foreign key sets their org_id to NULL. Deleting an
// account sets actor_id to NULL on the same rows. Without the actor's lock
// the two would update one set of rows in different orders and could
// deadlock. Since locks are per bucket, the actors add no locks past the
// bucket ceiling; they only add buckets for a small org with a long
// history. Team and domain scopes have no audit rows of their own.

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

// scopeLockedHook, when set (tests only), runs inside the transaction once
// lockScope holds all its locks.
var scopeLockedHook func(ctx context.Context, tx pgx.Tx)

// lockScope runs steps 2 to 4 above inside tx. quota, if not nil, takes the
// operation's inbox-quota locks between the user and the row locks. Returns
// postgres.ErrNotFound if a named org, team, domain or assignment is gone.
func lockScope(ctx context.Context, tx pgx.Tx, scope postgres.RowScope, quota func() error) error {
	users, err := postgres.ScopeUserIDs(ctx, tx, scope)
	if err != nil {
		return err
	}
	held, err := postgres.LockUsersAccess(ctx, tx, users...)
	if err != nil {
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
	// A user who joined in between is covered if their bucket is held.
	for _, u := range now {
		if _, ok := slices.BinarySearch(held, postgres.UserAccessBucket(u)); !ok {
			return errScopeUsersStale
		}
	}
	if scopeLockedHook != nil {
		scopeLockedHook(ctx, tx)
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
			return concurrentChanges("the data being changed kept changing while the operation ran; try again")
		}
	}
}
