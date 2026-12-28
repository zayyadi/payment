package payments

import (
	"context"
	"time"
)

// Store persists payment aggregates.
type Store interface {
	Create(ctx context.Context, p *Payment) error
	Get(ctx context.Context, id string) (*Payment, error)
	Update(ctx context.Context, p *Payment) error
	// ByReference finds a payment by its business reference.
	ByReference(ctx context.Context, reference string) (*Payment, error)
	// ByIdempotencyKey returns the payment the user previously created for a
	// key on this kind of payment. Keys are scoped to (user, kind): the same key
	// sent by another user, or on another endpoint, is a different request.
	ByIdempotencyKey(ctx context.Context, userID string, kind Kind, key string) (*Payment, bool, error)
	// ListAwaitingConfirmation returns top-ups that are still unsettled
	// (INITIATED or AWAITING_CONFIRMATION) whose last update predates the
	// cutoff. It is the inquiry worker's input.
	ListAwaitingConfirmation(ctx context.Context, olderThan time.Time, limit int) ([]*Payment, error)
	// ListUnsettledWithdrawals returns withdrawals that are still unsettled
	// (INITIATED, PENDING or AWAITING_CONFIRMATION) whose last update predates
	// the cutoff. It is the payout-settlement worker's input.
	ListUnsettledWithdrawals(ctx context.Context, olderThan time.Time, limit int) ([]*Payment, error)
	// DailyUsage sums the user's committed payment value (top-ups, transfers
	// sent, withdrawals) created at or after since, for KYC daily-limit checks.
	DailyUsage(ctx context.Context, userID string, since time.Time) (int64, error)
}

// AccountResolver maps domain identities to ledger accounts. It keeps the
// payment service independent of ledger account layout.
type AccountResolver interface {
	// UserWallet returns the ledger account id for a user's NGN wallet.
	UserWallet(ctx context.Context, userID string) (string, error)
	// PSPSettlement returns the system account that fronts PSP movements.
	PSPSettlement(ctx context.Context) (string, error)
}
