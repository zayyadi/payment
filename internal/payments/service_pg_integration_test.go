//go:build integration

// Integration tests for the payment service against a real PostgreSQL. They are
// excluded from the default `go test ./...` run by the `integration` build tag
// and are run with `make test-integration` (or `go test -tags=integration ./...`).
//
// The container engine is chosen by testcontainers: Docker by default, or
// Podman when DOCKER_HOST points at the podman socket. See docs/OPERATIONS.md
// §"Integration tests (Podman)".
package payments_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"payments/internal/events"
	"payments/internal/ledger"
	"payments/internal/payments"
	"payments/internal/payments/psp"
	"payments/internal/platform/db"
)

// startPostgres boots an ephemeral PostgreSQL and applies the embedded
// migrations. The container is torn down automatically at test end.
func startPostgres(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	ctx := context.Background()

	pg, err := postgres.Run(ctx, "postgres:16-alpine",
		postgres.WithDatabase("payments"),
		postgres.WithUsername("payments"),
		postgres.WithPassword("payments"),
		postgres.BasicWaitStrategies(),
	)
	testcontainers.CleanupContainer(t, pg)
	require.NoError(t, err, "start postgres container")

	dsn, err := pg.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)

	pool, err := db.Open(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })

	require.NoError(t, db.Migrate(ctx, pool), "apply embedded migrations")
	return pool, ctx
}

// seedUser inserts a user so payment rows satisfy the user_id foreign key.
func seedUser(t *testing.T, ctx context.Context, pool *sql.DB, id string) {
	t.Helper()
	_, err := pool.ExecContext(ctx, `
		INSERT INTO users (id, handle, email, phone, password_hash)
		VALUES ($1, $1, $1 || '@example.test', $1, 'x')`, id)
	require.NoError(t, err, "seed user %s", id)
}

func tableCount(t *testing.T, ctx context.Context, pool *sql.DB, table string) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&n))
	return n
}

// counts returns the row count of the four tables that must move together in an
// atomic write, so a walkthrough can print them as one line.
func counts(t *testing.T, ctx context.Context, pool *sql.DB) (payments, txns, entries, outbox int) {
	t.Helper()
	return tableCount(t, ctx, pool, "payments"),
		tableCount(t, ctx, pool, "ledger_transactions"),
		tableCount(t, ctx, pool, "ledger_entries"),
		tableCount(t, ctx, pool, "outbox_events")
}

// noopPSP satisfies psp.Client; transfers never call it.
type noopPSP struct{}

func (noopPSP) Charge(context.Context, psp.ChargeRequest) (psp.ChargeResult, error) {
	return psp.ChargeResult{}, nil
}
func (noopPSP) Verify(context.Context, string) (psp.ChargeResult, error) {
	return psp.ChargeResult{}, nil
}
func (noopPSP) Transfer(context.Context, psp.TransferRequest) (psp.TransferResult, error) {
	return psp.TransferResult{}, nil
}
func (noopPSP) VerifyTransfer(context.Context, string) (psp.TransferResult, error) {
	return psp.TransferResult{}, nil
}

// scriptedPSP is a controllable psp.Client for the top-up walkthrough: the test
// sets exactly what Charge and Verify return, which lets it drive the
// indeterminate-then-resolved inquiry path deterministically.
type scriptedPSP struct {
	chargeResult psp.ChargeResult
	chargeErr    error
	verifyResult psp.ChargeResult
	verifyErr    error
}

func (p *scriptedPSP) Charge(context.Context, psp.ChargeRequest) (psp.ChargeResult, error) {
	return p.chargeResult, p.chargeErr
}
func (p *scriptedPSP) Verify(context.Context, string) (psp.ChargeResult, error) {
	return p.verifyResult, p.verifyErr
}
func (p *scriptedPSP) Transfer(context.Context, psp.TransferRequest) (psp.TransferResult, error) {
	return psp.TransferResult{}, nil
}
func (p *scriptedPSP) VerifyTransfer(context.Context, string) (psp.TransferResult, error) {
	return psp.TransferResult{}, nil
}

// forceRollbackUOW runs the caller's function inside a real transaction and then
// rolls it back by returning a sentinel error. It simulates a crash between the
// business write and the commit, which is the fault §2.2 must survive.
type forceRollbackUOW struct {
	inner db.UnitOfWork
	err   error
}

func (u forceRollbackUOW) WithinTx(ctx context.Context, fn func(context.Context, db.Querier) error) error {
	return u.inner.WithinTx(ctx, func(ctx context.Context, q db.Querier) error {
		if err := fn(ctx, q); err != nil {
			return err
		}
		return u.err
	})
}

// TestDemonstrateAtomicWriteLifecycle is a verbose, linear walkthrough of the
// §2.2 guarantee. Run it with:
//
//	DOCKER_HOST=unix://$XDG_RUNTIME_DIR/podman/podman.sock \
//	TESTCONTAINERS_RYUK_DISABLED=true \
//	go test -tags=integration -run TestDemonstrateAtomicWriteLifecycle -v ./internal/payments/
//
// It is a test (not a throwaway script) so the guarantee stays honest in CI.
func TestDemonstrateAtomicWriteLifecycle(t *testing.T) {
	pool, ctx := startPostgres(t)
	seedUser(t, ctx, pool, "alice")
	seedUser(t, ctx, pool, "bob")

	books := ledger.New(ledger.NewSQLStore(pool))
	accounts := payments.NewSQLAccountResolver(pool)
	outbox := events.NewSQLOutbox(pool)
	payStore := payments.NewSQLStore(pool)

	settlement, err := accounts.PSPSettlement(ctx)
	require.NoError(t, err)
	aliceAcct, err := accounts.UserWallet(ctx, "alice")
	require.NoError(t, err)
	bobAcct, err := accounts.UserWallet(ctx, "bob")
	require.NoError(t, err)

	// report prints the four row counts that must move together plus the two
	// derived balances.
	report := func(label string) {
		aliceBal, err := books.Balance(ctx, aliceAcct)
		require.NoError(t, err)
		bobBal, err := books.Balance(ctx, bobAcct)
		require.NoError(t, err)
		t.Logf("%-46s | payments=%d ledger_txns=%d ledger_entries=%d outbox=%d | alice=%d bob=%d",
			label,
			tableCount(t, ctx, pool, "payments"),
			tableCount(t, ctx, pool, "ledger_transactions"),
			tableCount(t, ctx, pool, "ledger_entries"),
			tableCount(t, ctx, pool, "outbox_events"),
			aliceBal, bobBal)
	}

	t.Log("STEP 1 — fund alice with 10,000 kobo from the settlement account")
	_, err = books.Transfer(ctx, settlement, aliceAcct, 10_000, "demo-fund")
	require.NoError(t, err)
	report("after funding")

	commitSvc := payments.NewService(payStore, books, noopPSP{}, outbox, accounts,
		payments.WithUnitOfWork(db.SQLDB{Pool: pool}))

	t.Log("STEP 2 — transfer 3,000 kobo: payment row + ledger movement + event commit together")
	_, err = commitSvc.Transfer(ctx, payments.TransferInput{
		SenderUserID: "alice", RecipientUserID: "bob", Amount: 3_000, IdempotencyKey: "demo-ok",
	})
	require.NoError(t, err)
	report("after committed transfer")

	t.Log("STEP 3 — retry the same idempotency key: no second debit, no second event")
	_, err = commitSvc.Transfer(ctx, payments.TransferInput{
		SenderUserID: "alice", RecipientUserID: "bob", Amount: 3_000, IdempotencyKey: "demo-ok",
	})
	require.NoError(t, err)
	report("after idempotent retry")

	t.Log("STEP 4 — transfer 3,000 kobo, then crash before commit (forced rollback)")
	crash := errors.New("simulated crash before commit")
	crashSvc := payments.NewService(payStore, books, noopPSP{}, outbox, accounts,
		payments.WithUnitOfWork(forceRollbackUOW{inner: db.SQLDB{Pool: pool}, err: crash}))
	_, err = crashSvc.Transfer(ctx, payments.TransferInput{
		SenderUserID: "alice", RecipientUserID: "bob", Amount: 3_000, IdempotencyKey: "demo-crash",
	})
	require.ErrorIs(t, err, crash)
	report("after forced rollback (nothing survives)")
}

// TestPostgresAtomicWriteRollsBackAllRows proves that when the payment
// transaction does not commit, none of the three rows (payment, ledger movement,
// outbox event) survive, and the wallet is untouched.
func TestPostgresAtomicWriteRollsBackAllRows(t *testing.T) {
	pool, ctx := startPostgres(t)
	seedUser(t, ctx, pool, "alice")
	seedUser(t, ctx, pool, "bob")

	books := ledger.New(ledger.NewSQLStore(pool))
	accounts := payments.NewSQLAccountResolver(pool)
	outbox := events.NewSQLOutbox(pool)
	payStore := payments.NewSQLStore(pool)

	// Fund alice's wallet from the settlement account (committed normally).
	settlement, err := accounts.PSPSettlement(ctx)
	require.NoError(t, err)
	wallet, err := accounts.UserWallet(ctx, "alice")
	require.NoError(t, err)
	_, err = books.Transfer(ctx, settlement, wallet, 10_000, "fund-atomic")
	require.NoError(t, err)

	crash := errors.New("injected crash before commit")
	svc := payments.NewService(payStore, books, noopPSP{}, outbox, accounts,
		payments.WithUnitOfWork(forceRollbackUOW{inner: db.SQLDB{Pool: pool}, err: crash}))

	_, err = svc.Transfer(ctx, payments.TransferInput{
		SenderUserID: "alice", RecipientUserID: "bob", Amount: 1_000, IdempotencyKey: "idem-atomic",
	})
	require.ErrorIs(t, err, crash)

	// Only the funding commit remains: the transfer's payment row, ledger
	// transaction/entries and outbox event were all rolled back together.
	assert.Equal(t, 0, tableCount(t, ctx, pool, "payments"), "payment row")
	assert.Equal(t, 1, tableCount(t, ctx, pool, "ledger_transactions"), "only the funding txn")
	assert.Equal(t, 2, tableCount(t, ctx, pool, "ledger_entries"), "only the funding entries")
	assert.Equal(t, 0, tableCount(t, ctx, pool, "outbox_events"), "outbox event")

	bal, err := books.Balance(ctx, wallet)
	require.NoError(t, err)
	assert.EqualValues(t, 10_000, bal, "wallet untouched after rollback")
}

// TestPostgresAtomicWriteCommitsAllRows is the happy path: with a live
// transaction manager the payment row, its ledger movement and its outbox event
// all commit, and the balances move exactly once.
func TestPostgresAtomicWriteCommitsAllRows(t *testing.T) {
	pool, ctx := startPostgres(t)
	seedUser(t, ctx, pool, "alice")
	seedUser(t, ctx, pool, "bob")

	books := ledger.New(ledger.NewSQLStore(pool))
	accounts := payments.NewSQLAccountResolver(pool)
	outbox := events.NewSQLOutbox(pool)
	payStore := payments.NewSQLStore(pool)

	settlement, err := accounts.PSPSettlement(ctx)
	require.NoError(t, err)
	wallet, err := accounts.UserWallet(ctx, "alice")
	require.NoError(t, err)
	_, err = books.Transfer(ctx, settlement, wallet, 10_000, "fund-commit")
	require.NoError(t, err)

	svc := payments.NewService(payStore, books, noopPSP{}, outbox, accounts,
		payments.WithUnitOfWork(db.SQLDB{Pool: pool}))

	p, err := svc.Transfer(ctx, payments.TransferInput{
		SenderUserID: "alice", RecipientUserID: "bob", Amount: 2_500, IdempotencyKey: "idem-commit",
	})
	require.NoError(t, err)
	assert.Equal(t, payments.StateSucceeded, p.State)

	assert.Equal(t, 1, tableCount(t, ctx, pool, "payments"))
	assert.Equal(t, 2, tableCount(t, ctx, pool, "ledger_transactions"))
	assert.Equal(t, 4, tableCount(t, ctx, pool, "ledger_entries"))
	assert.Equal(t, 1, tableCount(t, ctx, pool, "outbox_events"))

	aliceBal, err := books.Balance(ctx, wallet)
	require.NoError(t, err)
	assert.EqualValues(t, 7_500, aliceBal)
}

// TestPostgresCreateConflictReturnsDuplicate covers the ON CONFLICT DO NOTHING
// path on a real database: a second insert with the same idempotency key reports
// ErrDuplicatePayment and the first row wins.
func TestPostgresCreateConflictReturnsDuplicate(t *testing.T) {
	pool, ctx := startPostgres(t)
	seedUser(t, ctx, pool, "alice")
	store := payments.NewSQLStore(pool)
	now := time.Now().UTC()

	first := &payments.Payment{
		ID: "pay_dup_1", Kind: payments.KindTopUp, State: payments.StatePending,
		UserID: "alice", Amount: 500, Currency: "NGN", Reference: "pay_dup_1",
		IdempotencyKey: "dup-key", CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, store.Create(ctx, first))

	second := &payments.Payment{
		ID: "pay_dup_2", Kind: payments.KindTopUp, State: payments.StatePending,
		UserID: "alice", Amount: 500, Currency: "NGN", Reference: "pay_dup_2",
		IdempotencyKey: "dup-key", CreatedAt: now, UpdatedAt: now,
	}
	err := store.Create(ctx, second)
	require.ErrorIs(t, err, payments.ErrDuplicatePayment)

	got, ok, err := store.ByIdempotencyKey(ctx, "alice", payments.KindTopUp, "dup-key")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "pay_dup_1", got.ID, "the first insert wins")
}

// TestPostgresIdempotencyKeyScopedToUserAndKind covers migration 0009 on a real
// database: the same key may be used by different users and on different kinds,
// and each lookup returns only the caller's own payment.
func TestPostgresIdempotencyKeyScopedToUserAndKind(t *testing.T) {
	pool, ctx := startPostgres(t)
	seedUser(t, ctx, pool, "alice")
	seedUser(t, ctx, pool, "bob")
	store := payments.NewSQLStore(pool)
	now := time.Now().UTC()

	mk := func(id, user string, kind payments.Kind) *payments.Payment {
		return &payments.Payment{
			ID: id, Kind: kind, State: payments.StatePending,
			UserID: user, Amount: 500, Currency: "NGN", Reference: id,
			IdempotencyKey: "shared-key", CreatedAt: now, UpdatedAt: now,
		}
	}
	require.NoError(t, store.Create(ctx, mk("pay_alice_topup", "alice", payments.KindTopUp)))
	require.NoError(t, store.Create(ctx, mk("pay_bob_topup", "bob", payments.KindTopUp)), "another user may reuse the key")
	require.NoError(t, store.Create(ctx, mk("pay_alice_wd", "alice", payments.KindWithdrawal)), "another kind may reuse the key")
	require.ErrorIs(t, store.Create(ctx, mk("pay_alice_topup_2", "alice", payments.KindTopUp)), payments.ErrDuplicatePayment)

	got, ok, err := store.ByIdempotencyKey(ctx, "bob", payments.KindTopUp, "shared-key")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "pay_bob_topup", got.ID)

	got, ok, err = store.ByIdempotencyKey(ctx, "alice", payments.KindWithdrawal, "shared-key")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "pay_alice_wd", got.ID)

	_, ok, err = store.ByIdempotencyKey(ctx, "bob", payments.KindWithdrawal, "shared-key")
	require.NoError(t, err)
	assert.False(t, ok, "bob has no withdrawal under this key")
}

// TestPostgresWorkerListQueries covers the inquiry and settlement workers' input
// queries against a real database: only the right kinds/states and only rows
// older than the cutoff are returned, oldest first.
func TestPostgresWorkerListQueries(t *testing.T) {
	pool, ctx := startPostgres(t)
	seedUser(t, ctx, pool, "alice")
	store := payments.NewSQLStore(pool)
	now := time.Now().UTC()
	old := now.Add(-2 * time.Hour)

	seed := func(id string, kind payments.Kind, state payments.State, updated time.Time) {
		require.NoError(t, store.Create(ctx, &payments.Payment{
			ID: id, Kind: kind, State: state, UserID: "alice",
			Amount: 100, Currency: "NGN", Reference: id,
			CreatedAt: updated, UpdatedAt: updated,
		}))
	}
	seed("pay_top_due", payments.KindTopUp, payments.StateAwaitingConfirmation, old)
	seed("pay_top_fresh", payments.KindTopUp, payments.StateAwaitingConfirmation, now)
	seed("pay_wd_due", payments.KindWithdrawal, payments.StatePending, old)

	cutoff := now.Add(-time.Hour)

	tops, err := store.ListAwaitingConfirmation(ctx, cutoff, 100)
	require.NoError(t, err)
	require.Len(t, tops, 1)
	assert.Equal(t, "pay_top_due", tops[0].ID, "fresh top-up excluded, old one returned")

	withdrawals, err := store.ListUnsettledWithdrawals(ctx, cutoff, 100)
	require.NoError(t, err)
	require.Len(t, withdrawals, 1)
	assert.Equal(t, "pay_wd_due", withdrawals[0].ID)
}

// TestDemonstrateConcurrentGuardedDebit shows the guard on the hot path: many
// transfers race on the same wallet and it can never be overdrawn. Run it with:
//
//	DOCKER_HOST=unix://$XDG_RUNTIME_DIR/podman/podman.sock \
//	TESTCONTAINERS_RYUK_DISABLED=true \
//	go test -tags=integration -run TestDemonstrateConcurrentGuardedDebit -v ./internal/payments/
//
// Each transfer runs its own database transaction. The guarded debit locks the
// sender's account row (SELECT ... FOR UPDATE) before reading the balance, so
// the racers serialise on that lock and each sees the committed balance. A
// racer that finds the wallet empty returns ErrInsufficientFunds and its whole
// transaction — debit, payment row, event — rolls back, leaving no partial rows.
func TestDemonstrateConcurrentGuardedDebit(t *testing.T) {
	pool, ctx := startPostgres(t)
	seedUser(t, ctx, pool, "alice")
	seedUser(t, ctx, pool, "bob")

	books := ledger.New(ledger.NewSQLStore(pool))
	accounts := payments.NewSQLAccountResolver(pool)
	outbox := events.NewSQLOutbox(pool)
	payStore := payments.NewSQLStore(pool)

	settlement, err := accounts.PSPSettlement(ctx)
	require.NoError(t, err)
	aliceAcct, err := accounts.UserWallet(ctx, "alice")
	require.NoError(t, err)
	bobAcct, err := accounts.UserWallet(ctx, "bob")
	require.NoError(t, err)

	_, err = books.Transfer(ctx, settlement, aliceAcct, 10_000, "fund-race")
	require.NoError(t, err)

	svc := payments.NewService(payStore, books, noopPSP{}, outbox, accounts,
		payments.WithUnitOfWork(db.SQLDB{Pool: pool}))

	const (
		racers = 20
		each   = 1_500 // 10,000 / 1,500 => exactly 6 can fit
	)

	var (
		wg           sync.WaitGroup
		succeeded    int64
		insufficient int64
		unexpected   int64
	)
	start := make(chan struct{})
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start // release every racer at once to maximise contention
			_, err := svc.Transfer(ctx, payments.TransferInput{
				SenderUserID:    "alice",
				RecipientUserID: "bob",
				Amount:          each,
				IdempotencyKey:  fmt.Sprintf("race-%d", i),
			})
			switch {
			case err == nil:
				atomic.AddInt64(&succeeded, 1)
			case errors.Is(err, payments.ErrInsufficientFunds):
				atomic.AddInt64(&insufficient, 1)
			default:
				atomic.AddInt64(&unexpected, 1)
				t.Errorf("racer %d: unexpected error: %v", i, err)
			}
		}(i)
	}
	t.Logf("STEP 1 — releasing %d concurrent transfers of %d kobo against a 10,000 kobo wallet", racers, each)
	close(start)
	wg.Wait()

	aliceBal, err := books.Balance(ctx, aliceAcct)
	require.NoError(t, err)
	bobBal, err := books.Balance(ctx, bobAcct)
	require.NoError(t, err)
	paymentsN, txns, entries, outboxN := counts(t, ctx, pool)
	t.Logf("succeeded=%d insufficient=%d unexpected=%d | payments=%d ledger_txns=%d ledger_entries=%d outbox=%d | alice=%d bob=%d",
		succeeded, insufficient, unexpected, paymentsN, txns, entries, outboxN, aliceBal, bobBal)

	// The guard is deterministic: exactly floor(10,000/1,500) = 6 debits fit.
	assert.EqualValues(t, 6, succeeded, "exactly six debits fit")
	assert.EqualValues(t, racers-6, insufficient, "the rest are rejected for funds")
	assert.Zero(t, unexpected, "no racer failed for any other reason")
	assert.GreaterOrEqual(t, aliceBal, int64(0), "the wallet can never go negative")
	assert.EqualValues(t, 10_000, aliceBal+bobBal, "money is conserved")
	assert.EqualValues(t, int64(succeeded)*each, bobBal, "bob received exactly the successful debits")

	// A rejected transfer rolled its whole transaction back: no payment row and
	// no event survive for the attempts that found the wallet empty.
	assert.EqualValues(t, succeeded, paymentsN, "one payment row per success, none for rejects")
	assert.EqualValues(t, succeeded, outboxN, "one event per success, none for rejects")
	assert.EqualValues(t, 1+succeeded, int64(txns), "funding + one ledger txn per success")
	assert.EqualValues(t, 2+2*succeeded, int64(entries), "two entries per ledger txn")
}

// TestDemonstrateTopUpLifecycle walks the top-up paths end to end: an immediate
// success, an idempotent retry, an indeterminate charge later resolved by the
// inquiry worker, and a decline. The wallet column shows a credit lands exactly
// once and never for a declined or still-unknown charge. Run it with:
//
//	DOCKER_HOST=unix://$XDG_RUNTIME_DIR/podman/podman.sock \
//	TESTCONTAINERS_RYUK_DISABLED=true \
//	go test -tags=integration -run TestDemonstrateTopUpLifecycle -v ./internal/payments/
func TestDemonstrateTopUpLifecycle(t *testing.T) {
	pool, ctx := startPostgres(t)
	seedUser(t, ctx, pool, "carol")

	books := ledger.New(ledger.NewSQLStore(pool))
	accounts := payments.NewSQLAccountResolver(pool)
	outbox := events.NewSQLOutbox(pool)
	payStore := payments.NewSQLStore(pool)

	wallet, err := accounts.UserWallet(ctx, "carol")
	require.NoError(t, err)

	fake := &scriptedPSP{chargeResult: psp.ChargeResult{Status: psp.StatusSucceeded, ProviderRef: "ps_ok_1"}}
	svc := payments.NewService(payStore, books, fake, outbox, accounts,
		payments.WithUnitOfWork(db.SQLDB{Pool: pool}))

	logRow := func(label string) {
		bal, err := books.Balance(ctx, wallet)
		require.NoError(t, err)
		p, tx, en, ob := counts(t, ctx, pool)
		t.Logf("%-44s | payments=%d ledger_txns=%d ledger_entries=%d outbox=%d | carol=%d",
			label, p, tx, en, ob, bal)
	}
	logRow("start")

	t.Log("STEP 1 — top up 5,000: the charge succeeds and the wallet is credited")
	p1, err := svc.TopUp(ctx, payments.TopUpInput{
		UserID: "carol", Email: "carol@example.test", Amount: 5_000,
		Channel: psp.ChannelCard, IdempotencyKey: "tu-ok",
	})
	require.NoError(t, err)
	require.Equal(t, payments.StateSucceeded, p1.State)
	logRow("after successful top-up")

	t.Log("STEP 2 — retry with the same idempotency key: nothing changes")
	_, err = svc.TopUp(ctx, payments.TopUpInput{
		UserID: "carol", Email: "carol@example.test", Amount: 5_000,
		Channel: psp.ChannelCard, IdempotencyKey: "tu-ok",
	})
	require.NoError(t, err)
	logRow("after idempotent retry")

	t.Log("STEP 3 — the charge times out (indeterminate): AWAITING_CONFIRMATION, not credited")
	fake.chargeResult = psp.ChargeResult{}
	fake.chargeErr = psp.ErrIndeterminate
	p2, err := svc.TopUp(ctx, payments.TopUpInput{
		UserID: "carol", Email: "carol@example.test", Amount: 4_000,
		Channel: psp.ChannelCard, IdempotencyKey: "tu-slow",
	})
	require.NoError(t, err)
	require.Equal(t, payments.StateAwaitingConfirmation, p2.State)
	logRow("after indeterminate top-up")

	t.Log("STEP 4 — the inquiry worker verifies the charge: it succeeded, credit lands once")
	fake.chargeErr = nil
	fake.verifyResult = psp.ChargeResult{Status: psp.StatusSucceeded, ProviderRef: "ps_ok_2"}
	resolved, err := svc.VerifyCharge(ctx, p2.Reference)
	require.NoError(t, err)
	require.Equal(t, payments.StateSucceeded, resolved.State)
	logRow("after inquiry resolves success")

	t.Log("STEP 5 — verifying again is idempotent: still exactly one credit")
	_, err = svc.VerifyCharge(ctx, p2.Reference)
	require.NoError(t, err)
	logRow("after second verify")

	t.Log("STEP 6 — a charge the PSP declines: FAILED, nothing credited")
	fake.chargeResult = psp.ChargeResult{Status: psp.StatusFailed, Message: "card declined"}
	p3, err := svc.TopUp(ctx, payments.TopUpInput{
		UserID: "carol", Email: "carol@example.test", Amount: 9_000,
		Channel: psp.ChannelCard, IdempotencyKey: "tu-declined",
	})
	require.NoError(t, err)
	require.Equal(t, payments.StateFailed, p3.State)
	logRow("after declined top-up")

	// 5,000 (step 1) + 4,000 (step 4) reached the wallet; the declined 9,000
	// never did, and the retries/re-verifies added nothing.
	bal, err := books.Balance(ctx, wallet)
	require.NoError(t, err)
	assert.EqualValues(t, 9_000, bal, "only the two successful charges are credited")
	assert.Equal(t, 3, tableCount(t, ctx, pool, "payments"), "one row per top-up attempt")
	assert.Equal(t, 4, tableCount(t, ctx, pool, "outbox_events"), "one event per state change")
	assert.Equal(t, 2, tableCount(t, ctx, pool, "ledger_transactions"), "only the two credits")
}

// countingPSP counts how many times the PSP is actually asked to charge or pay
// out, so a test can prove a claim race submitted the side effect exactly once.
type countingPSP struct {
	charges   int64
	transfers int64
}

func (p *countingPSP) Charge(_ context.Context, req psp.ChargeRequest) (psp.ChargeResult, error) {
	atomic.AddInt64(&p.charges, 1)
	return psp.ChargeResult{Status: psp.StatusSucceeded, Reference: req.Reference, ProviderRef: "ps_ok"}, nil
}
func (p *countingPSP) Verify(_ context.Context, ref string) (psp.ChargeResult, error) {
	return psp.ChargeResult{Status: psp.StatusSucceeded, Reference: ref}, nil
}
func (p *countingPSP) Transfer(_ context.Context, req psp.TransferRequest) (psp.TransferResult, error) {
	atomic.AddInt64(&p.transfers, 1)
	return psp.TransferResult{Status: psp.StatusPending, Reference: req.Reference}, nil
}
func (p *countingPSP) VerifyTransfer(_ context.Context, ref string) (psp.TransferResult, error) {
	return psp.TransferResult{Status: psp.StatusPending, Reference: ref}, nil
}

// TestPostgresConcurrentWithdrawClaimsOnce proves the withdrawal claim-ordering
// fix (roadmap §2.2): many concurrent same-key withdrawals submit exactly one
// payout and take exactly one hold. The losers claim nothing and never reach the
// PSP.
func TestPostgresConcurrentWithdrawClaimsOnce(t *testing.T) {
	pool, ctx := startPostgres(t)
	seedUser(t, ctx, pool, "alice")

	books := ledger.New(ledger.NewSQLStore(pool))
	accounts := payments.NewSQLAccountResolver(pool)
	outbox := events.NewSQLOutbox(pool)
	payStore := payments.NewSQLStore(pool)

	settlement, err := accounts.PSPSettlement(ctx)
	require.NoError(t, err)
	wallet, err := accounts.UserWallet(ctx, "alice")
	require.NoError(t, err)
	_, err = books.Transfer(ctx, settlement, wallet, 100_000, "fund-concurrent-wd")
	require.NoError(t, err)

	fake := &countingPSP{}
	svc := payments.NewService(payStore, books, fake, outbox, accounts,
		payments.WithUnitOfWork(db.SQLDB{Pool: pool}))

	const racers = 8
	var (
		wg    sync.WaitGroup
		errs  = make([]error, racers)
		start = make(chan struct{})
	)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, errs[i] = svc.Withdraw(ctx, payments.WithdrawalInput{
				UserID: "alice", Amount: 4_000, IdempotencyKey: "wd-concurrent",
				AccountName: "Alice", AccountNumber: "0000000000", BankCode: "000",
			})
		}(i)
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		require.NoError(t, err, "withdrawal %d", i)
	}

	assert.EqualValues(t, 1, atomic.LoadInt64(&fake.transfers), "exactly one payout submitted")
	assert.Equal(t, 1, tableCount(t, ctx, pool, "payments"), "one payment row")
	assert.Equal(t, 2, tableCount(t, ctx, pool, "ledger_transactions"), "funding + one hold")
	assert.Equal(t, 1, tableCount(t, ctx, pool, "outbox_events"), "one event")
	bal, err := books.Balance(ctx, wallet)
	require.NoError(t, err)
	assert.EqualValues(t, 96_000, bal, "the hold is taken exactly once")
}

// TestPostgresConcurrentTopUpChargesOnce proves the top-up claim fix: many
// concurrent same-key top-ups charge the card exactly once and credit once.
func TestPostgresConcurrentTopUpChargesOnce(t *testing.T) {
	pool, ctx := startPostgres(t)
	seedUser(t, ctx, pool, "alice")

	books := ledger.New(ledger.NewSQLStore(pool))
	accounts := payments.NewSQLAccountResolver(pool)
	outbox := events.NewSQLOutbox(pool)
	payStore := payments.NewSQLStore(pool)
	wallet, err := accounts.UserWallet(ctx, "alice")
	require.NoError(t, err)

	fake := &countingPSP{}
	svc := payments.NewService(payStore, books, fake, outbox, accounts,
		payments.WithUnitOfWork(db.SQLDB{Pool: pool}))

	const racers = 8
	var (
		wg    sync.WaitGroup
		errs  = make([]error, racers)
		start = make(chan struct{})
	)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, errs[i] = svc.TopUp(ctx, payments.TopUpInput{
				UserID: "alice", Email: "alice@example.test", Amount: 5_000,
				Channel: psp.ChannelCard, IdempotencyKey: "tu-concurrent",
			})
		}(i)
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		require.NoError(t, err, "top-up %d", i)
	}

	assert.EqualValues(t, 1, atomic.LoadInt64(&fake.charges), "exactly one charge")
	assert.Equal(t, 1, tableCount(t, ctx, pool, "payments"), "one payment row")
	assert.Equal(t, 1, tableCount(t, ctx, pool, "ledger_transactions"), "one credit")
	assert.Equal(t, 1, tableCount(t, ctx, pool, "outbox_events"), "one event")
	bal, err := books.Balance(ctx, wallet)
	require.NoError(t, err)
	assert.EqualValues(t, 5_000, bal, "credited exactly once")
}

// TestPostgresRecoversClaimedWithdrawalWithoutHold proves the settlement worker
// recovers a claimed (INITIATED) withdrawal whose hold never committed: it fails
// it with nothing moved and no PSP call.
func TestPostgresRecoversClaimedWithdrawalWithoutHold(t *testing.T) {
	pool, ctx := startPostgres(t)
	seedUser(t, ctx, pool, "alice")

	books := ledger.New(ledger.NewSQLStore(pool))
	accounts := payments.NewSQLAccountResolver(pool)
	outbox := events.NewSQLOutbox(pool)
	payStore := payments.NewSQLStore(pool)
	svc := payments.NewService(payStore, books, noopPSP{}, outbox, accounts,
		payments.WithUnitOfWork(db.SQLDB{Pool: pool}))

	old := time.Now().UTC().Add(-time.Hour)
	require.NoError(t, payStore.Create(ctx, &payments.Payment{
		ID: "pay_claim", Kind: payments.KindWithdrawal, State: payments.StateInitiated,
		UserID: "alice", Amount: 4_000, Currency: "NGN", Reference: "pay_claim",
		CreatedAt: old, UpdatedAt: old,
	}))

	worker := payments.NewSettlementWorker(svc, time.Second, time.Minute, 10, nil)
	worker.Tick(ctx)

	got, err := payStore.ByReference(ctx, "pay_claim")
	require.NoError(t, err)
	assert.Equal(t, payments.StateFailed, got.State, "a claimed withdrawal with no hold is failed")
	assert.Zero(t, tableCount(t, ctx, pool, "ledger_transactions"), "nothing moved")
	assert.Equal(t, 1, tableCount(t, ctx, pool, "outbox_events"), "one payment.failed event")
}

// TestPostgresConcurrentResolveCreditsOnce proves the concurrent-resolve fix
// against a real database (roadmap §4.3). A top-up sits in
// AWAITING_CONFIRMATION; many goroutines resolve it at once (as a webhook and
// the inquiry worker would). Re-reading the payment FOR UPDATE inside the settle
// transaction makes the state check a compare-and-set, so exactly one resolve
// credits the wallet; the rest see the settled row and do nothing.
func TestPostgresConcurrentResolveCreditsOnce(t *testing.T) {
	pool, ctx := startPostgres(t)
	seedUser(t, ctx, pool, "alice")

	books := ledger.New(ledger.NewSQLStore(pool))
	accounts := payments.NewSQLAccountResolver(pool)
	outbox := events.NewSQLOutbox(pool)
	payStore := payments.NewSQLStore(pool)

	wallet, err := accounts.UserWallet(ctx, "alice")
	require.NoError(t, err)

	fake := &scriptedPSP{verifyResult: psp.ChargeResult{Status: psp.StatusSucceeded, ProviderRef: "ps_race"}}
	svc := payments.NewService(payStore, books, fake, outbox, accounts,
		payments.WithUnitOfWork(db.SQLDB{Pool: pool}))

	// Seed an in-flight top-up exactly as the request path leaves an
	// indeterminate charge.
	now := time.Now().UTC()
	require.NoError(t, payStore.Create(ctx, &payments.Payment{
		ID: "pay_race", Kind: payments.KindTopUp, State: payments.StateAwaitingConfirmation,
		UserID: "alice", Amount: 4_000, Currency: "NGN", Reference: "pay_race",
		CreatedAt: now, UpdatedAt: now,
	}))

	const racers = 8
	var (
		wg    sync.WaitGroup
		errs  = make([]error, racers)
		start = make(chan struct{})
	)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start // release every resolver at once to maximise contention
			_, errs[i] = svc.Resolve(ctx, "pay_race")
		}(i)
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		require.NoError(t, err, "resolver %d", i)
	}

	bal, err := books.Balance(ctx, wallet)
	require.NoError(t, err)
	assert.EqualValues(t, 4_000, bal, "the wallet is credited exactly once")
	assert.Equal(t, 1, tableCount(t, ctx, pool, "outbox_events"), "exactly one settlement event")
	assert.Equal(t, 1, tableCount(t, ctx, pool, "payments"), "still one payment row")
	assert.Equal(t, 1, tableCount(t, ctx, pool, "ledger_transactions"), "exactly one credit")

	got, err := payStore.ByReference(ctx, "pay_race")
	require.NoError(t, err)
	assert.Equal(t, payments.StateSucceeded, got.State)
}
