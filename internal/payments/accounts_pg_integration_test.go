//go:build integration

package payments_test

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"payments/internal/payments"
)

// TestPostgresAccountResolverStable proves the resolver returns a stable wallet
// and settlement account and creates exactly one row per (owner, code).
func TestPostgresAccountResolverStable(t *testing.T) {
	pool, ctx := startPostgres(t)
	resolver := payments.NewSQLAccountResolver(pool)

	w1, err := resolver.UserWallet(ctx, "alice")
	require.NoError(t, err)
	w2, err := resolver.UserWallet(ctx, "alice")
	require.NoError(t, err)
	assert.Equal(t, w1, w2, "wallet id is stable across calls")

	s1, err := resolver.PSPSettlement(ctx)
	require.NoError(t, err)
	s2, err := resolver.PSPSettlement(ctx)
	require.NoError(t, err)
	assert.Equal(t, s1, s2, "settlement id is stable")
	assert.NotEqual(t, w1, s1, "wallet and settlement are distinct accounts")

	var wallets int
	require.NoError(t, pool.QueryRowContext(ctx,
		`SELECT count(*) FROM ledger_accounts
		 WHERE owner_type = 'user' AND owner_id = 'alice' AND code = 'USER_WALLET'`).Scan(&wallets))
	assert.Equal(t, 1, wallets, "exactly one wallet account row")
}

// TestPostgresAccountResolverConcurrent proves the ensure path is race-safe: many
// concurrent resolutions of the same user all converge on one account row.
func TestPostgresAccountResolverConcurrent(t *testing.T) {
	pool, ctx := startPostgres(t)
	resolver := payments.NewSQLAccountResolver(pool)

	const n = 20
	ids := make([]string, n)
	errs := make([]error, n)

	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			ids[i], errs[i] = resolver.UserWallet(ctx, "carol")
		}(i)
	}
	close(start)
	wg.Wait()

	for _, err := range errs {
		require.NoError(t, err)
	}
	for i := 1; i < n; i++ {
		assert.Equal(t, ids[0], ids[i], "all callers see the same wallet")
	}

	var count int
	require.NoError(t, pool.QueryRowContext(ctx,
		`SELECT count(*) FROM ledger_accounts WHERE owner_type = 'user' AND owner_id = 'carol'`).Scan(&count))
	assert.Equal(t, 1, count, "concurrent ensures create exactly one row")
}
