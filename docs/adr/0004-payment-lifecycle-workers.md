# ADR 0004 — Payment lifecycle workers and the payout-verify contract

- **Status:** Accepted
- **Date:** 2026-11-22
- **Deciders:** Engineering

## Context

Two kinds of payment are intentionally left non-terminal by the request path:

1. A **top-up** whose PSP charge returned an indeterminate outcome goes to
   `AWAITING_CONFIRMATION`. `Service.VerifyCharge` could resolve it, but nothing
   called it on a schedule — a payment only settled if a webhook happened to
   arrive. That violates the PRD's "unknown outcome is first-class" requirement
   (G6 / F-2) in practice.
2. A **withdrawal** accepted by the PSP stays `PENDING` forever. Nothing
   transitioned it to `SUCCEEDED` or emitted `withdrawal.settled`, and a late PSP
   failure left the hold in place.

`AGENTS.md` golden rule 3 is explicit: never guess a PSP outcome on timeout or
5xx — transition to `AWAITING_CONFIRMATION` and let an inquiry worker resolve it.

## Decision

Add background workers and the PSP surface they need.

**PSP contract.** `psp.Client` gains `VerifyTransfer(ctx, reference)
(TransferResult, error)`; the Paystack client implements it as
`GET /transfer/verify/{reference}`. It is the payout counterpart to `Verify`.

**Store queries.** `payments.Store` gains:

- `ListAwaitingConfirmation(ctx, olderThan, limit)` — top-ups in
  `AWAITING_CONFIRMATION` older than a cutoff;
- `ListUnsettledWithdrawals(ctx, olderThan, limit)` — withdrawals in `PENDING`
  or `AWAITING_CONFIRMATION` older than a cutoff.

Both return oldest-first and are bounded by `limit`.

**Service.** `Service.SettleWithdrawal` asks `VerifyTransfer` for the true
status:

- success → `SUCCEEDED`, emit `withdrawal.settled` (the hold already moved
  wallet → settlement, so no further ledger move);
- failure → `ReverseByReference(hold)`, `FAILED`, emit `payment.failed`.

`Service.Resolve` is a kind-dispatching entry point: `TOPUP → VerifyCharge`,
`WITHDRAWAL → SettleWithdrawal`. The webhook and both workers call it, so the
charge and payout paths share one resolution point.

**Workers.** `InquiryWorker` and `SettlementWorker` (`internal/payments/worker.go`)
each expose `Run(ctx)` (ticker loop) and `Tick(ctx)` (one pass, for tests). They
are started in `cmd/server/main.go` on the signal-aware context.

## Consequences

**Positive**

- In-flight money always converges, webhook or not. Both resolution methods are
  idempotent: terminal payments are returned unchanged and an indeterminate
  verify is retried next cycle, so repeated ticks never double-credit.
- The webhook becomes a pure signal — it calls `Resolve`, which asks the PSP for
  the authoritative status; a forged or replayed body cannot move money.
- `Tick` being exported makes the loops deterministic in tests (no sleeping).

**Negative / costs**

- Extra polling load on Paystack, bounded by the `minAge` cutoff and batch size.
- The workers are in-process; a crash between "PSP says success" and
  "`store.Update`" is safe because the next tick re-verifies and re-applies
  idempotently. At-least-once is the intended guarantee.
- No metrics yet for backlog/age (roadmap P2).

## Alternatives considered

- **Webhook-only resolution.** Rejected: webhooks are best-effort, and the PRD
  requires resolution independent of delivery.
- **Combine both flows into one "poller" with a single queue.** A single
  `payments.Store`-backed loop per concern keeps the queries and the log lines
  unambiguous; the shared `Resolve` dispatcher already removes the duplication.
- **Settle the withdrawal inside the request path by blocking on the payout.**
  Rejected: bank transfers are slow and the API is async by contract (202).

## References

- [`../ROADMAP.md`](../ROADMAP.md) §2.3, §2.4
- `internal/payments/worker.go`, `service.go`, `store_pg.go`
- `internal/payments/psp/psp.go`, `psp/paystack.go`
- `cmd/server/main.go`
- Tests: `TestResolveDispatchesWithdrawalToTransferVerify`,
  `TestSettleWithdrawalFailureReversesHold`,
  `TestInquiryWorkerResolvesAwaitingTopUp`
