package postgres

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/amjaradat01/burnerbyte/internal/database"
)

// SQLSTATEs of the transient conflicts PostgreSQL resolves by aborting one
// of the transactions involved. Running the aborted transaction again from
// the start is the documented remedy for both.
const (
	sqlstateDeadlock      = "40P01" // deadlock_detected
	sqlstateSerialization = "40001" // serialization_failure
)

// IsRetryableConflict reports whether err is a deadlock (40P01) or a
// serialization failure (40001).
func IsRetryableConflict(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == sqlstateDeadlock || pgErr.Code == sqlstateSerialization)
}

// RetryPolicy bounds the retries of a transaction aborted by a transient
// conflict. The wait before retry n is drawn at random from
// [d/2, d), where d = BaseDelay * 2^(n-1) capped at MaxDelay, so the
// transactions that collided do not collide again in lockstep.
type RetryPolicy struct {
	Attempts  int // total runs, including the first
	BaseDelay time.Duration
	MaxDelay  time.Duration
}

// DefaultRetryPolicy is what RetryConflicts and InTx use: five runs, about
// 0.6s of waiting at most.
var DefaultRetryPolicy = RetryPolicy{Attempts: 5, BaseDelay: 20 * time.Millisecond, MaxDelay: 320 * time.Millisecond}

// retrySleep waits d or until ctx is done. Replaced in tests.
var retrySleep = func(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (p RetryPolicy) delay(retry int) time.Duration {
	d := p.BaseDelay << (retry - 1)
	if d <= 0 || d > p.MaxDelay {
		d = p.MaxDelay
	}
	if d <= 1 {
		return d
	}
	half := d / 2
	return half + rand.N(d-half) //nolint:gosec // jitter, not a secret
}

// Do runs attempt until it returns nil or an error that is not a
// retryable conflict, at most p.Attempts times, waiting with jitter between
// runs. attempt must be a whole unit of work: a transaction it begins and
// ends itself, or one statement run outside any transaction. It must never
// be one statement of a transaction that is still open, which PostgreSQL
// has already aborted. When the attempts run out the last error is
// returned, wrapped, and still matches IsRetryableConflict.
func (p RetryPolicy) Do(ctx context.Context, attempt func(ctx context.Context) error) error {
	attempts := max(p.Attempts, 1)
	for n := 1; ; n++ {
		err := attempt(ctx)
		if err == nil || !IsRetryableConflict(err) {
			return err
		}
		if n >= attempts {
			return fmt.Errorf("gave up after %d attempts: %w", n, err)
		}
		if serr := retrySleep(ctx, p.delay(n)); serr != nil {
			return errors.Join(err, serr)
		}
	}
}

// RetryConflicts is DefaultRetryPolicy.Do.
func RetryConflicts(ctx context.Context, attempt func(ctx context.Context) error) error {
	return DefaultRetryPolicy.Do(ctx, attempt)
}

// TxStarter begins a transaction. *pgxpool.Pool and pgx.Tx satisfy it.
type TxStarter interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// InTx runs fn in a transaction of its own on db, committing when fn returns
// nil and rolling back otherwise. A deadlock or serialization failure, from
// fn or from the commit, rolls the transaction back and runs the whole of
// it again (DefaultRetryPolicy), so fn must not have effects outside the
// database that a second run would repeat.
//
// When db is already a transaction, fn runs once in it, without retries:
// the transaction that failed belongs to the caller, who must retry it.
func InTx(ctx context.Context, db TxStarter, fn func(tx pgx.Tx) error) error {
	if db == nil {
		return errors.New("transactions unavailable: no database pool configured")
	}
	if tx, ok := db.(pgx.Tx); ok {
		return fn(tx)
	}
	return RetryConflicts(ctx, func(ctx context.Context) error {
		tx, err := db.Begin(ctx)
		if err != nil {
			return fmt.Errorf("begin transaction: %w", err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit
		if err := fn(tx); err != nil {
			return err
		}
		return tx.Commit(ctx)
	})
}

// execRetry runs one statement on db, again if it fails with a retryable
// conflict, but only when db is not a transaction (see InTx).
func execRetry(ctx context.Context, db database.DBTX, sql string, args ...any) (pgconn.CommandTag, error) {
	if _, inTx := db.(pgx.Tx); inTx {
		return db.Exec(ctx, sql, args...)
	}
	var tag pgconn.CommandTag
	err := RetryConflicts(ctx, func(ctx context.Context) error {
		var err error
		tag, err = db.Exec(ctx, sql, args...)
		return err
	})
	return tag, err
}

// deleteBatchSize bounds each background delete, so a large backlog goes in
// short statements instead of one long lock-holding one.
const deleteBatchSize = 1000

// deleteSkipLocked deletes the rows of table matching where, batch by batch,
// and returns how many it removed. Each batch locks its rows FOR UPDATE SKIP
// LOCKED first, so it never waits for a row another transaction holds (an
// account deletion clearing or removing the same rows, say): such rows are
// left for the next run. A statement that never waits for a lock can never
// be part of a deadlock. args are bound from $1; the batch size takes the
// next parameter. Use it only where the rows' own cascades touch nothing a
// user-facing transaction locks.
func deleteSkipLocked(ctx context.Context, db database.DBTX, table, where string, args ...any) (int64, error) {
	var total int64
	for {
		n, err := deleteSkipLockedBatch(ctx, db, table, where, deleteBatchSize, args...)
		if err != nil {
			return total, err
		}
		total += n
		if n < deleteBatchSize {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}

// deleteSkipLockedBatch is one batch of deleteSkipLocked: it deletes at most
// batch rows of table matching where, skipping locked rows.
//
// The rows are picked in a MATERIALIZED CTE, evaluated exactly once, and
// then deleted by id. As a sub-select of the DELETE (`WHERE id IN (SELECT
// ... LIMIT n FOR UPDATE SKIP LOCKED)`) the limit is not guaranteed:
// PostgreSQL may run the sub-select again for each outer row, and since it
// skips the rows the statement has already deleted, every rescan picks new
// ones, until the whole table matching where is gone in one statement.
func deleteSkipLockedBatch(ctx context.Context, db database.DBTX, table, where string, batch int, args ...any) (int64, error) {
	limitArg := fmt.Sprintf("$%d", len(args)+1)
	sql := `WITH picked AS MATERIALIZED (
	          SELECT id FROM ` + table + ` WHERE ` + where + `
	          LIMIT ` + limitArg + ` FOR UPDATE SKIP LOCKED)
	        DELETE FROM ` + table + ` t USING picked WHERE t.id = picked.id`
	tag, err := execRetry(ctx, db, sql, append(append([]any{}, args...), batch)...)
	if err != nil {
		return 0, fmt.Errorf("delete from %s: %w", table, err)
	}
	return tag.RowsAffected(), nil
}
