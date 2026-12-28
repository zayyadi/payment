package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"payments/internal/platform/db"
)

// auditLockKey is the Postgres advisory-lock key that serialises chain appends.
const auditLockKey int64 = 823194552001

// SQLStore is the PostgreSQL implementation of Store.
type SQLStore struct {
	db *sql.DB
}

// NewSQLStore wraps a database handle.
func NewSQLStore(db *sql.DB) *SQLStore { return &SQLStore{db: db} }

const auditColumns = `id, actor, action, coalesce(reason, ''), coalesce(target, ''),
	coalesce(detail, '""'), coalesce(prev_hash, ''), hash, created_at`

// Record appends an entry in its own transaction.
func (s *SQLStore) Record(ctx context.Context, e Entry) (Entry, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Entry{}, fmt.Errorf("audit: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	out, err := s.RecordWith(ctx, tx, e)
	if err != nil {
		return Entry{}, err
	}
	if err := tx.Commit(); err != nil {
		return Entry{}, fmt.Errorf("audit: commit: %w", err)
	}
	return out, nil
}

// RecordWith appends an entry inside the caller's transaction. q must be a real
// transaction: the chain is serialised with a transaction-scoped advisory lock.
func (s *SQLStore) RecordWith(ctx context.Context, q db.Querier, e Entry) (Entry, error) {
	if q == nil {
		return Entry{}, errors.New("audit: record requires a transaction")
	}
	if _, err := q.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, auditLockKey); err != nil {
		return Entry{}, fmt.Errorf("audit: lock: %w", err)
	}

	var prev string
	err := q.QueryRowContext(ctx, `SELECT hash FROM audit_log ORDER BY id DESC LIMIT 1`).Scan(&prev)
	if errors.Is(err, sql.ErrNoRows) {
		prev = ""
	} else if err != nil {
		return Entry{}, fmt.Errorf("audit: read prev hash: %w", err)
	}

	// Microsecond precision matches timestamptz, so the hash computed here equals
	// the hash recomputed from the stored row during Verify.
	e.CreatedAt = time.Now().UTC().Truncate(time.Microsecond)
	e.PrevHash = prev
	e.Hash = ComputeHash(prev, e.Actor, e.Action, e.Reason, e.Target, e.Detail, e.CreatedAt)

	detail, err := json.Marshal(e.Detail)
	if err != nil {
		return Entry{}, fmt.Errorf("audit: marshal detail: %w", err)
	}
	if err := q.QueryRowContext(ctx, `
		INSERT INTO audit_log (actor, action, reason, target, detail, prev_hash, hash, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id`,
		e.Actor, e.Action, e.Reason, e.Target, string(detail), e.PrevHash, e.Hash, e.CreatedAt,
	).Scan(&e.ID); err != nil {
		return Entry{}, fmt.Errorf("audit: insert: %w", err)
	}
	return e, nil
}

// List returns the most recent entries, newest first.
func (s *SQLStore) List(ctx context.Context, limit int) ([]Entry, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+auditColumns+` FROM audit_log ORDER BY id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("audit: list: %w", err)
	}
	defer rows.Close()
	return scanEntries(rows)
}

// Verify walks the whole chain in id order and reports tampering.
func (s *SQLStore) Verify(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT `+auditColumns+` FROM audit_log ORDER BY id`)
	if err != nil {
		return fmt.Errorf("audit: verify query: %w", err)
	}
	defer rows.Close()

	entries, err := scanEntries(rows)
	if err != nil {
		return err
	}
	prev := ""
	for _, e := range entries {
		if e.PrevHash != prev {
			return fmt.Errorf("%w: entry %d prev_hash mismatch", ErrChainBroken, e.ID)
		}
		want := ComputeHash(prev, e.Actor, e.Action, e.Reason, e.Target, e.Detail, e.CreatedAt)
		if e.Hash != want {
			return fmt.Errorf("%w: entry %d hash mismatch", ErrChainBroken, e.ID)
		}
		prev = e.Hash
	}
	return nil
}

func scanEntries(rows *sql.Rows) ([]Entry, error) {
	var out []Entry
	for rows.Next() {
		var (
			e      Entry
			detail []byte
		)
		if err := rows.Scan(
			&e.ID, &e.Actor, &e.Action, &e.Reason, &e.Target, &detail,
			&e.PrevHash, &e.Hash, &e.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("audit: scan: %w", err)
		}
		if err := json.Unmarshal(detail, &e.Detail); err != nil {
			return nil, fmt.Errorf("audit: decode detail: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("audit: iterate: %w", err)
	}
	return out, nil
}
