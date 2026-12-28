# ADR 0011 — Reconciliation: settlement vs ledger, auto-resolve, exceptions

- **Status:** Accepted
- **Date:** 2026-12-12
- **Deciders:** Engineering

## Context

PRD F-9 / US-7 requires a nightly job that matches Paystack settlement against our
ledger, auto-resolves status mismatches, and flags amount mismatches for humans.
The `recon` package had matching types and a `Run`, but `STATUS_MISMATCH` was
never produced, and there was no source, SQL store, scheduler, or admin view.

## Decision

### Sources: CSV file or Paystack settlement API

`SettlementSource` has two implementations:

- `FileSettlementSource` reads a CSV export (`reference,amount,status,settled_at`)
  — deterministic, testable, and usable for manual uploads.
- `PaystackSettlementClient` calls the settlement API. Its endpoint/response shape
  is documented in code as needing validation against Paystack's sandbox; the CSV
  source is the safe default (`RECON_SETTLEMENT_FILE` wins over the API).

### Match on our reference; only PSP-relevant kinds

We pass our payment `reference` to Paystack, so settlement rows join the ledger's
`payments` by `reference`. Only `TOPUP` and `WITHDRAWAL` are read: internal
transfers have no settlement leg and would otherwise all appear as
`MISSING_IN_SETTLEMENT`.

The ledger window is `[date, date + 24h)`; the job reconciles the previous **WAT**
calendar day (`startOfDayWAT(now) - 24h`).

### Classification and auto-resolution

For each settlement row:

1. Not in the ledger → `MISSING_IN_LEDGER`.
2. Amount differs → `AMOUNT_MISMATCH` (human review).
3. Canonical status differs → **auto-resolve**: call `Service.Resolve` (which asks
   the PSP for the authoritative status). If it succeeds, count `AutoResolved` and
   do not persist; if it fails, record `STATUS_MISMATCH`.
4. Otherwise → matched.

Any ledger row left over → `MISSING_IN_SETTLEMENT`. Exceptions are persisted in
`recon_exceptions` with status `OPEN` and listed at
`GET /v1/admin/recon/exceptions`.

`canonicalStatus` normalises PSP strings and payment states so
`success`/`SUCCEEDED`/`completed` compare equal, and `initiated`/`pending`/
`awaiting_confirmation` map to `PENDING`.

## Consequences

**Positive**

- Every settlement row is accounted for: matched, auto-resolved, or an exception.
- Auto-resolution reuses the existing `Service.Resolve` path, so it never guesses
  a PSP outcome — it asks the PSP.
- The CSV source makes reconciliation runnable and testable without Paystack.
- Exceptions are visible to ops through the admin API.

**Negative / costs**

- The Paystack settlement adapter is unvalidated; until it is checked against a
  sandbox, production should use a settlement file.
- No backfill/retry for a missed day, no manual run endpoint, no run-to-run
  dedupe, and no exception resolve workflow yet — all follow-ups.
- Auto-resolution re-uses `Resolve`, which for an already-terminal payment is a
  no-op; a genuinely divergent terminal state still becomes an exception.

## Alternatives considered

- **Match by PSP provider reference (`provider_ref`).** Rejected: our reference is
  what we control and is always present; provider refs are backend-specific.
- **Include all payment kinds.** Rejected: transfers never settle at the PSP.
- **Auto-resolve amount mismatches too.** Rejected: an amount difference is a real
  money discrepancy and needs a human.
- **Run in-process at a fixed wall-clock hour.** Deferred: a 24h ticker
  reconciling the previous WAT day is simpler; the `triggers` scheduler can take
  it over later.

## References

- [`../ROADMAP.md`](../ROADMAP.md) §3.3
- [`../API.md`](../API.md) — admin recon exceptions
- `internal/recon/{recon,source_file,source_paystack,store_pg,job}.go`
- `internal/admin/admin.go`, `internal/api/admin.go`
- `cmd/server/main.go` (`reconResolver`)