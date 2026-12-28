# Glossary

| Term | Meaning in this codebase |
|---|---|
| **NGN** | Nigerian naira. The only currency in v1. |
| **Kobo** | 1/100 of a naira. All amounts are stored as integer kobo. `₦1 = 100`. |
| **Minor units** | The smallest indivisible unit of a currency (kobo for NGN). Never floats. |
| **Double-entry** | Every money movement is at least two entries (a debit and a credit) whose sums are equal. |
| **Debit** | Entry side that increases assets / decreases liabilities. In a user wallet, money leaving. |
| **Credit** | Entry side that increases liabilities / decreases assets. In a user wallet, money entering. |
| **Ledger account** | A named bucket (`USER_WALLET`, `PSP_SETTLEMENT`) that entries post to. Not the same as a `wallets` metadata row. |
| **Ledger transaction** | A balanced group of entries, posted atomically. |
| **Entry** | One account movement inside a transaction (`direction`, `amount`, `account_id`). |
| **Balance** | Derived: `Σ credits − Σ debits` for an account. No stored balance column. |
| **Append-only** | Rows are never updated or deleted; corrections are new compensating transactions. |
| **Reversal** | A new transaction whose entries mirror the original with flipped directions and `reversal_of` set. |
| **Hold** | Debiting a wallet into the settlement account up front (used for withdrawals), reversed if the payout is rejected. |
| **Guarded debit** | A debit whose balance check and ledger append are one atomic step (`AppendTransactionGuarded`), so concurrent debits cannot overdraw an account. |
| **PSP** | Payment service provider. Here: Paystack. |
| **Charge** | Collecting money from a customer (top-up). |
| **Transfer** | Paying money out to a bank account (withdrawal). |
| **Settlement** | PSP-side funds movement/batch used to reconcile against the ledger. |
| **`AWAITING_CONFIRMATION`** | Payment state for an unknown PSP outcome (timeout/5xx). Resolved by inquiry/webhook/recon, never guessed. |
| **Indeterminate** | `psp.ErrIndeterminate`: the PSP call did not yield a trustworthy result. |
| **Inquiry / verify** | Asking the PSP for the authoritative status of a reference. |
| **Inquiry worker** | The loop that polls `AWAITING_CONFIRMATION` top-ups and resolves each via `VerifyCharge`. |
| **Settlement worker** | The loop that polls `PENDING`/`AWAITING_CONFIRMATION` withdrawals and settles them via `VerifyTransfer`. |
| **Invariant checker** | The 5-minute job that verifies every transaction balances and the whole ledger nets to zero. |
| **Webhook** | PSP callback. Only a trigger here — status is re-fetched, never trusted directly. |
| **HMAC-SHA512** | Signature scheme used to verify Paystack webhooks. |
| **Outbox (transactional outbox)** | Table where domain events are written so they can be delivered at-least-once without losing them on crash. |
| **Poller** | Loop that claims pending outbox rows and hands them to consumers. |
| **At-least-once** | Consumers may see an event more than once; handlers must be idempotent. |
| **`FOR UPDATE SKIP LOCKED`** | Postgres row-locking idiom that lets multiple pollers claim disjoint batches concurrently. |
| **Idempotency key** | Client-supplied key making a mutating request safe to retry; replay returns the original response. |
| **Recon (reconciliation)** | Matching PSP settlement rows against ledger rows and recording discrepancies. |
| **Recon exception** | One recorded mismatch (`MISSING_IN_LEDGER`, `MISSING_IN_SETTLEMENT`, `AMOUNT_MISMATCH`, `STATUS_MISMATCH`). |
| **Trigger** | Scheduled (cron) or event-based automation rule. |
| **Locker** | Cross-instance lock guaranteeing a trigger fires once. |
| **KYC** | Know Your Customer; tiered wallet limits. Not implemented yet. |
| **Tier limits** | Daily caps by KYC tier (₦50k / ₦500k / ₦5M). Not implemented yet. |
| **TPS** | Transactions per second; the PRD target is 500 sustained. |
| **p95 / p99** | Latency percentile targets. |
| **WAT** | West Africa Time (UTC+1), used for quiet hours and the 08:00 statement. |
| **Migrate command** | `cmd/migrate`: applies embedded SQL and exits. |
| **Embedded migration** | A `.sql` file compiled into the binary via `go:embed`. |
| **SLO / RPO / RTO** | Service-level objective / recovery point objective / recovery time objective (PRD §5). |