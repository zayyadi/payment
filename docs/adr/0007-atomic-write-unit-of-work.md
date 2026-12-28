# ADR 0007 — Atomic payment + ledger + outbox write via a UnitOfWork seam

- **Status:** Accepted
- **Date:** 2026-11-27
- **Deciders:** Engineering

## Context

`AGENTS.md` golden rule #5 requires events to be written to `outbox_events` in
the **same Postgres transaction** as the business write. Before this change the
payment service wrote the payment row (`Store.Create`/`Update`), the ledger
movement (`Ledger.Transfer*`) and the outbox row (`events.Recorder.Record`) as
three independent statements. A crash between them could:

- persist a payment row with no event (consumers never learn about it),
- post a ledger movement with no payment row (money moves, no record), or
- credit a top-up and then lose the success event.

`events.RecordWith(ctx, exec, e)` already accepted any `Execer` (`*sql.DB` **or**
`*sql.Tx`), but nothing wired the pieces into one transaction. This was the last
open P0 item (roadmap §2.2).

## Decision

Introduce a small transaction seam in `internal/platform/db`:

```go
type Querier interface { ExecContext / QueryContext / QueryRowContext / PrepareContext }

type UnitOfWork interface {
    WithinTx(ctx context.Context, fn func(ctx context.Context, q Querier) error) error
}

type SQLDB struct{ Pool *sql.DB } // *sql.DB adapter; commits on nil, rolls back on error
```

- The **SQL stores** gained transaction-aware variants that take a `Querier`:
  `ledger.SQLStore.AppendTransactionGuardedTx` / `AppendTransactionTx` /
  `TransactionByReferenceTx`, and `payments.SQLStore.CreateTx` / `UpdateTx`.
  The existing methods now delegate to these, so there is one SQL path.
- `Ledger` gained `TransferGuardedTx`, `TransferTx`, `ReverseTx`,
  `ReverseByReferenceTx`. These type-assert the backing store to an unexported
  `txStore` and return `ErrTxUnsupported` for the in-memory store.
- `payments.Service` gained a `WithUnitOfWork` option. `Service` writes the
  payment row + ledger movement + outbox event inside `WithinTx`; when no
  `UnitOfWork` is wired (in-memory tests) it runs the same closure directly and
  falls back to the previous per-statement behaviour.
- `cmd/server/main.go` wires `db.SQLDB{Pool: database}`.

`WithinTx` hands the closure a `Querier`, not a typed `*sql.Tx`, so the ledger,
payment and outbox stores can all enlist without importing each other.

### Ordering inside the transaction

For `Transfer`, the guarded debit, the payment insert and the event commit
together. If the insert loses the idempotency-key race, `ON CONFLICT DO NOTHING`
reports `ErrDuplicatePayment`, the closure returns it, and **the whole
transaction rolls back** — undoing the debit. The service then re-reads the
winner outside the transaction. This replaces the old "post, then compensate
with a reversal" dance for the SQL path; the in-memory (no-transaction) path
keeps the explicit reversal.

## Consequences

**Positive**

- All three writes commit or none do (roadmap §2.2 acceptance). Covered by
  `TestPostgresAtomicWriteRollsBackAllRows` (a `UnitOfWork` that force-rolls
  back after the writes) and `TestPostgresAtomicWriteCommitsAllRows`.
- A top-up that loses the idempotency race can no longer double-credit the
  wallet: the credit is inside the same rolled-back transaction.
- Event insert errors are now returned, not swallowed (`recordEvent` replaces
  the old best-effort `emit`), satisfying golden rule #6.
- The `Querier` seam is store-agnostic; adding a new participant is mechanical.

**Negative / costs**

- Two code paths exist: transactional (production) and direct (tests). The
  helpers (`withinTx`, `moveGuarded`, `insertPayment`, …) keep the operation
  logic single-sourced; only the dispatch on `q == nil` differs.
- `Create`/`Update` and the ledger append methods now delegate through a new
  indirection, so a stack trace is one frame deeper.
- Unit tests cannot prove rollback with the in-memory store (it has no
  transaction); the real proof lives in the `integration`-tagged suite.

## Scope and follow-ups

**Covered:** the payment row, ledger movement and outbox event for transfers,
top-up success/failure/indeterminate, charge verification, withdrawal
settlement, and the withdrawal rejection reversal.

**Not covered (separate follow-up):** `Withdraw` still holds the funds and calls
the PSP *before* creating the payment row, because the PSP round-trip cannot sit
inside a database transaction. A concurrent same-key withdrawal can therefore
submit a payout whose payment row is later discarded. Claiming the idempotency
key before any side effect needs a recovery path for a committed hold whose PSP
call never happened, and is tracked on `Service.Withdraw` and in the roadmap.

## Alternatives considered

- **One combined SQL method on the payments store that also writes ledger and
  outbox tables.** Rejected: it would make `payments` own the ledger and event
  schemas, violating the package boundaries in `AGENTS.md` §3.
- **`sql.Tx` threaded through every interface.** Rejected: it leaks the driver
  type into `ledger`/`payments` and makes the in-memory stores impossible to
  implement. A narrow `Querier` keeps the seam.
- **Claim-first (insert payment before the ledger move) for every flow.**
  Rejected for this change: it introduces an orphaned `INITIATED`-row recovery
  problem and a second transaction; the single-transaction version is simpler and
  strictly safer for the synchronous paths.

## References

- [`../ROADMAP.md`](../ROADMAP.md) §2.2, §4.3
- [`../ARCHITECTURE.md`](../ARCHITECTURE.md) §5
- `internal/platform/db/uow.go`
- `internal/ledger/{ledger,store_pg}.go`
- `internal/payments/{service,store_pg}.go`
- Tests: `TestServiceUsesUnitOfWork`, `TestServicePropagatesUnitOfWorkFailure`,
  `TestPostgresAtomicWriteRollsBackAllRows`,
  `TestPostgresAtomicWriteCommitsAllRows`