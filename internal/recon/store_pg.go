package recon

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

// SQLStore implements both LedgerReader (reading PSP-relevant payments) and
// ExceptionStore (persisting recon_exceptions).
type SQLStore struct {
	db *sql.DB
}

// NewSQLStore wraps a database handle.
func NewSQLStore(db *sql.DB) *SQLStore { return &SQLStore{db: db} }

// Fetch returns the ledger's view of the day's PSP movements (top-ups and
// withdrawals) as LedgerRows. Internal transfers have no settlement and are
// excluded. The window is [date, date + 24h).
func (s *SQLStore) Fetch(ctx context.Context, date time.Time) ([]LedgerRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT reference, amount, state FROM payments
		WHERE kind IN ('TOPUP', 'WITHDRAWAL')
		  AND created_at >= $1 AND created_at < $1 + interval '1 day'
		ORDER BY reference`, date)
	if err != nil {
		return nil, fmt.Errorf("recon: ledger fetch: %w", err)
	}
	defer rows.Close()

	var out []LedgerRow
	for rows.Next() {
		var lr LedgerRow
		if err := rows.Scan(&lr.Reference, &lr.Amount, &lr.State); err != nil {
			return nil, fmt.Errorf("recon: scan ledger row: %w", err)
		}
		out = append(out, lr)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("recon: iterate ledger rows: %w", err)
	}
	return out, nil
}

// Save persists exceptions with status OPEN.
func (s *SQLStore) Save(ctx context.Context, exceptions []Exception) error {
	for _, e := range exceptions {
		detail, err := json.Marshal(e.Detail)
		if err != nil {
			return fmt.Errorf("recon: marshal detail: %w", err)
		}
		// Skip if an identical OPEN exception already exists, so a manual re-run
		// or backfill does not duplicate rows.
		if _, err := s.db.ExecContext(ctx, `
			INSERT INTO recon_exceptions
				(id, business_date, kind, reference, expected_amount, actual_amount, detail, status)
			SELECT $1, $2, $3, $4, $5, $6, $7, 'OPEN'
			WHERE NOT EXISTS (
				SELECT 1 FROM recon_exceptions
				WHERE business_date = $2 AND kind = $3
				  AND coalesce(reference, '') = coalesce($4::text, '')
				  AND status = 'OPEN'
			)`,
			newID(), e.BusinessDate, e.Kind, nullable(e.Reference),
			e.ExpectedAmount, e.ActualAmount, string(detail),
		); err != nil {
			return fmt.Errorf("recon: save exception: %w", err)
		}
	}
	return nil
}

// StoredException is a persisted recon exception (for the admin view).
type StoredException struct {
	ID             string    `json:"id"`
	BusinessDate   time.Time `json:"business_date"`
	Kind           string    `json:"kind"`
	Reference      string    `json:"reference,omitempty"`
	ExpectedAmount int64     `json:"expected_amount"`
	ActualAmount   int64     `json:"actual_amount"`
	Detail         string    `json:"detail,omitempty"`
	Status         string    `json:"status"`
	CreatedAt      time.Time `json:"created_at"`
}

// List returns open exceptions, newest first.
func (s *SQLStore) List(ctx context.Context, limit int) ([]StoredException, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, business_date, kind, coalesce(reference, ''),
		       coalesce(expected_amount, 0), coalesce(actual_amount, 0),
		       coalesce(detail, '""'), status, created_at
		FROM recon_exceptions
		WHERE status = 'OPEN'
		ORDER BY created_at DESC
		LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("recon: list exceptions: %w", err)
	}
	defer rows.Close()

	var out []StoredException
	for rows.Next() {
		var (
			e      StoredException
			detail []byte
		)
		if err := rows.Scan(&e.ID, &e.BusinessDate, &e.Kind, &e.Reference,
			&e.ExpectedAmount, &e.ActualAmount, &detail, &e.Status, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("recon: scan exception: %w", err)
		}
		_ = json.Unmarshal(detail, &e.Detail)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("recon: iterate exceptions: %w", err)
	}
	return out, nil
}

// MarkResolved flips an OPEN exception to RESOLVED. It reports false when the
// id was not found or was already resolved.
func (s *SQLStore) MarkResolved(ctx context.Context, id string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE recon_exceptions SET status = 'RESOLVED' WHERE id = $1 AND status = 'OPEN'`, id)
	if err != nil {
		return false, fmt.Errorf("recon: mark resolved %s: %w", id, err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// PurgeResolved deletes RESOLVED exceptions whose business date is before
// cutoff, keeping operational history for the configured retention window.
// OPEN exceptions are never deleted. It returns the number of rows removed.
func (s *SQLStore) PurgeResolved(ctx context.Context, cutoff time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM recon_exceptions WHERE status = 'RESOLVED' AND business_date < $1`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("recon: purge resolved exceptions: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("rex_%d", time.Now().UnixNano())
	}
	return "rex_" + hex.EncodeToString(b[:])
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
