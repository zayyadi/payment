//go:build integration

// Integration tests for the audit SQL store. Run with `make test-integration`.
package audit_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"payments/internal/audit"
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

// TestPostgresAuditChain proves appends form a valid chain and that tampering is
// detected by Verify.
func TestPostgresAuditChain(t *testing.T) {
	pool, ctx := startPostgres(t)
	store := audit.NewSQLStore(pool)

	for i := 0; i < 3; i++ {
		e, err := store.Record(ctx, audit.Entry{
			Actor: "admin_1", Action: "wallet.freeze", Reason: "review",
			Target: fmt.Sprintf("usr_%d", i),
		})
		require.NoError(t, err)
		require.NotEmpty(t, e.Hash)
		if i > 0 {
			assert.NotEqual(t, "", e.PrevHash, "later entries chain to the previous hash")
		}
	}
	require.NoError(t, store.Verify(ctx), "a freshly written chain verifies")

	entries, err := store.List(ctx, 10)
	require.NoError(t, err)
	require.Len(t, entries, 3)
	assert.Equal(t, "wallet.freeze", entries[0].Action, "newest first")

	// Tamper with the first entry: Verify must catch it.
	_, err = pool.ExecContext(ctx,
		`UPDATE audit_log SET action = 'tampered' WHERE id = (SELECT min(id) FROM audit_log)`)
	require.NoError(t, err)
	assert.ErrorIs(t, store.Verify(ctx), audit.ErrChainBroken)
}
