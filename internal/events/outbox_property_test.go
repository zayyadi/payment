//go:build integration

// Property test for the outbox delivery contract against real PostgreSQL.
package events_test

import (
	"errors"
	"fmt"
	"testing"

	"pgregory.net/rapid"

	"payments/internal/events"
)

// TestPropertyPostgresOutboxAtMostOnce draws random batches of events and random
// delivery outcomes, then asserts the core guarantees: no event is delivered
// twice, and every recorded event ends up either delivered or dead-lettered.
func TestPropertyPostgresOutboxAtMostOnce(t *testing.T) {
	pool, ctx := startPostgres(t)

	rapid.Check(t, func(t *rapid.T) {
		if _, err := pool.ExecContext(ctx, `TRUNCATE outbox_events`); err != nil {
			t.Fatalf("truncate: %v", err)
		}
		ob := events.NewSQLOutbox(pool, events.WithMaxAttempts(1))

		n := rapid.IntRange(0, 8).Draw(t, "events")
		recorded := make(map[string]bool, n)
		for i := 0; i < n; i++ {
			id := fmt.Sprintf("evt_%02d", i)
			recorded[id] = true
			if err := ob.Record(ctx, events.Event{
				ID: id, Topic: "payment.succeeded", AggregateType: "payment", AggregateID: id,
			}); err != nil {
				t.Fatalf("record %s: %v", id, err)
			}
		}

		delivered := map[string]bool{}
		dead := map[string]bool{}
		for round := 0; ; round++ {
			claimed, err := ob.Claim(ctx, 4)
			if errors.Is(err, events.ErrNoEvents) {
				break
			}
			if err != nil {
				t.Fatalf("claim: %v", err)
			}
			for i, e := range claimed {
				if delivered[e.ID] {
					t.Fatalf("event %s claimed after delivery", e.ID)
				}
				if rapid.Bool().Draw(t, fmt.Sprintf("deliver-%d-%d", round, i)) {
					if err := ob.MarkDelivered(ctx, e.ID); err != nil {
						t.Fatalf("mark delivered %s: %v", e.ID, err)
					}
					delivered[e.ID] = true
				} else {
					if err := ob.MarkFailed(ctx, e.ID, errors.New("boom")); err != nil {
						t.Fatalf("mark failed %s: %v", e.ID, err)
					}
					dead[e.ID] = true
				}
			}
			if round > len(recorded)+2 {
				t.Fatal("delivery loop did not converge")
			}
		}

		for id := range recorded {
			if delivered[id] && dead[id] {
				t.Fatalf("event %s both delivered and dead-lettered", id)
			}
			if !delivered[id] && !dead[id] {
				t.Fatalf("event %s neither delivered nor dead-lettered", id)
			}
		}
		for id := range delivered {
			if !recorded[id] {
				t.Fatalf("delivered unknown event %s", id)
			}
		}
	})
}
