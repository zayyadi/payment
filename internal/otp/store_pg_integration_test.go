//go:build integration

// Integration tests for the OTP SQL store and migration 0011 against real
// PostgreSQL.
package otp

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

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

func TestPostgresOTPLifecycleAndConcurrentGuesses(t *testing.T) {
	pool, ctx := startPostgres(t)
	store := NewSQLStore(pool)
	sms := &fakeSMS{}
	svc, err := NewService(store, sms, Config{HMACKey: []byte("integration-hmac-key-0123456789ab")})
	require.NoError(t, err)

	// Issue and verify once.
	id, err := svc.Issue(ctx, IssueInput{Purpose: PurposeSignup, Phone: "+2348012345678"})
	require.NoError(t, err)
	code := sms.lastCode(t)
	got, err := svc.Verify(ctx, id, code)
	require.NoError(t, err)
	assert.Equal(t, PurposeSignup, got.Purpose)
	_, err = svc.Verify(ctx, id, code)
	assert.ErrorIs(t, err, ErrInvalidCode, "a code works once")

	// 50 parallel wrong guesses: the row lock allows at most 5 comparisons.
	id2, err := svc.Issue(ctx, IssueInput{Purpose: PurposeSignup, Phone: "+2348012345679"})
	require.NoError(t, err)
	var wg sync.WaitGroup
	var mu sync.Mutex
	compared := 0
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.Verify(ctx, id2, "999999"); errors.Is(err, ErrInvalidCode) {
				mu.Lock()
				compared++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	assert.LessOrEqual(t, compared, 5)
	ch, err := store.Get(ctx, id2)
	require.NoError(t, err)
	assert.LessOrEqual(t, ch.Attempts, 5)

	// Counting and cleanup queries.
	n, err := store.CountSentSince(ctx, "+2348012345678", time.Now().Add(-time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	all, err := store.CountAllSince(ctx, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 2, all)
	deleted, err := store.DeleteExpired(ctx, time.Now().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, int64(2), deleted)
}

// TestPostgresMigration0011Invariants checks the schema rules the code relies
// on: one active device per user, and valid enum values only.
func TestPostgresMigration0011Invariants(t *testing.T) {
	pool, ctx := startPostgres(t)
	_, err := pool.ExecContext(ctx, `INSERT INTO users (id, handle, email, phone, password_hash)
		VALUES ('usr_a', 'ada', 'ada@example.com', '+2348010000001', 'x')`)
	require.NoError(t, err)

	insert := func(id, status string) error {
		_, err := pool.ExecContext(ctx, `INSERT INTO devices (id, user_id, public_key, platform, status)
			VALUES ($1, 'usr_a', 'pk', 'ANDROID', $2)`, id, status)
		return err
	}
	require.NoError(t, insert("dev_1", "ACTIVE"))
	require.NoError(t, insert("dev_2", "PENDING"))
	assert.Error(t, insert("dev_3", "ACTIVE"), "a second ACTIVE device must be refused")
	assert.Error(t, insert("dev_4", "BOGUS"), "unknown status must be refused")

	// Legacy sessions default to kind LEGACY.
	_, err = pool.ExecContext(ctx, `INSERT INTO sessions (id, user_id, token_hash, expires_at)
		VALUES ('ses_1', 'usr_a', 'h', now() + interval '1 day')`)
	require.NoError(t, err)
	var kind string
	require.NoError(t, pool.QueryRowContext(ctx, `SELECT kind FROM sessions WHERE id = 'ses_1'`).Scan(&kind))
	assert.Equal(t, "LEGACY", kind)
}
