package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// TxBeginner starts a database transaction. *pgxpool.Pool and pgx.Tx both
// satisfy it, as does the mock DBTX used by the unit tests.
type TxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// withTx runs fn in a transaction, committing when it returns nil and rolling
// back otherwise.
func withTx(ctx context.Context, db TxBeginner, fn func(tx pgx.Tx) error) error {
	if db == nil {
		return errors.New("transactions unavailable: no database pool configured")
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// withTxRetry is withTx, except that a deadlock or serialization failure
// rolls the transaction back and runs the whole of it again, a bounded
// number of times with jitter (postgres.InTx). fn may run more than once,
// so it must reset whatever it collects and have no effects outside the
// database.
func withTxRetry(ctx context.Context, db TxBeginner, fn func(tx pgx.Tx) error) error {
	if db == nil {
		return errors.New("transactions unavailable: no database pool configured")
	}
	return postgres.InTx(ctx, db, fn)
}

// notFoundError carries a client-facing message and matches
// postgres.ErrNotFound under errors.Is, so handlers can answer 404 for it via
// writeServiceError without string matching.
type notFoundError struct{ msg string }

func (e *notFoundError) Error() string        { return e.msg }
func (e *notFoundError) Is(target error) bool { return target == postgres.ErrNotFound }

// notFound returns an error reading msg that is errors.Is(postgres.ErrNotFound).
func notFound(msg string) error { return &notFoundError{msg: msg} }

// conflictError carries a client-facing message and matches
// postgres.ErrConflict under errors.Is, so writeServiceError answers 409.
type conflictError struct{ msg string }

func (e *conflictError) Error() string        { return e.msg }
func (e *conflictError) Is(target error) bool { return target == postgres.ErrConflict }

// ErrConcurrentChanges matches the error an operation gives up with after
// restarting a few times because concurrent requests kept changing the rows
// it was about to delete (an org, team or domain delete or transfer whose
// users kept changing, an account whose roles kept changing). Nothing was
// changed; trying again normally succeeds. Handlers answer 409 with code
// "concurrent_changes".
var ErrConcurrentChanges = errors.New("concurrent changes")

type concurrentChangesError struct{ msg string }

func (e *concurrentChangesError) Error() string        { return e.msg }
func (e *concurrentChangesError) Is(target error) bool { return target == ErrConcurrentChanges }

func concurrentChanges(msg string) error { return &concurrentChangesError{msg: msg} }

// Sentinel errors shared by services and matched by handlers.
var (
	// ErrNotOrgMember is returned when a user being added to a team (or
	// otherwise acted on) is not a member of the team's organization. The same
	// message is used whether or not the user exists at all, so the endpoint
	// cannot be used to probe which email addresses have accounts.
	ErrNotOrgMember = errors.New("user is not a member of this organization")

	// ErrAssignmentHasActiveInboxes is returned by Unassign when the
	// assignment still has live inboxes and force was not requested.
	ErrAssignmentHasActiveInboxes = errors.New("domain assignment has active inboxes")

	// ErrInviteAlreadyPending is returned when inviting an address that
	// already has a pending invite to the org. The existing invite (with its
	// team assignments and allowed sign-in methods) is kept; resend or
	// revoke it instead. The text maps to 409 in the handlers.
	ErrInviteAlreadyPending = errors.New("a pending invite for this address already exists in this organization; resend or revoke it instead")
	// ErrInboxExpired is returned when extending an inbox that has expired
	// or been deactivated. It is a 409: the inbox exists but can no longer
	// be renewed; create a new one instead.
	ErrInboxExpired error = &conflictError{msg: "inbox has expired or been deactivated and can no longer be extended"}

	// ErrInviterGone is returned when the account sending an invite was
	// deleted while the invite was being created. It is a 409.
	ErrInviterGone error = &conflictError{msg: "the inviting account was deleted; the invite was not created"}
)

// lockUserAccess takes postgres.LockUserAccess for each user (their
// buckets, in ascending order, so two callers locking overlapping sets
// cannot deadlock).
func lockUserAccess(ctx context.Context, tx pgx.Tx, userIDs ...uuid.UUID) error {
	_, err := postgres.LockUsersAccess(ctx, tx, userIDs...)
	return err
}
