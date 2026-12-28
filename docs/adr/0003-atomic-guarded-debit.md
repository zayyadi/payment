# ADR 0003 — Atomic guarded debit (`SELECT ... FOR UPDATE`)

- **Status:** Accepted
- **Date:** 2026-11-22
- **Deciders:** Engineering

## Context

`Service.Transfer` used a read-then-write:

```go
balance, _ := ledger.Balance(from)   // read
if balance < amount { return ErrInsufficientFunds }
ledger.Transfer(from, to, amount)    // write
```

Under concurrency two transfers can both read a sufficient balance and both
post, overdrawing the wallet. PRD F-3 makes "no overdraft under concurrent
transfers" an acceptance criterion, and `AGENTS.md` treats money correctness as
non-negotiable. The wallet balance has no stored column to guard with a
conditional `UPDATE`; it is derived from append-only entries.

## Decision

Push the balance check down into the ledger store, in the same database
transaction that appends the entries.

`ledger.Store` gains:

```go
AppendTransactionGuarded(ctx, t *Transaction, debitAccount string) error
```

`SQLStore` implements it as:

1. `BEGIN`
2. `SELECT id FROM ledger_accounts WHERE id = $1 FOR UPDATE` — lock **only** the
   debit account row.
3. Recompute that account's balance from `ledger_entries`.
4. If `balance - debit < 0`, return `ErrInsufficientFunds` (rolls back).
5. Otherwise insert the transaction's entries and `COMMIT`.

`MemoryStore` implements the same contract under its existing mutex, so tests
exercise identical semantics without a database.

`Ledger.TransferGuarded` wraps the store call; `Service.Transfer` and
`Service.Withdraw` use it and map `ledger.ErrInsufficientFunds` to
`payments.ErrInsufficientFunds` (HTTP 422).

## Consequences

**Positive**

- Concurrent debits on the same account serialise on the row lock; the wallet can
  never go negative. Tested with 10 concurrent transfers against a balance that
  only covers 5.
- Locking only the debit account means a transfer A→B never deadlocks against a
  concurrent B→A: each takes a single lock, and the pair is ordered by which
  transaction reaches the account first.
- The existing `Transfer` (unguarded) is retained for flows that must post
  unconditionally (e.g. PSP settlement credits), keeping the change narrow.

**Negative / costs**

- Hot accounts serialise on the lock. Hold time is one small insert batch, which
  is acceptable at the PRD's target volume; a per-account balance cache would be
  the next step if contention becomes real (and would itself need the same
  guard).
- The guarded path re-reads the balance inside the transaction; the derived
  balance is a `SUM` over the account's entries. Backed by
  `ledger_entries_account_idx (account_id, id)`.

## Alternatives considered

- **Conditional `UPDATE ledger_accounts SET available = available - $2 WHERE
  available >= $2`.** Requires an `available` column to keep in sync — exactly
  the drift-prone state the ledger deliberately avoids.
- **`SERIALIZABLE` isolation with retry.** Correct but pushes retry logic into
  every caller and surfaces serialization failures; a targeted row lock is
  simpler and predictably scoped.
- **Advisory lock keyed by account.** Works, but a row lock on the account is the
  natural fit and shows up in `pg_locks` under the account id.

## References

- [`../ROADMAP.md`](../ROADMAP.md) §2.1, §4.3
- `internal/ledger/ledger.go`, `store.go`, `store_mem.go`, `store_pg.go`
- `internal/payments/service.go`
- Tests: `TestGuardedTransferConcurrentNoOverdraft`,
  `TestTransferConcurrentNoOverdraft`
