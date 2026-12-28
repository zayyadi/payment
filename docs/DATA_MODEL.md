# Data Model

PostgreSQL 16. Money is always `bigint` **minor units** (kobo, `₦1 = 100`).
All ids are opaque `text` (application-generated, e.g. `pay_…`, `acct_…`).
Timestamps are `timestamptz`, defaulting to `now()`.

Migrations live in `migrations/` and are embedded at build time. `0001_init.sql`
creates everything below; `0002_accounts_index.sql` adds the account uniqueness
index.

---

## Entity relationships (textual ER)

```
users 1───1 wallets
users 1───* payments
users 1───1 notification_preferences
users 1───* notifications
users 1───* triggers

ledger_accounts 1───* ledger_entries
ledger_transactions 1───* ledger_entries
ledger_transactions 1───0..1 ledger_transactions (reversal_of, self-FK)
payments 1───0..1 payments (reversal_of, self-FK)

triggers 1───* trigger_runs
```

`ledger_accounts.owner_type`/`owner_id` are a polymorphic owner link
(`user/<id>` or `system/system`), not a hard foreign key.

---

## Identity

### `users`

| Column | Type | Constraints | Notes |
|---|---|---|---|
| `id` | `text` | PK | |
| `handle` | `text` | NOT NULL UNIQUE | referenced as `@handle` |
| `email` | `text` | NOT NULL UNIQUE | |
| `phone` | `text` | NOT NULL UNIQUE | |
| `password_hash` | `text` | NOT NULL | Argon2id (not yet implemented) |
| `kyc_tier` | `smallint` | NOT NULL DEFAULT 0 | 0 unverified, 1–3 |
| `kyc_status` | `text` | NOT NULL DEFAULT `'PENDING'` | |
| `created_at` / `updated_at` | `timestamptz` | NOT NULL DEFAULT `now()` | |

### `wallets`

| Column | Type | Constraints | Notes |
|---|---|---|---|
| `id` | `text` | PK | |
| `user_id` | `text` | NOT NULL FK → `users(id)` | |
| `currency` | `char(3)` | NOT NULL DEFAULT `'NGN'` | |
| `status` | `text` | NOT NULL DEFAULT `'ACTIVE'` | `ACTIVE`, `FROZEN`, `CLOSED` |
| `created_at` | `timestamptz` | NOT NULL DEFAULT `now()` | |

Unique `(user_id, currency)`.

> `wallets` stores wallet *metadata/state*. The money itself lives in
> `ledger_entries`. There is deliberately **no balance column** anywhere.

---

## Double-entry ledger

### `ledger_accounts`

| Column | Type | Constraints | Notes |
|---|---|---|---|
| `id` | `text` | PK | `acct_…` |
| `owner_type` | `text` | NOT NULL | `user` or `system` |
| `owner_id` | `text` | | user id, or `system` |
| `code` | `text` | NOT NULL | `USER_WALLET`, `PSP_SETTLEMENT` |
| `currency` | `char(3)` | NOT NULL DEFAULT `'NGN'` | |
| `created_at` | `timestamptz` | NOT NULL DEFAULT `now()` | |

**Index `ledger_accounts_owner_code_idx`** — UNIQUE `(owner_type, owner_id, code)`.
This is what makes `INSERT … ON CONFLICT` in `SQLAccountResolver.ensure` race-safe.

### `ledger_transactions`

| Column | Type | Constraints | Notes |
|---|---|---|---|
| `id` | `text` | PK | `txn_…` |
| `reference` | `text` | NOT NULL | business reference |
| `reversal_of` | `text` | FK → `ledger_transactions(id)` | set on reversing transactions |
| `description` | `text` | | |
| `created_at` | `timestamptz` | NOT NULL DEFAULT `now()` | |

### `ledger_entries`

| Column | Type | Constraints | Notes |
|---|---|---|---|
| `id` | `bigserial` | PK | insertion order |
| `transaction_id` | `text` | NOT NULL FK → `ledger_transactions(id)` | |
| `account_id` | `text` | NOT NULL FK → `ledger_accounts(id)` | |
| `direction` | `text` | NOT NULL CHECK IN (`debit`,`credit`) | |
| `amount` | `bigint` | NOT NULL CHECK `> 0` | kobo |
| `currency` | `char(3)` | NOT NULL DEFAULT `'NGN'` | |
| `created_at` | `timestamptz` | NOT NULL DEFAULT `now()` | |

Indexes: `(account_id, id)` for statements/balances, `(transaction_id)`.

Balance of an account:

```sql
SELECT COALESCE(SUM(CASE WHEN direction='credit' THEN amount ELSE -amount END),0)
FROM ledger_entries WHERE account_id = $1;
```

A balanced transaction has `SUM(debit.amount) = SUM(credit.amount)`; the
application enforces this before insert, and the invariant checker
(`internal/ledger/check.go`) re-verifies it every 5 minutes, along with the
whole-ledger net position (PRD N-6).

---

## Payments

### `payments`

| Column | Type | Constraints | Notes |
|---|---|---|---|
| `id` | `text` | PK | `pay_…` |
| `kind` | `text` | NOT NULL | `TOPUP`, `TRANSFER`, `WITHDRAWAL`, `REFUND` |
| `state` | `text` | NOT NULL | state machine value |
| `user_id` | `text` | NOT NULL FK → `users(id)` | |
| `counterparty_user_id` | `text` | | transfer recipient |
| `amount` | `bigint` | NOT NULL CHECK `> 0` | kobo |
| `currency` | `char(3)` | NOT NULL DEFAULT `'NGN'` | |
| `reference` | `text` | NOT NULL UNIQUE | sent to the PSP |
| `provider_ref` | `text` | | PSP id |
| `failure_reason` | `text` | | |
| `reversal_of` | `text` | FK → `payments(id)` | |
| `idempotency_key` | `text` | | |
| `created_at` / `updated_at` | `timestamptz` | NOT NULL DEFAULT `now()` | |

Indexes:

- `payments_user_kind_idempotency_idx` — UNIQUE `(user_id, kind, idempotency_key)
  WHERE idempotency_key IS NOT NULL` (migration `0009`; partial unique: many rows
  may have `NULL`). Keys are client-chosen, so they are unique only within one
  user's requests of one kind; before `0009` the index was global and a key
  reused by another user returned that user's payment. `SQLStore.Create` leans
  on this with `ON CONFLICT ... DO NOTHING` so an idempotency-key race yields
  the winner rather than a raw unique violation.
- `payments_state_idx` on `(state)` for the inquiry worker. The lifecycle workers
  query `(kind, state, updated_at)` (top-ups in `AWAITING_CONFIRMATION`;
  withdrawals in `PENDING`/`AWAITING_CONFIRMATION`); at current volume that scans
  a small state partition, and a covering index is a P2 concern.

---

## Idempotency

### `idempotency_keys`

| Column | Type | Constraints | Notes |
|---|---|---|---|
| `key` | `text` | PK | client `Idempotency-Key` |
| `request_hash` | `text` | NOT NULL | SHA-256 of method+URI+body |
| `response_code` | `int` | NOT NULL | replay status |
| `response_body` | `jsonb` | NOT NULL | replay body |
| `created_at` | `timestamptz` | NOT NULL DEFAULT `now()` | |
| `expires_at` | `timestamptz` | NOT NULL | `now() + 24h` |

Rows are read only while `expires_at > now()`. A cleanup job is not yet
implemented.

---

## Transactional outbox

### `outbox_events`

| Column | Type | Constraints | Notes |
|---|---|---|---|
| `id` | `text` | PK | `evt_…` |
| `topic` | `text` | NOT NULL | e.g. `payment.succeeded` |
| `aggregate_type` | `text` | NOT NULL | `payment` |
| `aggregate_id` | `text` | NOT NULL | payment id |
| `payload` | `jsonb` | NOT NULL | event body |
| `attempts` | `int` | NOT NULL DEFAULT 0 | |
| `available_at` | `timestamptz` | NOT NULL DEFAULT `now()` | retry schedule |
| `delivered_at` | `timestamptz` | | `NULL` = pending |
| `last_error` | `text` | | |
| `created_at` | `timestamptz` | NOT NULL DEFAULT `now()` | |

Index `outbox_events_pending_idx` on `(available_at) WHERE delivered_at IS NULL`.

Claim query:

```sql
SELECT … FROM outbox_events
WHERE delivered_at IS NULL AND available_at <= now()
ORDER BY created_at
FOR UPDATE SKIP LOCKED
LIMIT $1;
```

---

## Notifications

### `notification_preferences`

| Column | Type | Notes |
|---|---|---|
| `user_id` | `text` PK FK → `users(id)` | |
| `email` | `boolean` NOT NULL DEFAULT true | |
| `sms` | `boolean` NOT NULL DEFAULT true | |
| `quiet_from` / `quiet_to` | `smallint` | hours 0–23, WAT; equal values mean "off" |

### `notifications`

| Column | Type | Notes |
|---|---|---|
| `id` | `text` PK | |
| `user_id` | `text` NOT NULL FK | |
| `channel` | `text` NOT NULL | `email` / `sms` |
| `template` | `text` NOT NULL | e.g. `payment.succeeded` |
| `dedupe_key` | `text` NOT NULL UNIQUE | exactly-once guard |
| `status` | `text` NOT NULL DEFAULT `'PENDING'` | |
| `provider_ref` | `text` | |
| `error` | `text` | |
| `sent_at` | `timestamptz` | |
| `created_at` | `timestamptz` NOT NULL DEFAULT `now()` | |

---

## Triggers

### `triggers`

| Column | Type | Notes |
|---|---|---|
| `id` | `text` PK | |
| `kind` | `text` NOT NULL | `cron` / `event` |
| `name` | `text` NOT NULL | |
| `user_id` | `text` FK → `users(id)` | |
| `config` | `jsonb` NOT NULL | rule definition |
| `enabled` | `boolean` NOT NULL DEFAULT true | |
| `created_at` | `timestamptz` NOT NULL DEFAULT `now()` | |

### `trigger_runs`

| Column | Type | Notes |
|---|---|---|
| `id` | `text` PK | |
| `trigger_id` | `text` NOT NULL FK → `triggers(id)` | |
| `fired_at` | `timestamptz` NOT NULL DEFAULT `now()` | |

UNIQUE `(trigger_id, fired_at)` — the database-level exactly-once guard
complementing the `Locker` interface.

---

## Reconciliation

### `recon_exceptions`

| Column | Type | Notes |
|---|---|---|
| `id` | `text` PK | |
| `business_date` | `date` NOT NULL | |
| `kind` | `text` NOT NULL | `MISSING_IN_LEDGER`, `MISSING_IN_SETTLEMENT`, `AMOUNT_MISMATCH`, `STATUS_MISMATCH` |
| `reference` | `text` | |
| `expected_amount` | `bigint` | settlement amount |
| `actual_amount` | `bigint` | ledger amount |
| `detail` | `jsonb` | |
| `status` | `text` NOT NULL DEFAULT `'OPEN'` | `OPEN` / `RESOLVED` |
| `created_at` | `timestamptz` NOT NULL DEFAULT `now()` | |

---

## Audit

### `audit_log`

| Column | Type | Notes |
|---|---|---|
| `id` | `bigserial` PK | |
| `actor` | `text` NOT NULL | admin user id |
| `action` | `text` NOT NULL | e.g. `wallet.freeze`, `payment.reverse` |
| `reason` | `text` | |
| `target` | `text` | |
| `detail` | `jsonb` | |
| `prev_hash` | `text` | previous row's hash |
| `hash` | `text` NOT NULL | hash chaining |
| `created_at` | `timestamptz` NOT NULL DEFAULT `now()` | |

Append-only by convention; the hash-chain writer and verifier are roadmap items.

---

## Devices, sessions and one-time codes (migration `0011`, ADR 0015)

`users` gains `phone_verified_at`, `email_verified_at` and `security_hold_until`
(a timestamp until which security changes are refused and outflows capped).
`sessions` gains `device_id`, `family_id` and `kind`
(`LEGACY` | `DEVICE` | `ADMIN_CONSOLE`; existing rows are `LEGACY`).

### `devices`

One row per phone that has registered a key. `public_key` is the device key and
`approval_public_key` the biometric-bound approval key (ADR 0016), both base64
SPKI DER, ECDSA P-256. `status` is `PENDING` | `ACTIVE` | `REVOKED`;
`devices_one_active_per_user` (UNIQUE on `user_id` WHERE `status = 'ACTIVE'`)
enforces one active device per account. `restricted_until` ends the new-device
outflow cap. `attestation` is `UNVERIFIED` until the verification adapters ship.
Retention: 13 months after revocation.

### `device_enrollments`

A new-device login in progress: which SMS code it waits on, whether liveness is
required, and when each step finished. Expires 30 minutes after creation.
Retention: 13 months.

### `refresh_tokens`

Rotating refresh tokens, stored as SHA-256 hashes. A family is one login on one
device; `used_at` + `successor_id` record rotation, and reuse outside the grace
window revokes the family. Indexed by family, user and expiry. Retention: 13
months after expiry.

### `otp_challenges`

SMS one-time codes. Only `code_hmac` (HMAC-SHA256 with `OTP_HMAC_KEY`) is
stored. `attempts` is incremented atomically before each comparison (at most 5).
Indexed by `(phone, created_at)` for per-phone send limits and by `created_at`
for the global daily budget. Retention: deleted 24 hours after expiry.

### Optional email (migration `0012`)

`users.email` is nullable: phone-first signup creates users without one.
Uniqueness is a partial unique index `users_email_key` on `lower(email)` over
non-NULL emails, so it is now case-insensitive and any number of users may have
no email. The index keeps the old constraint's name, which the identity store
maps to `email_taken`. A later migration narrows it to verified emails only
(ADR 0015 §3).

### `approval_challenges` (migration `0014`)

The exact text a phone signs to approve one action (ADR 0016). Unique on
`(user_id, action, idempotency_key)`. `consumed_at` is set in the same
transaction as the payment or security change it approves. Retention: kept with
the payment that references it; unconsumed rows are deleted 7 days after expiry.

`payments` gains `approval_id`, `approval_method` (`BIOMETRIC` | `PIN`) and
`request_hash`; `payments_approval_idx` (UNIQUE) allows one payment per approval.
`users` gains `pin_hash` (Argon2id), `pin_failed_attempts` and `pin_locked_at`.
`devices` gains `approval_key_set_at`, set when the approval key is replaced.

### `pin_resets` (migration `0016`)

A PIN reset in progress (ADR 0016 §5): `otp_done_at` and `liveness_done_at` record
the steps; `completed_at` is set in the transaction that swaps the PIN. The partial
unique index `pin_resets_one_open_idx` allows one open reset per user. A new reset
inherits `liveness_failures` from the last day's unfinished ones. Retention: 13
months after it ends.

### `auth_nonces` (migration `0013`)

Single-use server nonces for device login, refresh and enrollment steps; only
a SHA-256 is stored. A nonce lives 60 seconds, and consuming it is one
`UPDATE … WHERE consumed_at IS NULL AND expires_at > now`. Retention: deleted
by a janitor once expired. Migration `0013` also adds
`device_enrollments.cancelled_at` (set after three failed liveness checks).

### `webhook_deliveries` (migration `0015`)

Processed webhook event ids for replay dedupe. The id is derived from the event
type and Paystack `data.id`, falling back to `data.reference`, then a SHA-256 of
the body. Only the derived id and timestamps are stored (no raw payload or PII).
Retention: 7 days (`WEBHOOK_DEDUPE_RETENTION`), removed by a janitor. A failed
resolve deletes the claim so Paystack's retry is processed.

## Invariants to remember

1. `ledger_entries.amount > 0` and `direction ∈ {debit, credit}` (DB CHECK).
2. Per transaction, `Σ debit = Σ credit` (application; DB cannot express it
   cheaply without a trigger).
3. No balance column; all balances are derived.
4. Reversals are new rows with `reversal_of` set; originals are immutable.
5. `payments.idempotency_key` is unique per `(user_id, kind)`, and only when non-null.
6. Outbox rows are pending until `delivered_at IS NOT NULL`.