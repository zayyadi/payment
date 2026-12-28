# ADR 0006 — Idempotency-create race via `ON CONFLICT DO NOTHING`

- **Status:** Accepted
- **Date:** 2026-11-22
- **Deciders:** Engineering

## Context

Idempotency for mutating requests has two layers:

1. the API middleware (`internal/platform/idempotency`) replays stored 2xx
   responses for a repeated `Idempotency-Key`, and
2. the domain checks `Store.ByIdempotencyKey` before creating a payment.

The domain check is a lookup followed by an insert — not atomic. Two concurrent
requests with the same key can both miss the lookup and both reach
`SQLStore.Create`, which did a plain `INSERT`. The second insert then fails with
a **raw unique-violation** error, surfacing as a 500 instead of returning the
payment the first request created. `AGENTS.md` rule 4 requires idempotency to be
watertight; a transient 500 on a retry is exactly the failure it forbids.

## Decision

Make the insert itself conflict-safe and give the loser a typed signal:

```sql
INSERT INTO payments (...)
VALUES (...)
ON CONFLICT (idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING
```

- Zero rows affected → return `payments.ErrDuplicatePayment`.
- `Service.create` catches `ErrDuplicatePayment`, re-reads the winner by
  idempotency key, and returns it **without emitting a second event**.
- `Service.Transfer` additionally reverses its own ledger move when it loses the
  race, so the sender is not debited by both requests
  (`TestTransferLostRaceReversesLedgerMove`).

The partial predicate matches the existing unique index
`payments_idempotency_idx (idempotency_key) WHERE idempotency_key IS NOT NULL`,
so rows with a `NULL` key are never deduped (many payments legitimately have no
key).

## Scope: what this does and does not cover

**Covered.** No mutating request produces a raw unique-violation 500, and the
loser of a `Transfer` race returns the winner with no stray debit.

**Not covered (roadmap §2.2).** Idempotency is claimed *after* side effects
(the ledger move, and for withdrawals the PSP payout call). Making the claim
happen before any side effect is the remaining P0 item. Until then, a genuinely
concurrent same-key **withdrawal** could submit a second payout while its payment
row is discarded; same-key withdrawal concurrency should be avoided (the API
middleware makes retries sequential, which the top-of-function check handles).
This is documented on `Service.Withdraw`.

## Consequences

**Positive**

- A lost race is indistinguishable from a replay: the caller gets the original
  payment, and no duplicate side effect (event, further ledger move) occurs.
- No database-specific error-string matching; the typedd `ErrDuplicatePayment`
  flows through `errors.Is`.
- Preserves the existing two-layer model; this just makes the inner layer atomic.

**Negative / costs**

- `Create` now reports a semantic outcome (`ErrDuplicatePayment`) rather than
  "inserted"; callers must handle it. Only `Service.create` calls it.
- Postgres `ON CONFLICT` requires the conflict target to match a unique index; if
  the index changes, the clause must change with it. Covered by the
  schema/migration review.

## Alternatives considered

- **Insert, catch the unique violation, re-select.** Works, but requires matching
  Postgres error codes (`23505`) and is noisier in logs.
- **`SELECT ... FOR UPDATE` on a lock row, then insert.** More moving parts; the
  unique index already provides the atomicity.
- **Rely on the middleware alone.** Insufficient: callers can omit the header or
  race inside the middleware window.

## References

- [`../ROADMAP.md`](../ROADMAP.md) §2.5, §4.2
- `internal/payments/store_pg.go`, `service.go`
- `migrations/0001_init.sql` (`payments_idempotency_idx`)
- Tests: `TestCreateRaceReturnsWinner`,
  `TestTransferLostRaceReversesLedgerMove`
