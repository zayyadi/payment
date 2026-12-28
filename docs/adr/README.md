# Architecture Decision Records

Short records of the decisions that shaped this system: the context, the choice,
and the trade-offs. New decisions get the next zero-padded number; accepted ADRs
are not edited (supersede with a new one).

| ADR | Decision | Status |
|---|---|---|
| [0001](./0001-adopt-approved-dependencies.md) | Adopt the approved testing & platform dependencies | Accepted |
| [0002](./0002-chi-router.md) | Use chi for HTTP routing | Accepted |
| [0003](./0003-atomic-guarded-debit.md) | Atomic guarded debit (`SELECT ... FOR UPDATE`) | Accepted |
| [0004](./0004-payment-lifecycle-workers.md) | Payment lifecycle workers and the payout-verify contract | Accepted |
| [0005](./0005-ledger-invariant-checker.md) | Continuous ledger invariant checker | Accepted |
| [0006](./0006-idempotency-create-race.md) | Idempotency-create race via `ON CONFLICT DO NOTHING` | Accepted |
| [0007](./0007-atomic-write-unit-of-work.md) | Atomic payment + ledger + outbox write via a UnitOfWork seam | Accepted |
| [0008](./0008-authentication-sessions.md) | Auth: Argon2id passwords and server-side bearer sessions | Accepted |
| [0009](./0009-kyc-tiers-and-provider.md) | KYC tiers, provider seam, and the money-movement gate | Accepted |
| [0010](./0010-admin-and-audit-log.md) | Admin operations and a hash-chained audit log | Accepted |
| [0011](./0011-reconciliation.md) | Reconciliation: settlement vs ledger, auto-resolve, exceptions | Accepted |
| [0012](./0012-observability.md) | Observability: Prometheus metrics and OpenTelemetry tracing | Accepted |
| [0013](./0013-outbox-claim-visibility.md) | Outbox claims with a persisted visibility timeout | Accepted |
| [0014](./0014-totp-encryption-at-rest.md) | Encrypt admin TOTP secrets at rest | Accepted |
| [0015](./0015-totp-key-rotation.md) | TOTP encryption key rotation | Accepted |
| [0015](./0015-sessions-and-device-binding.md) | Sessions and device binding for the mobile app | Accepted |
| [0016](./0016-signed-approval-and-pin.md) | Signed payment approval and the transaction PIN | Accepted |

## When an ADR is required

Per [`../../AGENTS.md`](../../AGENTS.md) §5.4, stop and write an ADR before
changing a ledger invariant, adding a payment state/transition, adding an
external dependency, changing the API or event schema in a breaking way, or any
other decision a reviewer would want justified. Small, pattern-following changes
do not need one.
