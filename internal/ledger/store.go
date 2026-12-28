package ledger

import (
	"context"
	"crypto/rand"
	"encoding/hex"
)

// Store is the durable backing for the ledger. Implementations must append
// transactions atomically (all entries of a transaction, or none).
type Store interface {
	// AppendTransaction persists a validated, balanced transaction.
	AppendTransaction(ctx context.Context, t *Transaction) error
	// AppendTransactionGuarded appends t only when debitAccount's balance after
	// applying t would remain non-negative, returning ErrInsufficientFunds
	// otherwise. Implementations must make the balance check and the append a
	// single atomic step so concurrent debits cannot overdraw the account.
	AppendTransactionGuarded(ctx context.Context, t *Transaction, debitAccount string) error
	// Balance returns the account's net position (credits - debits) in kobo.
	Balance(ctx context.Context, accountID string) (int64, error)
	// TransactionByReference returns the most recently posted transaction with
	// the given business reference, including its entries, so callers can post
	// a compensating reversal.
	TransactionByReference(ctx context.Context, reference string) (*Transaction, error)
}

func defaultID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "txn_unknown"
	}
	return "txn_" + hex.EncodeToString(b[:])
}
