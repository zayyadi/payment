package ledger

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
)

func newTestLedger() (*Ledger, *MemoryStore) {
	store := NewMemoryStore()
	var seq atomic.Int64 // some tests post from several goroutines
	l := New(store, WithIDGenerator(func() string {
		return fmt.Sprintf("txn_%d", seq.Add(1))
	}))
	return l, store
}

func TestTransferMovesFunds(t *testing.T) {
	l, _ := newTestLedger()
	ctx := context.Background()

	if _, err := l.Transfer(ctx, "alice", "bob", 2500, "p2p-1"); err != nil {
		t.Fatalf("transfer: %v", err)
	}

	alice, _ := l.Balance(ctx, "alice")
	bob, _ := l.Balance(ctx, "bob")
	if alice != -2500 {
		t.Errorf("alice balance = %d, want -2500", alice)
	}
	if bob != 2500 {
		t.Errorf("bob balance = %d, want 2500", bob)
	}
}

func TestPostRejectsUnbalanced(t *testing.T) {
	l, _ := newTestLedger()
	err := l.Post(context.Background(), &Transaction{
		Entries: []Entry{
			{AccountID: "a", Direction: Debit, Amount: 100},
			{AccountID: "b", Direction: Credit, Amount: 90},
		},
	})
	if err == nil {
		t.Fatal("expected unbalanced transaction to be rejected")
	}
}

func TestReverseIsCompensating(t *testing.T) {
	l, _ := newTestLedger()
	ctx := context.Background()

	original, err := l.Transfer(ctx, "alice", "bob", 1000, "p2p-2")
	if err != nil {
		t.Fatalf("transfer: %v", err)
	}
	if _, err := l.Reverse(ctx, original, "reversal-1"); err != nil {
		t.Fatalf("reverse: %v", err)
	}

	alice, _ := l.Balance(ctx, "alice")
	bob, _ := l.Balance(ctx, "bob")
	if alice != 0 || bob != 0 {
		t.Errorf("balances after reversal = (%d, %d), want (0, 0)", alice, bob)
	}
}

// TestPropertyEveryTransactionBalances posts many randomised transactions and
// asserts the global ledger invariant: sum of all entries is zero.
func TestPropertyEveryTransactionBalances(t *testing.T) {
	l, store := newTestLedger()
	ctx := context.Background()
	accounts := []string{"a", "b", "c", "d"}

	for i := 0; i < 1000; i++ {
		from := accounts[rand.Intn(len(accounts))]
		to := accounts[rand.Intn(len(accounts))]
		if from == to {
			continue
		}
		amount := int64(rand.Intn(100_000) + 1)
		if _, err := l.Transfer(ctx, from, to, amount, fmt.Sprintf("prop-%d", i)); err != nil {
			t.Fatalf("iteration %d: transfer: %v", i, err)
		}
	}

	var total int64
	for _, txn := range store.Transactions() {
		if imb := txn.Imbalance(); imb != 0 {
			t.Fatalf("transaction %s is imbalanced by %d", txn.ID, imb)
		}
		for _, e := range txn.Entries {
			if e.Direction == Credit {
				total += e.Amount
			} else {
				total -= e.Amount
			}
		}
	}
	if total != 0 {
		t.Fatalf("ledger is unbalanced: net = %d, want 0", total)
	}
}

// TestTransferGuardedRejectsOverdraft proves the guarded primitive refuses a
// debit that the account cannot cover.
func TestTransferGuardedRejectsOverdraft(t *testing.T) {
	l, _ := newTestLedger()
	ctx := context.Background()

	if _, err := l.Transfer(ctx, "psp", "alice", 1000, "fund"); err != nil {
		t.Fatalf("fund: %v", err)
	}
	if _, err := l.TransferGuarded(ctx, "alice", "bob", 600, "g1"); err != nil {
		t.Fatalf("first guarded transfer: %v", err)
	}
	_, err := l.TransferGuarded(ctx, "alice", "bob", 600, "g2")
	if !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("second guarded transfer err = %v, want ErrInsufficientFunds", err)
	}

	alice, _ := l.Balance(ctx, "alice")
	if alice != 400 {
		t.Errorf("alice balance = %d, want 400", alice)
	}
}

// TestGuardedTransferConcurrentNoOverdraft is the PRD F-3 acceptance test: many
// concurrent transfers whose sum exceeds the balance must allow exactly the
// affordable number and reject the rest, never overdrawing.
func TestGuardedTransferConcurrentNoOverdraft(t *testing.T) {
	l, _ := newTestLedger()
	ctx := context.Background()

	const (
		fund       = int64(1000)
		perRequest = int64(200)
		workers    = 10
	)
	if _, err := l.Transfer(ctx, "psp", "alice", fund, "fund"); err != nil {
		t.Fatalf("fund: %v", err)
	}

	var success, insufficient int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, err := l.TransferGuarded(ctx, "alice", "bob", perRequest, fmt.Sprintf("c-%d", i))
			switch {
			case err == nil:
				atomic.AddInt64(&success, 1)
			case errors.Is(err, ErrInsufficientFunds):
				atomic.AddInt64(&insufficient, 1)
			default:
				t.Errorf("worker %d: unexpected error %v", i, err)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	if success != 5 {
		t.Errorf("successes = %d, want 5", success)
	}
	if insufficient != 5 {
		t.Errorf("insufficient = %d, want 5", insufficient)
	}
	alice, _ := l.Balance(ctx, "alice")
	bob, _ := l.Balance(ctx, "bob")
	if alice < 0 {
		t.Errorf("alice overdrawn: %d", alice)
	}
	if alice != 0 || bob != fund {
		t.Errorf("balances = (alice=%d, bob=%d), want (0, %d)", alice, bob, fund)
	}
}

// TestReverseByReference proves the ledger can locate a transaction by its
// business reference and reverse it, which the settlement worker relies on.
func TestReverseByReference(t *testing.T) {
	l, _ := newTestLedger()
	ctx := context.Background()

	if _, err := l.Transfer(ctx, "psp", "alice", 700, "fund"); err != nil {
		t.Fatalf("fund: %v", err)
	}
	hold, err := l.Transfer(ctx, "alice", "psp", 700, "pay_hold")
	if err != nil {
		t.Fatalf("hold: %v", err)
	}

	reversal, err := l.ReverseByReference(ctx, "pay_hold", "pay_hold-reversal")
	if err != nil {
		t.Fatalf("reverse by reference: %v", err)
	}
	if reversal.ReversalOf != hold.ID {
		t.Errorf("reversal.ReversalOf = %q, want %q", reversal.ReversalOf, hold.ID)
	}
	alice, _ := l.Balance(ctx, "alice")
	if alice != 700 {
		t.Errorf("alice balance = %d, want 700", alice)
	}

	if _, err := l.ReverseByReference(ctx, "does-not-exist", "x"); !errors.Is(err, ErrTransactionNotFound) {
		t.Errorf("missing reference err = %v, want ErrTransactionNotFound", err)
	}
}

// driftReader is a fake IntegrityReader used to prove the checker flags drift.
type driftReader struct {
	unbalanced []UnbalancedTransaction
	totals     LedgerTotals
}

func (d driftReader) UnbalancedTransactions(context.Context, int) ([]UnbalancedTransaction, error) {
	return d.unbalanced, nil
}

func (d driftReader) LedgerTotals(context.Context) (LedgerTotals, error) { return d.totals, nil }

func TestIntegrityCheckerHealthy(t *testing.T) {
	l, store := newTestLedger()
	ctx := context.Background()

	if _, err := l.Transfer(ctx, "psp", "alice", 500, "fund"); err != nil {
		t.Fatalf("fund: %v", err)
	}
	if _, err := l.TransferGuarded(ctx, "alice", "bob", 200, "spend"); err != nil {
		t.Fatalf("spend: %v", err)
	}

	checker := NewChecker(store, 0, nil)
	report, err := checker.Check(ctx)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !report.Healthy() {
		t.Fatalf("report not healthy: %+v", report.Violations)
	}
	if report.Totals.NetMinor != 0 {
		t.Errorf("net = %d, want 0", report.Totals.NetMinor)
	}
}

func TestIntegrityCheckerDetectsDrift(t *testing.T) {
	reader := driftReader{
		unbalanced: []UnbalancedTransaction{{ID: "txn_bad", Reference: "ref-1", Imbalance: 5}},
		totals:     LedgerTotals{Transactions: 1, Entries: 2, NetMinor: 5},
	}
	checker := NewChecker(reader, 0, nil)

	report, err := checker.Check(context.Background())
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if report.Healthy() {
		t.Fatal("report should be unhealthy")
	}
	kinds := map[string]int{}
	for _, v := range report.Violations {
		kinds[v.Kind]++
	}
	if kinds[ViolationUnbalanced] != 1 {
		t.Errorf("unbalanced violations = %d, want 1", kinds[ViolationUnbalanced])
	}
	if kinds[ViolationNonZeroNet] != 1 {
		t.Errorf("nonzero-net violations = %d, want 1", kinds[ViolationNonZeroNet])
	}
}
