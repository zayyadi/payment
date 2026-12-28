//go:build integration

package notifications_test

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
	"payments/internal/notifications"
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

	now := time.Now().UTC()
	require.NoError(t, identity.NewSQLStore(pool).CreateUser(ctx, &identity.User{
		ID: "usr_n", Handle: "ada", Email: "ada@example.com", Phone: "+2348010000001",
		PasswordHash: "x", KYCTier: 1, KYCStatus: "VERIFIED", CreatedAt: now, UpdatedAt: now,
	}))
	return pool, ctx
}

func TestPostgresNotificationStore(t *testing.T) {
	pool, ctx := startPostgres(t)
	store := notifications.NewSQLStore(pool)

	// Defaults when no preferences row exists.
	prefs, err := store.Preferences(ctx, "usr_n")
	require.NoError(t, err)
	assert.True(t, prefs.Email)
	assert.True(t, prefs.SMS)

	msg := notifications.Message{
		UserID: "usr_n", Channel: notifications.ChannelSMS, Template: "payment.succeeded",
		To: "+2348010000001", DedupeKey: "evt:1:sms",
	}
	seen, err := store.Seen(ctx, msg.DedupeKey)
	require.NoError(t, err)
	assert.False(t, seen)

	require.NoError(t, store.MarkSeen(ctx, msg))
	// Marking again is idempotent (ON CONFLICT DO NOTHING).
	require.NoError(t, store.MarkSeen(ctx, msg))

	seen, err = store.Seen(ctx, msg.DedupeKey)
	require.NoError(t, err)
	assert.True(t, seen)

	n, err := store.SMsLastHour(ctx, "usr_n")
	require.NoError(t, err)
	assert.Equal(t, 1, n)
}
