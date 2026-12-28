// Package webhooks implements replay protection for incoming PSP webhooks.
//
// HMAC verification proves authenticity; this package remembers processed event
// ids so a captured, correctly signed request cannot be replayed. A claim is
// taken before processing and released if processing fails, so the PSP's retry
// is still handled.
package webhooks

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"
)

// Deduper judges whether an event id is a duplicate.
type Deduper interface {
	// Claim records eventID and reports first=true only for the first caller.
	// A duplicate returns first=false with a nil error.
	Claim(ctx context.Context, eventID string) (first bool, err error)
	// Forget releases a claim after processing failed, allowing a retry.
	Forget(ctx context.Context, eventID string) error
}

// SQLStore is the durable Deduper over Postgres.
type SQLStore struct {
	db *sql.DB
}

// NewSQLStore wraps a database handle.
func NewSQLStore(db *sql.DB) *SQLStore { return &SQLStore{db: db} }

// Claim inserts the event id; ON CONFLICT makes a replay a no-op.
func (s *SQLStore) Claim(ctx context.Context, eventID string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO webhook_deliveries (event_id) VALUES ($1) ON CONFLICT (event_id) DO NOTHING`,
		eventID)
	if err != nil {
		return false, fmt.Errorf("webhooks: claim %s: %w", eventID, err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// Forget removes a claim after a failed resolve.
func (s *SQLStore) Forget(ctx context.Context, eventID string) error {
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM webhook_deliveries WHERE event_id = $1`, eventID); err != nil {
		return fmt.Errorf("webhooks: forget %s: %w", eventID, err)
	}
	return nil
}

// Purge deletes claims older than cutoff and returns how many rows were removed.
func (s *SQLStore) Purge(ctx context.Context, cutoff time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM webhook_deliveries WHERE created_at < $1`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("webhooks: purge: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// Memory is an in-process Deduper for tests and local runs.
type Memory struct {
	mu   sync.Mutex
	seen map[string]struct{}
}

// NewMemory builds an empty in-memory deduper.
func NewMemory() *Memory { return &Memory{seen: map[string]struct{}{}} }

// Claim records eventID.
func (m *Memory) Claim(_ context.Context, eventID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.seen[eventID]; ok {
		return false, nil
	}
	m.seen[eventID] = struct{}{}
	return true, nil
}

// Forget removes eventID.
func (m *Memory) Forget(_ context.Context, eventID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.seen, eventID)
	return nil
}
