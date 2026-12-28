//go:build integration

// Integration tests for the idempotency SQL store against real PostgreSQL.
package idempotency_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"payments/internal/platform/db"
	"payments/internal/platform/idempotency"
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

// TestPostgresIdempotencyTTLAndCleanup proves a configurable TTL is honoured and
// that DeleteExpired removes lapsed keys.
func TestPostgresIdempotencyTTLAndCleanup(t *testing.T) {
	pool, ctx := startPostgres(t)
	store := idempotency.NewSQLStore(pool, 50*time.Millisecond)

	require.NoError(t, store.Put(ctx, idempotency.Record{
		Key: "k1", RequestHash: "h", ResponseCode: 201, ResponseBody: []byte(`{"ok":1}`),
	}))

	got, ok, err := store.Get(ctx, "k1")
	require.NoError(t, err)
	require.True(t, ok, "record should exist before the TTL")
	assert.Equal(t, 201, got.ResponseCode)

	time.Sleep(80 * time.Millisecond)

	_, ok, err = store.Get(ctx, "k1")
	require.NoError(t, err)
	assert.False(t, ok, "record should be expired")

	n, err := store.DeleteExpired(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
}
