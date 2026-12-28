//go:build integration

// Integration tests for reconciliation against real PostgreSQL.
package recon_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"payments/internal/identity"
	"payments/internal/platform/db"
	"payments/internal/recon"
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

type staticSettlement struct{ rows []recon.SettlementRow }

func (s staticSettlement) Fetch(context.Context, time.Time) ([]recon.SettlementRow, error) {
	return s.rows, nil
}

func seedPayment(t *testing.T, ctx context.Context, pool *sql.DB, id, reference, kind, state string, amount int64, at time.Time) {
	t.Helper()
	_, err := pool.ExecContext(ctx, `
		INSERT INTO payments (id, kind, state, user_id, amount, currency, reference, created_at, updated_at)
		VALUES ($1, $2, $3, 'usr_recon', $4, 'NGN', $5, $6, $6)`,
		id, kind, state, amount, reference, at)
	require.NoError(t, err)
}

func TestPostgresReconcile(t *testing.T) {
	pool, ctx := startPostgres(t)
	now := time.Now().UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	// Foreign-key target for payments.user_id.
	require.NoError(t, identity.NewSQLStore(pool).CreateUser(ctx, &identity.User{
		ID: "usr_recon", Handle: "recon", Email: "recon@example.test", Phone: "+2348010099999",
		PasswordHash: "x", KYCTier: 2, KYCStatus: "VERIFIED", CreatedAt: now, UpdatedAt: now,
	}))

	seedPayment(t, ctx, pool, "pay_1", "ref_1", "TOPUP", "SUCCEEDED", 1000, now)
	seedPayment(t, ctx, pool, "pay_2", "ref_2", "WITHDRAWAL", "PENDING", 600, now)

	store := recon.NewSQLStore(pool)

	rows, err := store.Fetch(ctx, day)
	require.NoError(t, err)
	require.Len(t, rows, 2, "only PSP-relevant payments are read")
	states := map[string]string{}
	for _, r := range rows {
		states[r.Reference] = r.State
	}
	assert.Equal(t, "SUCCEEDED", states["ref_1"])
	assert.Equal(t, "PENDING", states["ref_2"])

	settlement := staticSettlement{rows: []recon.SettlementRow{
		{Reference: "ref_1", Amount: 1000, Status: "success"},    // matches
		{Reference: "ref_2", Amount: 600, Status: "success"},     // status mismatch (ledger PENDING)
		{Reference: "ref_ghost", Amount: 250, Status: "success"}, // missing in ledger
	}}
	report, err := recon.New(settlement, store, store).Run(ctx, day)
	require.NoError(t, err)

	assert.Equal(t, 1, report.Matched)
	assert.Equal(t, 3, report.SettlementRows)
	kinds := map[string]int{}
	for _, e := range report.Exceptions {
		kinds[e.Kind]++
	}
	assert.Equal(t, 1, kinds[recon.KindStatusMismatch])
	assert.Equal(t, 1, kinds[recon.KindMissingInLedger])

	// The exceptions were persisted and are listable for the admin view.
	list, err := store.List(ctx, 10)
	require.NoError(t, err)
	require.Len(t, list, 2)
	for _, e := range list {
		assert.Equal(t, "OPEN", e.Status)
	}

	// Re-running the same day (backfill) must not duplicate open exceptions.
	_, err = recon.New(settlement, store, store).Run(ctx, day)
	require.NoError(t, err)
	list, err = store.List(ctx, 10)
	require.NoError(t, err)
	assert.Len(t, list, 2, "re-run dedupes identical open exceptions")

	// Retention deletes only RESOLVED exceptions older than the cutoff.
	for _, e := range list {
		_, err = store.MarkResolved(ctx, e.ID)
		require.NoError(t, err)
	}
	n, err := store.PurgeResolved(ctx, day.AddDate(0, 0, 1))
	require.NoError(t, err)
	assert.EqualValues(t, 2, n, "resolved exceptions older than cutoff are purged")
	list, err = store.List(ctx, 10)
	require.NoError(t, err)
	assert.Empty(t, list)
}
