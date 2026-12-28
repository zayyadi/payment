# ADR 0013 — Outbox claims with a persisted visibility timeout

- **Status:** Accepted
- **Date:** 2026-12-12
- **Deciders:** Engineering

## Context

`SQLOutbox.Claim` opened a transaction, selected pending rows with
`FOR UPDATE SKIP LOCKED`, and **committed immediately** (releasing the row locks)
before the poller handled them. `SKIP LOCKED` only prevents overlap while the
claim transaction is open. Once it commits, the rows are unlocked and still
undelivered, so a second poller running shortly after could claim and deliver the
same events — a double delivery. The integration test for concurrent `Claim`
surfaced this.

At-least-once delivery tolerates duplicates *if consumers are idempotent*, but the
outbox should not manufacture them, and the roadmap (§4.3) explicitly asked for
`Claim` coverage under concurrency.

## Decision

Make the claim a **persisted state change** with a visibility timeout:

```sql
UPDATE outbox_events AS o
SET claimed_at = now()
FROM (
    SELECT id FROM outbox_events
    WHERE delivered_at IS NULL
      AND dead_lettered_at IS NULL
      AND available_at <= now()
      AND (claimed_at IS NULL OR claimed_at < now() - ($2 * interval '1 second'))
    ORDER BY created_at, id
    FOR UPDATE SKIP LOCKED
    LIMIT $1
) AS pick
WHERE o.id = pick.id
RETURNING o.id, o.topic, o.aggregate_type, o.aggregate_id, o.payload, o.attempts, o.created_at
```

- `claimed_at` (migration `0007`) records the claim. A row is only re-claimable
  after the **visibility timeout** (`OUTBOX_CLAIM_TIMEOUT`, default 5 minutes), so
  a poller that crashes mid-delivery does not strand the event.
- `MarkFailed` clears `claimed_at` (and schedules the retry / dead-letters).
  `MarkDelivered` sets `delivered_at`.
- The ordering (`created_at, id`) and `FOR UPDATE SKIP LOCKED` are unchanged, so
  concurrent claims stay disjoint and non-blocking.

## Consequences

**Positive**

- Concurrent claims never return the same event (proven by
  `TestPostgresOutboxClaimConcurrent` and the `TestPropertyPostgresOutboxAtMostOnce`
  property test).
- Crash recovery: an abandoned claim becomes eligible again after the timeout.
- No connection is held across handler execution.

**Negative / costs**

- The timeout must exceed the slowest handler. A handler that runs longer than
  `OUTBOX_CLAIM_TIMEOUT` can be re-claimed and delivered twice; keep the timeout
  comfortably above expected handler latency (5 minutes by default).
- One more column and index on `outbox_events`.
- Delivery is still at-least-once (consumers must remain idempotent); this change
  removes accidental duplicates from the claim, not the delivery guarantee.

## Alternatives considered

- **Hold the claim transaction open across the handler.** Rejected: ties up a DB
  connection for the whole handler and still fails on process crash.
- **Per-event advisory locks.** Rejected: more bookkeeping; a persisted column is
  simpler and observable.
- **A `status` enum column (pending/processing/delivered).** Equivalent; an
  extra state machine for no benefit over `claimed_at`.

## References

- [`../ROADMAP.md`](../ROADMAP.md) §4.3
- `internal/events/outbox.go`, `migrations/0007_outbox_claim.sql`
- Tests: `TestPostgresOutboxClaimConcurrent`,
  `TestPropertyPostgresOutboxAtMostOnce`