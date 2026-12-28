package ledger

import (
	"context"
	"sync"
)

// MemoryStore is an in-process Store used for tests and local experiments.
// It is safe for concurrent use.
type MemoryStore struct {
	mu       sync.RWMutex
	txns     []*Transaction
	balances map[string]int64
}

// NewMemoryStore returns an empty in-memory ledger store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{balances: make(map[string]int64)}
}

// AppendTransaction stores a deep copy of the transaction and updates balances.
func (s *MemoryStore) AppendTransaction(_ context.Context, t *Transaction) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.appendLocked(t)
	return nil
}

// AppendTransactionGuarded appends t only when debitAccount can cover its
// debits. The mutex makes the check and the append one atomic step, mirroring
// the row lock the SQL store takes.
func (s *MemoryStore) AppendTransactionGuarded(_ context.Context, t *Transaction, debitAccount string) error {
	if err := t.Validate(); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var debit int64
	for _, e := range t.Entries {
		if e.AccountID == debitAccount && e.Direction == Debit {
			debit += e.Amount
		}
	}
	if s.balances[debitAccount]-debit < 0 {
		return ErrInsufficientFunds
	}
	s.appendLocked(t)
	return nil
}

// appendLocked records the transaction and applies its balance deltas. The
// caller must hold s.mu.
func (s *MemoryStore) appendLocked(t *Transaction) {
	cp := *t
	cp.Entries = append([]Entry(nil), t.Entries...)
	s.txns = append(s.txns, &cp)

	for _, e := range t.Entries {
		if e.Direction == Credit {
			s.balances[e.AccountID] += e.Amount
		} else {
			s.balances[e.AccountID] -= e.Amount
		}
	}
}

// Balance returns the net position for an account.
func (s *MemoryStore) Balance(_ context.Context, accountID string) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.balances[accountID], nil
}

// TransactionByReference returns the most recently recorded transaction with
// the given reference, or ErrTransactionNotFound.
func (s *MemoryStore) TransactionByReference(_ context.Context, reference string) (*Transaction, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for i := len(s.txns) - 1; i >= 0; i-- {
		if s.txns[i].Reference == reference {
			return cloneTransaction(s.txns[i]), nil
		}
	}
	return nil, ErrTransactionNotFound
}

// Transactions returns the recorded transactions in insertion order.
func (s *MemoryStore) Transactions() []*Transaction {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]*Transaction(nil), s.txns...)
}

func cloneTransaction(t *Transaction) *Transaction {
	cp := *t
	cp.Entries = append([]Entry(nil), t.Entries...)
	return &cp
}

// UnbalancedTransactions scans recorded transactions for any whose debits do
// not equal credits. MemoryStore validates on append, so in practice this is
// always empty; it exists so tests can exercise the checker against a store
// that reports drift.
func (s *MemoryStore) UnbalancedTransactions(_ context.Context, limit int) ([]UnbalancedTransaction, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []UnbalancedTransaction
	for _, t := range s.txns {
		if len(out) >= limit {
			break
		}
		if imb := t.Imbalance(); imb != 0 {
			out = append(out, UnbalancedTransaction{ID: t.ID, Reference: t.Reference, Imbalance: imb})
		}
	}
	return out, nil
}

// LedgerTotals returns whole-ledger counts and the signed net position.
func (s *MemoryStore) LedgerTotals(_ context.Context) (LedgerTotals, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var totals LedgerTotals
	for _, t := range s.txns {
		totals.Transactions++
		totals.Entries += int64(len(t.Entries))
		totals.NetMinor += t.Imbalance()
	}
	return totals, nil
}
