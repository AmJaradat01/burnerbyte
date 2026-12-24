package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/database"
)

// Outbox row states (event_outbox.status, migration 000068).
const (
	OutboxPending = "pending"
	OutboxDone    = "done"
	OutboxDead    = "dead"
)

// OutboxEvent is a row of event_outbox: an event whose side effects (Pending)
// are still to be performed, or were.
type OutboxEvent struct {
	ID            uuid.UUID       `json:"id"`
	Event         string          `json:"event"`
	AggregateID   uuid.UUID       `json:"aggregate_id"`
	OrgID         *uuid.UUID      `json:"org_id,omitempty"`
	Payload       json.RawMessage `json:"-"`
	Pending       []string        `json:"pending"`
	Status        string          `json:"status"`
	Attempts      int             `json:"attempts"`
	NextAttemptAt time.Time       `json:"next_attempt_at"`
	LastError     *string         `json:"last_error,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	CompletedAt   *time.Time      `json:"completed_at,omitempty"`
}

// OutboxSettlement is the outcome of one run of an event's effects.
type OutboxSettlement struct {
	// Now is the processor's clock.
	Now time.Time
	// Completed are the effects the run performed; they are removed from
	// the row's pending effects. When none are left the row is done.
	Completed []string
	// Reschedule, when effects are left, makes the row due again at
	// NextAttempt with Error recorded, or dead when it was created before
	// DeadBefore. Without it the row keeps its lease (an asynchronous
	// effect of the run is still in flight and settles it later).
	Reschedule  bool
	NextAttempt time.Time
	Error       string
	DeadBefore  time.Time
}

// OutboxCounts summarises event_outbox for the health view.
type OutboxCounts struct {
	// Pending rows still have effects to perform; Overdue are those of them
	// that have been due for more than a minute (the worker is behind or not
	// running).
	Pending int64 `json:"pending"`
	Overdue int64 `json:"overdue"`
	Dead    int64 `json:"dead"`
}

// ErrOutboxNotDead is returned when an admin action that applies to
// dead-lettered events names one that is not (or no longer) dead.
var ErrOutboxNotDead = errors.New("outbox event is not dead-lettered")

type OutboxRepo struct {
	db database.DBTX
}

func NewOutboxRepo(db database.DBTX) *OutboxRepo {
	return &OutboxRepo{db: db}
}

const outboxInsertSQL = `INSERT INTO event_outbox (id, event, aggregate_id, org_id, payload, pending, status, attempts, next_attempt_at, created_at)
	VALUES ($1, $2, $3, $4, $5, $6, 'pending', $7, $8, $9)
	ON CONFLICT (id) DO NOTHING`

// InsertWithEmail is the insert of e as a side write of its email (see
// EmailRepo.CreateWithAttachmentsAnd): stored only when the email is.
// e.Attempts and e.NextAttemptAt say whether the inserting process performs
// the effects itself (attempts 1, next attempt after its lease) or leaves
// them to the worker.
func (r *OutboxRepo) InsertWithEmail(e *OutboxEvent) EmailSideWrite {
	return EmailSideWrite{
		Query: `INSERT INTO event_outbox (id, event, aggregate_id, org_id, payload, pending, status, attempts, next_attempt_at, created_at)
			SELECT $1::uuid, $2::text, $3::uuid, $4::uuid, $5::jsonb, $6::text[], 'pending', $7::int, $8::timestamptz, $9::timestamptz FROM stored
			ON CONFLICT (id) DO NOTHING`,
		Args: []any{e.ID, e.Event, e.AggregateID, e.OrgID, []byte(e.Payload), e.Pending, e.Attempts, e.NextAttemptAt, e.CreatedAt},
	}
}

// Insert stores e on its own.
func (r *OutboxRepo) Insert(ctx context.Context, e *OutboxEvent) error {
	_, err := r.db.Exec(ctx, outboxInsertSQL, e.ID, e.Event, e.AggregateID, e.OrgID, []byte(e.Payload), e.Pending,
		e.Attempts, e.NextAttemptAt, e.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert outbox event: %w", err)
	}
	return nil
}

// Claim takes up to limit pending rows that are due at now and leases them
// for lease: their next attempt moves to now+lease and their attempt count
// goes up, in the same statement, so another process (or replica) running
// Claim at the same time skips them (FOR UPDATE SKIP LOCKED) and later
// claims see them as not due. A claimer that dies leaves the row to be
// claimed again when the lease runs out.
func (r *OutboxRepo) Claim(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]OutboxEvent, error) {
	rows, err := r.db.Query(ctx,
		`WITH due AS (
		   SELECT id FROM event_outbox
		    WHERE status = 'pending' AND next_attempt_at <= $1
		    ORDER BY next_attempt_at
		    LIMIT $3
		    FOR UPDATE SKIP LOCKED
		 )
		 UPDATE event_outbox o
		    SET next_attempt_at = $2, attempts = o.attempts + 1
		   FROM due
		  WHERE o.id = due.id
		 RETURNING o.id, o.event, o.aggregate_id, o.org_id, o.payload, o.pending, o.status, o.attempts,
		           o.next_attempt_at, o.last_error, o.created_at, o.completed_at`,
		now, now.Add(lease), limit)
	if err != nil {
		return nil, fmt.Errorf("claim outbox events: %w", err)
	}
	return scanOutbox(rows)
}

// Settle records the outcome of a run of a pending row's effects (see
// OutboxSettlement). Rows that are no longer pending (done, dead, or
// pruned) are left alone.
func (r *OutboxRepo) Settle(ctx context.Context, id uuid.UUID, s OutboxSettlement) error {
	completed := s.Completed
	if completed == nil {
		completed = []string{}
	}
	// The settlement commits without waiting for its WAL flush
	// (synchronous_commit off for this statement's transaction). Losing it
	// in a crash only repeats effects, which are idempotent; and WAL is
	// written in order, so a settlement that survives never outlives the
	// writes of the effects it records (the audit entry). It saves a disk
	// flush per stored email.
	_, err := r.db.Exec(ctx,
		`WITH async AS (SELECT set_config('synchronous_commit', 'off', true) AS v),
		 n AS (
		   SELECT ARRAY(SELECT p FROM unnest(pending) p WHERE NOT (p = ANY($2::text[]))) AS pending
		     FROM event_outbox, async WHERE id = $1 AND status = 'pending' AND async.v IS NOT NULL
		 )
		 UPDATE event_outbox o SET
		   pending = n.pending,
		   status = CASE
		              WHEN cardinality(n.pending) = 0 THEN 'done'
		              WHEN $4 AND o.created_at < $7 THEN 'dead'
		              ELSE 'pending' END,
		   completed_at = CASE WHEN cardinality(n.pending) = 0 THEN $3::timestamptz ELSE NULL END,
		   payload = CASE WHEN cardinality(n.pending) = 0 THEN NULL ELSE o.payload END,
		   next_attempt_at = CASE WHEN $4 AND cardinality(n.pending) > 0 THEN $5 ELSE o.next_attempt_at END,
		   last_error = CASE WHEN $4 AND cardinality(n.pending) > 0 THEN NULLIF($6, '') ELSE o.last_error END
		 FROM n
		 WHERE o.id = $1 AND o.status = 'pending'`,
		id, completed, s.Now, s.Reschedule, s.NextAttempt, s.Error, s.DeadBefore)
	if err != nil {
		return fmt.Errorf("settle outbox event: %w", err)
	}
	return nil
}

// Complete marks pending rows done: every effect of theirs was performed.
// Like Settle it commits without waiting for the WAL flush.
func (r *OutboxRepo) Complete(ctx context.Context, ids []uuid.UUID, now time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := r.db.Exec(ctx,
		`WITH async AS (SELECT set_config('synchronous_commit', 'off', true) AS v)
		 UPDATE event_outbox SET status = 'done', pending = '{}', payload = NULL, completed_at = $2
		  FROM async
		 WHERE id = ANY($1) AND status = 'pending' AND async.v IS NOT NULL`, ids, now)
	if err != nil {
		return fmt.Errorf("complete outbox events: %w", err)
	}
	return nil
}

// Get returns one row.
func (r *OutboxRepo) Get(ctx context.Context, id uuid.UUID) (*OutboxEvent, error) {
	rows, err := r.db.Query(ctx,
		`SELECT id, event, aggregate_id, org_id, payload, pending, status, attempts,
		        next_attempt_at, last_error, created_at, completed_at
		   FROM event_outbox WHERE id = $1`, id)
	if err != nil {
		return nil, err
	}
	out, err := scanOutbox(rows)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrNotFound
	}
	return &out[0], nil
}

// Counts returns how many rows are pending (and of those overdue, due
// before now minus a minute) and dead.
func (r *OutboxRepo) Counts(ctx context.Context, now time.Time) (OutboxCounts, error) {
	var c OutboxCounts
	err := r.db.QueryRow(ctx,
		`SELECT COUNT(*) FILTER (WHERE status = 'pending'),
		        COUNT(*) FILTER (WHERE status = 'pending' AND next_attempt_at < $1),
		        COUNT(*) FILTER (WHERE status = 'dead')
		   FROM event_outbox WHERE status IN ('pending', 'dead')`, now.Add(-time.Minute)).
		Scan(&c.Pending, &c.Overdue, &c.Dead)
	if err != nil {
		return c, fmt.Errorf("count outbox events: %w", err)
	}
	return c, nil
}

// OutboxDeadEvent is a dead-lettered event as administrators see it: the
// row without its payload, with its organization's name.
type OutboxDeadEvent struct {
	OutboxEvent
	OrgName *string `json:"org_name,omitempty"`
}

// ListDead returns a page of dead-lettered rows, newest first, without
// their payloads, and how many there are.
func (r *OutboxRepo) ListDead(ctx context.Context, page, perPage int) ([]OutboxDeadEvent, int, error) {
	var total int
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM event_outbox WHERE status = 'dead'`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count dead outbox events: %w", err)
	}
	rows, err := r.db.Query(ctx,
		`SELECT e.id, e.event, e.aggregate_id, e.org_id, e.pending, e.status, e.attempts,
		        e.next_attempt_at, e.last_error, e.created_at, e.completed_at, o.name
		   FROM event_outbox e LEFT JOIN organizations o ON o.id = e.org_id
		  WHERE e.status = 'dead'
		  ORDER BY e.created_at DESC, e.id
		  LIMIT $1 OFFSET $2`, perPage, (page-1)*perPage)
	if err != nil {
		return nil, 0, fmt.Errorf("list dead outbox events: %w", err)
	}
	defer rows.Close()
	out := []OutboxDeadEvent{}
	for rows.Next() {
		var d OutboxDeadEvent
		if err := rows.Scan(&d.ID, &d.Event, &d.AggregateID, &d.OrgID, &d.Pending, &d.Status, &d.Attempts,
			&d.NextAttemptAt, &d.LastError, &d.CreatedAt, &d.CompletedAt, &d.OrgName); err != nil {
			return nil, 0, fmt.Errorf("scan dead outbox event: %w", err)
		}
		out = append(out, d)
	}
	return out, total, rows.Err()
}

// Retry makes a dead-lettered row pending and due at now, with a fresh
// attempt count and age (created_at moves to now, so it gets the full
// max age again). It returns ErrNotFound or ErrOutboxNotDead.
func (r *OutboxRepo) Retry(ctx context.Context, id uuid.UUID, now time.Time) (*OutboxEvent, error) {
	rows, err := r.db.Query(ctx,
		`UPDATE event_outbox SET status = 'pending', attempts = 0, next_attempt_at = $2, created_at = $2
		  WHERE id = $1 AND status = 'dead'
		 RETURNING id, event, aggregate_id, org_id, NULL::jsonb, pending, status, attempts,
		           next_attempt_at, last_error, created_at, completed_at`, id, now)
	if err != nil {
		return nil, fmt.Errorf("retry outbox event: %w", err)
	}
	out, err := scanOutbox(rows)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, r.notDead(ctx, id)
	}
	return &out[0], nil
}

// Discard deletes a dead-lettered row: its remaining effects will not be
// performed. It returns ErrNotFound or ErrOutboxNotDead.
func (r *OutboxRepo) Discard(ctx context.Context, id uuid.UUID) (*OutboxEvent, error) {
	rows, err := r.db.Query(ctx,
		`DELETE FROM event_outbox WHERE id = $1 AND status = 'dead'
		 RETURNING id, event, aggregate_id, org_id, NULL::jsonb, pending, status, attempts,
		           next_attempt_at, last_error, created_at, completed_at`, id)
	if err != nil {
		return nil, fmt.Errorf("discard outbox event: %w", err)
	}
	out, err := scanOutbox(rows)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, r.notDead(ctx, id)
	}
	return &out[0], nil
}

func (r *OutboxRepo) notDead(ctx context.Context, id uuid.UUID) error {
	var exists bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM event_outbox WHERE id = $1)`, id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	return ErrOutboxNotDead
}

// PurgeCompletedBefore deletes done rows completed before cutoff, at most
// batch rows per statement until none are left, and returns how many went.
func (r *OutboxRepo) PurgeCompletedBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	const batch = 5000
	var total int64
	for {
		tag, err := r.db.Exec(ctx,
			`DELETE FROM event_outbox WHERE id IN (
			   SELECT id FROM event_outbox WHERE status = 'done' AND completed_at < $1 LIMIT $2)`,
			cutoff, batch)
		if err != nil {
			return total, fmt.Errorf("purge outbox events: %w", err)
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < batch {
			return total, nil
		}
	}
}

func scanOutbox(rows pgx.Rows) ([]OutboxEvent, error) {
	defer rows.Close()
	var out []OutboxEvent
	for rows.Next() {
		var e OutboxEvent
		var payload []byte
		if err := rows.Scan(&e.ID, &e.Event, &e.AggregateID, &e.OrgID, &payload, &e.Pending, &e.Status, &e.Attempts,
			&e.NextAttemptAt, &e.LastError, &e.CreatedAt, &e.CompletedAt); err != nil {
			return nil, err
		}
		if payload != nil {
			e.Payload = json.RawMessage(payload)
		}
		if e.Pending == nil {
			e.Pending = []string{}
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
