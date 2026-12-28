//go:build integration

package triggers_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"payments/internal/identity"
	"payments/internal/platform/db"
	"payments/internal/triggers"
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

func TestPostgresTriggersStore(t *testing.T) {
	pool, ctx := startPostgres(t)
	store := triggers.NewSQLStore(pool)
	require.NoError(t, store.EnsureDailyStatement(ctx))

	// 08:00 WAT = 07:00 UTC. At 06:00 UTC it is not due yet.
	early := time.Date(2026, 12, 26, 6, 0, 0, 0, time.UTC)
	due, err := store.Due(ctx, early)
	require.NoError(t, err)
	assert.Empty(t, due)

	at := time.Date(2026, 12, 26, 7, 0, 0, 0, time.UTC)
	due, err = store.Due(ctx, at)
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, "trg_daily_statement", due[0].ID)

	slot, ok := triggers.CronSlot(due[0], at)
	require.True(t, ok)
	won, err := store.Acquire(ctx, due[0].ID, slot)
	require.NoError(t, err)
	assert.True(t, won, "first instance wins the slot")
	won, err = store.Acquire(ctx, due[0].ID, slot)
	require.NoError(t, err)
	assert.False(t, won, "second instance loses the slot")

	// Credit alert rule (needs a user row for the FK).
	now := time.Now().UTC()
	require.NoError(t, identity.NewSQLStore(pool).CreateUser(ctx, &identity.User{
		ID: "usr_t", Handle: "ada", Email: "ada@example.com", Phone: "+2348010000001",
		PasswordHash: "x", KYCTier: 1, KYCStatus: "VERIFIED", CreatedAt: now, UpdatedAt: now,
	}))
	require.NoError(t, store.SetCreditAlert(ctx, "usr_t", 100000))

	ts, err := store.EventTriggers(ctx, "usr_t")
	require.NoError(t, err)
	require.Len(t, ts, 1)
	assert.True(t, strings.Contains(string(ts[0].Config), "100000"))

	all, err := store.ListForUser(ctx, "usr_t")
	require.NoError(t, err)
	assert.Len(t, all, 1)
}
