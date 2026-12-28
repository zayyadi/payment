# Architecture

This document explains how the pieces fit together and why. For a symbol-by-symbol
reference see [`PACKAGES.md`](./PACKAGES.md); for tables see
[`DATA_MODEL.md`](./DATA_MODEL.md); for running it see [`OPERATIONS.md`](./OPERATIONS.md).

---

## 1. Layers

```
                        ┌──────────────────────────────────────────┐
   HTTP (net/http)      │ cmd/server/main.go                        │
                        │   config → logging → db → domain → api    │
                        └───────────────┬──────────────────────────┘
                                        │ constructs
                        ┌───────────────▼──────────────────────────┐
   Transport            │ internal/api                              │
                        │   router, DTOs, handlers, webhook         │
                        └───────────────┬──────────────────────────┘
                                        │ calls
                        ┌───────────────▼──────────────────────────┐
   Domain               │ internal/payments   internal/ledger       │
                        │   state machine      double-entry core    │
                        │   PSP orchestration  append-only          │
                        └───────────────┬──────────────────────────┘
                                        │ depends on narrow interfaces
                        ┌───────────────▼──────────────────────────┐
   Infrastructure       │ internal/events   internal/platform/*     │
                        │   outbox + poller config/logging/db/httpx │
                        │   idempotency                             │
                        └──────────────────────────────────────────┘
```

Dependency direction is always **inward**: `api → payments → ledger/events/psp`,
and `platform` knows nothing about the domain. Domain packages depend on
interfaces (`ledger.Store`, `payments.Store`, `events.Recorder`, `psp.Client`,
`payments.AccountResolver`) so they can be tested without a database or network.

### Defined but not yet wired

Three domain packages are fully defined and compile, but `main.go` does not
schedule them yet because they require external providers or jobs:

| Package | What exists | What is missing to run |
|---|---|---|
| `internal/notifications` | `Dispatcher`, preferences, quiet hours, dedup | Resend/Termii `Sender` implementations, outbox→notification consumer |
| `internal/triggers` | `Runner`, `Trigger`, `Locker` interface | SQL `Store`, advisory-lock `Locker`, scheduler goroutine |
| `internal/recon` | `Reconciler.Run`, exception model | settlement source (Paystack), SQL ledger reader, nightly job |

See [`ROADMAP.md`](./ROADMAP.md) for the complete gap list.

---

## 2. Money representation

All amounts are `int64` **minor units** (kobo). `₦1 = 100`. No floats anywhere.
Currency is a 3-char string (`NGN`). This matches the SQL columns (`bigint`,
`char(3)`).

---

## 3. The ledger

The ledger is the source of truth for balances; there is no `balance` column to
drift out of sync.

### Data shape

- A **transaction** groups entries and carries a `reference`, optional
  `reversal_of`, and a description.
- An **entry** moves a positive `amount` on one `account_id` in one
  `direction` (`debit` or `credit`).

### Invariants enforced by `Transaction.Validate()`

1. At least two entries.
2. Every amount is strictly positive.
3. Every direction is `debit` or `credit`.
4. `sum(debits) == sum(credits)`.

`Post` refuses to persist anything that fails validation. `Imbalance()` returns
`credits - debits` and is zero for a valid transaction.

### Append-only and reversals

Nothing is updated or deleted. A correction is a **new** transaction whose
entries mirror the original with flipped directions and whose `ReversalOf`
points at the original id:

```
original:  debit  alice 1000 ; credit bob 1000
reversal:  credit alice 1000 ; debit  bob 1000
```

Balances are derived as `sum(credits) - sum(debits)` per account. A user wallet
is a liability: credits (money in) increase it, debits (money out) decrease it.

### Where `Post` is called

| Flow | Movement |
|---|---|
| P2P transfer | wallet(sender) → wallet(recipient) |
| Top-up success | PSP settlement → wallet(user) |
| Withdrawal hold | wallet(user) → PSP settlement |
| Withdrawal rejected | reversal of the hold |
| Refund / admin reversal | `Reverse(original)` |

> **Concurrency (fixed).** `Service.Transfer` no longer reads-then-posts. It calls
> `Ledger.TransferGuarded`, which routes to
> `Store.AppendTransactionGuarded`. That method takes a row lock on the debit
> account (`SELECT ... FOR NO KEY UPDATE`) inside the same transaction that inserts the
> entries, recomputes the balance, and rejects with `ErrInsufficientFunds` when
> the debit would overdraw. Two concurrent transfers therefore serialise on the
> account row and cannot both post. Only the debit account is locked, so a
> two-way transfer between A and B never deadlocks against the reverse transfer.
> The in-memory store implements the same contract under a mutex, so the
> no-overdraft property is tested without a database.

---

## 4. Payment state machine

```
INITIATED ──▶ PENDING ──▶ SUCCEEDED ──▶ REVERSED
    │            │
    │            ├──▶ FAILED
    │            └──▶ AWAITING_CONFIRMATION ──▶ SUCCEEDED | FAILED
    ├──▶ SUCCEEDED
    ├──▶ FAILED
    └──▶ AWAITING_CONFIRMATION
```

Defined in `internal/payments/state.go`. `Transition(from,to)` returns
`ErrInvalidTransition` for any edge not in the table. Terminal states are
`FAILED` and `REVERSED`.

`AWAITING_CONFIRMATION` is a first-class state. It is entered when the PSP
outcome is unknown (network error, timeout, HTTP 5xx). It is **never** collapsed
into `FAILED`, which is the PRD's core correctness requirement (G6 / F-2).

### Flow: synchronous top-up success

```
POST /v1/topups
  api.handleTopUp
    payments.Service.TopUp
      p.apply(PENDING)
      psp.Client.Charge ─────────────▶ Paystack
        ◀── StatusSucceeded
      ┌─ one transaction (db.UnitOfWork) ────────────────────┐
      │ ledger.Transfer(settlement → wallet)                │
      │ p.apply(SUCCEEDED)                                  │
      │ store.Create(p)                                     │
      │ outbox "payment.succeeded"                          │
      └─────────────────────────────────────────────────────┘
  ◀── 201 Payment
```

### Flow: indeterminate top-up

```
POST /v1/topups
  Service.TopUp
    psp.Client.Charge ─────────────▶ Paystack
      ◀── network timeout / 5xx  ⇒ psp.ErrIndeterminate
    p.apply(AWAITING_CONFIRMATION)
    ┌─ one transaction ────────────────────────┐
    │ store.Create(p)                          │
    │ outbox "payment.pending"                 │
    └──────────────────────────────────────────┘
  ◀── 202 Payment {state: AWAITING_CONFIRMATION}
```

Resolution is by `Service.Resolve`, which dispatches on the payment kind: a
top-up goes to `Service.VerifyCharge`. It is called by:

- `POST /v1/webhooks/paystack` after HMAC verification, and
- the **inquiry worker** (`InquiryWorker`), which polls
  `Store.ListAwaitingConfirmation` for payments past a cutoff and resolves each.

`VerifyCharge` is idempotent: it resolves only a top-up that is still in flight
(`PENDING` or `AWAITING_CONFIRMATION`); anything else is returned unchanged, and
an indeterminate verify leaves the payment for the next cycle. It deliberately
does **not** gate on `State.Terminal()`: `SUCCEEDED` is not terminal (it can still
become `REVERSED`), so a `Terminal()`-only guard would let a duplicate webhook
re-run the success branch and credit the wallet a second time. See
[`CHANGELOG.md`](./CHANGELOG.md) (2026-11-27, later).

> **Known race (tracked).** Two *concurrent* resolves of the same in-flight
> payment (e.g. a webhook and the inquiry worker at the same instant) can both
> observe `AWAITING_CONFIRMATION` and both credit, because the state re-check is
> not yet a row-locked compare-and-set. Sequential duplicate webhooks — the
> common retry case — are safe after the fix above. Closing the concurrent case
> needs `SELECT ... FOR UPDATE` on the payment row around the settle; tracked in
> [`ROADMAP.md`](./ROADMAP.md) §4.3.

### Flow: withdrawal

```
POST /v1/withdrawals
  Service.Withdraw
    ledger.TransferGuarded(wallet → settlement)   # atomic hold of the funds
    psp.Client.Transfer ─────────────▶ Paystack
      indeterminate ⇒ AWAITING_CONFIRMATION
      rejected      ⇒ Reverse(hold) + FAILED
      accepted      ⇒ PENDING (settles later)
    ┌─ one transaction ─────────────────────────┐
    │ store.Create(p) + any hold reversal +      │
    │ outbox event                              │
    └────────────────────────────────────────────┘
  ◀── 202 Payment
```

The final settle is `Service.SettleWithdrawal`, called by the **settlement
worker** (`SettlementWorker`, polling `Store.ListUnsettledWithdrawals`) and by the
webhook via `Service.Resolve`. It asks `psp.Client.VerifyTransfer` for the
authoritative payout status:

- **success** → `PENDING`/`AWAITING_CONFIRMATION` → `SUCCEEDED`, emit
  `withdrawal.settled` (the hold already moved wallet → settlement, so no further
  ledger move);
- **failure** → reverse the hold with `Ledger.ReverseByReference`, → `FAILED`,
  emit `payment.failed`.

Like `VerifyCharge` it is idempotent and leaves indeterminate outcomes for the
next cycle.

### Background workers

Three goroutines keep in-flight money moving. All are started in
`cmd/server/main.go` on the signal-aware context, so a `SIGTERM` stops them.

| Worker | Input | Action | Interval / knob |
|---|---|---|---|
| `payments.InquiryWorker` | top-ups in `AWAITING_CONFIRMATION` older than `minAge` | `Service.Resolve` → `VerifyCharge` | `INQUIRY_POLL_INTERVAL`, `INQUIRY_MIN_AGE`, `INQUIRY_BATCH_SIZE` |
| `payments.SettlementWorker` | withdrawals in `PENDING`/`AWAITING_CONFIRMATION` | `Service.SettleWithdrawal` → `VerifyTransfer` | `SETTLEMENT_*` |
| `ledger.Checker` | the whole ledger | recompute invariants, log drift at ERROR | `INTEGRITY_CHECK_INTERVAL` (5m) |

Each worker exposes a `Tick(ctx)` method (one pass) alongside `Run(ctx)` (the
ticker loop), so tests drive a single deterministic pass.

---

## 5. Event backbone (transactional outbox)

`internal/events` implements the outbox pattern:

1. A domain state change inserts a row into `outbox_events`.
2. `Poller` claims pending rows with
   `SELECT ... FOR UPDATE SKIP LOCKED LIMIT $1`, so several app instances can
   drain concurrently without double-claiming the same row.
3. Each event is handed to a `Handler`. Success sets `delivered_at`; failure
   increments `attempts`, stores `last_error`, and schedules
   `available_at = now() + (attempts+1)s` (linear backoff).

Topics currently emitted: `payment.initiated`, `payment.pending`,
`payment.succeeded`, `payment.failed`, `payment.reversed`,
`withdrawal.settled`.

`main.go` wires a logging handler as a placeholder. Real consumers
(notifications, trigger evaluation, analytics) attach to the same `Handler`.

> **Transactional write (implemented).** A domain state change, its ledger
> movement and its outbox row are written inside one Postgres transaction via
> `db.UnitOfWork` (`db.SQLDB` in production). `payments.Service` enlists the
> ledger store, the payment store and the outbox on the transaction's
> `db.Querier`; `events.RecordWith(ctx, q, e)` writes the outbox row on the same
> querier. A crash before commit leaves none of the three. See
> [ADR 0007](./adr/0007-atomic-write-unit-of-work.md) and roadmap §2.2. In-memory
> test stores have no transaction, so they run the same closure directly.

---

## 6. Idempotency

Two independent layers:

1. **API middleware** (`internal/platform/idempotency`): for mutating requests
   with an `Idempotency-Key` header, hashes `method + URI + body` with SHA-256
   and stores the response. Replays with the same hash return the stored status
   and body (`Idempotency-Replayed: true`). Reuse with a different hash returns
   `409 idempotency_key_reuse`. Only 2xx responses are stored. TTL is 24 hours.
2. **Domain dedupe**: `payments` has a partial unique index on
   `payments.idempotency_key`, and the service checks
   `Store.ByIdempotencyKey` before creating a payment. This protects against
   races that slip past the middleware (or callers that omit the header). The
   insert itself is `INSERT ... ON CONFLICT (idempotency_key) WHERE
   idempotency_key IS NOT NULL DO NOTHING`, so if two requests still race past
   the check the loser gets a typed `ErrDuplicatePayment` and the service
   re-reads and returns the winner instead of surfacing a raw unique violation.

---

## 7. HTTP middleware chain

`api.NewRouter` (chi) wraps the routes in this order (outermost first):

```
RequestID → Recover → Logging → Idempotency → routes
                                                └─ /v1/webhooks/paystack (+ RateLimiter)
```

- **RequestID**: accepts or generates `X-Request-Id` (a UUID), stores it in
  context, echoes it in the response.
- **Recover**: turns a panic into `500 internal_error` and logs it.
- **Logging**: one JSON line per request with method, path, status, bytes,
  duration.
- **Idempotency**: as described above.
- **RateLimiter** (webhook only): per-client token bucket; over-budget requests
  get `429 rate_limited` + `Retry-After: 1`. Attached with `r.With(...)` so it
  does not throttle the rest of the API. See
  [`DEPENDENCIES.md`](./DEPENDENCIES.md) §4.

---

## 8. Configuration and startup

`config.Load` reads environment variables, applies defaults, and fails fast if
`DATABASE_URL` is missing. `main.run` then:

1. builds the JSON logger,
2. creates a signal-aware context (`SIGINT`, `SIGTERM`),
3. opens the pgx pool and pings it,
4. applies embedded migrations when `MIGRATE_ON_START=true`,
5. constructs the domain graph,
6. starts the outbox poller,
7. starts the payment lifecycle workers (inquiry + settlement) and the ledger
   invariant checker, each on the signal-aware context so they stop on shutdown,
8. serves HTTP,
9. on signal, shuts the server down with a 20-second timeout.

---

## 9. Why these choices

- **Postgres only.** No Kafka/Temporal/Kubernetes; the PRD explicitly defers
  them. `FOR UPDATE SKIP LOCKED` gives a durable, ordered-enough queue.
- **No balance column.** Balances are `SUM` over append-only entries; the
  invariant checker (`internal/ledger/check.go`) recomputes the whole-ledger net
  every 5 minutes and logs any drift at ERROR (PRD N-6).
- **Interface-first domain.** Every external dependency is an interface, so the
  API tests run with in-memory fakes and no container.
- **Integer money.** Eliminates rounding drift.
- **Explicit unknown state.** Unknown PSP outcomes are modelled, not hidden.
- **Stdlib-first, thin dependencies.** Beyond the Postgres driver the build uses
  a small, approved set (chi, uuid, x/time/rate) plus test-only modules. Every
  one is justified in [`DEPENDENCIES.md`](./DEPENDENCIES.md); the production
  binary links none of the test-only tree.