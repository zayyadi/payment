# ADR 0010 — Admin operations and a hash-chained audit log

- **Status:** Accepted
- **Date:** 2026-12-11
- **Deciders:** Engineering

## Context

PRD F-8 and US-6 require ops to **freeze a wallet** and **reverse a fraudulent
transaction with a reason**, and N-14 requires every admin action to be logged in
an append-only, hash-chained audit trail. The roadmap (§3.5) also lists a recon
exception view and TOTP; those are deferred.

Two questions had to be settled: how admins authenticate, and how a reversal is
recorded without breaking the ledger invariants.

## Decision

### Admin authentication: `ADMIN_EMAILS` allowlist

> **Amended 2026-12-26: superseded by an `ADMIN_USER_IDS` allowlist.** Emails
> are never verified at registration, so if `ADMIN_EMAILS` listed an address
> nobody had registered yet, anyone could register it and become an admin (and
> even enrol their own TOTP). The gate now matches the caller's server-assigned
> user id against `ADMIN_USER_IDS`; setting `ADMIN_EMAILS` makes startup fail so
> an old config cannot linger. Operators register the admin account, then add
> its id and restart. A role table with two-person control (planned milestone
> M5 of the mobile plan) will replace this allowlist. The original text follows.

After the normal bearer-token check, `requireAdmin` allows the request only if the
caller's email is in the configured `ADMIN_EMAILS` set; otherwise `403`. The
audit actor is the admin's user id. This avoids a new dependency (TOTP) and an
`is_admin` migration, and keeps admin access a deploy-time configuration. An empty
allowlist disables the routes (logged at startup).

### Freeze

`FreezeWallet`/`UnfreezeWallet` write `wallets.status` (`ACTIVE`/`FROZEN`/`CLOSED`).
The KYC gate already checks this before every debit, so a frozen wallet cannot
send, top up or withdraw.

### Reversal

`ReversePayment` runs in one transaction:

1. post the compensating ledger transaction (`Ledger.ReverseByReferenceTx`),
2. set the payment to `REVERSED`,
3. emit `payment.reversed`, and
4. append the `payment.reverse` audit entry.

Only a `SUCCEEDED` top-up or transfer is reversible. A withdrawal whose payout
already left via the PSP cannot be clawed back through the ledger, so it is
rejected with `ErrNotReversible`.

The ledger reversal is **unguarded**: it does not check the balance, so the
books always balance even if the recipient has spent the funds. The wallet may go
negative, which is the PRD F-5 rule for system reversals; the gate blocks further
outbound movement until funds return.

### Hash-chained audit log

Each `audit_log` row stores `prev_hash` and
`hash = sha256(prev | actor | action | reason | target | detail | created_at)`.
Appends take a Postgres **advisory transaction lock** so concurrent admin actions
cannot fork the chain; `created_at` is truncated to microseconds so a hash
recomputed from the stored row matches. `Verify` walks the chain in `id` order and
returns `ErrChainBroken` on any modification, insertion or deletion. `Detail` is
stored as JSON and never contains raw PII.

## Consequences

**Positive**

- Ops can contain fraud (freeze) and correct a transaction (reversal) with a
  full, tamper-evident audit trail.
- Reversal reuses the existing reversal primitive and the `SUCCEEDED → REVERSED`
  edge, so no new state or ledger rule is introduced.
- The audit append can share the reversal transaction (`RecordWith`), so an action
  and its record commit together.

**Negative / costs**

- The email allowlist is coarse: anyone who can register the configured email (or
  compromise that account) is an admin. **TOTP/MFA is required before public
  beta** and is tracked.
- A hash chain detects tampering but is not anchored externally: an actor with
  write access to the whole table could rewrite every hash. Exporting/anchoring
  the head hash (e.g. daily to cold storage) is a follow-up.
- Reversal can drive a wallet negative by design; support tooling must expect it.

## Alternatives considered

- **A shared admin API key (`X-Admin-Key`).** Rejected: a second credential
  scheme, and the audit actor would be a key label rather than a user id.
- **`is_admin` column + bootstrap endpoint.** Rejected for now: more schema and a
  chicken-and-egg for the first admin; the env allowlist is simpler and safer.
- **Per-row signatures instead of a chain.** Rejected: a chain also proves
  ordering and detects deletion, with the same primitive cost.

## References

- [`../ROADMAP.md`](../ROADMAP.md) §3.5
- [`../API.md`](../API.md) — Admin endpoints
- `internal/admin/`, `internal/audit/`
- `internal/api/admin.go`, `internal/payments/payment.go`
- `internal/identity/store_pg.go` (`SetWalletStatus`)