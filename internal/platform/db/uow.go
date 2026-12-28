package db

import (
	"context"
	"database/sql"
	"fmt"
)

// Querier is the statement-executing surface shared by *sql.DB and *sql.Tx. A
// store method that accepts a Querier can run either on the pool (its own
// implicit unit of work) or inside a caller-supplied transaction, which is how
// the payment service writes the payment row, the ledger movement and the
// outbox event atomically (AGENTS.md golden rule #5).
type Querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	PrepareContext(ctx context.Context, query string) (*sql.Stmt, error)
}

// UnitOfWork runs a function inside a single database transaction. It is the
// seam the payment service uses to make a multi-store write atomic: the ledger
// store, the payment store and the outbox all enlist on the Querier it hands
// to fn, and are committed together or not at all.
type UnitOfWork interface {
	// WithinTx begins a transaction, calls fn with a Querier bound to that
	// transaction, and commits on a nil return. Any error (including a panic,
	// though callers must not rely on that) rolls the transaction back.
	WithinTx(ctx context.Context, fn func(ctx context.Context, q Querier) error) error
}

// SQLDB adapts a *sql.DB to UnitOfWork.
type SQLDB struct {
	Pool *sql.DB
}

// WithinTx implements UnitOfWork against a live connection pool.
func (u SQLDB) WithinTx(ctx context.Context, fn func(ctx context.Context, q Querier) error) error {
	if u.Pool == nil {
		return fmt.Errorf("db: unit of work: nil pool")
	}
	tx, err := u.Pool.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("db: begin: %w", err)
	}
	// Rollback is a no-op after a successful commit; it is the safety net for
	// every error path and for a panic unwinding through fn.
	defer func() { _ = tx.Rollback() }()

	if err := fn(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("db: commit: %w", err)
	}
	return nil
}
