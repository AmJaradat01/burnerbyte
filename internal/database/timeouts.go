package database

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Statement time limits.
//
// Every pool built here sends its statement_timeout as a session default
// when it connects, so a query that runs longer is cancelled by PostgreSQL
// itself, whatever the client does. A context can ask for another limit for
// the statements it runs (WithStatementTimeout: the API's background
// workers, whose sweeps run longer than a request may); the pool sets it on
// the connection it hands out and puts the pool's own back on the next
// acquire by a context that does not ask for one. That costs a round trip
// only when a connection changes hands between the two kinds of work.
//
// A statement cancelled by its limit, or by its context's deadline, is
// logged, and marked on the request it ran for (TrackTimeouts), so the API
// answers 503 query_timeout instead of a 500 (see middleware.QueryTimeouts).

type ctxKey int

const (
	stmtTimeoutKey ctxKey = iota
	timeoutFlagKey
	reportsKey
	jobKey
)

// connTimeoutKey is the key of a connection's CustomData holding the
// statement timeout set on it for a context (a time.Duration), absent while
// it has the pool's own.
const connTimeoutKey = "burnerbyte.statement_timeout"

// WithStatementTimeout returns a context whose statements, on a pool built
// by NewPool or NewPostgres, run with the time limit d instead of the
// pool's; d of 0 means no limit.
func WithStatementTimeout(ctx context.Context, d time.Duration) context.Context {
	if d < 0 {
		d = 0
	}
	return context.WithValue(ctx, stmtTimeoutKey, d)
}

func statementTimeoutOverride(ctx context.Context) (time.Duration, bool) {
	d, ok := ctx.Value(stmtTimeoutKey).(time.Duration)
	return d, ok
}

// WithJob returns a context whose statements are attributed to the
// background job name: a statement of it that runs out of time is logged
// with the job's name.
func WithJob(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, jobKey, name)
}

// JobFrom returns the background job named by WithJob, or "".
func JobFrom(ctx context.Context) string {
	name, _ := ctx.Value(jobKey).(string)
	return name
}

// PoolOptions are the settings of one connection pool.
type PoolOptions struct {
	// Name names the pool in logs ("main", "reports").
	Name     string
	MaxConns int32
	MinConns int32
	// StatementTimeout is the pool's statement_timeout; 0 leaves the
	// server's (or the role's) default.
	StatementTimeout time.Duration
	MaxConnLifetime  time.Duration
}

// NewPool connects a pool to dsn with opts, and pings it.
func NewPool(ctx context.Context, dsn string, opts PoolOptions) (*pgxpool.Pool, error) {
	poolCfg, err := parsePoolConfig(dsn)
	if err != nil {
		return nil, err
	}
	poolCfg.MaxConns = opts.MaxConns
	poolCfg.MinConns = opts.MinConns
	if opts.MaxConnLifetime > 0 {
		poolCfg.MaxConnLifetime = opts.MaxConnLifetime
	}
	poolCfg.MaxConnIdleTime = 10 * time.Minute
	poolCfg.HealthCheckPeriod = 30 * time.Second
	applyStatementTimeout(poolCfg, opts)
	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return pool, nil
}

// applyStatementTimeout makes opts.StatementTimeout the session default of
// every connection, lets a context ask for another limit, and installs the
// tracer that reports statements cancelled by a limit.
func applyStatementTimeout(poolCfg *pgxpool.Config, opts PoolOptions) {
	if opts.StatementTimeout > 0 {
		if poolCfg.ConnConfig.RuntimeParams == nil {
			poolCfg.ConnConfig.RuntimeParams = map[string]string{}
		}
		poolCfg.ConnConfig.RuntimeParams["statement_timeout"] = durationMillis(opts.StatementTimeout)
	}
	poolCfg.PrepareConn = func(ctx context.Context, conn *pgx.Conn) (bool, error) {
		return true, prepareStatementTimeout(ctx, conn)
	}
	poolCfg.ConnConfig.Tracer = &timeoutTracer{pool: opts.Name, limit: opts.StatementTimeout}
}

// prepareStatementTimeout gives conn the statement timeout ctx asks for, or
// the pool's when it asks for none.
func prepareStatementTimeout(ctx context.Context, conn *pgx.Conn) error {
	data := conn.PgConn().CustomData()
	current, overridden := data[connTimeoutKey].(time.Duration)
	want, override := statementTimeoutOverride(ctx)
	switch {
	case override && (!overridden || current != want):
		if _, err := conn.Exec(ctx, `SELECT set_config('statement_timeout', $1, false)`, durationMillis(want)); err != nil {
			return fmt.Errorf("set statement timeout: %w", err)
		}
		data[connTimeoutKey] = want
	case !override && overridden:
		// RESET returns to the session default: the pool's timeout, sent
		// when the connection was opened.
		if _, err := conn.Exec(ctx, `RESET statement_timeout`); err != nil {
			return fmt.Errorf("reset statement timeout: %w", err)
		}
		delete(data, connTimeoutKey)
	}
	return nil
}

func durationMillis(d time.Duration) string {
	return fmt.Sprintf("%d", d.Milliseconds())
}

// IsTimeout reports whether err is a statement cancelled because it ran out
// of time: by statement_timeout, or by its context's deadline (a request's,
// or a pool acquire that waited until it).
func IsTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	return IsStatementTimeout(err)
}

// IsStatementTimeout reports whether PostgreSQL cancelled a statement because
// it ran past statement_timeout. Unlike a context deadline, which a caller
// may set for reasons of its own, this always means the query was too slow.
func IsStatementTimeout(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "57014" && strings.Contains(pgErr.Message, "statement timeout")
}

// TimeoutFlag records that a statement run for a request ran out of time.
type TimeoutFlag struct{ set atomic.Bool }

// TimedOut reports whether a statement of the request ran out of time.
func (f *TimeoutFlag) TimedOut() bool { return f != nil && f.set.Load() }

// TrackTimeouts returns a context whose statements that run out of time are
// recorded on the returned flag.
func TrackTimeouts(ctx context.Context) (context.Context, *TimeoutFlag) {
	f := &TimeoutFlag{}
	return context.WithValue(ctx, timeoutFlagKey, f), f
}

// timeoutTracer logs statements that ran out of time and marks them on
// their request's TimeoutFlag.
type timeoutTracer struct {
	pool  string
	limit time.Duration
}

type traceStartKey struct{}

type traceStart struct {
	sql   string
	start time.Time
}

func (t *timeoutTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, traceStartKey{}, traceStart{sql: data.SQL, start: time.Now()})
}

func (t *timeoutTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if !IsTimeout(data.Err) {
		return
	}
	st, _ := ctx.Value(traceStartKey{}).(traceStart)
	t.report(ctx, "statement", st.sql, time.Since(st.start), data.Err)
}

func (t *timeoutTracer) TraceAcquireStart(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData) context.Context {
	return context.WithValue(ctx, traceStartKey{}, traceStart{start: time.Now()})
}

func (t *timeoutTracer) TraceAcquireEnd(ctx context.Context, _ *pgxpool.Pool, data pgxpool.TraceAcquireEndData) {
	if !IsTimeout(data.Err) {
		return
	}
	st, _ := ctx.Value(traceStartKey{}).(traceStart)
	t.report(ctx, "waiting for a connection", "", time.Since(st.start), data.Err)
}

func (t *timeoutTracer) report(ctx context.Context, what, sql string, took time.Duration, err error) {
	if f, ok := ctx.Value(timeoutFlagKey).(*TimeoutFlag); ok {
		f.set.Store(true)
	}
	limit := t.limit
	if d, ok := statementTimeoutOverride(ctx); ok {
		limit = d
	}
	attrs := []any{"pool", t.pool, "during", what, "elapsed_ms", took.Milliseconds(),
		"statement_timeout", limit.String(), "error", err}
	if job := JobFrom(ctx); job != "" {
		attrs = append(attrs, "job", job)
	}
	if sql != "" {
		attrs = append(attrs, "sql", firstLine(sql, 160))
	}
	slog.Warn("database: query cancelled: it ran out of time", attrs...)
}

// firstLine is the start of a statement's text for a log line: whitespace
// folded, at most n bytes. Statements carry their values as parameters, so
// the text holds none.
func firstLine(sql string, n int) string {
	s := strings.Join(strings.Fields(sql), " ")
	if len(s) > n {
		s = s[:n] + "..."
	}
	return s
}
