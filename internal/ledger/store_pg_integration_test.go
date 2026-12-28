//go:build integration

// Integration tests that need a real PostgreSQL. They are excluded from the
// default `go test ./...` run by the `integration` build tag and are run with
// `make test-integration` (or `go test -tags=integration ./...`).
//
// The container engine is chosen by testcontainers: Docker by default, or
// Podman when DOCKER_HOST points at the podman socket. See docs/OPERATIONS.md
// §"Integration tests (Podman)".
package ledger_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"payments/internal/ledger"
	"payments/internal/platform/db"
)

// startPostgres boots an ephemeral PostgreSQL, applies the embedded migrations,
// and returns the open pool plus a helper to seed ledger accounts. The container
// is torn down automatically at test end.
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

// seedAccount inserts a ledger_accounts row. ledger_entries has a foreign key to
// ledger_accounts, so accounts must exist before any entry references them.
func seedAccount(t *testing.T, ctx context.Context, pool *sql.DB, id string) {
	t.Helper()
	_, err := pool.ExecContext(ctx,
		`INSERT INTO ledger_accounts (id, owner_type, owner_id, code, currency)
		 VALUES ($1, 'user', $1, 'USER_WALLET', 'NGN')`, id)
	require.NoError(t, err, "seed account %s", id)
}

// TestPostgresLedgerRoundTrip exercises the durable ledger end to end: post a
// transfer, assert derived balances, reverse it, and prove the store is
// append-only (rows are added, never edited).
func TestPostgresLedgerRoundTrip(t *testing.T) {
	pool, ctx := startPostgres(t)
	seedAccount(t, ctx, pool, "acct_alice")
	seedAccount(t, ctx, pool, "acct_bob")

	books := ledger.New(ledger.NewSQLStore(pool))

	txn, err := books.Transfer(ctx, "acct_alice", "acct_bob", 2500, "p2p-it-1")
	require.NoError(t, err)

	alice, err := books.Balance(ctx, "acct_alice")
	require.NoError(t, err)
	bob, err := books.Balance(ctx, "acct_bob")
	require.NoError(t, err)
	assert.EqualValues(t, -2500, alice, "alice is debited")
	assert.EqualValues(t, 2500, bob, "bob is credited")

	// Reverse: a NEW transaction that references the original.
	_, err = books.Reverse(ctx, txn, "p2p-it-1-reversal")
	require.NoError(t, err)

	var reversalOf sql.NullString
	require.NoError(t, pool.QueryRowContext(ctx,
		`SELECT reversal_of FROM ledger_transactions WHERE reference = $1`,
		"p2p-it-1-reversal",
	).Scan(&reversalOf))
	require.True(t, reversalOf.Valid, "reversal must set reversal_of")
	assert.Equal(t, txn.ID, reversalOf.String)

	alice, err = books.Balance(ctx, "acct_alice")
	require.NoError(t, err)
	bob, err = books.Balance(ctx, "acct_bob")
	require.NoError(t, err)
	assert.EqualValues(t, 0, alice, "reversal restores alice")
	assert.EqualValues(t, 0, bob, "reversal restores bob")

	// Append-only: two transactions, four entries, nothing mutated.
	var txns, entries int
	require.NoError(t, pool.QueryRowContext(ctx, `SELECT count(*) FROM ledger_transactions`).Scan(&txns))
	require.NoError(t, pool.QueryRowContext(ctx, `SELECT count(*) FROM ledger_entries`).Scan(&entries))
	assert.Equal(t, 2, txns)
	assert.Equal(t, 4, entries)
}

// TestPostgresUnbalancedRejectedAtWriteTime checks that an unbalanced
// transaction never reaches the database: the core validates it first, so no
// partial rows are written.
func TestPostgresUnbalancedRejectedAtWriteTime(t *testing.T) {
	pool, ctx := startPostgres(t)
	seedAccount(t, ctx, pool, "acct_a")
	seedAccount(t, ctx, pool, "acct_b")

	books := ledger.New(ledger.NewSQLStore(pool))

	err := books.Post(ctx, &ledger.Transaction{
		Reference: "bad-1",
		Entries: []ledger.Entry{
			{AccountID: "acct_a", Direction: ledger.Debit, Amount: 100},
			{AccountID: "acct_b", Direction: ledger.Credit, Amount: 90},
		},
	})
	require.ErrorIs(t, err, ledger.ErrUnbalanced)

	var txns int
	require.NoError(t, pool.QueryRowContext(ctx, `SELECT count(*) FROM ledger_transactions`).Scan(&txns))
	assert.Equal(t, 0, txns, "rejected transaction must not be persisted")
}

// TestPostgresStatementPagination walks a statement with a cursor and proves
// pages neither overlap nor skip entries.
func TestPostgresStatementPagination(t *testing.T) {
	pool, ctx := startPostgres(t)
	seedAccount(t, ctx, pool, "acct_stmt_alice")
	seedAccount(t, ctx, pool, "acct_stmt_bob")

	store := ledger.NewSQLStore(pool)
	books := ledger.New(store)
	for i := 0; i < 5; i++ {
		_, err := books.Transfer(ctx, "acct_stmt_alice", "acct_stmt_bob", 100, "stmt-ref-"+string(rune('a'+i)))
		require.NoError(t, err)
	}

	from := time.Now().UTC().Add(-time.Hour)
	to := time.Now().UTC().Add(time.Hour)
	var refs []string
	var afterID int64
	for pages := 0; pages < 10; pages++ {
		lines, hasMore, err := store.StatementPage(ctx, "acct_stmt_alice", from, to, afterID, 2)
		require.NoError(t, err)
		for _, l := range lines {
			refs = append(refs, l.Reference)
		}
		if !hasMore {
			break
		}
		require.NotEmpty(t, lines)
		afterID = lines[len(lines)-1].EntryID
	}
	require.Len(t, refs, 5, "all five debits returned exactly once")
	for i := 1; i < len(refs); i++ {
		require.NotEqual(t, refs[i-1], refs[i])
	}
}

// TestPostgresMigrateIsIdempotent re-runs Migrate and asserts it is safe to
// apply twice (the server calls it on every start).
func TestPostgresMigrateIsIdempotent(t *testing.T) {
	pool, ctx := startPostgres(t)
	require.NoError(t, db.Migrate(ctx, pool))

	var applied int
	require.NoError(t, pool.QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&applied))
	require.Positive(t, applied)
}
