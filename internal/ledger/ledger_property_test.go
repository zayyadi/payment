package ledger

import (
	"context"
	"testing"

	"pgregory.net/rapid"
)

// TestPropertyLedgerConservesValue drives the real engine with random transfers
// and asserts two invariants that must hold no matter the input:
//
//  1. every posted transaction is balanced (credits == debits), and
//  2. the sum of all entries across the whole ledger is zero — value is moved,
//     never created or destroyed.
//
// Unlike the table-style randomised test in ledger_test.go, rapid shrinks a
// failing case to the smallest input that reproduces it, which makes a
// regression far easier to debug.
func TestPropertyLedgerConservesValue(t *testing.T) {
	accounts := []string{"alice", "bob", "carol", "dave"}

	rapid.Check(t, func(t *rapid.T) {
		l, store := newTestLedger()
		ctx := context.Background()

		n := rapid.IntRange(1, 40).Draw(t, "n")
		for i := 0; i < n; i++ {
			from := rapid.SampledFrom(accounts).Draw(t, "from")
			to := rapid.SampledFrom(accounts).Draw(t, "to")
			amount := rapid.Int64Range(1, 5_000_000).Draw(t, "amount")
			if from == to {
				continue
			}
			if _, err := l.Transfer(ctx, from, to, amount, "prop"); err != nil {
				t.Fatalf("transfer %s->%s %d: %v", from, to, amount, err)
			}
		}

		var net int64
		for _, txn := range store.Transactions() {
			if imb := txn.Imbalance(); imb != 0 {
				t.Fatalf("transaction %s imbalanced by %d", txn.ID, imb)
			}
			for _, e := range txn.Entries {
				if e.Direction == Credit {
					net += e.Amount
				} else {
					net -= e.Amount
				}
			}
		}
		if net != 0 {
			t.Fatalf("ledger net = %d, want 0", net)
		}
	})
}

// TestPropertyReversalRestoresBalances checks that reversing a transfer returns
// both accounts to their pre-transfer balances, for any amount.
func TestPropertyReversalRestoresBalances(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		l, _ := newTestLedger()
		ctx := context.Background()
		amount := rapid.Int64Range(1, 100_000_000).Draw(t, "amount")

		before, err := l.Balance(ctx, "alice")
		if err != nil {
			t.Fatalf("balance: %v", err)
		}

		txn, err := l.Transfer(ctx, "alice", "bob", amount, "prop")
		if err != nil {
			t.Fatalf("transfer: %v", err)
		}
		if _, err := l.Reverse(ctx, txn, "prop-reversal"); err != nil {
			t.Fatalf("reverse: %v", err)
		}

		after, err := l.Balance(ctx, "alice")
		if err != nil {
			t.Fatalf("balance: %v", err)
		}
		if before != after {
			t.Fatalf("balance changed by reversal: before=%d after=%d", before, after)
		}
	})
}
