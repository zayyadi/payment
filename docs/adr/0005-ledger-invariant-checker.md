# ADR 0005 — Continuous ledger invariant checker

- **Status:** Accepted
- **Date:** 2026-11-22
- **Deciders:** Engineering

## Context

The ledger enforces "balanced" at write time (`Transaction.Validate` rejects
`Σ debit ≠ Σ credit`, and a deferred commit-time check is the safety net). But
nothing re-verified the *persisted* data after the fact. A migration bug, a
manual `UPDATE` (which golden rule 1 forbids), or a code defect could leave
drift that no request path would notice. PRD N-6 requires continuous invariant
checking; `AGENTS.md` §6 calls `invariants.go` a critical path.

## Decision

Add `internal/ledger/check.go` with a small, optional read surface:

```go
type IntegrityReader interface {
    UnbalancedTransactions(ctx, limit) ([]UnbalancedTransaction, error)
    LedgerTotals(ctx) (LedgerTotals, error)
}
```

Both `MemoryStore` and `SQLStore` implement it (the SQL side with a
`GROUP BY ... HAVING` over entries, and counts + signed net). `Checker.Check(ctx)`
produces an `IntegrityReport`:

- `UNBALANCED_TRANSACTION` for any transaction whose debits ≠ credits;
- `NONZERO_NET_POSITION` when the whole-ledger signed sum is not zero.

`Checker.Run(ctx)` ticks every 5 minutes, logs a violation at ERROR with
per-violation detail, and a clean pass at DEBUG (to keep noise down).
`cmd/server/main.go` starts it on the signal-aware context.

The interface is deliberately separate from `Store` so the checker is optional
and the stores stay minimal.

## Consequences

**Positive**

- Drift is detected automatically and logged with the offending transaction
  id/reference and imbalance, giving an investigator a starting point.
- The read surface is tiny and testable: a fake reader drives the drift-path test
  without a database.
- The 5-minute cadence is the PRD's; it is configurable via
  `INTEGRITY_CHECK_INTERVAL`.

**Negative / costs**

- A full-ledger pass is a `SUM` over `ledger_entries`. At v1 volumes that is
  cheap; at large volume the query should move to a sampled or incremental form.
  Noted as a scaling item.
- Detection only today — no metric/alert sink yet (roadmap P2 adds Prometheus).
  ERROR logs are the current alerting surface.

## Alternatives considered

- **A DB trigger that raises on imbalance.** A per-statement trigger cannot see
  the whole transaction cheaply and would reject legitimate mid-statement states;
  the deferred constraint already covers write-time. The checker is for
  *post-hoc* verification.
- **Trust `Validate` and skip the DB check.** Misses exactly the cases the
  checker exists for (external mutation, corruption).

## References

- [`../ROADMAP.md`](../ROADMAP.md) §2.6, §4.4
- `internal/ledger/check.go`, `store_mem.go`, `store_pg.go`
- `cmd/server/main.go`
- Tests: `TestIntegrityCheckerHealthy`, `TestIntegrityCheckerDetectsDrift`
