// Package ledger implements the double-entry core.
//
// Invariants:
//   - Every transaction has at least two entries.
//   - Every entry amount is strictly positive.
//   - Sum of debits equals sum of credits (a transaction is always balanced).
//   - Transactions are append-only; a correction is a NEW transaction with
//     ReversalOf set, never an edit or delete of the original.
package ledger

import (
	"context"
	"errors"
	"fmt"
	"time"

	"payments/internal/platform/db"
)

// Sentinel errors returned by the core.
var (
	ErrTooFewEntries      = errors.New("ledger: transaction needs at least two entries")
	ErrNonPositiveAmount  = errors.New("ledger: entry amount must be positive")
	ErrUnbalanced         = errors.New("ledger: transaction is not balanced")
	ErrMissingReversalOf  = errors.New("ledger: reversal must reference an original transaction")
	ErrDuplicateEntrySide = errors.New("ledger: entry has an invalid direction")

	// ErrInsufficientFunds is returned by a guarded append when the debit
	// account cannot cover the transaction. It is the atomic, authoritative
	// version of "not enough balance"; callers must not pre-check the balance
	// and assume it still holds.
	ErrInsufficientFunds = errors.New("ledger: insufficient funds")
	// ErrTransactionNotFound is returned when a transaction cannot be located
	// by its reference.
	ErrTransactionNotFound = errors.New("ledger: transaction not found")
	// ErrTxUnsupported is returned by the transaction-aware methods when the
	// backing Store cannot enlist on a caller's transaction (the in-memory
	// store used in tests does not).
	ErrTxUnsupported = errors.New("ledger: store does not support transactions")
)

// txStore is implemented by stores that can write through a caller-supplied
// transaction. Only the SQL store implements it; the memory store does not,
// which is why the transaction-aware Ledger methods return ErrTxUnsupported.
type txStore interface {
	AppendTransactionTx(ctx context.Context, q db.Querier, t *Transaction) error
	AppendTransactionGuardedTx(ctx context.Context, q db.Querier, t *Transaction, debitAccount string) error
	TransactionByReferenceTx(ctx context.Context, q db.Querier, reference string) (*Transaction, error)
}

// Direction is the side of an entry.
type Direction string

const (
	// Debit increases assets / decreases liabilities.
	Debit Direction = "debit"
	// Credit increases liabilities / decreases assets.
	Credit Direction = "credit"
)

// Opposite returns the other side.
func (d Direction) Opposite() Direction {
	if d == Debit {
		return Credit
	}
	return Debit
}

func (d Direction) valid() bool { return d == Debit || d == Credit }

// Entry is a single account movement in minor units (kobo).
type Entry struct {
	AccountID string
	Direction Direction
	Amount    int64
}

// Transaction is a balanced set of entries that must be applied atomically.
type Transaction struct {
	ID          string
	Reference   string
	Description string
	ReversalOf  string // set when this transaction reverses another
	Entries     []Entry
	CreatedAt   time.Time
}

// Validate checks every structural invariant of a transaction.
func (t *Transaction) Validate() error {
	if len(t.Entries) < 2 {
		return ErrTooFewEntries
	}
	var debits, credits int64
	for _, e := range t.Entries {
		if !e.Direction.valid() {
			return fmt.Errorf("%w: %q", ErrDuplicateEntrySide, e.Direction)
		}
		if e.Amount <= 0 {
			return fmt.Errorf("%w: account %s has %d", ErrNonPositiveAmount, e.AccountID, e.Amount)
		}
		if e.Direction == Debit {
			debits += e.Amount
		} else {
			credits += e.Amount
		}
	}
	if debits != credits {
		return fmt.Errorf("%w: debits=%d credits=%d", ErrUnbalanced, debits, credits)
	}
	return nil
}

// Imbalance returns the signed difference credits-debits. Zero means balanced.
func (t *Transaction) Imbalance() int64 {
	var debits, credits int64
	for _, e := range t.Entries {
		if e.Direction == Debit {
			debits += e.Amount
		} else {
			credits += e.Amount
		}
	}
	return credits - debits
}

// Ledger is the double-entry engine. It delegates durable storage to a Store.
type Ledger struct {
	store Store
	now   func() time.Time
	newID func() string
}

// Option customises a Ledger (used mainly in tests).
type Option func(*Ledger)

// WithClock overrides the time source.
func WithClock(now func() time.Time) Option { return func(l *Ledger) { l.now = now } }

// WithIDGenerator overrides the id source.
func WithIDGenerator(newID func() string) Option { return func(l *Ledger) { l.newID = newID } }

// New constructs a Ledger backed by store.
func New(store Store, opts ...Option) *Ledger {
	l := &Ledger{store: store, now: time.Now, newID: defaultID}
	for _, opt := range opts {
		opt(l)
	}
	return l
}

// Post validates and durably appends a transaction. It fills in the id and
// creation time when they are unset.
func (l *Ledger) Post(ctx context.Context, t *Transaction) error {
	if err := l.prepare(t); err != nil {
		return err
	}
	return l.store.AppendTransaction(ctx, t)
}

// prepare validates a transaction and fills in defaults. It is shared by Post
// and the guarded transfer so both apply identical invariants.
func (l *Ledger) prepare(t *Transaction) error {
	if err := t.Validate(); err != nil {
		return err
	}
	if t.ID == "" {
		t.ID = l.newID()
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = l.now()
	}
	return nil
}

// Transfer moves amount from one account to another and returns the posted
// transaction. It is the building block for P2P, top-ups and withdrawals.
func (l *Ledger) Transfer(ctx context.Context, fromAccount, toAccount string, amount int64, reference string) (*Transaction, error) {
	t, err := pair(fromAccount, toAccount, amount, reference)
	if err != nil {
		return nil, err
	}
	return t, l.Post(ctx, t)
}

// TransferTx is Transfer writing through a caller's transaction, so the ledger
// movement commits together with the payment row and its outbox event.
func (l *Ledger) TransferTx(ctx context.Context, q db.Querier, fromAccount, toAccount string, amount int64, reference string) (*Transaction, error) {
	st, ok := l.store.(txStore)
	if !ok {
		return nil, ErrTxUnsupported
	}
	t, err := pair(fromAccount, toAccount, amount, reference)
	if err != nil {
		return nil, err
	}
	if err := l.prepare(t); err != nil {
		return nil, err
	}
	if err := st.AppendTransactionTx(ctx, q, t); err != nil {
		return nil, err
	}
	return t, nil
}

// TransferGuarded moves amount from one account to another only when the source
// can cover it, performing the balance check and the append as one atomic
// operation. It returns ErrInsufficientFunds when the source would go negative.
//
// This is the safe primitive for user-initiated debits (P2P, withdrawal hold):
// unlike checking Balance and then calling Transfer, two concurrent guarded
// transfers can never both succeed and overdraw the account.
func (l *Ledger) TransferGuarded(ctx context.Context, fromAccount, toAccount string, amount int64, reference string) (*Transaction, error) {
	t, err := pair(fromAccount, toAccount, amount, reference)
	if err != nil {
		return nil, err
	}
	if err := l.prepare(t); err != nil {
		return nil, err
	}
	if err := l.store.AppendTransactionGuarded(ctx, t, fromAccount); err != nil {
		return nil, err
	}
	return t, nil
}

// TransferGuardedTx is TransferGuarded writing through a caller's transaction.
// The account row lock is held until the caller commits, so the reservation and
// the payment write are one atomic step.
func (l *Ledger) TransferGuardedTx(ctx context.Context, q db.Querier, fromAccount, toAccount string, amount int64, reference string) (*Transaction, error) {
	st, ok := l.store.(txStore)
	if !ok {
		return nil, ErrTxUnsupported
	}
	t, err := pair(fromAccount, toAccount, amount, reference)
	if err != nil {
		return nil, err
	}
	if err := l.prepare(t); err != nil {
		return nil, err
	}
	if err := st.AppendTransactionGuardedTx(ctx, q, t, fromAccount); err != nil {
		return nil, err
	}
	return t, nil
}

// pair builds the balanced two-entry transaction that underpins every transfer.
func pair(fromAccount, toAccount string, amount int64, reference string) (*Transaction, error) {
	if amount <= 0 {
		return nil, fmt.Errorf("%w: %d", ErrNonPositiveAmount, amount)
	}
	return &Transaction{
		Reference: reference,
		Entries: []Entry{
			{AccountID: fromAccount, Direction: Debit, Amount: amount},
			{AccountID: toAccount, Direction: Credit, Amount: amount},
		},
	}, nil
}

// Reverse posts a compensating transaction that mirrors the original with
// flipped directions. The original is never modified.
func (l *Ledger) Reverse(ctx context.Context, original *Transaction, reference string) (*Transaction, error) {
	reversal, err := buildReversal(original, reference)
	if err != nil {
		return nil, err
	}
	return reversal, l.Post(ctx, reversal)
}

// ReverseTx is Reverse writing through a caller's transaction.
func (l *Ledger) ReverseTx(ctx context.Context, q db.Querier, original *Transaction, reference string) (*Transaction, error) {
	st, ok := l.store.(txStore)
	if !ok {
		return nil, ErrTxUnsupported
	}
	reversal, err := buildReversal(original, reference)
	if err != nil {
		return nil, err
	}
	if err := l.prepare(reversal); err != nil {
		return nil, err
	}
	if err := st.AppendTransactionTx(ctx, q, reversal); err != nil {
		return nil, err
	}
	return reversal, nil
}

// buildReversal is the shared construction behind Reverse and its variants.
func buildReversal(original *Transaction, reference string) (*Transaction, error) {
	if original == nil || original.ID == "" {
		return nil, ErrMissingReversalOf
	}
	reversal := &Transaction{
		Reference:   reference,
		Description: "reversal of " + original.ID,
		ReversalOf:  original.ID,
		Entries:     make([]Entry, 0, len(original.Entries)),
	}
	for _, e := range original.Entries {
		reversal.Entries = append(reversal.Entries, Entry{
			AccountID: e.AccountID,
			Direction: e.Direction.Opposite(),
			Amount:    e.Amount,
		})
	}
	return reversal, nil
}

// ReverseByReference loads a posted transaction by its business reference and
// posts a compensating reversal. Background workers use it to undo an earlier
// hold (for example a withdrawal that the PSP later rejects) without keeping
// the original transaction in memory.
func (l *Ledger) ReverseByReference(ctx context.Context, reference, reversalReference string) (*Transaction, error) {
	original, err := l.store.TransactionByReference(ctx, reference)
	if err != nil {
		return nil, err
	}
	return l.Reverse(ctx, original, reversalReference)
}

// ReverseByReferenceTx is ReverseByReference writing through a caller's
// transaction, so a compensating reversal commits together with the payment
// state change that depends on it.
func (l *Ledger) ReverseByReferenceTx(ctx context.Context, q db.Querier, reference, reversalReference string) (*Transaction, error) {
	st, ok := l.store.(txStore)
	if !ok {
		return nil, ErrTxUnsupported
	}
	original, err := st.TransactionByReferenceTx(ctx, q, reference)
	if err != nil {
		return nil, err
	}
	return l.ReverseTx(ctx, q, original, reversalReference)
}

// Balance returns the account's net position (credits - debits) in kobo.
func (l *Ledger) Balance(ctx context.Context, accountID string) (int64, error) {
	return l.store.Balance(ctx, accountID)
}

// TransactionByReference returns the posted transaction with the given business
// reference, or ErrTransactionNotFound. It lets a worker check whether an
// operation actually happened (for example whether a withdrawal's hold was
// committed) without guessing.
func (l *Ledger) TransactionByReference(ctx context.Context, reference string) (*Transaction, error) {
	return l.store.TransactionByReference(ctx, reference)
}
