package idempotency

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// DefaultTTL is how long a stored response remains replayable (PRD F-12: 24h).
const DefaultTTL = 24 * time.Hour

// SQLStore is the PostgreSQL implementation of Store.
type SQLStore struct {
	db  *sql.DB
	ttl time.Duration
}

// NewSQLStore wraps a database handle. A non-positive ttl falls back to
// DefaultTTL.
func NewSQLStore(db *sql.DB, ttl time.Duration) *SQLStore {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	return &SQLStore{db: db, ttl: ttl}
}

// Get returns the stored record for a key, if it exists and has not expired.
func (s *SQLStore) Get(ctx context.Context, key string) (Record, bool, error) {
	var rec Record
	err := s.db.QueryRowContext(ctx, `
		SELECT key, request_hash, response_code, response_body
		FROM idempotency_keys
		WHERE key = $1 AND expires_at > now()`, key).
		Scan(&rec.Key, &rec.RequestHash, &rec.ResponseCode, &rec.ResponseBody)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, fmt.Errorf("idempotency: get %s: %w", key, err)
	}
	return rec, true, nil
}

// Put stores a response for a key. Concurrent first-writers are deduplicated
// by the primary key: ON CONFLICT DO NOTHING keeps the earliest response.
func (s *SQLStore) Put(ctx context.Context, rec Record) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO idempotency_keys (key, request_hash, response_code, response_body, expires_at)
		VALUES ($1, $2, $3, $4, now() + ($5 * interval '1 second'))
		ON CONFLICT (key) DO NOTHING`,
		rec.Key, rec.RequestHash, rec.ResponseCode, string(rec.ResponseBody),
		s.ttl.Seconds(),
	)
	if err != nil {
		return fmt.Errorf("idempotency: put %s: %w", rec.Key, err)
	}
	return nil
}

// DeleteExpired removes records whose TTL has passed, bounding table growth.
func (s *SQLStore) DeleteExpired(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM idempotency_keys WHERE expires_at <= now()`)
	if err != nil {
		return 0, fmt.Errorf("idempotency: delete expired: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}
