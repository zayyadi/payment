// Package db opens and configures the PostgreSQL connection pool and runs
// embedded SQL migrations.
package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

const (
	maxOpenConns    = 25
	maxIdleConns    = 25
	connMaxLifetime = 30 * time.Minute
	pingTimeout     = 5 * time.Second
)

// OpenOption customises the connection pool.
type OpenOption func(*openOptions)

type openOptions struct {
	maxOpen, maxIdle int
}

// WithMaxOpenConns sets the pool's max open (and idle) connections.
func WithMaxOpenConns(n int) OpenOption {
	return func(o *openOptions) {
		if n > 0 {
			o.maxOpen = n
			o.maxIdle = n
		}
	}
}

// Open creates the shared connection pool and verifies connectivity.
func Open(ctx context.Context, dsn string, opts ...OpenOption) (*sql.DB, error) {
	o := openOptions{maxOpen: maxOpenConns, maxIdle: maxIdleConns}
	for _, opt := range opts {
		opt(&o)
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("db: parse dsn: %w", err)
	}
	cfg.Tracer = &otelQueryTracer{}
	// RegisterConnConfig returns a connection string that sql.Open("pgx", ...)
	// resolves to this configured connection (with the query tracer attached).
	pool, err := sql.Open("pgx", stdlib.RegisterConnConfig(cfg))
	if err != nil {
		return nil, fmt.Errorf("db: open: %w", err)
	}
	pool.SetMaxOpenConns(o.maxOpen)
	pool.SetMaxIdleConns(o.maxIdle)
	pool.SetConnMaxLifetime(connMaxLifetime)

	pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	if err := pool.PingContext(pingCtx); err != nil {
		_ = pool.Close()
		return nil, fmt.Errorf("db: ping: %w", err)
	}
	return pool, nil
}
