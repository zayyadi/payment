//go:build integration

// Integration tests for the outbox against real PostgreSQL.
package events_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"payments/internal/events"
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

func ids(evs []events.Event) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.ID
	}
	return out
}

// TestPostgresOutboxOrderingDeadLetterAndPurge covers deterministic ordering
// (created_at, then id), dead-lettering after the attempt cap, stats and
// retention.
func TestPostgresOutboxOrderingDeadLetterAndPurge(t *testing.T) {
	pool, ctx := startPostgres(t)
	ob := events.NewSQLOutbox(pool,
		events.WithMaxAttempts(2),
		events.WithClaimTimeout(100*time.Millisecond),
	)

	base := time.Now().UTC().Add(-time.Minute)
	record := func(id string, at time.Time) {
		t.Helper()
		require.NoError(t, ob.Record(ctx, events.Event{
			ID: id, Topic: "payment.succeeded", AggregateType: "payment", AggregateID: id, CreatedAt: at,
		}))
	}
	// evt_z and evt_m share a timestamp to prove the id tie-breaker.
	record("evt_b", base)
	record("evt_a", base.Add(time.Second))
	record("evt_c", base.Add(2*time.Second))
	record("evt_z", base.Add(3*time.Second))
	record("evt_m", base.Add(3*time.Second))

	claimed, err := ob.Claim(ctx, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"evt_b", "evt_a", "evt_c", "evt_m", "evt_z"}, ids(claimed),
		"ordered by created_at, then id")

	// Fail evt_b twice: the second failure dead-letters it.
	require.NoError(t, ob.MarkFailed(ctx, "evt_b", errors.New("handler boom")))
	require.NoError(t, ob.MarkFailed(ctx, "evt_b", errors.New("handler boom")))

	st, err := ob.Stats(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 1, st.DeadLettered)
	assert.EqualValues(t, 4, st.Pending, "dead-lettered event is not pending")

	// A dead-lettered event is never claimed again. Let the other claims age past
	// the visibility timeout first.
	time.Sleep(150 * time.Millisecond)
	again, err := ob.Claim(ctx, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"evt_a", "evt_c", "evt_m", "evt_z"}, ids(again))

	// Retention removes delivered events.
	require.NoError(t, ob.MarkDelivered(ctx, "evt_a"))
	n, err := ob.PurgeDelivered(ctx, time.Now().Add(time.Hour))
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
}

// TestPostgresOutboxClaimConcurrent proves concurrent pollers never claim the
// same event: the persisted claim (claimed_at) plus FOR UPDATE SKIP LOCKED makes
// the union of claims disjoint and complete.
func TestPostgresOutboxClaimConcurrent(t *testing.T) {
	pool, ctx := startPostgres(t)
	ob := events.NewSQLOutbox(pool)

	const total = 40
	for i := 0; i < total; i++ {
		require.NoError(t, ob.Record(ctx, events.Event{
			ID: fmt.Sprintf("evt_%03d", i), Topic: "payment.succeeded",
			AggregateType: "payment", AggregateID: "x",
		}))
	}

	var (
		mu   sync.Mutex
		seen = map[string]int{}
		wg   sync.WaitGroup
	)
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			claimed, err := ob.Claim(ctx, total)
			if errors.Is(err, events.ErrNoEvents) {
				return
			}
			if err != nil {
				t.Errorf("claim: %v", err)
				return
			}
			mu.Lock()
			for _, e := range claimed {
				seen[e.ID]++
			}
			mu.Unlock()
		}()
	}
	wg.Wait()

	assert.Len(t, seen, total, "every event is claimed exactly once across pollers")
	for id, count := range seen {
		assert.Equal(t, 1, count, "event %s was claimed %d times", id, count)
	}
}
