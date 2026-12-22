// Package db is the only sanctioned way to run tenant-scoped SQL.
//
// Tenant work goes through (*DB).WithVenue, which sets app.current_venue_id
// transaction-locally (set_config(..., true)) before any caller SQL runs.
// Forced row-level security in the database does the rest: without a venue
// in context, tenant tables return no rows and accept no writes.
//
// Never use session-level SET for the venue, and never trust a
// client-supplied venue id: derive it from the authenticated principal.
package db

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Pool tuning from the infrastructure risk register: recycle connections
// before managed-Postgres proxies or poolers drop them.
const (
	maxConnIdleTime   = 45 * time.Second
	maxConnLifetime   = 10 * time.Minute
	healthCheckPeriod = 30 * time.Second
)

// DB wraps the runtime connection pool. The pool itself is not exported, so
// tenant queries cannot bypass WithVenue.
type DB struct {
	pool *pgxpool.Pool
}

type options struct {
	maxConns int32
}

// Option configures Open.
type Option func(*options)

// WithMaxConns caps the pool size. Values <= 0 keep the pgx default.
func WithMaxConns(n int32) Option {
	return func(o *options) { o.maxConns = n }
}

// Open creates a connection pool for dsn. Connections are established
// lazily; call Ping to fail fast on bad configuration.
func Open(ctx context.Context, dsn string, opts ...Option) (*DB, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}

	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("db: parse dsn: %w", err)
	}
	cfg.MaxConnIdleTime = maxConnIdleTime
	cfg.MaxConnLifetime = maxConnLifetime
	cfg.HealthCheckPeriod = healthCheckPeriod
	if o.maxConns > 0 {
		cfg.MaxConns = o.maxConns
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("db: open pool: %w", err)
	}
	return &DB{pool: pool}, nil
}

// Close closes all pool connections.
func (d *DB) Close() {
	d.pool.Close()
}

// Ping verifies a connection can be acquired and used.
func (d *DB) Ping(ctx context.Context) error {
	if err := d.pool.Ping(ctx); err != nil {
		return fmt.Errorf("db: ping: %w", err)
	}
	return nil
}

// WithVenue runs fn in a transaction scoped to venue. The venue is set with
// set_config('app.current_venue_id', ..., true) as the first statement, so it
// ends with the transaction and never leaks to the next user of the pooled
// connection. The transaction commits if fn returns nil and rolls back
// otherwise.
//
// A zero venue returns ErrNoVenue before a connection is acquired.
func (d *DB) WithVenue(ctx context.Context, venue VenueID, fn func(pgx.Tx) error) error {
	if venue.IsZero() {
		return ErrNoVenue
	}
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.current_venue_id', $1, true)", venue.String()); err != nil {
			return fmt.Errorf("db: set venue context: %w", err)
		}
		return fn(tx)
	})
}

// WithoutVenue runs fn in a transaction with no venue context. It exists only
// to call approved SECURITY DEFINER functions in schema app_sys (for example,
// resolving a venue from a device secret before the venue is known). Direct
// reads of tenant tables here return no rows and writes are rejected.
func (d *DB) WithoutVenue(ctx context.Context, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, d.pool, fn)
}
