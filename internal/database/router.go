package database

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ForReports marks ctx as a report request's: a Router runs its statements
// on the reports pool.
func ForReports(ctx context.Context) context.Context {
	return context.WithValue(ctx, reportsKey, true)
}

// IsReports reports whether ctx is a report request's (ForReports).
func IsReports(ctx context.Context) bool {
	v, _ := ctx.Value(reportsKey).(bool)
	return v
}

// Router is a DBTX (and transaction starter) over two pools: statements of
// a report request (ForReports) run on Reports, every other on Main. The
// repositories behind the heavy read endpoints use one, so a report waits
// for one of the few reports connections and is held to the reports time
// limit, while the same repositories serve everything else, writes and
// background work included, from the main pool as before.
type Router struct {
	Main    *pgxpool.Pool
	Reports *pgxpool.Pool
}

// NewRouter returns a Router; a nil reports pool sends everything to main.
func NewRouter(main, reports *pgxpool.Pool) *Router {
	return &Router{Main: main, Reports: reports}
}

func (r *Router) pool(ctx context.Context) *pgxpool.Pool {
	if r.Reports != nil && IsReports(ctx) {
		return r.Reports
	}
	return r.Main
}

func (r *Router) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return r.pool(ctx).Exec(ctx, sql, args...)
}

func (r *Router) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return r.pool(ctx).Query(ctx, sql, args...)
}

func (r *Router) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return r.pool(ctx).QueryRow(ctx, sql, args...)
}

func (r *Router) Begin(ctx context.Context) (pgx.Tx, error) {
	return r.pool(ctx).Begin(ctx)
}

func (r *Router) BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	return r.pool(ctx).BeginTx(ctx, opts)
}
