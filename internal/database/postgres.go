package database

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/config"
)

// DBTX is the common interface for pgxpool.Pool and pgx.Tx so repositories
// can accept either a pool or a transaction.
type DBTX interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// defaultConnectTimeout bounds each connection attempt when the DSN does not
// choose its own timeout, so an unreachable database fails startup promptly
// instead of hanging on the operating system's TCP timeout.
const defaultConnectTimeout = 5 * time.Second

// NewPostgres connects the process's main pool: database.max_open_conns
// connections with database.statement_timeout (see PoolOptions).
func NewPostgres(ctx context.Context, cfg config.DatabaseConfig) (*pgxpool.Pool, error) {
	return NewPool(ctx, cfg.URL, PoolOptions{
		Name:             "main",
		MaxConns:         int32(cfg.MaxOpenConns),
		MinConns:         int32(cfg.MaxIdleConns),
		StatementTimeout: cfg.StatementTimeout,
		MaxConnLifetime:  cfg.ConnMaxLifetime,
	})
}

// NewReportsPool connects the API's reports pool: database.reports_max_conns
// connections with database.reports_statement_timeout, for the heavy read
// endpoints (see Router), so that they cannot take the connections sign-ins
// and mail need.
func NewReportsPool(ctx context.Context, cfg config.DatabaseConfig) (*pgxpool.Pool, error) {
	return NewPool(ctx, cfg.URL, PoolOptions{
		Name:             "reports",
		MaxConns:         int32(cfg.ReportsMaxConns),
		StatementTimeout: cfg.ReportsStatementTimeout,
		MaxConnLifetime:  cfg.ConnMaxLifetime,
	})
}

// parsePoolConfig parses a DSN in either form libpq accepts — a URL
// (postgres://user@host/db?sslmode=disable) or keyword/value pairs
// (host=db user=app dbname=app sslmode=disable) — and applies the default
// connect timeout. The timeout used to be appended to the string as
// "?connect_timeout=5", which corrupted keyword/value DSNs; setting it on the
// parsed config works for both. A connect_timeout in the DSN, or the libpq
// PGCONNECT_TIMEOUT environment variable, is left as configured (including 0,
// which means wait indefinitely).
func parsePoolConfig(dsn string) (*pgxpool.Config, error) {
	poolCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		// pgx error messages can quote the DSN, password included.
		return nil, fmt.Errorf("parse database url: %w", redactParseError(err))
	}
	if !dsnSetsConnectTimeout(dsn) {
		poolCfg.ConnConfig.ConnectTimeout = defaultConnectTimeout
	}
	return poolCfg, nil
}

// dsnSetsConnectTimeout reports whether the operator chose a connect timeout,
// either as a connect_timeout parameter in the DSN (URL query or keyword/value
// pair) or through PGCONNECT_TIMEOUT.
func dsnSetsConnectTimeout(dsn string) bool {
	if _, ok := os.LookupEnv("PGCONNECT_TIMEOUT"); ok {
		return true
	}
	return connectTimeoutRe.MatchString(dsn)
}

// connectTimeoutRe matches connect_timeout as a parameter name: after "?" or
// "&" in a URL, or at the start of a keyword/value pair, followed by "=" (with
// optional spaces, which keyword/value syntax allows).
var connectTimeoutRe = regexp.MustCompile(`(^|[?&\s])connect_timeout\s*=`)

// redactParseError replaces a pgconn.ParseConfigError, whose message quotes
// the connection string, with one that cannot carry a credential. pgx masks
// the password itself, but the wrapped cause can be a *url.Error, which quotes
// the raw URL; only that error's inner reason is kept.
func redactParseError(err error) error {
	var pe *pgconn.ParseConfigError
	if !errors.As(err, &pe) {
		return err
	}
	cause := pe.Unwrap()
	var ue *url.Error
	if errors.As(cause, &ue) {
		cause = ue.Err
	}
	if cause == nil {
		// No wrapped cause: the message is pgx's own, with the password
		// already masked by pgconn.
		return errors.New(pe.Error())
	}
	return fmt.Errorf("invalid connection string: %w", cause)
}

// WithTx executes fn inside a PostgreSQL transaction. It commits on success
// and rolls back on error or panic.
func WithTx(ctx context.Context, pool *pgxpool.Pool, fn func(tx pgx.Tx) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}

	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback(ctx)
			panic(p)
		}
	}()

	if err := fn(tx); err != nil {
		_ = tx.Rollback(ctx)
		return err
	}

	return tx.Commit(ctx)
}
