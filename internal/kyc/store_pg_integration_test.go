//go:build integration

// Integration tests for the KYC SQL store against a real PostgreSQL. Run with
// `make test-integration` (see docs/OPERATIONS.md §7.1).
package kyc_test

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
	"payments/internal/kyc"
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

	require.NoError(t, db.Migrate(ctx, pool), "apply embedded migrations (includes 0004_kyc_verifications)")
	return pool, ctx
}

// TestPostgresKYCSubmit proves the end-to-end KYC write path: verification runs,
// the user's tier is updated, and an audit row is stored with only the last four
// digits of the document.
func TestPostgresKYCSubmit(t *testing.T) {
	pool, ctx := startPostgres(t)

	users := identity.NewSQLStore(pool)
	now := time.Now().UTC()
	require.NoError(t, users.CreateUser(ctx, &identity.User{
		ID: "usr_kyc", Handle: "ada", Email: "ada@example.com", Phone: "+2348010000001",
		PasswordHash: "x", KYCTier: 0, KYCStatus: kyc.StatusPending,
		CreatedAt: now, UpdatedAt: now,
	}))

	svc := kyc.NewService(users, kyc.NewSQLStore(pool), kyc.FakeProvider{})
	u, err := svc.Submit(ctx, kyc.SubmitInput{UserID: "usr_kyc", BVN: "12345678901"})
	require.NoError(t, err)
	assert.Equal(t, int(kyc.Tier1), u.KYCTier)
	assert.Equal(t, kyc.StatusVerified, u.KYCStatus)

	var last4, status string
	var tier int
	require.NoError(t, pool.QueryRowContext(ctx,
		`SELECT id_last4, status, tier FROM kyc_verifications WHERE user_id = 'usr_kyc'`).
		Scan(&last4, &status, &tier))
	assert.Equal(t, "8901", last4, "only the last four digits are stored")
	assert.Equal(t, kyc.StatusVerified, status)
	assert.Equal(t, int(kyc.Tier1), tier)

	var count int
	require.NoError(t, pool.QueryRowContext(ctx,
		`SELECT count(*) FROM kyc_verifications WHERE user_id = 'usr_kyc'`).Scan(&count))
	assert.Equal(t, 1, count)
}
