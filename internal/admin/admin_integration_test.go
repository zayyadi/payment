//go:build integration

// Integration tests for admin operations against real PostgreSQL.
package admin_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"payments/internal/admin"
	"payments/internal/audit"
	"payments/internal/events"
	"payments/internal/identity"
	"payments/internal/ledger"
	"payments/internal/payments"
	"payments/internal/payments/psp"
	"payments/internal/platform/db"
)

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
	require.NoError(t, db.Migrate(ctx, pool))
	return pool, ctx
}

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

func seedUser(t *testing.T, ctx context.Context, store *identity.SQLStore, id string) {
	t.Helper()
	now := time.Now().UTC()
	require.NoError(t, store.CreateUser(ctx, &identity.User{
		ID: id, Handle: id, Email: id + "@example.test", Phone: "+23480100" + id,
		PasswordHash: "x", KYCTier: 3, KYCStatus: "VERIFIED", CreatedAt: now, UpdatedAt: now,
	}))
}

// TestPostgresReversePayment proves an admin reversal posts a compensating
// ledger transaction, flips the payment to REVERSED, emits payment.reversed and
// records a verifiable audit entry — all atomically.
func TestPostgresReversePayment(t *testing.T) {
	pool, ctx := startPostgres(t)
	books := ledger.New(ledger.NewSQLStore(pool))
	accounts := payments.NewSQLAccountResolver(pool)
	outbox := events.NewSQLOutbox(pool)
	payStore := payments.NewSQLStore(pool)
	idStore := identity.NewSQLStore(pool)
	auditStore := audit.NewSQLStore(pool)

	seedUser(t, ctx, idStore, "alice")
	seedUser(t, ctx, idStore, "bob")

	settlement, err := accounts.PSPSettlement(ctx)
	require.NoError(t, err)
	aliceAcct, err := accounts.UserWallet(ctx, "alice")
	require.NoError(t, err)
	bobAcct, err := accounts.UserWallet(ctx, "bob")
	require.NoError(t, err)
	_, err = books.Transfer(ctx, settlement, aliceAcct, 10_000, "fund")
	require.NoError(t, err)

	paySvc := payments.NewService(payStore, books, noopPSP{}, outbox, accounts,
		payments.WithUnitOfWork(db.SQLDB{Pool: pool}))
	transfer, err := paySvc.Transfer(ctx, payments.TransferInput{
		SenderUserID: "alice", RecipientUserID: "bob", Amount: 3_000, IdempotencyKey: "t1",
	})
	require.NoError(t, err)
	require.Equal(t, payments.StateSucceeded, transfer.State)

	adminSvc := admin.NewService(payStore, books, db.SQLDB{Pool: pool}, outbox, auditStore, idStore)

	reversed, err := adminSvc.ReversePayment(ctx, "admin_1", transfer.ID, "fraud")
	require.NoError(t, err)
	assert.Equal(t, payments.StateReversed, reversed.State)

	// The compensating reversal moved the money back: alice is whole, bob is not
	// enriched.
	aliceBal, err := books.Balance(ctx, aliceAcct)
	require.NoError(t, err)
	bobBal, err := books.Balance(ctx, bobAcct)
	require.NoError(t, err)
	assert.EqualValues(t, 10_000, aliceBal, "sender restored")
	assert.EqualValues(t, 0, bobBal, "recipient clawed back")

	// A second reversal is rejected.
	_, err = adminSvc.ReversePayment(ctx, "admin_1", transfer.ID, "again")
	assert.ErrorIs(t, err, admin.ErrNotReversible)

	// The audit chain is intact and records the reversal.
	require.NoError(t, adminSvc.VerifyAudit(ctx))
	entries, err := adminSvc.ListAudit(ctx, 10)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "payment.reverse", entries[0].Action)
	assert.Equal(t, "admin_1", entries[0].Actor)

	// A payment.reversed event was emitted.
	var n int
	require.NoError(t, pool.QueryRowContext(ctx,
		`SELECT count(*) FROM outbox_events WHERE topic = 'payment.reversed'`).Scan(&n))
	assert.Equal(t, 1, n)
}

// TestPostgresFreezeWallet proves freezing updates the wallet and audits it.
func TestPostgresFreezeWallet(t *testing.T) {
	pool, ctx := startPostgres(t)
	books := ledger.New(ledger.NewSQLStore(pool))
	outbox := events.NewSQLOutbox(pool)
	payStore := payments.NewSQLStore(pool)
	idStore := identity.NewSQLStore(pool)
	auditStore := audit.NewSQLStore(pool)
	seedUser(t, ctx, idStore, "alice")

	adminSvc := admin.NewService(payStore, books, db.SQLDB{Pool: pool}, outbox, auditStore, idStore)

	require.NoError(t, adminSvc.FreezeWallet(ctx, "admin_1", "alice", "fraud"))
	status, err := idStore.WalletStatus(ctx, "alice")
	require.NoError(t, err)
	assert.Equal(t, "FROZEN", status)

	require.NoError(t, adminSvc.VerifyAudit(ctx))
	entries, err := adminSvc.ListAudit(ctx, 10)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "wallet.freeze", entries[0].Action)

	require.NoError(t, adminSvc.UnfreezeWallet(ctx, "admin_2", "alice", "cleared"))
	status, err = idStore.WalletStatus(ctx, "alice")
	require.NoError(t, err)
	assert.Equal(t, "ACTIVE", status)
}
