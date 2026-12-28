package payments

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"payments/internal/events"
	"payments/internal/ledger"
	"payments/internal/payments/psp"
	"payments/internal/platform/db"
)

// --- fakes ----------------------------------------------------------------

type memPaymentStore struct {
	mu sync.Mutex
	m  map[string]*Payment
}

func newMemPaymentStore() *memPaymentStore {
	return &memPaymentStore{m: map[string]*Payment{}}
}

func (s *memPaymentStore) Create(_ context.Context, p *Payment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Mirror the (user_id, kind, idempotency_key) partial unique index.
	if p.IdempotencyKey != "" {
		for _, q := range s.m {
			if q.UserID == p.UserID && q.Kind == p.Kind && q.IdempotencyKey == p.IdempotencyKey {
				return ErrDuplicatePayment
			}
		}
	}
	cp := *p
	s.m[p.ID] = &cp
	return nil
}

func (s *memPaymentStore) Get(_ context.Context, id string) (*Payment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.m[id]
	if !ok {
		return nil, ErrNotFound
	}
	return p, nil
}

func (s *memPaymentStore) Update(_ context.Context, p *Payment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[p.ID] = p
	return nil
}

func (s *memPaymentStore) ByReference(_ context.Context, ref string) (*Payment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.m {
		if p.Reference == ref {
			return p, nil
		}
	}
	return nil, ErrNotFound
}

func (s *memPaymentStore) ByIdempotencyKey(_ context.Context, userID string, kind Kind, key string) (*Payment, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.m {
		if p.UserID == userID && p.Kind == kind && p.IdempotencyKey == key {
			return p, true, nil
		}
	}
	return nil, false, nil
}

func (s *memPaymentStore) ListAwaitingConfirmation(_ context.Context, _ time.Time, _ int) ([]*Payment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Payment
	for _, p := range s.m {
		if p.Kind == KindTopUp && (p.State == StateInitiated || p.State == StateAwaitingConfirmation) {
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *memPaymentStore) ListUnsettledWithdrawals(_ context.Context, _ time.Time, _ int) ([]*Payment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Payment
	for _, p := range s.m {
		if p.Kind == KindWithdrawal &&
			(p.State == StateInitiated || p.State == StatePending || p.State == StateAwaitingConfirmation) {
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *memPaymentStore) DailyUsage(_ context.Context, userID string, since time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var total int64
	for _, p := range s.m {
		if p.UserID != userID || p.CreatedAt.Before(since) {
			continue
		}
		switch p.Kind {
		case KindTopUp, KindTransfer, KindWithdrawal:
		default:
			continue
		}
		switch p.State {
		case StateSucceeded, StatePending, StateAwaitingConfirmation:
			total += p.Amount
		}
	}
	return total, nil
}

func (s *memPaymentStore) put(p *Payment) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[p.ID] = p
}

type fakePSP struct {
	chargeResult psp.ChargeResult
	chargeErr    error

	verifyResult psp.ChargeResult
	verifyErr    error

	transferResult psp.TransferResult
	transferErr    error

	verifyTransferResult psp.TransferResult
	verifyTransferErr    error

	chargeCalls         int
	transferCalls       int
	verifyCalls         int
	verifyTransferCalls int
}

func (f *fakePSP) Charge(context.Context, psp.ChargeRequest) (psp.ChargeResult, error) {
	f.chargeCalls++
	return f.chargeResult, f.chargeErr
}

func (f *fakePSP) Verify(context.Context, string) (psp.ChargeResult, error) {
	f.verifyCalls++
	return f.verifyResult, f.verifyErr
}

func (f *fakePSP) Transfer(context.Context, psp.TransferRequest) (psp.TransferResult, error) {
	f.transferCalls++
	return f.transferResult, f.transferErr
}

func (f *fakePSP) VerifyTransfer(context.Context, string) (psp.TransferResult, error) {
	f.verifyTransferCalls++
	return f.verifyTransferResult, f.verifyTransferErr
}

type capturingRecorder struct {
	mu     sync.Mutex
	topics []string
}

func (r *capturingRecorder) Record(_ context.Context, e events.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.topics = append(r.topics, e.Topic)
	return nil
}

func (r *capturingRecorder) has(topic string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, t := range r.topics {
		if t == topic {
			return true
		}
	}
	return false
}

type testAccounts struct{}

func (testAccounts) UserWallet(_ context.Context, userID string) (string, error) {
	return "acct_" + userID, nil
}

func (testAccounts) PSPSettlement(context.Context) (string, error) { return "acct_settlement", nil }

func newTestService(store Store, client psp.Client, rec events.Recorder) (*Service, *ledger.Ledger) {
	books := ledger.New(ledger.NewMemoryStore())
	return NewService(store, books, client, rec, testAccounts{}), books
}

// --- transaction-seam fakes -----------------------------------------------

// txMemoryStore is a ledger.Store that also implements the transaction-aware
// methods, so tests can exercise the service's UnitOfWork path without a
// database. The Querier is ignored: the memory store has no real transaction.
type txMemoryStore struct {
	*ledger.MemoryStore
	txCalls int
}

func (s *txMemoryStore) AppendTransactionTx(ctx context.Context, _ db.Querier, t *ledger.Transaction) error {
	s.txCalls++
	return s.MemoryStore.AppendTransaction(ctx, t)
}

func (s *txMemoryStore) AppendTransactionGuardedTx(ctx context.Context, _ db.Querier, t *ledger.Transaction, debitAccount string) error {
	s.txCalls++
	return s.MemoryStore.AppendTransactionGuarded(ctx, t, debitAccount)
}

func (s *txMemoryStore) TransactionByReferenceTx(ctx context.Context, _ db.Querier, reference string) (*ledger.Transaction, error) {
	return s.MemoryStore.TransactionByReference(ctx, reference)
}

// CreateTx/UpdateTx let the memory payment store satisfy txPaymentStore.
func (s *memPaymentStore) CreateTx(ctx context.Context, _ db.Querier, p *Payment) error {
	return s.Create(ctx, p)
}

func (s *memPaymentStore) UpdateTx(ctx context.Context, _ db.Querier, p *Payment) error {
	return s.Update(ctx, p)
}

// nopQuerier is a non-nil db.Querier handed to the service by the spy unit of
// work. The in-memory stores ignore it; the outbox write is a no-op success so
// the transaction path completes.
type nopQuerier struct{}

type nopResult struct{}

func (nopResult) LastInsertId() (int64, error) { return 0, nil }
func (nopResult) RowsAffected() (int64, error) { return 1, nil }

func (nopQuerier) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nopResult{}, nil
}
func (nopQuerier) QueryContext(context.Context, string, ...any) (*sql.Rows, error) {
	return nil, errors.New("nop querier")
}
func (nopQuerier) QueryRowContext(context.Context, string, ...any) *sql.Row { return nil }
func (nopQuerier) PrepareContext(context.Context, string) (*sql.Stmt, error) {
	return nil, errors.New("nop querier")
}

// spyUnitOfWork records use and can fail before running fn, to prove the
// service propagates a transaction failure.
type spyUnitOfWork struct {
	calls int
	err   error
}

func (u *spyUnitOfWork) WithinTx(ctx context.Context, fn func(context.Context, db.Querier) error) error {
	u.calls++
	if u.err != nil {
		return u.err
	}
	return fn(ctx, nopQuerier{})
}

// TestServiceUsesUnitOfWork proves that, when a UnitOfWork is wired, the
// transfer goes through it and through the transaction-aware store methods.
func TestServiceUsesUnitOfWork(t *testing.T) {
	pmtStore := newMemPaymentStore()
	ledgerStore := &txMemoryStore{MemoryStore: ledger.NewMemoryStore()}
	books := ledger.New(ledgerStore)
	uow := &spyUnitOfWork{}
	svc := NewService(pmtStore, books, &fakePSP{}, &capturingRecorder{}, testAccounts{}, WithUnitOfWork(uow))
	ctx := context.Background()

	if _, err := books.Transfer(ctx, "acct_settlement", "acct_alice", 1_000, "fund"); err != nil {
		t.Fatalf("fund: %v", err)
	}

	p, err := svc.Transfer(ctx, TransferInput{SenderUserID: "alice", RecipientUserID: "bob", Amount: 400})
	if err != nil {
		t.Fatalf("transfer: %v", err)
	}
	if uow.calls != 1 {
		t.Errorf("unit of work calls = %d, want 1", uow.calls)
	}
	if ledgerStore.txCalls == 0 {
		t.Errorf("transaction-aware ledger path was not used")
	}
	if p.State != StateSucceeded {
		t.Errorf("state = %s, want SUCCEEDED", p.State)
	}
	if len(pmtStore.m) != 1 {
		t.Errorf("stored payments = %d, want 1", len(pmtStore.m))
	}
}

// TestServicePropagatesUnitOfWorkFailure proves a transaction failure aborts the
// transfer and leaves no payment behind.
func TestServicePropagatesUnitOfWorkFailure(t *testing.T) {
	pmtStore := newMemPaymentStore()
	ledgerStore := &txMemoryStore{MemoryStore: ledger.NewMemoryStore()}
	books := ledger.New(ledgerStore)
	failure := errors.New("commit failed")
	svc := NewService(pmtStore, books, &fakePSP{}, &capturingRecorder{}, testAccounts{},
		WithUnitOfWork(&spyUnitOfWork{err: failure}))
	ctx := context.Background()

	if _, err := books.Transfer(ctx, "acct_settlement", "acct_alice", 1_000, "fund"); err != nil {
		t.Fatalf("fund: %v", err)
	}

	_, err := svc.Transfer(ctx, TransferInput{SenderUserID: "alice", RecipientUserID: "bob", Amount: 400})
	if !errors.Is(err, failure) {
		t.Fatalf("err = %v, want the unit-of-work failure", err)
	}
	if len(pmtStore.m) != 0 {
		t.Errorf("stored payments = %d, want 0 after failed transaction", len(pmtStore.m))
	}
}

// --- tests ----------------------------------------------------------------

func TestTransferRejectsInsufficientFunds(t *testing.T) {
	store := newMemPaymentStore()
	svc, books := newTestService(store, &fakePSP{}, &capturingRecorder{})
	ctx := context.Background()

	if _, err := books.Transfer(ctx, "acct_settlement", "acct_alice", 1000, "fund"); err != nil {
		t.Fatalf("fund: %v", err)
	}

	_, err := svc.Transfer(ctx, TransferInput{SenderUserID: "alice", RecipientUserID: "bob", Amount: 5000})
	if !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("err = %v, want ErrInsufficientFunds", err)
	}
}

func TestTransferConcurrentNoOverdraft(t *testing.T) {
	store := newMemPaymentStore()
	svc, books := newTestService(store, &fakePSP{}, &capturingRecorder{})
	ctx := context.Background()

	if _, err := books.Transfer(ctx, "acct_settlement", "acct_alice", 1000, "fund"); err != nil {
		t.Fatalf("fund: %v", err)
	}

	var success, insufficient int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := svc.Transfer(ctx, TransferInput{SenderUserID: "alice", RecipientUserID: "bob", Amount: 200})
			switch {
			case err == nil:
				atomic.AddInt64(&success, 1)
			case errors.Is(err, ErrInsufficientFunds):
				atomic.AddInt64(&insufficient, 1)
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if success != 5 || insufficient != 5 {
		t.Errorf("success=%d insufficient=%d, want 5/5", success, insufficient)
	}
	alice, _ := books.Balance(ctx, "acct_alice")
	if alice < 0 {
		t.Errorf("alice overdrawn: %d", alice)
	}
}

func TestResolveDispatchesWithdrawalToTransferVerify(t *testing.T) {
	store := newMemPaymentStore()
	pspFake := &fakePSP{
		// If Resolve wrongly called Verify (the charge path) this would return
		// success too, so we assert on the call counters and kind-specific path.
		verifyResult:         psp.ChargeResult{Status: psp.StatusSucceeded},
		verifyTransferResult: psp.TransferResult{Status: psp.StatusSucceeded},
	}
	rec := &capturingRecorder{}
	svc, _ := newTestService(store, pspFake, rec)

	store.put(&Payment{
		ID: "pay_w1", Kind: KindWithdrawal, State: StatePending,
		UserID: "alice", Amount: 5000, Currency: "NGN", Reference: "pay_w1",
	})

	p, err := svc.Resolve(context.Background(), "pay_w1")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if p.State != StateSucceeded {
		t.Errorf("state = %s, want SUCCEEDED", p.State)
	}
	if pspFake.verifyCalls != 0 {
		t.Errorf("charge Verify called %d times, want 0", pspFake.verifyCalls)
	}
	if pspFake.verifyTransferCalls != 1 {
		t.Errorf("VerifyTransfer called %d times, want 1", pspFake.verifyTransferCalls)
	}
	if !rec.has(events.TopicWithdrawalSettled) {
		t.Errorf("missing %s event; got %v", events.TopicWithdrawalSettled, rec.topics)
	}
}

func TestSettleWithdrawalFailureReversesHold(t *testing.T) {
	store := newMemPaymentStore()
	pspFake := &fakePSP{verifyTransferResult: psp.TransferResult{Status: psp.StatusFailed, Message: "invalid account"}}
	rec := &capturingRecorder{}
	svc, books := newTestService(store, pspFake, rec)
	ctx := context.Background()

	// Fund the wallet, then apply the withdrawal hold (wallet -> settlement).
	if _, err := books.Transfer(ctx, "acct_settlement", "acct_alice", 10_000, "fund"); err != nil {
		t.Fatalf("fund: %v", err)
	}
	if _, err := books.Transfer(ctx, "acct_alice", "acct_settlement", 4_000, "pay_w2"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	store.put(&Payment{
		ID: "pay_w2", Kind: KindWithdrawal, State: StatePending,
		UserID: "alice", Amount: 4_000, Currency: "NGN", Reference: "pay_w2",
	})

	p, err := svc.SettleWithdrawal(ctx, "pay_w2")
	if err != nil {
		t.Fatalf("settle: %v", err)
	}
	if p.State != StateFailed {
		t.Errorf("state = %s, want FAILED", p.State)
	}
	alice, _ := books.Balance(ctx, "acct_alice")
	if alice != 10_000 {
		t.Errorf("alice balance = %d, want 10000 (hold reversed)", alice)
	}
	if !rec.has(events.TopicPaymentFailed) {
		t.Errorf("missing %s event; got %v", events.TopicPaymentFailed, rec.topics)
	}
}

func TestWithdrawFailureReversesHold(t *testing.T) {
	store := newMemPaymentStore()
	pspFake := &fakePSP{transferResult: psp.TransferResult{Status: psp.StatusFailed, Message: "invalid account"}}
	rec := &capturingRecorder{}
	svc, books := newTestService(store, pspFake, rec)
	ctx := context.Background()

	if _, err := books.Transfer(ctx, "acct_settlement", "acct_alice", 10_000, "fund"); err != nil {
		t.Fatalf("fund: %v", err)
	}

	p, err := svc.Withdraw(ctx, WithdrawalInput{
		UserID: "alice", Amount: 4_000,
		AccountName: "Alice", AccountNumber: "0000000000", BankCode: "000",
		IdempotencyKey: "wd-failed",
	})
	if err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if p.State != StateFailed {
		t.Errorf("state = %s, want FAILED", p.State)
	}
	alice, _ := books.Balance(ctx, "acct_alice")
	if alice != 10_000 {
		t.Errorf("alice balance = %d, want 10000 (hold reversed)", alice)
	}
	if !rec.has(events.TopicPaymentFailed) {
		t.Errorf("missing %s event; got %v", events.TopicPaymentFailed, rec.topics)
	}
}

func TestWithdrawIndeterminateKeepsHold(t *testing.T) {
	store := newMemPaymentStore()
	pspFake := &fakePSP{transferErr: psp.ErrIndeterminate}
	rec := &capturingRecorder{}
	svc, books := newTestService(store, pspFake, rec)
	ctx := context.Background()

	if _, err := books.Transfer(ctx, "acct_settlement", "acct_alice", 10_000, "fund"); err != nil {
		t.Fatalf("fund: %v", err)
	}

	p, err := svc.Withdraw(ctx, WithdrawalInput{
		UserID: "alice", Amount: 4_000,
		AccountName: "Alice", AccountNumber: "0000000000", BankCode: "000",
		IdempotencyKey: "wd-indeterminate",
	})
	if err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if p.State != StateAwaitingConfirmation {
		t.Errorf("state = %s, want AWAITING_CONFIRMATION", p.State)
	}
	alice, _ := books.Balance(ctx, "acct_alice")
	if alice != 6_000 {
		t.Errorf("alice balance = %d, want 6000 (hold retained until resolved)", alice)
	}
	if !rec.has(events.TopicPaymentPending) {
		t.Errorf("missing %s event; got %v", events.TopicPaymentPending, rec.topics)
	}
}

func TestInquiryWorkerResolvesAwaitingTopUp(t *testing.T) {
	store := newMemPaymentStore()
	pspFake := &fakePSP{verifyResult: psp.ChargeResult{Status: psp.StatusSucceeded}}
	rec := &capturingRecorder{}
	svc, books := newTestService(store, pspFake, rec)

	store.put(&Payment{
		ID: "pay_t1", Kind: KindTopUp, State: StateAwaitingConfirmation,
		UserID: "alice", Amount: 3_000, Currency: "NGN", Reference: "pay_t1",
	})

	worker := NewInquiryWorker(svc, time.Second, time.Second, 10, nil)
	worker.Tick(context.Background())

	got, err := store.ByReference(context.Background(), "pay_t1")
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got.State != StateSucceeded {
		t.Errorf("state = %s, want SUCCEEDED", got.State)
	}
	alice, _ := books.Balance(context.Background(), "acct_alice")
	if alice != 3_000 {
		t.Errorf("alice balance = %d, want 3000 (credited)", alice)
	}
}

// TestVerifyChargeDoesNotRecreditSucceededTopUp is the regression for a
// double-credit bug. StateSucceeded is not Terminal() — the state graph still
// allows SUCCEEDED -> REVERSED — so the old Terminal-only guard let a repeated
// VerifyCharge of an already-succeeded top-up run the success branch again and
// credit the wallet a second time. PSP webhooks are retried and the handler
// calls Resolve on every delivery, so this was reachable in production.
func TestVerifyChargeDoesNotRecreditSucceededTopUp(t *testing.T) {
	store := newMemPaymentStore()
	pspFake := &fakePSP{verifyResult: psp.ChargeResult{Status: psp.StatusSucceeded}}
	rec := &capturingRecorder{}
	svc, books := newTestService(store, pspFake, rec)
	ctx := context.Background()

	store.put(&Payment{
		ID: "pay_t2", Kind: KindTopUp, State: StateAwaitingConfirmation,
		UserID: "alice", Amount: 3_000, Currency: "NGN", Reference: "pay_t2",
	})

	if _, err := svc.VerifyCharge(ctx, "pay_t2"); err != nil {
		t.Fatalf("first verify: %v", err)
	}
	// A duplicate webhook re-resolves an already-succeeded top-up. It must not
	// ask the PSP again and must not credit again.
	if _, err := svc.VerifyCharge(ctx, "pay_t2"); err != nil {
		t.Fatalf("second verify: %v", err)
	}

	alice, _ := books.Balance(ctx, "acct_alice")
	if alice != 3_000 {
		t.Errorf("alice balance = %d, want 3000 (credited exactly once)", alice)
	}
	if pspFake.verifyCalls != 1 {
		t.Errorf("PSP Verify called %d times, want 1 (second resolve is a no-op)", pspFake.verifyCalls)
	}
}

// racyStore simulates two requests racing on the same idempotency key: the
// first ByIdempotencyKey lookup misses, Create loses the race, and the
// follow-up lookup finds the winner.
type racyStore struct {
	*memPaymentStore
	existing  *Payment
	lookups   int
	createErr error
}

func (s *racyStore) ByIdempotencyKey(_ context.Context, _ string, _ Kind, _ string) (*Payment, bool, error) {
	s.lookups++
	if s.lookups == 1 {
		return nil, false, nil
	}
	return s.existing, true, nil
}

func (s *racyStore) Create(context.Context, *Payment) error {
	return s.createErr
}

func TestCreateRaceReturnsWinner(t *testing.T) {
	winner := &Payment{
		ID: "pay_winner", Kind: KindTransfer, State: StateSucceeded,
		UserID: "alice", Amount: 100, Currency: "NGN", Reference: "pay_winner",
		IdempotencyKey: "idem-race",
	}
	store := &racyStore{memPaymentStore: newMemPaymentStore(), existing: winner, createErr: ErrDuplicatePayment}
	svc, books := newTestService(store, &fakePSP{}, &capturingRecorder{})
	ctx := context.Background()

	if _, err := books.Transfer(ctx, "acct_settlement", "acct_alice", 100, "fund"); err != nil {
		t.Fatalf("fund: %v", err)
	}

	got, err := svc.Transfer(ctx, TransferInput{
		SenderUserID: "alice", RecipientUserID: "bob", Amount: 100, IdempotencyKey: "idem-race",
	})
	if err != nil {
		t.Fatalf("transfer: %v", err)
	}
	if got.ID != winner.ID {
		t.Errorf("returned payment %s, want the race winner %s", got.ID, winner.ID)
	}
}

// TestTransferLostRaceReversesLedgerMove proves that when a transfer loses the
// idempotency-key race, its own ledger move is reversed: the sender is not left
// debited twice by a duplicate.
func TestTransferLostRaceReversesLedgerMove(t *testing.T) {
	winner := &Payment{
		ID: "pay_winner", Kind: KindTransfer, State: StateSucceeded,
		UserID: "alice", Amount: 100, Currency: "NGN", Reference: "pay_winner",
		IdempotencyKey: "idem-race",
	}
	store := &racyStore{memPaymentStore: newMemPaymentStore(), existing: winner, createErr: ErrDuplicatePayment}
	svc, books := newTestService(store, &fakePSP{}, &capturingRecorder{})
	ctx := context.Background()

	if _, err := books.Transfer(ctx, "acct_settlement", "acct_alice", 100, "fund"); err != nil {
		t.Fatalf("fund: %v", err)
	}

	if _, err := svc.Transfer(ctx, TransferInput{
		SenderUserID: "alice", RecipientUserID: "bob", Amount: 100, IdempotencyKey: "idem-race",
	}); err != nil {
		t.Fatalf("transfer: %v", err)
	}

	alice, _ := books.Balance(ctx, "acct_alice")
	if alice != 100 {
		t.Errorf("alice balance = %d, want 100 (loser's move reversed)", alice)
	}
	bob, _ := books.Balance(ctx, "acct_bob")
	if bob != 0 {
		t.Errorf("bob balance = %d, want 0 (loser's move reversed)", bob)
	}
}

// lockedMemStore is a memPaymentStore that also implements lockedPaymentStore,
// so a test can simulate another resolver having already settled the payment:
// ByReference still sees the stale in-flight row while GetForUpdateTx (the lock
// read) reports the post-race row.
type lockedMemStore struct {
	*memPaymentStore
	locked *Payment
}

func (s *lockedMemStore) GetForUpdateTx(context.Context, db.Querier, string) (*Payment, error) {
	return s.locked, nil
}

func (s *lockedMemStore) Get(context.Context, string) (*Payment, error) {
	return s.locked, nil
}

// TestVerifyChargeConcurrentResolverDoesNotRecredit is the regression for the
// concurrent-resolve race (roadmap §4.3). Two resolvers of the same in-flight
// top-up can both observe AWAITING_CONFIRMATION; the row-lock compare-and-set
// makes the loser see a settled payment and skip the credit. Here the store
// reports that the payment is already SUCCEEDED at lock time, so this resolve
// must not credit again or emit an event.
func TestVerifyChargeConcurrentResolverDoesNotRecredit(t *testing.T) {
	inFlight := &Payment{
		ID: "pay_crs", Kind: KindTopUp, State: StateAwaitingConfirmation,
		UserID: "alice", Amount: 3_000, Currency: "NGN", Reference: "pay_crs",
	}
	settled := &Payment{
		ID: "pay_crs", Kind: KindTopUp, State: StateSucceeded,
		UserID: "alice", Amount: 3_000, Currency: "NGN", Reference: "pay_crs",
	}
	base := newMemPaymentStore()
	base.put(inFlight)
	store := &lockedMemStore{memPaymentStore: base, locked: settled}

	pspFake := &fakePSP{verifyResult: psp.ChargeResult{Status: psp.StatusSucceeded}}
	rec := &capturingRecorder{}
	books := ledger.New(ledger.NewMemoryStore())
	svc := NewService(store, books, pspFake, rec, testAccounts{}, WithUnitOfWork(&spyUnitOfWork{}))
	ctx := context.Background()

	got, err := svc.VerifyCharge(ctx, "pay_crs")
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if got.State != StateSucceeded {
		t.Errorf("state = %s, want SUCCEEDED (the winner's state)", got.State)
	}
	if alice, _ := books.Balance(ctx, "acct_alice"); alice != 0 {
		t.Errorf("alice balance = %d, want 0 (a superseded resolve must not credit)", alice)
	}
	if rec.has(events.TopicPaymentSucceeded) {
		t.Errorf("emitted %s for a superseded resolve; topics=%v", events.TopicPaymentSucceeded, rec.topics)
	}
}

// TestWithdrawClaimRaceDoesNotSubmitPayout proves the claim-before-side-effect
// fix: when a same-key withdrawal loses the claim race, it returns the winner
// and never calls the PSP or holds funds.
func TestWithdrawClaimRaceDoesNotSubmitPayout(t *testing.T) {
	winner := &Payment{
		ID: "pay_w_win", Kind: KindWithdrawal, State: StatePending,
		UserID: "alice", Amount: 4_000, Currency: "NGN", Reference: "pay_w_win",
		IdempotencyKey: "wd-race",
	}
	store := &racyStore{memPaymentStore: newMemPaymentStore(), existing: winner, createErr: ErrDuplicatePayment}
	pspFake := &fakePSP{transferResult: psp.TransferResult{Status: psp.StatusPending}}
	svc, _ := newTestService(store, pspFake, &capturingRecorder{})
	ctx := context.Background()

	got, err := svc.Withdraw(ctx, WithdrawalInput{
		UserID: "alice", Amount: 4_000, IdempotencyKey: "wd-race",
		AccountName: "Alice", AccountNumber: "0000000000", BankCode: "000",
	})
	if err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if got.ID != winner.ID {
		t.Errorf("returned %s, want the race winner %s", got.ID, winner.ID)
	}
	if pspFake.transferCalls != 0 {
		t.Errorf("PSP Transfer called %d times, want 0 (the loser must not pay out)", pspFake.transferCalls)
	}
}

// TestWithdrawInsufficientFundsFailsClaim proves a withdrawal that claims the
// key but cannot cover the hold is recorded FAILED (so the key stays replayable)
// and reports insufficient funds.
func TestWithdrawInsufficientFundsFailsClaim(t *testing.T) {
	store := newMemPaymentStore()
	svc, books := newTestService(store, &fakePSP{}, &capturingRecorder{})
	ctx := context.Background()

	if _, err := books.Transfer(ctx, "acct_settlement", "acct_alice", 1_000, "fund-insufficient"); err != nil {
		t.Fatalf("fund: %v", err)
	}

	_, err := svc.Withdraw(ctx, WithdrawalInput{
		UserID: "alice", Amount: 5_000, IdempotencyKey: "wd-insufficient",
		AccountName: "Alice", AccountNumber: "0000000000", BankCode: "000",
	})
	if !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("err = %v, want ErrInsufficientFunds", err)
	}
	alice, _ := books.Balance(ctx, "acct_alice")
	if alice != 1_000 {
		t.Errorf("alice balance = %d, want 1000 (no hold taken)", alice)
	}
	got, ok, _ := store.ByIdempotencyKey(ctx, "alice", KindWithdrawal, "wd-insufficient")
	if !ok {
		t.Fatalf("expected a FAILED payment row for the claimed withdrawal")
	}
	if got.State != StateFailed {
		t.Errorf("state = %s, want FAILED (claimed then failed)", got.State)
	}
}

// TestSettleWithdrawalRecoversClaimedWithoutHold proves recovery of a claimed
// withdrawal whose hold never committed: nothing moved, so it fails without
// asking the PSP.
func TestSettleWithdrawalRecoversClaimedWithoutHold(t *testing.T) {
	store := newMemPaymentStore()
	pspFake := &fakePSP{verifyTransferResult: psp.TransferResult{Status: psp.StatusSucceeded}}
	rec := &capturingRecorder{}
	svc, _ := newTestService(store, pspFake, rec)
	ctx := context.Background()

	store.put(&Payment{
		ID: "pay_rec1", Kind: KindWithdrawal, State: StateInitiated,
		UserID: "alice", Amount: 4_000, Currency: "NGN", Reference: "pay_rec1",
	})

	got, err := svc.SettleWithdrawal(ctx, "pay_rec1")
	if err != nil {
		t.Fatalf("settle: %v", err)
	}
	if got.State != StateFailed {
		t.Errorf("state = %s, want FAILED (never held funds)", got.State)
	}
	if pspFake.verifyTransferCalls != 0 {
		t.Errorf("VerifyTransfer called %d times, want 0 (no hold => nothing to verify)", pspFake.verifyTransferCalls)
	}
	if !rec.has(events.TopicPaymentFailed) {
		t.Errorf("missing %s event; got %v", events.TopicPaymentFailed, rec.topics)
	}
}

// TestSettleWithdrawalRecoversClaimedHoldNotAtPSP proves recovery of a claimed
// withdrawal whose hold committed but whose payout was never submitted: the PSP
// reports not-found, so the hold is reversed and the payment fails.
func TestSettleWithdrawalRecoversClaimedHoldNotAtPSP(t *testing.T) {
	store := newMemPaymentStore()
	pspFake := &fakePSP{verifyTransferErr: psp.ErrNotFound}
	rec := &capturingRecorder{}
	svc, books := newTestService(store, pspFake, rec)
	ctx := context.Background()

	if _, err := books.Transfer(ctx, "acct_settlement", "acct_alice", 10_000, "fund-rec2"); err != nil {
		t.Fatalf("fund: %v", err)
	}
	// The hold committed, but the request died before submitting the payout.
	if _, err := books.Transfer(ctx, "acct_alice", "acct_settlement", 4_000, "pay_rec2"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	store.put(&Payment{
		ID: "pay_rec2", Kind: KindWithdrawal, State: StateInitiated,
		UserID: "alice", Amount: 4_000, Currency: "NGN", Reference: "pay_rec2",
	})

	got, err := svc.SettleWithdrawal(ctx, "pay_rec2")
	if err != nil {
		t.Fatalf("settle: %v", err)
	}
	if got.State != StateFailed {
		t.Errorf("state = %s, want FAILED", got.State)
	}
	if alice, _ := books.Balance(ctx, "acct_alice"); alice != 10_000 {
		t.Errorf("alice balance = %d, want 10000 (hold reversed)", alice)
	}
	if !rec.has(events.TopicPaymentFailed) {
		t.Errorf("missing %s event; got %v", events.TopicPaymentFailed, rec.topics)
	}
}

// TestVerifyChargeRecoversClaimedTopUpNotAtPSP proves recovery of a claimed
// top-up whose charge was never submitted: the PSP reports not-found, so it
// fails without crediting.
func TestVerifyChargeRecoversClaimedTopUpNotAtPSP(t *testing.T) {
	store := newMemPaymentStore()
	pspFake := &fakePSP{verifyErr: psp.ErrNotFound}
	rec := &capturingRecorder{}
	svc, books := newTestService(store, pspFake, rec)
	ctx := context.Background()

	store.put(&Payment{
		ID: "pay_rec3", Kind: KindTopUp, State: StateInitiated,
		UserID: "alice", Amount: 3_000, Currency: "NGN", Reference: "pay_rec3",
	})

	got, err := svc.VerifyCharge(ctx, "pay_rec3")
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if got.State != StateFailed {
		t.Errorf("state = %s, want FAILED (charge never submitted)", got.State)
	}
	if alice, _ := books.Balance(ctx, "acct_alice"); alice != 0 {
		t.Errorf("alice balance = %d, want 0 (nothing credited)", alice)
	}
}

// TestVerifyChargeRecoversClaimedTopUpSuccess proves recovery of a claimed
// top-up whose charge did succeed before the request died: the inquiry path
// credits it exactly once.
func TestVerifyChargeRecoversClaimedTopUpSuccess(t *testing.T) {
	store := newMemPaymentStore()
	pspFake := &fakePSP{verifyResult: psp.ChargeResult{Status: psp.StatusSucceeded}}
	rec := &capturingRecorder{}
	svc, books := newTestService(store, pspFake, rec)
	ctx := context.Background()

	store.put(&Payment{
		ID: "pay_rec4", Kind: KindTopUp, State: StateInitiated,
		UserID: "alice", Amount: 3_000, Currency: "NGN", Reference: "pay_rec4",
	})

	got, err := svc.VerifyCharge(ctx, "pay_rec4")
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if got.State != StateSucceeded {
		t.Errorf("state = %s, want SUCCEEDED", got.State)
	}
	if alice, _ := books.Balance(ctx, "acct_alice"); alice != 3_000 {
		t.Errorf("alice balance = %d, want 3000 (credited once)", alice)
	}
}
