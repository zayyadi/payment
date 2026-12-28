# Roadmap & Known Gaps

This is the honest status board: what is implemented, what is defined but not
wired, and what still needs building. It exists so you can read the code and know
exactly which parts are load-bearing today.

Legend: ✅ implemented · 🟡 defined/partial · ⬜ not started.

> **Last change (2026-12-28):** closed the remaining tractable hardening and
> ops items: statement cursor pagination (default 50 / max 200), webhook replay
> dedupe by event id (migration `0015`), resolved recon-exception retention,
> Termii transactional route config (`TERMII_CHANNEL`, default `dnd`), Grafana
> dashboard + Alertmanager severity routing + compose stack, an improved admin
> console, and the failover runbook. Still open: velocity/fraud rules (mobile
> M3/ADR 0017), a cross-instance rate limiter, a secrets manager, deployment
> WAL/replica infrastructure + monthly game day, production-hardware load run,
> and live provider validation. See [`CHANGELOG.md`](./CHANGELOG.md).
>
> **Earlier (2026-12-26, final):** added provider contract tests +
> `verify-providers` CLI, Prometheus alert rules / OTel collector / compose
> configs (`ops/`), a pre-commit hook (`make hooks`), TOTP key rotation
> (`make rotate-totp`, ADR 0015), and `scripts/loadtest-run.sh`. Still open:
> the formal 500 TPS run on production hardware and live provider accounts.
>
> **Earlier (2026-12-26, latest):** closed the remaining P2 items: credit
> alerts for received P2P transfers, TOTP secrets encrypted at rest, service/DB
> trace spans + OTLP exporter, seed command, load-test command (local 426 req/s,
> p99 388ms), in-memory second PSP adapter, migration checksums, and a
> backup/restore guide. See [`CHANGELOG.md`](./CHANGELOG.md).
>
> **Earlier (2026-12-26, later):** shipped **notifications** (Resend email +
> Termii SMS, dedupe, quiet hours, SMS cap), **triggers** (daily 08:00 WAT
> statement, credit-alert rules), **admin 2-factor (TOTP) + a simple admin web
> page** at `/admin`, and **manual reconciliation re-run/backfill**. See
> [`CHANGELOG.md`](./CHANGELOG.md).
>
> **Earlier (2026-12-26):** finished a batch of hardening items. `GET /readyz`
> now checks the DB and outbox lag; bad config fails at startup; migrations take
> an advisory lock; logged-in requests are rate-limited per user; admins can set
> a KYC tier (e.g. Tier 3) and resolve recon exceptions. Also shipped
> observability (`/metrics` + HTTP traces) and fixed the outbox double-claim bug
> (ADR 0013). See [`CHANGELOG.md`](./CHANGELOG.md).
>
> **Earlier (2026-12-12):** shipped **reconciliation** (roadmap §3.3): a
> nightly settlement-vs-ledger match with a CSV or Paystack source, `STATUS_MISMATCH`
> auto-resolution via the payment service, `recon_exceptions` persistence, and an
> admin view. The Paystack settlement source needs sandbox validation; the CSV
> file is the safe default. See [`CHANGELOG.md`](./CHANGELOG.md).
>
> **Earlier (2026-12-11):** shipped the **admin API + hash-chained audit
> log** (roadmap §3.5): freeze/unfreeze, payment reversal (compensating ledger
> txn), and a verifiable append-only audit trail, gated by `ADMIN_EMAILS`. TOTP
> and the recon-exception view remain. See [`CHANGELOG.md`](./CHANGELOG.md).
>
> **Earlier (2026-12-11):** shipped **authentication and KYC** (roadmap
> §3.1). Auth: Argon2id passwords, registration with `@handle`/email/phone
> uniqueness, server-side bearer sessions (migration `0003`), real auth
> middleware replacing the `X-User-Id` placeholder, `@handle` resolution. KYC:
> BVN/NIN verification via a provider seam (Smile ID + dev fake),
> tier limits (₦50k/₦500k/₦5M daily) and wallet freeze enforced by a
> `payments.Gate`, migration `0004`. See [`CHANGELOG.md`](./CHANGELOG.md). The
> Smile ID adapter still needs sandbox validation, and Tier 3 / freeze need the
> admin API (§3.5).
>
> **Earlier (2026-12-10):** closed **both money-correctness leftovers.**
> (1) The **concurrent-resolve double-credit race** (§4.3): resolving is now a
> row-locked compare-and-set, so a webhook and the inquiry worker racing on the
> same top-up credit it exactly once. (2) The **withdrawal/top-up claim-ordering
> race** (§2.2): the idempotency key is claimed before any side effect, so a
> concurrent same-key request cannot submit a second payout or charge, with
> worker-based recovery for claims whose request died. See
> [`CHANGELOG.md`](./CHANGELOG.md).
>
> **Earlier (2026-11-27):** closed the final P0 item, **§2.2
> (single-transaction payment + ledger + outbox write)**, via a `UnitOfWork`
> seam. All of §2.1–§2.6 is now implemented. See [`CHANGELOG.md`](./CHANGELOG.md)
> and [`adr/0007`](./adr/0007-atomic-write-unit-of-work.md).
>
> **Earlier (2026-11-22, later):** closed the P0 correctness slice
> (§2.1–§2.6): atomic guarded debits, the inquiry and settlement workers, the
> continuous ledger invariant checker, and the idempotency-create race fix. See
> [`CHANGELOG.md`](./CHANGELOG.md) and the new ADRs.
>
> **Earlier (2026-11-22):** adopted the approved dependencies and used them for
> property tests, Postgres integration tests, a webhook rate limiter, and the chi
> router. See [`DEPENDENCIES.md`](./DEPENDENCIES.md).

---

## 1. Status at a glance

| Area | Status | Where |
|---|---|---|
| Double-entry ledger (post/transfer/reverse/balance) | ✅ | `internal/ledger` |
| Atomic guarded debit (no overdraft under concurrency) | ✅ | `ledger.Store.AppendTransactionGuarded` |
| Ledger property test (1000 random transfers) | ✅ | `internal/ledger/ledger_test.go` |
| Continuous ledger invariant checker (5 min) | ✅ | `internal/ledger/check.go` |
| Payment state machine | ✅ | `internal/payments/state.go` |
| P2P transfer (synchronous, guarded) | ✅ | `Service.Transfer` |
| Top-up with indeterminate → `AWAITING_CONFIRMATION` | ✅ | `Service.TopUp` |
| Withdrawal with hold + reversal on rejection | ✅ | `Service.Withdraw` |
| Charge verification (`VerifyCharge`) | ✅ | `Service.VerifyCharge` |
| Withdrawal settlement (`SettleWithdrawal` + `VerifyTransfer`) | ✅ | `Service.SettleWithdrawal` |
| Kind-dispatching resolver for webhooks/workers | ✅ | `Service.Resolve` |
| Inquiry worker (`AWAITING_CONFIRMATION` → terminal) | ✅ | `internal/payments/worker.go` |
| Settlement worker (payout `PENDING`/`AC` → terminal) | ✅ | `internal/payments/worker.go` |
| Idempotency-create race fix (`ON CONFLICT DO NOTHING`) | ✅ | `payments.SQLStore.Create` |
| Atomic payment + ledger + outbox write (`UnitOfWork`) | ✅ | `internal/platform/db/uow.go`, `payments.Service` |
| Paystack client + webhook HMAC | ✅ | `internal/payments/psp` |
| SQL payment store + account resolver | ✅ | `store_pg.go`, `accounts_pg.go` |
| Transactional outbox + concurrent poller | ✅ | `internal/events` |
| Idempotency middleware (24h replay, 409 conflict) | ✅ | `internal/platform/idempotency` |
| HTTP handlers + DTOs + error mapping | ✅ | `internal/api` |
| Statements (JSON + CSV) | ✅ | `api/statements.go`, `ledger/statement.go` |
| Embedded migrations + migrate command | ✅ | `migrations/`, `cmd/migrate` |
| Config, logging, DB pool, middleware | ✅ | `internal/platform` |
| Podman/Docker/dev quickstarts | ✅ | `Makefile`, `docs/OPERATIONS.md` |
| CI (fmt/build/vet/race test/image) | ✅ | `.github/workflows/ci.yml` |
| Notifications (Resend/Termii + consumer) | ✅ | `internal/notifications` |
| Triggers (SQL store/locker + daily statement + credit alert) | ✅ | `internal/triggers` |
| Reconciliation engine (settlement vs ledger) | ✅ | `internal/recon` |
| Property tests (rapid, ledger + state machine) | ✅ | `ledger_property_test.go`, `state_property_test.go` |
| Postgres integration tests (testcontainers) | ✅ | `internal/ledger/store_pg_integration_test.go` |
| Webhook rate limiting | ✅ | `internal/platform/httpx/ratelimit.go` |
| chi router (route groups + route-scoped middleware) | ✅ | `internal/api/router.go` |
| Authentication (register/login/sessions/handles) | ✅ | `internal/identity`, `api/auth.go` |
| KYC (BVN/NIN, tier limits, wallet freeze) | ✅ | `internal/kyc` |
| Admin API (freeze, reversal) + hash-chained audit | ✅ | `internal/admin`, `internal/audit` |
| Metrics (`/metrics`), traces, dashboards + alert routing | ✅ | `internal/platform/{metrics,tracing}`, `ops/` |
| Webhook replay dedupe (event id) | ✅ | `internal/webhooks`, migration `0015` |

---

## 2. P0 — correctness before real money

These are the items that separate "demo" from "safe to move money". Each cites
the code that must change.

> **Status (2026-11-27): all of §2.1–§2.6 are implemented.** Each subsection
> keeps its original problem statement (so the reasoning is preserved) and now
> records how it was fixed.

### 2.1 Make the transfer debit atomic — ✅ done

**Problem.** `Service.Transfer` did a read-then-write:

```
balance := ledger.Balance(from)      // read
if balance < amount { reject }
ledger.Transfer(from, to, amount)    // write
```

Two concurrent transfers could both read a sufficient balance and both post,
overdrawing the wallet. This violates PRD F-3's acceptance criterion.

**Fix (as built).** Added `AppendTransactionGuarded(ctx, t, debitAccount)` to the
`ledger.Store` interface. It locks the debit account row inside the same
transaction that inserts the entries:

```sql
SELECT id FROM ledger_accounts WHERE id = $1 FOR UPDATE;
-- recompute balance, reject when it would go negative, else INSERT entries
```

`MemoryStore` implements the same contract with its mutex, so tests exercise the
identical semantics without a database. `Ledger.TransferGuarded` wraps it and
maps to `ledger.ErrInsufficientFunds`; `Service.Transfer` and `Service.Withdraw`
use it and translate the sentinel to `payments.ErrInsufficientFunds`.

**Acceptance.** `TestGuardedTransferConcurrentNoOverdraft` (ledger) and
`TestTransferConcurrentNoOverdraft` (service) run N concurrent transfers whose
sum exceeds the balance, assert exactly the affordable number succeed, the rest
return `ErrInsufficientFunds`, and the wallet never goes negative.

**Files.** `internal/ledger/store.go`, `store_mem.go`, `store_pg.go`,
`ledger.go`; `internal/payments/service.go`.

### 2.2 Write the state change and the outbox row in one transaction — ✅ done

**Problem.** `store.Create(p)` and `outbox.Record(...)` were separate statements.
A crash between them lost the event (or recorded an event for a payment that was
never stored), breaking "no event lost on crash". The ledger movement was a third
independent statement, so a crash could also move money with no payment record.

**Fix (as built).** A transaction seam in `internal/platform/db`:

- `db.Querier` is the statement surface shared by `*sql.DB` and `*sql.Tx`.
- `db.UnitOfWork.WithinTx(ctx, fn)` runs a closure inside one transaction,
  handing it a `Querier`. `db.SQLDB{Pool}` is the production adapter.
- The SQL stores gained `Querier`-taking variants
  (`ledger.AppendTransactionGuardedTx`/`AppendTransactionTx`/
  `TransactionByReferenceTx`, `payments.CreateTx`/`UpdateTx`); the existing
  methods delegate to them so there is one SQL path.
- `Ledger` gained `TransferGuardedTx`, `TransferTx`, `ReverseTx`,
  `ReverseByReferenceTx`.
- `payments.Service` gained `WithUnitOfWork`; it writes the payment row (create
  or update), any adjacent ledger movement, and the outbox event inside
  `WithinTx`. `cmd/server/main.go` wires `db.SQLDB{Pool: database}`.

On the paths where they occur together this now commits atomically: transfer
(guarded debit + row + event), top-up (credit on success + row + event),
charge verification, withdrawal settlement, and the withdrawal rejection
reversal. A losing transfer idempotency race now rolls its debit back with the
transaction instead of posting then reversing it. In-memory tests, which have no
transaction, run the same closure directly and keep the explicit compensating
reversal.

**Acceptance.** `TestPostgresAtomicWriteRollsBackAllRows` injects a
`UnitOfWork` that rolls back after all three writes and asserts none of the
payment, ledger or outbox rows survive (and the wallet is untouched);
`TestPostgresAtomicWriteCommitsAllRows` asserts the happy path commits all three
and moves the balances once. Both run under the `integration` tag.

**Withdrawal / top-up claim ordering (was a separate follow-up) — ✅ done
(2026-12-10).** `Withdraw` and `TopUp` now create the payment row (`INITIATED`)
to claim the idempotency key *before* any money moves or the PSP is called, so a
concurrent same-key request cannot submit a second payout or charge. Recovery for
a claim whose request died is handled by the workers: the list queries include
`INITIATED`, and `SettleWithdrawal`/`VerifyCharge` fail a claim whose hold or PSP
record does not exist (using the new `psp.ErrNotFound` for a 404). See the
2026-12-10 "claim the idempotency key before side effects" changelog entry.

**Files.** `internal/platform/db/uow.go`, `internal/ledger/{ledger,store_pg}.go`,
`internal/payments/{service,store_pg}.go`, `cmd/server/main.go`,
`internal/payments/service_pg_integration_test.go`.

### 2.3 Withdrawal settlement worker — ✅ done

**Problem.** An accepted withdrawal stayed `PENDING` forever. Nothing transitioned
it to `SUCCEEDED` or emitted `withdrawal.settled`.

**Fix (as built).**

- `psp.Client` gained `VerifyTransfer(ctx, reference)`; the Paystack client calls
  `GET /transfer/verify/{reference}`.
- `Service.SettleWithdrawal` asks the PSP for the true transfer status and:
  - success → `PENDING`/`AWAITING_CONFIRMATION` → `SUCCEEDED`, emit
    `withdrawal.settled` (the hold already moved wallet → settlement);
  - failure → reverse the hold (`Ledger.ReverseByReference`), `FAILED`, emit
    `payment.failed`.
  It is idempotent: terminal payments are returned unchanged and an
  indeterminate verify leaves the payment for the next cycle.
- `SettlementWorker` (`internal/payments/worker.go`) polls via
  `Store.ListUnsettledWithdrawals` and is wired in `cmd/server/main.go`.

**Acceptance.** `TestSettleWithdrawalFailureReversesHold` proves the late-failure
path returns the money and emits `payment.failed`; the success path is covered by
`TestResolveDispatchesWithdrawalToTransferVerify`.

**Files.** `internal/payments/worker.go`, `service.go`, `store_pg.go`,
`psp/psp.go`, `psp/paystack.go`, `cmd/server/main.go`.

### 2.4 Inquiry worker for `AWAITING_CONFIRMATION` — ✅ done

**Problem.** `VerifyCharge` existed but nothing called it on a schedule. A payment
stuck in `AWAITING_CONFIRMATION` was only resolved if a webhook arrived.

**Fix (as built).** `Store.ListAwaitingConfirmation(ctx, olderThan, limit)` selects
top-ups in `AWAITING_CONFIRMATION` past a cutoff (oldest first). `InquiryWorker`
polls it on a ticker and calls `Service.Resolve` (which routes top-ups to
`VerifyCharge`), logging resolved transitions. Wired in `cmd/server/main.go`.

**Acceptance.** `TestInquiryWorkerResolvesAwaitingTopUp` drives one `Tick` with a
stub PSP returning a late success and asserts the payment reaches `SUCCEEDED` and
the wallet is credited exactly once.

**Files.** `internal/payments/worker.go`, `service.go`, `store_pg.go`,
`cmd/server/main.go`.

### 2.5 Handle idempotency unique-violation races in `SQLStore.Create` — ✅ done

**Problem.** `Create` did a plain `INSERT`. If two requests with the same
`idempotency_key` raced past the service check, the second got a raw unique
violation instead of the existing payment.

**Fix (as built).** The insert is now
`INSERT ... ON CONFLICT (idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING`.
Zero rows affected becomes a typed `payments.ErrDuplicatePayment`; `Service`
catches it, re-reads the winner by key, and returns it without emitting a second
event. A losing `Transfer` also reverses its own ledger move, so the sender is
not debited twice.

**Files.** `internal/payments/store_pg.go`, `service.go`
(`TestCreateRaceReturnsWinner`, `TestTransferLostRaceReversesLedgerMove`).

### 2.6 Continuous ledger invariant checker — ✅ done

**Problem.** A bug could post an unbalanced transaction or a drift between the
statement sum and the balance; nothing alerted.

**Fix (as built).** `internal/ledger/check.go` adds an `IntegrityReader`
(`UnbalancedTransactions`, `LedgerTotals`) implemented by both stores, and a
`Checker` that on each tick:

- finds transactions where `Σ debit ≠ Σ credit`,
- verifies the whole-ledger net is zero.

Drift is logged at ERROR with per-violation detail (PRD N-6); a healthy pass logs
at DEBUG. `cmd/server/main.go` starts it on a 5-minute interval
(`INTEGRITY_CHECK_INTERVAL`).

**Acceptance.** `TestIntegrityCheckerHealthy` (clean ledger → no violations) and
`TestIntegrityCheckerDetectsDrift` (fake reader reporting drift → both violation
kinds).

**Files.** `internal/ledger/check.go`, `store_mem.go`, `store_pg.go`,
`cmd/server/main.go`.

---

## 3. P1 — before internal beta

### 3.1 Authentication, registration, KYC

✅ **Done (2026-12-11) — authentication foundation.**
- Argon2id password hashing (PRD F-1) — `internal/identity/password.go`.
- Registration with phone + email + password and `@handle` uniqueness —
  `identity.Service.Register`; `409 handle_taken`/`email_taken`/`phone_taken`.
- Server-side bearer sessions (opaque token; only its SHA-256 hash is stored) —
  `internal/identity`, migration `0003_sessions.sql`. Replaces the `X-User-Id`
  placeholder: `api.requireAuth` resolves the token and puts the user id in the
  request context.
- Handle→user resolution for transfers — `identity.Service.ResolveHandle`, used
  by `api.handleTransfer`.

✅ **Done (2026-12-11) — KYC.**
- BVN/NIN verification through a `kyc.Provider` seam (Smile ID adapter +
  deterministic dev fake), `POST /v1/kyc`.
- Tier limits (Tier 1 ₦50k, Tier 2 ₦500k, Tier 3 ₦5M daily) enforced by
  `kyc.Gate` in `Service.Transfer`/`TopUp`/`Withdraw`.
- Wallet-freeze check before every debit.
- Unverified (tier 0, limit 0) users can receive P2P but cannot send, top up or
  withdraw (PRD F-1) — the gate returns `kyc_required`.
- Raw BVN/NIN are never stored; only `id_last4` and the provider reference
  (`migrations/0004_kyc_verifications.sql`).

**Caveats / follow-ups.** The Smile ID request/signature/response mapping must be
validated against Smile ID's sandbox before `KYC_PROVIDER=smileid` in production.
The daily limit is a pre-check (a concurrent burst can collectively exceed it);
a serialized daily counter is a follow-up. Tier 3 and wallet freeze are data-level
until the admin API (§3.5) exists.

**Files.** `internal/identity`, `internal/kyc`, `internal/api/{auth,kyc}.go`,
`internal/payments/{service,store,store_pg}.go`,
`migrations/0003_sessions.sql`, `migrations/0004_kyc_verifications.sql`.

### 3.2 Notifications

✅ **Done (2026-12-26).** Resend (email) and Termii (SMS) senders (a dev log
sender is used when no key is set); the outbox poller runs the notification
consumer for payment/withdrawal events; preferences, quiet hours, dedupe
(`notifications.dedupe_key`) and the **≤10 SMS/user/hour** cap are enforced.
`Store` is wired to `notification_preferences` + `notifications`.

✅ **Termii route decision (2026-12-28).** Payment/security SMS and one-time
codes use Termii's transactional `dnd` route so they still reach numbers on
the do-not-disturb list. `TERMII_CHANNEL` defaults to `dnd` and accepts `dnd`
or `generic` (validation at startup).

**Files.** `internal/notifications/{notifications,consumer,templates,resend,termii,log,store_pg}.go`.

### 3.3 Reconciliation

✅ **Done (2026-12-12).**
- `SettlementSource` from a CSV file (`FileSettlementSource`) or Paystack's
  settlement API (`PaystackSettlementClient`).
- `LedgerReader` SQL implementation over `payments` (top-ups + withdrawals).
- Nightly scheduler (`recon.Job`) reconciling the previous WAT day, writing to
  `recon_exceptions`.
- `STATUS_MISMATCH` is now produced and auto-resolved via `Service.Resolve`;
  `AMOUNT_MISMATCH` / missing rows are flagged for humans.
- Open exceptions are visible at `GET /v1/admin/recon/exceptions`.

✅ **Added (2026-12-26).** Manual re-run/backfill via
`POST /v1/admin/recon/run` (one date or a `from`/`to` range, max 31 days);
exception resolve (`POST /v1/admin/recon/exceptions/{id}/resolve`); re-runs skip
duplicate open exceptions.

⬜ **Remaining / caveats.**
- The Paystack settlement endpoint/response must be validated against their docs
  and sandbox; use `RECON_SETTLEMENT_FILE` (CSV) until then.
- No automatic retry for a missed day (manual run covers it).

**Files.** `internal/recon/{recon,source_file,source_paystack,store_pg,job}.go`,
`internal/admin/admin.go`, `internal/api/admin.go`.

### 3.4 Triggers

✅ **Done (2026-12-26).** SQL `Store`/`Locker` over `triggers` + `trigger_runs`
(unique `(trigger_id, fired_at)` row = once-only across instances); the daily
**08:00 WAT** statement email; user credit-alert rules evaluated in the outbox
consumer (`PUT /v1/triggers/credit-alert`, `GET /v1/triggers`).
`credit > ₦X` watches top-up credits **and** received P2P transfers (the
recipient is alerted).

**Files.** `internal/triggers/{triggers,store_pg}.go`, `internal/api/triggers.go`,
`cmd/server/main.go`.

### 3.5 Admin API + audit log

✅ **Done (2026-12-11).**
- Freeze/unfreeze wallet — `POST /v1/admin/wallets/{userID}/{freeze,unfreeze}`.
- Reverse a succeeded top-up/transfer with a reason — compensating ledger txn +
  `REVERSED` payment + `payment.reversed` event, in one transaction.
- Append-only, hash-chained `audit_log` with `Verify`
  (`GET /v1/admin/audit`, `POST /v1/admin/audit/verify`) — see
  [`adr/0010`](./adr/0010-admin-and-audit-log.md).
- Admin authorisation via the `ADMIN_USER_IDS` allowlist (was `ADMIN_EMAILS`
  until 2026-12-26; see the ADR 0010 amendment).

✅ **Added (2026-12-26).**
- View open recon exceptions: `GET /v1/admin/recon/exceptions`.
- Resolve one: `POST /v1/admin/recon/exceptions/{id}/resolve`.
- Grant a KYC tier manually (e.g. Tier 3): `POST /v1/admin/users/{userID}/kyc`.
- **TOTP 2-factor** (stdlib implementation, migration `0008`): enroll/confirm,
  then admin calls require `X-TOTP-Code`. Secrets are **encrypted at rest**
  (AES-256-GCM, `TOTP_ENCRYPTION_KEY`; dev key in development) and support
  **key rotation** (`TOTP_ENCRYPTION_KEY_PREVIOUS` + `make rotate-totp`,
  [ADR 0015](./adr/0015-totp-key-rotation.md)).
- **Admin web page** at `GET /admin` (login, TOTP, freeze, reverse, KYC tier,
  audit, recon).

✅ **Admin console polish (2026-12-28).** `GET /admin` now shows API health at
a glance, has clearer layout and labels, keeps the logged-in admin visible
with a logout button, confirms destructive actions (freeze/reverse/tier
change), and reports errors/successes in a status-coloured result panel.

**Files.** `internal/admin`, `internal/audit`, `internal/api/admin.go`,
`internal/payments/payment.go`.

### 3.6 Readiness probe

✅ **Done (2026-12-26).** `GET /readyz` pings the database, reports outbox
details (pending events, oldest pending age, dead letters), and returns `503`
when the database is unreachable or the outbox lag is over
`READY_MAX_OUTBOX_LAG` (default 5m).

**Files.** `internal/api/router.go`, `cmd/server/main.go`.

### 3.7 Configuration validation

✅ **Done (2026-12-26).** `config.Load` now fails fast at startup when:
`DATABASE_URL` is empty; `HTTP_ADDR` is empty; `PAYSTACK_BASE_URL` is not an
http(s) URL; `PAYSTACK_SECRET_KEY` is empty outside `APP_ENV=development`; or a
poll interval / batch size / TTL is not positive.

**Files.** `internal/platform/config/config.go`, `config_test.go`.

### 3.8 Migration safety

✅ **Done (2026-12-26).** `db.Migrate` takes a Postgres advisory lock on a
dedicated connection (concurrent starts cannot race), records a SHA-256 checksum
per applied migration (editing an applied file fails startup; old rows are
backfilled), and there are no down migrations by design — fix forward. Backup
and restore steps are in [`BACKUP_AND_RESTORE.md`](./BACKUP_AND_RESTORE.md).

**Files.** `internal/platform/db/migrate.go`, `migrate_integration_test.go`.

---

## 4. P2 — hardening & scale

### 4.1 Event delivery guarantees

- ✅ `Claim` orders by `created_at, id` for deterministic per-aggregate ordering.
- ✅ Dead-letter after `OUTBOX_MAX_ATTEMPTS` (default 10): `MarkFailed` stamps
  `dead_lettered_at` and `Claim` skips them (migration `0005`).
- ✅ Retention: `PurgeDelivered` + a daily janitor (`OUTBOX_RETENTION`, default
  168h).
- ✅ Queue stats (`Outbox.Stats`: pending, oldest lag, dead-lettered, attempts),
  logged by the poller as a heartbeat every 30s.
- ✅ Persisted claims with a visibility timeout (`claimed_at`, migration `0007`,
  `OUTBOX_CLAIM_TIMEOUT`) so concurrent pollers cannot re-claim/double-deliver an
  event — see [ADR 0013](./adr/0013-outbox-claim-visibility.md).
- ✅ Outbox health is exported as Prometheus metrics (pending, lag,
  dead-lettered, attempts) — see §4.4.
- ⬜ Partitioning for very high volume.

**Files.** `internal/events/outbox.go`, `poller.go`,
`migrations/0005_outbox_dead_letter.sql`.

### 4.2 Idempotency hardening

- ✅ The authenticated user id is folded into the request hash; the middleware
  runs after auth. The same key from a different user is `409`, not a replay.
- ✅ Scheduled cleanup of expired keys (`DeleteExpired` + an hourly janitor,
  `IDEMPOTENCY_CLEANUP_INTERVAL`) with an index on `expires_at` (migration
  `0006`).
- ✅ Configurable TTL (`IDEMPOTENCY_TTL`, default 24h).
- ✅ Non-2xx decision: only 2xx responses are stored/replayed (a failed request is
  not frozen for the TTL). Documented on `idempotency.Middleware`.

**Files.** `internal/platform/idempotency/*`,
`migrations/0006_idempotency_expiry.sql`.

### 4.3 Testing

- ✅ **Postgres integration tests** (testcontainers) — ledger store, migrations,
  payment atomic write, worker list queries, `ON CONFLICT`, `SQLAccountResolver`
  (stable + 20-way concurrent, `TestPostgresAccountResolver*`), and the outbox
  `Claim` under concurrency (`TestPostgresOutboxClaimConcurrent`). Run with
  `make test-integration`.
- ✅ **Property-based tests** with `pgregory.net/rapid` — ledger, state machine,
  and the outbox delivery contract (`TestPropertyPostgresOutboxAtMostOnce`: no
  event delivered twice; every event ends delivered XOR dead-lettered).
- ✅ **Fuzz targets** — `FuzzVerifyWebhook` (never panics; valid HMAC always
  verifies) and `FuzzDecodeJSON` (decoder never panics). Seed corpus runs in
  `go test`; use `-fuzz` for longer runs.
- ✅ Concurrency test for the transfer overdraft fix: the ledger guard
  (`TestGuardedTransferConcurrentNoOverdraft`) and the service
  (`TestTransferConcurrentNoOverdraft`).
- ✅ Integration coverage for the new worker queries
  (`ListAwaitingConfirmation`, `ListUnsettledWithdrawals`), the
  `ON CONFLICT DO NOTHING` create path, and the atomic write
  (`TestPostgresAtomicWriteRollsBackAllRows` / `...CommitsAllRows`).
- ✅ Executable walkthroughs against real Postgres:
  `TestDemonstrateAtomicWriteLifecycle`, `TestDemonstrateConcurrentGuardedDebit`
  (20 racers on one wallet — exactly 6 debits fit, never overdrawn) and
  `TestDemonstrateTopUpLifecycle` (success, retry, indeterminate→inquiry,
  re-verify no-op, decline). Run each with `-run TestDemonstrate...`.
- ✅ **Concurrent resolve of the same in-flight payment.** Sequential duplicate
  webhooks are safe (`VerifyCharge` resolves only `PENDING`/
  `AWAITING_CONFIRMATION`, see the 2026-11-27-later changelog entry), and so are
  *simultaneous* resolves: `atomicUpdate` re-reads the payment `FOR UPDATE`
  inside the settle transaction and only proceeds while it is still in flight,
  so exactly one resolver (webhook or inquiry worker) applies its outcome and the
  others are no-ops. See the 2026-12-10 changelog entry. Regression tests:
  `TestVerifyChargeConcurrentResolverDoesNotRecredit` (unit) and
  `TestPostgresConcurrentResolveCreditsOnce` (integration).
- ✅ **Claim ordering (withdrawals + top-ups).** The idempotency key is claimed
  before any side effect. Unit tests: `TestWithdrawClaimRaceDoesNotSubmitPayout`,
  `TestWithdrawInsufficientFundsFailsClaim`, and the claimed-payment recovery
  tests (`TestSettleWithdrawalRecoversClaimedWithoutHold`,
  `TestSettleWithdrawalRecoversClaimedHoldNotAtPSP`,
  `TestVerifyChargeRecoversClaimedTopUpNotAtPSP`,
  `TestVerifyChargeRecoversClaimedTopUpSuccess`). Integration tests:
  `TestPostgresConcurrentWithdrawClaimsOnce` (8 racers → one payout),
  `TestPostgresConcurrentTopUpChargesOnce` (8 racers → one charge) and
  `TestPostgresRecoversClaimedWithdrawalWithoutHold`. See the 2026-12-10
  claim-ordering changelog entry.
- 🟡 **Load test** — `cmd/loadtest` + `scripts/loadtest-run.sh` drive transfers at
  a target rate and print achieved req/s + p50/p95/p99. Local runs on this shared
  6-core dev host varied with host load: **426 req/s** (p99 388ms) at lower load,
  337/193 req/s and 179 req/s for a 1000 TPS burst while load average was ~34;
  one hot wallet only ~27 req/s (row-lock serialisation). Still open: run the
  formal 500 TPS sustained / 1000 TPS burst on production-sized hardware.
- ✅ Fuzz the webhook verifier (`FuzzVerifyWebhook`) and request decoder
  (`FuzzDecodeJSON`).

See [`CHANGELOG.md`](./CHANGELOG.md) for the most recent additions.

### 4.4 Observability

- ✅ Prometheus `/metrics`: HTTP request count + latency histogram (by route
  pattern, status), in-flight gauge, PSP operations by outcome + latency, outbox
  pending/lag/dead-letters/attempts, payment state counts, open recon exceptions
  (plus Go/process collectors). See [ADR 0012](./adr/0012-observability.md).
- ✅ `/metrics` endpoint (`METRICS_ENABLED`, default on).
- ✅ OpenTelemetry traces with `request_id` as a span attribute: HTTP spans
  (`otelhttp`), service spans in `payments.Service`, and DB query spans via a
  pgx tracer. Exports to stdout, or **OTLP/HTTP** when
  `OTEL_EXPORTER_OTLP_ENDPOINT` is set.
- ✅ Prometheus scrape config + alert rules, Alertmanager severity routing, a
  provisioned Grafana dashboard, and an OTel collector config are in `ops/`
  (`ops/prometheus/*.yml`, `ops/alertmanager/alertmanager.yml`,
  `ops/grafana/**`, `ops/otel/collector.yaml`,
  `ops/observability/docker-compose.yml`); see
  [`OBSERVABILITY.md`](./OBSERVABILITY.md). Point Alertmanager at your real
  pager/chat/email receiver in production.

### 4.5 Security & abuse

- TLS termination (expect a proxy in front; document it).
- ✅ Rate limits: webhook per client IP; register/login per client IP
  (`AUTH_RATE_LIMIT_*`); authenticated money/read routes per user id
  (`USER_RATE_LIMIT_PER_SEC`, `USER_RATE_LIMIT_BURST`).
- ✅ SMS-per-user cap (≤10/hour, enforced in the notifications dispatcher).
- ⬜ A shared (cross-instance) limiter backend if a global cap is ever needed.
- Basic velocity/fraud checks (PRD risk table).
- Secrets from a manager rather than plain env for production.
- ✅ Webhook replay protection beyond HMAC: processed event ids are claimed in
  `webhook_deliveries` (migration `0015`) and purged by a 7-day janitor; a
  failed resolve releases the claim so Paystack's retry is handled. See
  `internal/webhooks`, `internal/api/webhooks.go`.
- ✅ Admin MFA (TOTP) with secrets encrypted at rest.
- PCI SAQ-A reminder: never log PANs (we never store them).

### 4.6 Data lifecycle

- ✅ Statement pagination: cursor-based `limit` (default 50, max 200) and
  `cursor` → `next_cursor`; CSV sets `X-Next-Cursor`. See `internal/ledger/statement.go`
  and `docs/API.md`.
- ✅ Recon exception view/resolve (`GET /v1/admin/recon/exceptions`,
  `POST /v1/admin/recon/exceptions/{id}/resolve`) and retention:
  `RECON_EXCEPTION_RETENTION` (default 90 days) purges RESOLVED exceptions by
  business date; OPEN exceptions are never purged.
- ✅ Backup/restore steps documented ([`BACKUP_AND_RESTORE.md`](./BACKUP_AND_RESTORE.md)).
- ✅ Failover runbook and monthly game-day checklist documented
  ([`FAILOVER_RUNBOOK.md`](./FAILOVER_RUNBOOK.md)); the monthly rehearsal is an
  ongoing operations task.
- ⬜ WAL archiving / streaming replica are deployment infrastructure; setup and
  verification steps are in the failover runbook.

### 4.7 Developer experience

- ✅ A seed command (`cmd/seed`, `make seed`): creates/reuses demo users, sets
  their KYC tier, funds their wallets.
- ✅ `make test-integration` gated on Docker/Podman (needs `DOCKER_HOST` set for
  rootless Podman; see [`OPERATIONS.md`](./OPERATIONS.md) §7.1).
- ✅ Pre-commit hook (`.githooks/pre-commit` runs `make lint` + `make test`);
  enable with `make hooks` once the workspace is a git repository.
- ✅ `golangci-lint` in CI (`.golangci.yml` v2 config). Advisory
  (`continue-on-error`) until the pre-existing baseline is clean, then make it
  required.
- ✅ A CI **integration** job running `go test -tags=integration ./...` on GitHub
  runners (Docker present).
- ✅ A second PSP adapter (`psp.MemoryClient`, `PSP_PROVIDER=memory`) proves the
  `psp.Client` seam with no domain changes. A real second provider can be added
  the same way.
- ✅ Automated AI code review on pull requests (`.github/workflows/ai-review.yml`
  + `scripts/ai_review.py`, with unit tests in CI). Supports Claude
  subscription login tokens (`claude setup-token`) as well as OpenAI and
  Anthropic API keys; posts inline findings and fails on high/critical issues.
  See [`AI_CODE_REVIEW.md`](./AI_CODE_REVIEW.md).

---

## 5. What is intentionally *not* built (per PRD non-goals)

Multi-currency/FX, lending/savings, virtual cards, bill payments,
chargeback workflows, websocket push, microservices, Kafka, Kubernetes,
Temporal, automated regulatory reporting. Do not add these without a PRD change.

---

## 6. How to extend safely

1. **New endpoint**: add a DTO in `internal/api/dto.go`, a handler in the
   matching file, register the route in `api.NewRouter`, add a test in
   `api_test.go`.
2. **New state transition**: edit the table in `internal/payments/state.go` and
   add a positive + negative test in `state_test.go`.
3. **New event consumer**: implement `events.Handler` and pass it to the poller
   in `cmd/server/main.go` (or compose handlers into a fan-out).
4. **New table**: add a zero-padded `migrations/NNNN_*.sql`; the embed glob
   picks it up automatically.
5. **New external provider**: implement the relevant interface
   (`psp.Client`, `notifications.Sender`, `recon.SettlementSource`) and inject
   it in `main.go`; no domain code changes.