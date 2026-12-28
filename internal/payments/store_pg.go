package payments

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"payments/internal/platform/db"
)

// ErrNotFound is returned when a payment cannot be located.
var ErrNotFound = errors.New("payments: not found")

// ErrDuplicatePayment signals that a concurrent request already created a
// payment for the same idempotency key. `Create` returns it instead of a raw
// unique-violation so the service can re-read and return the winner.
var ErrDuplicatePayment = errors.New("payments: duplicate idempotency key")

// SQLStore is the PostgreSQL implementation of Store.
type SQLStore struct {
	db *sql.DB
}

// NewSQLStore wraps a database handle.
func NewSQLStore(db *sql.DB) *SQLStore { return &SQLStore{db: db} }

const paymentColumns = `id, kind, state, user_id, counterparty_user_id, amount, currency,
	reference, provider_ref, failure_reason, reversal_of, idempotency_key, created_at, updated_at,
	approval_id, approval_method, request_hash`

// Create inserts a new payment row.
//
// When a caller supplies an idempotency key, the insert is guarded with
// ON CONFLICT ... DO NOTHING against the partial unique index, so two requests
// racing past the service's check cannot both insert. The loser gets
// ErrDuplicatePayment (zero rows affected) rather than a raw unique violation.
func (s *SQLStore) Create(ctx context.Context, p *Payment) error {
	return s.CreateTx(ctx, s.db, p)
}

// CreateTx is Create using an existing transaction, so the payment row can be
// committed together with its ledger movement and outbox event (roadmap §2.2).
func (s *SQLStore) CreateTx(ctx context.Context, q db.Querier, p *Payment) error {
	res, err := q.ExecContext(ctx, `
		INSERT INTO payments (`+paymentColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
		ON CONFLICT (user_id, kind, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING`,
		p.ID, string(p.Kind), string(p.State), p.UserID,
		nullable(p.CounterpartyUserID), p.Amount, p.Currency, p.Reference,
		nullable(p.ProviderRef), nullable(p.FailureReason), nullable(p.ReversalOf),
		nullable(p.IdempotencyKey), p.CreatedAt, p.UpdatedAt,
		nullable(p.ApprovalID), nullable(p.ApprovalMethod), nullable(p.RequestHash),
	)
	if err != nil {
		return fmt.Errorf("payments: create %s: %w", p.ID, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return fmt.Errorf("%w: %s", ErrDuplicatePayment, p.IdempotencyKey)
	}
	return nil
}

// Update persists mutable fields of an existing payment.
func (s *SQLStore) Update(ctx context.Context, p *Payment) error {
	return s.UpdateTx(ctx, s.db, p)
}

// UpdateTx is Update using an existing transaction, so the state change
// commits together with its ledger movement and outbox event (roadmap §2.2).
func (s *SQLStore) UpdateTx(ctx context.Context, q db.Querier, p *Payment) error {
	_, err := q.ExecContext(ctx, `
		UPDATE payments
		SET state = $2, provider_ref = $3, failure_reason = $4, updated_at = $5
		WHERE id = $1`,
		p.ID, string(p.State), nullable(p.ProviderRef), nullable(p.FailureReason), p.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("payments: update %s: %w", p.ID, err)
	}
	return nil
}

// Get loads a payment by id.
func (s *SQLStore) Get(ctx context.Context, id string) (*Payment, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+paymentColumns+` FROM payments WHERE id = $1`, id)
	return scanPayment(row, id)
}

// ByReference loads a payment by its business reference.
func (s *SQLStore) ByReference(ctx context.Context, reference string) (*Payment, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+paymentColumns+` FROM payments WHERE reference = $1`, reference)
	return scanPayment(row, reference)
}

// GetForUpdateTx loads a payment by id with a row-level write lock held until
// the caller's transaction ends. A resolver re-reads through it to turn "is this
// payment still in flight?" into an atomic compare-and-set, so two concurrent
// resolves of the same in-flight payment cannot both credit it (roadmap §4.3).
func (s *SQLStore) GetForUpdateTx(ctx context.Context, q db.Querier, id string) (*Payment, error) {
	row := q.QueryRowContext(ctx, `SELECT `+paymentColumns+` FROM payments WHERE id = $1 FOR UPDATE`, id)
	return scanPayment(row, id)
}

// ByIdempotencyKey returns the payment the user created for a key on this kind
// of payment, if any. The lookup matches the (user_id, kind, idempotency_key)
// unique index, so it can never return another user's payment.
func (s *SQLStore) ByIdempotencyKey(ctx context.Context, userID string, kind Kind, key string) (*Payment, bool, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+paymentColumns+`
		FROM payments
		WHERE user_id = $1 AND kind = $2 AND idempotency_key = $3`, userID, string(kind), key)
	p, err := scanPayment(row, key)
	if errors.Is(err, ErrNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return p, true, nil
}

// ListAwaitingConfirmation returns top-ups that are still unsettled —
// AWAITING_CONFIRMATION, or INITIATED when a claim died before recording the
// charge outcome — last updated before olderThan, oldest first. Bounded by
// limit. It is the inquiry worker's input, which both resolves unknown charges
// and recovers claimed-but-unfinished top-ups.
func (s *SQLStore) ListAwaitingConfirmation(ctx context.Context, olderThan time.Time, limit int) ([]*Payment, error) {
	return s.list(ctx, `
		SELECT `+paymentColumns+` FROM payments
		WHERE kind = 'TOPUP' AND state IN ('INITIATED', 'AWAITING_CONFIRMATION') AND updated_at <= $1
		ORDER BY updated_at
		LIMIT $2`, olderThan, limit)
}

// ListUnsettledWithdrawals returns withdrawals that are still unsettled —
// INITIATED (claimed, payout may or may not have been submitted), PENDING or
// AWAITING_CONFIRMATION — last updated before olderThan, oldest first. Bounded
// by limit. It is the settlement worker's input, which both settles accepted
// payouts and recovers claimed-but-unfinished withdrawals.
func (s *SQLStore) ListUnsettledWithdrawals(ctx context.Context, olderThan time.Time, limit int) ([]*Payment, error) {
	return s.list(ctx, `
		SELECT `+paymentColumns+` FROM payments
		WHERE kind = 'WITHDRAWAL' AND state IN ('INITIATED', 'PENDING', 'AWAITING_CONFIRMATION') AND updated_at <= $1
		ORDER BY updated_at
		LIMIT $2`, olderThan, limit)
}

// DailyUsage sums the user's committed payment value (top-ups, transfers sent,
// withdrawals) created at or after since. Failed and reversed payments are
// excluded, so a declined attempt does not consume the daily limit.
func (s *SQLStore) DailyUsage(ctx context.Context, userID string, since time.Time) (int64, error) {
	var total sql.NullInt64
	err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(amount), 0) FROM payments
		WHERE user_id = $1
		  AND kind IN ('TOPUP', 'TRANSFER', 'WITHDRAWAL')
		  AND state IN ('SUCCEEDED', 'PENDING', 'AWAITING_CONFIRMATION')
		  AND created_at >= $2`, userID, since).Scan(&total)
	if err != nil {
		return 0, fmt.Errorf("payments: daily usage %s: %w", userID, err)
	}
	return total.Int64, nil
}

// list runs a paymentColumns query and scans every row.
func (s *SQLStore) list(ctx context.Context, query string, args ...any) ([]*Payment, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("payments: list: %w", err)
	}
	defer rows.Close()

	var out []*Payment
	for rows.Next() {
		p, err := scanPayment(rows, "list row")
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("payments: iterate list: %w", err)
	}
	return out, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanPayment(row rowScanner, ref string) (*Payment, error) {
	var (
		p                                  Payment
		kind, state                        string
		counterparty, providerRef, failure sql.NullString
		reversalOf, idempotencyKey         sql.NullString
		approvalID, method, requestHash    sql.NullString
	)
	err := row.Scan(
		&p.ID, &kind, &state, &p.UserID, &counterparty, &p.Amount, &p.Currency,
		&p.Reference, &providerRef, &failure, &reversalOf, &idempotencyKey,
		&p.CreatedAt, &p.UpdatedAt, &approvalID, &method, &requestHash,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, ref)
	}
	if err != nil {
		return nil, fmt.Errorf("payments: scan %s: %w", ref, err)
	}
	p.Kind = Kind(kind)
	p.State = State(state)
	p.CounterpartyUserID = counterparty.String
	p.ProviderRef = providerRef.String
	p.FailureReason = failure.String
	p.ReversalOf = reversalOf.String
	p.IdempotencyKey = idempotencyKey.String
	p.ApprovalID = approvalID.String
	p.ApprovalMethod = method.String
	p.RequestHash = requestHash.String
	return &p, nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
