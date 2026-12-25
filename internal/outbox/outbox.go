// Package outbox performs the side effects of committed events at least
// once.
//
// A process that stores something with side effects outside its database
// transaction (a webhook, an audit entry written later, a realtime publish)
// inserts an event row in event_outbox in the same transaction, naming the
// effects still to perform. Right after the commit it runs them itself
// (Processor.Run), so the normal path is as fast as calling them directly,
// and each effect it completes is removed from the row. Whatever is left (the
// process crashed, Redis was down, the webhook queue was full) is picked up
// by the outbox worker (Processor.Start) once the row is due: rows are
// claimed in batches with FOR UPDATE SKIP LOCKED and leased, so replicas
// share the work without taking the same row. A failing effect is retried
// with exponential backoff until the row is older than the max age, when it
// is dead-lettered for a system admin to look at.
//
// Effects must therefore be safe to repeat: each one sees the event's fixed
// ID and makes a repeat harmless (a webhook event keeps its id, an audit
// entry is stored under the event id once, a realtime event names the email
// that clients already show).
package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/bgtask"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// Event is an outbox row being processed.
type Event = postgres.OutboxEvent

// Effect performs one side effect of ev. It returns once the effect is done,
// or, for an effect that completes in the background (webhook deliveries),
// returns a channel that receives its outcome; a nil channel means done. An
// error, from the call or the channel, leaves the effect to be retried.
type Effect func(ctx context.Context, ev *Event) (<-chan error, error)

// Store is the persistence the processor needs; *postgres.OutboxRepo
// implements it.
type Store interface {
	Claim(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]Event, error)
	Settle(ctx context.Context, id uuid.UUID, s postgres.OutboxSettlement) error
	Complete(ctx context.Context, ids []uuid.UUID, now time.Time) error
}

// Defaults for Config.
const (
	DefaultInterval  = 5 * time.Second
	DefaultBatchSize = 100
	DefaultMaxAge    = 24 * time.Hour
	DefaultLease     = 2 * time.Minute
	// BaseBackoff and MaxBackoff bound the wait before an event's next
	// attempt after a failed one: BaseBackoff doubled per attempt.
	BaseBackoff = 5 * time.Second
	MaxBackoff  = 10 * time.Minute
)

// Config tunes a Processor. Zero values take the defaults above.
type Config struct {
	// Interval is how often the worker looks for due rows when the last
	// batch was not full.
	Interval time.Duration
	// BatchSize is how many rows one claim takes.
	BatchSize int
	// MaxAge is how long an event's effects are retried before the row is
	// dead-lettered.
	MaxAge time.Duration
	// Lease is how long a run owns a row before the worker may claim it
	// again. It must outlast the slowest effect: a webhook delivery's
	// whole budget, so that a delivery still retrying is not started a
	// second time.
	Lease time.Duration
}

func (c Config) withDefaults() Config {
	if c.Interval <= 0 {
		c.Interval = DefaultInterval
	}
	if c.BatchSize <= 0 {
		c.BatchSize = DefaultBatchSize
	}
	if c.MaxAge <= 0 {
		c.MaxAge = DefaultMaxAge
	}
	if c.Lease <= 0 {
		c.Lease = DefaultLease
	}
	return c
}

// Processor runs the effects of outbox events.
type Processor struct {
	store   Store
	cfg     Config
	effects map[string]map[string]Effect
	order   map[string][]string
	// retired are effects that new rows no longer name, still performed
	// for rows stored before (see HandleRetired).
	retired map[string]map[string]bool
	tasks   *bgtask.Group
	now     func() time.Time

	// Crash-injection hooks (see Hooks), nil outside tests.
	afterEffect  func(ev *Event, effect string) error
	beforeSettle func(ev *Event) error

	mu      sync.Mutex
	running bool

	// Completed rows waiting to be marked done, in batches, by one
	// background task (see markDone).
	doneMu    sync.Mutex
	doneQueue []uuid.UUID
	doneIdle  chan struct{} // open while a task is recording; closed when it is done
}

// maxDoneBatch caps how many rows one completion statement marks done.
const maxDoneBatch = 500

// doneDelay is how long completed rows wait to be marked done, so the rows
// completing meanwhile are marked by the same statement.
const doneDelay = 50 * time.Millisecond

// New builds a processor over store. A nil store runs effects without
// recording them (no persistence: tests and tools only).
func New(store Store, cfg Config) *Processor {
	return &Processor{
		store:   store,
		cfg:     cfg.withDefaults(),
		effects: map[string]map[string]Effect{},
		order:   map[string][]string{},
		retired: map[string]map[string]bool{},
		tasks:   bgtask.Default,
		now:     time.Now,
	}
}

// Hooks are crash-injection points for tests. AfterEffect runs after an
// effect was performed, before its completion is recorded; BeforeSettle
// runs before a run records its outcome. An error from either ends the run
// there and records nothing, as a crash of the process at that point would.
type Hooks struct {
	AfterEffect  func(ev *Event, effect string) error
	BeforeSettle func(ev *Event) error
}

// SetHooks installs crash-injection hooks (tests only; nil fields are no
// hooks). Set them before the processor runs.
func (p *Processor) SetHooks(h Hooks) {
	p.afterEffect, p.beforeSettle = h.AfterEffect, h.BeforeSettle
}

// SetClock replaces the processor's clock (tests only), which decides which
// rows are due and how old they are. Set it before the processor runs.
func (p *Processor) SetClock(now func() time.Time) { p.now = now }

// Config returns the processor's effective configuration.
func (p *Processor) Config() Config { return p.cfg }

// Now is the processor's clock, which also stamps the rows it inserts.
func (p *Processor) Now() time.Time { return p.now() }

// Handle registers fn as the effect named effect of event. Effects of one
// event run in the order they were registered.
func (p *Processor) Handle(event, effect string, fn Effect) {
	if p.effects[event] == nil {
		p.effects[event] = map[string]Effect{}
	}
	if _, ok := p.effects[event][effect]; !ok {
		p.order[event] = append(p.order[event], effect)
	}
	p.effects[event][effect] = fn
}

// HandleRetired registers fn as the effect named effect of event for rows
// that already name it, without adding it to new rows: an effect a newer
// version performs elsewhere (in the event's own transaction), whose rows
// stored by an older version must still be completed.
func (p *Processor) HandleRetired(event, effect string, fn Effect) {
	p.Handle(event, effect, fn)
	if p.retired[event] == nil {
		p.retired[event] = map[string]bool{}
	}
	p.retired[event][effect] = true
}

// Effects returns the effect names a new row of event has pending: those
// registered for it, in order, except retired ones.
func (p *Processor) Effects(event string) []string {
	var out []string
	for _, e := range p.order[event] {
		if !p.retired[event][e] {
			out = append(out, e)
		}
	}
	return out
}

// NewEvent builds the row for a new event with every registered effect
// pending, leased to the caller, which runs it after its commit (Run).
func (p *Processor) NewEvent(id uuid.UUID, event string, aggregateID uuid.UUID, orgID *uuid.UUID, payload any) (*Event, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode %s event: %w", event, err)
	}
	// Stored with microsecond precision: truncate now so the run right
	// after the commit sees the same CreatedAt as a later claim (webhook
	// bodies carry it and must be identical on redelivery).
	now := p.now().UTC().Truncate(time.Microsecond)
	return &Event{
		ID:            id,
		Event:         event,
		AggregateID:   aggregateID,
		OrgID:         orgID,
		Payload:       raw,
		Pending:       p.Effects(event),
		Status:        postgres.OutboxPending,
		Attempts:      1,
		NextAttemptAt: now.Add(p.cfg.Lease),
		CreatedAt:     now,
	}, nil
}

// Backoff is the wait after the attempt-th failed attempt.
func Backoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	d := BaseBackoff
	for i := 1; i < attempt; i++ {
		d *= 2
		if d >= MaxBackoff {
			return MaxBackoff
		}
	}
	return d
}

// errCrash is what a test hook's error turns into: the run stops without
// recording anything.
var errCrash = errors.New("outbox run stopped by a test hook")

// Run performs ev's pending effects and records the outcome: completed
// effects are removed from the row, which is done when none are left;
// otherwise it is due again after a backoff (or dead past the max age). An
// effect completing in the background is waited for in a background task,
// and the row keeps its lease until it settles. Run returns an error only
// when the outcome could not be recorded (or a test hook stopped it); the
// row is then retried when its lease runs out.
func (p *Processor) Run(ctx context.Context, ev *Event) error {
	handlers := p.effects[ev.Event]
	var completed, failures []string
	type inflight struct {
		name string
		ch   <-chan error
	}
	var waits []inflight
	for _, name := range p.ordered(ev) {
		fn := handlers[name]
		if fn == nil {
			failures = append(failures, name+": no handler for this effect")
			continue
		}
		ch, err := safeEffect(ctx, fn, ev)
		if err != nil {
			slog.Warn("outbox: effect failed", "event", ev.Event, "event_id", ev.ID, "effect", name, "attempt", ev.Attempts, "error", err)
			failures = append(failures, name+": "+err.Error())
			continue
		}
		if p.afterEffect != nil {
			if err := p.afterEffect(ev, name); err != nil {
				return fmt.Errorf("%w: %w", errCrash, err)
			}
		}
		if ch == nil {
			completed = append(completed, name)
		} else {
			waits = append(waits, inflight{name, ch})
		}
	}
	if p.beforeSettle != nil {
		if err := p.beforeSettle(ev); err != nil {
			return fmt.Errorf("%w: %w", errCrash, err)
		}
	}
	if len(waits) == 0 {
		return p.settle(ev, completed, failures, true)
	}
	// Record what is done now and keep the lease for the rest: the row is
	// not claimed again while the background effects run.
	if len(completed) > 0 {
		if err := p.settle(ev, completed, nil, false); err != nil {
			return err
		}
	}
	p.tasks.Go("outbox-wait", func(tctx context.Context) {
		var done []string
		fails := failures
		for _, w := range waits {
			select {
			case err := <-w.ch:
				if err != nil {
					slog.Warn("outbox: effect failed", "event", ev.Event, "event_id", ev.ID, "effect", w.name, "attempt", ev.Attempts, "error", err)
					fails = append(fails, w.name+": "+err.Error())
				} else {
					done = append(done, w.name)
				}
			case <-tctx.Done():
				// Shutting down before the effect finished: the row
				// keeps its lease and is claimed again after it.
				return
			}
		}
		if err := p.settle(ev, done, fails, true); err != nil {
			slog.Error("outbox: failed to record an event's outcome; it will be retried", "event_id", ev.ID, "error", err)
		}
	})
	return nil
}

// ordered returns ev's pending effects in registration order, then any it
// has that are not registered (which fail).
func (p *Processor) ordered(ev *Event) []string {
	pending := map[string]bool{}
	for _, e := range ev.Pending {
		pending[e] = true
	}
	var out []string
	for _, e := range p.order[ev.Event] {
		if pending[e] {
			out = append(out, e)
			delete(pending, e)
		}
	}
	for _, e := range ev.Pending {
		if pending[e] {
			out = append(out, e)
			delete(pending, e)
		}
	}
	return out
}

func safeEffect(ctx context.Context, fn Effect, ev *Event) (ch <-chan error, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return fn(ctx, ev)
}

// settle records a run's outcome. It uses a context of its own: the run's
// may be ending (shutdown, a finished SMTP job), and losing the record only
// means repeating the effects.
func (p *Processor) settle(ev *Event, completed, failures []string, final bool) error {
	if p.store == nil {
		return nil
	}
	now := p.now()
	s := postgres.OutboxSettlement{Now: now, Completed: completed}
	if final && len(failures) > 0 {
		s.Reschedule = true
		s.NextAttempt = now.Add(Backoff(ev.Attempts))
		s.Error = truncate(strings.Join(failures, "; "), 2000)
		// Microseconds, as stored, so this check and the store's agree.
		s.DeadBefore = now.Add(-p.cfg.MaxAge).Truncate(time.Microsecond)
		if ev.CreatedAt.Before(s.DeadBefore) {
			slog.Error("outbox: event dead-lettered after its max age", "event", ev.Event, "event_id", ev.ID,
				"attempts", ev.Attempts, "max_age", p.cfg.MaxAge.String(), "error", s.Error)
		}
	}
	if final && len(failures) == 0 {
		// Every effect is performed: the row is done. That is recorded in
		// the background, batched with other rows completing meanwhile, so
		// the caller (an SMTP worker) does not wait for it. Until it is
		// recorded the row stays leased; a crash before then only repeats
		// the effects.
		p.markDone(ev.ID)
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.store.Settle(ctx, ev.ID, s); err != nil {
		return fmt.Errorf("settle outbox event %s: %w", ev.ID, err)
	}
	return nil
}

// markDone queues id to be recorded done and makes sure a background task
// is recording.
func (p *Processor) markDone(id uuid.UUID) {
	p.doneMu.Lock()
	p.doneQueue = append(p.doneQueue, id)
	start := p.doneIdle == nil
	if start {
		p.doneIdle = make(chan struct{})
	}
	p.doneMu.Unlock()
	if start {
		p.tasks.Go("outbox-complete", p.recordDone)
	}
}

// recordDone marks queued rows done, a batch per statement, until the queue
// is empty. Rows queued while a statement runs go into the next batch, so
// the batches grow with the load.
func (p *Processor) recordDone(ctx context.Context) {
	for {
		// Let the rows completing in the next moment join this batch.
		select {
		case <-ctx.Done():
		case <-time.After(doneDelay):
		}
		p.doneMu.Lock()
		n := min(len(p.doneQueue), maxDoneBatch)
		if n == 0 {
			close(p.doneIdle)
			p.doneIdle = nil
			p.doneMu.Unlock()
			return
		}
		batch := append([]uuid.UUID(nil), p.doneQueue[:n]...)
		p.doneQueue = p.doneQueue[n:]
		p.doneMu.Unlock()
		// Not tied to shutdown: a few rows more are worth recording, and
		// the statement is bounded.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := p.store.Complete(ctx, batch, p.now()); err != nil {
			slog.Error("outbox: failed to record completed events; their effects will be repeated", "count", len(batch), "error", err)
		}
		cancel()
	}
}

// Flush waits until every row completed so far is recorded done (see
// markDone), or ctx ends.
func (p *Processor) Flush(ctx context.Context) error {
	p.doneMu.Lock()
	idle := p.doneIdle
	p.doneMu.Unlock()
	if idle == nil {
		return nil
	}
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// Drain claims one batch of due rows and runs each. It returns how many
// rows it claimed.
func (p *Processor) Drain(ctx context.Context) (int, error) {
	if p.store == nil {
		return 0, nil
	}
	events, err := p.store.Claim(ctx, p.now(), p.cfg.Lease, p.cfg.BatchSize)
	if err != nil {
		return 0, err
	}
	for i := range events {
		ev := &events[i]
		if err := p.Run(ctx, ev); err != nil {
			if errors.Is(err, errCrash) {
				return i + 1, err
			}
			slog.Error("outbox: run failed", "event_id", ev.ID, "error", err)
		}
	}
	return len(events), nil
}

// Start runs the outbox worker until ctx is done: it drains due rows every
// Interval, and at once again while batches come back full. It returns at
// once if a worker of this processor is already running.
func (p *Processor) Start(ctx context.Context) {
	p.mu.Lock()
	if p.running || p.store == nil {
		p.mu.Unlock()
		return
	}
	p.running = true
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.running = false
		p.mu.Unlock()
	}()
	slog.Info("outbox worker started", "interval", p.cfg.Interval, "batch_size", p.cfg.BatchSize,
		"lease", p.cfg.Lease, "max_age", p.cfg.MaxAge)
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		n, err := p.Drain(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("outbox worker: drain failed", "error", err)
		}
		if n > 0 {
			slog.Info("outbox worker: ran events", "count", n)
		}
		next := p.cfg.Interval
		if err == nil && n >= p.cfg.BatchSize {
			next = 0
		}
		timer.Reset(next)
	}
}
