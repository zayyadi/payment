//go:build integration

package webhooks_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"payments/internal/platform/db"
	"payments/internal/webhooks"
)

func TestPostgresWebhookDedupeAndPurge(t *testing.T) {
	ctx := context.Background()
	pg, err := postgres.Run(ctx, "postgres:16-alpine",
		postgres.WithDatabase("payments"),
		postgres.WithUsername("payments"),
		postgres.WithPassword("payments"),
		postgres.BasicWaitStrategies(),
	)
	testcontainers.CleanupContainer(t, pg)
	require.NoError(t, err)

	dsn, err := pg.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)
	pool, err := db.Open(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	require.NoError(t, db.Migrate(ctx, pool))

	store := webhooks.NewSQLStore(pool)
	first, err := store.Claim(ctx, "charge:1")
	require.NoError(t, err)
	assert.True(t, first)

	dup, err := store.Claim(ctx, "charge:1")
	require.NoError(t, err)
	assert.False(t, dup, "second claim is a replay")

	require.NoError(t, store.Forget(ctx, "charge:1"))
	retry, err := store.Claim(ctx, "charge:1")
	require.NoError(t, err)
	assert.True(t, retry, "claim after failure is allowed")

	_, err = pool.ExecContext(ctx,
		`UPDATE webhook_deliveries SET created_at = now() - interval '8 days' WHERE event_id = 'charge:1'`)
	require.NoError(t, err)
	n, err := store.Purge(ctx, time.Now().Add(-7*24*time.Hour))
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
}
