# ADR 0009 — KYC tiers, provider seam, and the money-movement gate

- **Status:** Accepted
- **Date:** 2026-12-11
- **Deciders:** Engineering

## Context

PRD F-1 requires BVN/NIN verification, wallet limits by KYC tier (₦50k / ₦500k /
₦5M daily), and "unverified users can receive P2P but cannot top up or withdraw
beyond ₦0". PRD F-8 requires a wallet-freeze check before debits. The `users`
table already carried `kyc_tier` and `kyc_status`, and `wallets.status` exists, but
nothing enforced either and there was no verification flow.

Two design questions had to be settled: how tiers map to checks, and how
enforcement plugs into the payment service without coupling it to KYC.

## Decision

### Verification behind a `Provider` seam

`kyc.Provider` has `Name()` and `Verify(ctx, VerifyRequest) (VerifyResult, error)`
and is implemented by:

- `SmileIDClient` — production adapter (HMAC-signed Enhanced KYC call).
- `FakeProvider` — deterministic dev/test provider (rejects all-zero numbers).

The provider is chosen by `KYC_PROVIDER` (`fake` default in development). This
keeps the domain testable and lets Smile ID's contract evolve independently. The
Smile ID request path/signature/`ResultCode` mapping must be validated against
their sandbox before production; the adapter documents this.

### Tier mapping

- One document verified (BVN **or** NIN) → **Tier 1** (₦50k/day).
- BVN **and** NIN verified → **Tier 2** (₦500k/day).
- **Tier 3** (₦5M/day) is an administrative upgrade and is never auto-granted.
- Tier never downgrades on a later submission; a failed check on an unverified
  user sets `REJECTED` (tier 0).

### Enforcement via a consumer-side `Gate`

`payments` defines a narrow `Gate` interface:

```go
type Gate interface {
    Authorize(ctx, userID string, kind Kind, amount int64) error
}
```

`kyc.Gate` implements it, checking, in order:

1. wallet status (`wallets.status`; `FROZEN` → `ErrWalletFrozen`),
2. tier (`Tier 0` → `ErrKYCRequired`),
3. `DailyUsage(user, since 00:00 WAT) + amount > Tier.DailyLimit()` →
   `ErrLimitExceeded`.

`Service.Transfer`/`TopUp`/`Withdraw` call `authorize` right after the
idempotency check (replays are not re-gated) and before any money moves. `payments`
depends only on its own interface, satisfying AGENTS.md §4.1 (interfaces at the
consumer). The gate is optional (`WithGate`); nil disables it for tests.

`Store.DailyUsage` sums the user's non-failed top-ups, transfers and withdrawals
created today; failed and reversed payments do not consume the limit.

### No raw PII

A submission stores a `kyc_verifications` row with `id_last4`, the provider
reference, outcome and tier — never the full BVN/NIN (AGENTS.md §4.4/§9).

## Consequences

**Positive**

- Unverified users are blocked from outbound money (`kyc_required`), the daily
  limit is enforced, and frozen wallets cannot be debited — the three PRD rules.
- `payments` stays independent of the verification provider; the gate is a seam
  that can be swapped or extended (per-transaction limits, velocity checks).
- Sensitive identifiers never enter the database.

**Negative / costs**

- The daily limit is a **pre-check**, not a serialized counter: concurrent
  requests can each observe a stale `DailyUsage` and collectively exceed the
  limit. Closing that needs a per-user daily counter row locked in the same
  transaction as the payment — a follow-up, like the overdraft guard but for a
  windowed budget.
- `DailyUsage` is an aggregate query on `payments` per authorized request; the
  `payments` table is indexed by state, and a `(user_id, created_at)` index may be
  warranted at scale.
- Tier 3 and freeze are data-level until the admin API (roadmap §3.5) exists.

## Alternatives considered

- **Enforce limits inside each SQL store transaction.** Rejected: it would couple
  the ledger/payments stores to KYC policy. The gate keeps policy out of the
  money primitives.
- **A `kyc` flag on the payment request.** Rejected: policy must be server-side.
- **Auto-granting Tier 3 on BVN+NIN.** Rejected: Tier 3 is a higher-risk limit
  requiring human review.
- **Store the raw BVN/NIN.** Rejected: unnecessary PII exposure.

## References

- [`../ROADMAP.md`](../ROADMAP.md) §3.1, §3.5
- [`../API.md`](../API.md) — `POST /v1/kyc`
- `internal/kyc/` (`kyc.go`, `service.go`, `gate.go`, `fake.go`, `smileid.go`,
  `store_pg.go`)
- `internal/payments/{service,store,store_pg}.go`
- `migrations/0004_kyc_verifications.sql`