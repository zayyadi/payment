# HTTP API

Base URL locally: `http://localhost:8080`. The machine-readable contract is
[`api/openapi.yaml`](../api/openapi.yaml).

## Conventions

| Topic | Rule |
|---|---|
| Money | `int64` **kobo** (`₦1 = 100`). Never floats. |
| Currency | Always `NGN` in v1. |
| Content type | `application/json` for requests and responses (statements can be `text/csv`). |
| Request id | Send `X-Request-Id` if you want to correlate; otherwise one is generated and echoed. |
| Time | RFC 3339. |
| Payment states | `INITIATED`, `PENDING`, `AWAITING_CONFIRMATION`, `SUCCEEDED`, `FAILED`, `REVERSED`. |

### Authentication

Register or log in to obtain an opaque session token, then send it as a bearer
token on every user-scoped endpoint:

```
Authorization: Bearer <token>
```

Missing or invalid/expired/revoked → `401 {"error":"unauthenticated"}`. Tokens
are server-side sessions (the database stores only a SHA-256 hash) and last
`AUTH_SESSION_TTL` (default 30 days). `POST /v1/auth/logout` revokes the current
token. The unauthenticated routes are `/v1/auth/register`, `/v1/auth/login`,
`/v1/auth/signup/*`, the Paystack webhook, and the health probes.

Phone signup and device login (below) issue device-bound tokens instead: a
15-minute access token and a 30-day refresh token (ADR 0015). Every response
carries `X-Server-Time` (unix seconds) so the app can correct its clock.

### Idempotency

Mutating endpoints accept:

```
Idempotency-Key: <opaque string>
```

- Replay with the same key **and identical body** within 24h → the original
  status + body, plus `Idempotency-Replayed: true`.
- Same key, **different body** → `409 {"error":"idempotency_key_reuse"}`.
- No key → no replay protection (but the payments table still dedupes on the key
  when one is supplied through the service).
- The payments table dedupes per **user and payment kind**: the same key on
  `/v1/transfers` and `/v1/topups` is two different requests, and another user's
  key never matches yours. Clients should still send a fresh random UUID per
  logical operation and reuse it only for retries of that operation.

Only 2xx responses are stored for replay (a failed request is not frozen for the
TTL). Keys are **scoped to the authenticated user**: the same key used by a
different account is treated as reuse (`409`), not a replay. The window is
`IDEMPOTENCY_TTL` (default 24h).

### Error envelope

```json
{ "error": "insufficient_funds" }
```

| HTTP | `error` | Cause |
|---|---|---|
| 400 | `invalid_json` | malformed body |
| 400 | `invalid_body` | body unreadable / too large |
| 400 | `invalid_from` / `invalid_to` / `invalid_range` | bad statement range |
| 401 | `unauthenticated` | missing / invalid / expired bearer token |
| 401 | `invalid_credentials` | wrong identifier or password on login |
| 401 | `totp_required` | admin 2FA is on and `X-TOTP-Code` is missing/wrong |
| 401 | `invalid_totp` | wrong code when confirming 2FA |
| 401 | `invalid_signature` | bad Paystack webhook signature |
| 403 | `forbidden` | caller is not an admin |
| 404 | `not_found` | unknown payment / user |
| 409 | `idempotency_key_reuse` | key reused with a different body |
| 409 | `audit_chain_broken` | audit log verification failed |
| 429 | `rate_limited` | too many requests (per-IP or per-user limit) |
| 409 | `handle_taken` / `email_taken` / `phone_taken` | registration collision |
| 422 | `invalid_amount` / `invalid_request` | validation failed |
| 422 | `invalid_<field>` | registration field rejected (e.g. `invalid_password`) |
| 422 | `unknown_recipient` | P2P recipient handle does not exist |
| 422 | `insufficient_funds` | wallet cannot cover the amount |
| 422 | `kyc_required` | unverified user cannot send, top up or withdraw |
| 422 | `limit_exceeded` | would exceed the tier's daily limit |
| 422 | `wallet_frozen` | wallet is frozen |
| 422 | `invalid_bvn` / `invalid_nin` / `no_documents` | KYC input invalid |
| 422 | `not_reversible` | payment cannot be reversed (not succeeded, or a withdrawal) |
| 422 | `invalid_threshold` | credit-alert threshold must be > 0 |
| 400 | `invalid_date` | recon date must be `YYYY-MM-DD` |
| 422 | `verification_failed` | the identity provider did not verify the document |
| 501 | `statements_unavailable` | statement reader not wired |
| 500 | `internal_error` | unexpected failure (logged with `request_id`) |

---

## Endpoints

### `GET /healthz`

Liveness. Always `200 {"status":"ok"}`.

### `GET /readyz`

Readiness. Pings the database and reports the outbox queue.

```json
{
  "status": "ready",
  "details": {
    "db": "ok",
    "outbox_pending": 0,
    "outbox_oldest_pending_seconds": 0,
    "outbox_dead_lettered": 0
  }
}
```

Returns `503` with `"status":"unavailable"` when the database is unreachable or
the oldest pending event is older than `READY_MAX_OUTBOX_LAG` (default 5m).

---

### `POST /v1/auth/register`

Create an account. Unauthenticated.

**Body**

```json
{ "handle": "ada", "email": "ada@example.com", "phone": "+2348012345678", "password": "s3cret-pass" }
```

- `handle` — 3–30 chars of `a-z 0-9 _` (a leading `@` is accepted and stripped;
  stored lower-case).
- `password` — 8–128 characters, stored as Argon2id.

**Responses**

| Status | When | Body |
|---|---|---|
| `201` | created | `{"token":"…","user":{…}}` |
| `409` | handle/email/phone taken | `{"error":"handle_taken"}` etc. |
| `422` | validation failed | `{"error":"invalid_password","data":{"message":"…"}}` |

### `POST /v1/auth/login`

Log in by email, phone or `@handle`. Unauthenticated.

```json
{ "identifier": "ada@example.com", "password": "s3cret-pass" }
```

`200 {"token":"…","user":{…}}` on success; `401 {"error":"invalid_credentials"}`
otherwise (an unknown identifier and a wrong password are indistinguishable).

### Phone signup (mobile app, ADR 0015)

Three unauthenticated steps, throttled per IP like login. With the default
in-house SMS provider (`SMS_PROVIDER=simulated`), nothing is sent: open
`/dev/sms?phone=0801…` in a browser to read the code. That page exists only
with the simulated provider, which is refused in production.

1. `POST /v1/auth/signup/start` `{"phone":"0801 234 5678"}` → `202
   {"otp_id":"otp_…","expires_in":300}`. Nigerian mobile numbers only;
   stored as E.164 (`+2348012345678`). The answer is the same for a number that
   already has an account: that number gets an "already has an account" SMS
   instead of a code. Limits: 3 codes per number per 15 minutes, 10 per day
   (`429 rate_limited`), and `OTP_DAILY_BUDGET` codes per day across all users
   (`503 sms_unavailable`).
2. `POST /v1/auth/signup/verify` `{"otp_id":"…","code":"123456"}` → `200
   {"signup_token":"…"}`, valid 15 minutes. Wrong, unknown, used and expired
   codes all return `422 invalid_code`; the 6th attempt on a code returns
   `429 too_many_attempts`.
3. `POST /v1/auth/signup/complete`:

   ```json
   { "signup_token": "…", "handle": "ada", "password": "s3cret-pass",
     "device": { "public_key": "<base64 SPKI P-256>",
                 "approval_public_key": "<base64 SPKI P-256>",
                 "platform": "ANDROID", "model": "Tecno Spark 10" } }
   ```

   `201 {"access_token","access_expires_at","refresh_token",
   "refresh_expires_at","device_id","user"}`. The new user has a verified
   phone and no email (`email` is omitted from the user object). Errors:
   `401 invalid_signup_token`, `409 handle_taken | phone_taken` (a used
   signup token reports `phone_taken`), `422 invalid_handle | invalid_password
   | invalid_device.public_key | invalid_device.approval_public_key |
   invalid_device.platform | invalid_device.model`.

### Device sessions (mobile app, ADR 0015)

**Signed requests.** On a device session, every `POST`, `PUT`, `PATCH` and
`DELETE`, including logout, carries:

```
X-Device-Id: dev_…
X-Device-Ts: <unix seconds, server time>
X-Device-Signature: base64 DER ECDSA (P-256, SHA-256) by the device key over
    "req/v1\n<METHOD>\n<path>\n<X-Device-Ts>\n<Idempotency-Key or ->\n<hex sha256 of body>"
```

Missing or wrong → `401 device_proof_required`. A timestamp more than 5 minutes
off → `401 clock_skew` with `data.server_time`. A device that is no longer
active → `401 device_not_active`. `GET` requests need only the bearer token.
Legacy sessions (from `/v1/auth/register` and password-only login) are not
asked for a signature.

**`GET /v1/auth/nonce`** → `{"nonce","expires_at"}`. Single-use, valid 60
seconds. Login, refresh and enrollment steps sign one, so a captured signature
cannot be replayed.

**`POST /v1/auth/login` with a device.** Body: `identifier` (phone in any
format, handle or email), `password`, `nonce`, `signature`, and either:
- `device_id`: this phone is the account's active device. Sign
  `"login/v1\n<device_id>\n<nonce>"`; the response is `200` with the token pair.
- `device{public_key, approval_public_key?, platform, model}`: a new phone. Sign
  `"login/v1\nnew\n<nonce>"` with the new key; the response is `202
  {"enrollment_id","status":"OPEN","steps":["otp","liveness"],…}` and a code is
  texted to the account's phone. No tokens are returned.

Errors: `401 invalid_credentials | invalid_nonce | device_proof_required |
device_not_active`; `403 security_hold` (no new devices during a hold).

**New-device enrollment.** These endpoints are unauthenticated. Each `POST`
body is `{"nonce","signature"}`, with the new device key signing
`"enroll/v1\n<enrollment_id>\n<nonce>"`.
- `POST /v1/devices/enrollments/{id}/otp` (body also has `code`) → the
  enrollment, with `steps` updated.
- `GET /v1/devices/enrollments/{id}` → `{"status": OPEN|COMPLETED|CANCELLED|EXPIRED,
  "steps", "liveness_failures"}`. Poll this while waiting for the liveness
  check.
- `POST /v1/devices/enrollments/{id}/complete` → `200` token pair once
  `steps` is empty, otherwise `409 enrollment_incomplete`. In one transaction,
  the old device and all its sessions are revoked, the new device becomes active
  with a 24-hour `restricted_until`, and `device.enrolled` is written to the
  outbox.
- Liveness: in the prototype, an operator passes or fails the check at
  `/dev/liveness`. Three failures cancel the enrollment and put a 24-hour
  `security_hold_until` on the account. An unknown, expired or used enrollment
  returns `404 enrollment_invalid`.

**`POST /v1/auth/refresh`** `{"refresh_token","device_id","nonce","signature"}`.
The device key signs `"refresh/v1\n<device_id>\n<nonce>\n<hex sha256 of refresh_token>"`.
- Returns a new pair; the refresh token rotates on every use.
- Presenting a used token again within 60 seconds from the same device (a
  retry) returns a fresh pair.
- Any other reuse revokes the whole login (`401 refresh_token_reused`) and
  writes `security.token_reuse` to the outbox.
- A login family lives at most 90 days.

**`GET /v1/me`** → `{"user", "balance_kobo", "device_id", "approval"}`. On a
device session, `approval` is `{"pin_set","pin_locked","pin_setup_open",
"approval_key"}`.

### Approvals and the PIN (ADR 0016)

On a device session, every transfer needs the user's approval. All endpoints
here are device-signed (see above). They bypass the stored-response replay, so
no hash of a PIN is ever kept.

**`POST /v1/approvals`** asks for a challenge. `idempotency_key` (8-128
characters) is the key the money request will carry; do not send it as a header
here.

```json
{ "action": "TRANSFER", "idempotency_key": "9f2c…",
  "details": { "recipient_handle": "@chidi", "amount": 250000 } }
```

`action` is `TRANSFER`, `PIN_CHANGE` (no details) or `APPROVAL_KEY`
(`details.public_key`). The response is `200 {"challenge_id","action","message",
"methods","display","expires_at"}`. It lives 3 minutes (`APPROVAL_TTL`), and the
same request returns the same live challenge. `methods` is `["BIOMETRIC"]`,
`["PIN"]`, or empty when the user has neither.

`message` is the exact text to sign, 14 lines: `approve/v1`, challenge id, nonce,
action, user id, device id, idempotency key, amount, `NGN`, fee, total debit,
payee id (or the new key's SHA-256), payee display, payee name as displayed.
Fields that do not apply are `-`. Check it against the screen before signing. The
payee name is the `@handle` until KYC stores legal names.

Then send the real request with the same `Idempotency-Key` and:

```
X-Approval-Id: apc_…
X-Approval-Signature: base64 DER ECDSA over the message, by the approval key,
                      or by the device key when a PIN is sent
X-Approval-Pin: 6 digits (PIN method only)
```

| Status | Error |
|---|---|
| `403` | `approval_required`, `approval_invalid`, `approval_expired`, `approval_method_not_allowed`, `wrong_pin` (`data.attempts_left`), `pin_locked`, `security_hold`, `device_session_required` |
| `409` | `payment_in_progress` (retry with the **same** key), `approval_used` |
| `422` | `idempotency_key_reused`, `pin_only_limit_exceeded`, `cannot_send_to_self`, `weak_pin` |
| `429` | `too_many_approvals` (30 challenges or 10 PIN checks an hour) |

A retry of a payment that already exists returns it without a new approval.
Payments approved by PIN, or in the 24 hours after the approval key is replaced,
are capped at `PIN_ONLY_DAILY_CAP_KOBO` a day (default ₦50,000).

- **`POST /v1/me/pin`** `{"pin"}` → `204`. The first PIN, once, within 30 minutes
  of signup or enrollment: else `409 pin_already_set` or `403 pin_setup_closed`.
- **`PUT /v1/me/pin`** `{"new_pin"}` with a `PIN_CHANGE` approval → `204`.
- **`PUT /v1/devices/{id}/approval-key`** `{"public_key"}` with an `APPROVAL_KEY`
  approval, always by PIN → `204`.

**Resetting a locked or forgotten PIN** asks for the same proof as a new phone.
It works only from the account's phone, and never during a security hold
(including the first 24 hours after enrolling a phone).

1. **`POST /v1/me/pin/reset`** `{"password"}` → `200 {"reset_id","status","steps",
   "liveness_failures","expires_at"}` and texts a code. It stays open 30 minutes.
   Calling it again sends a new code and cancels the earlier reset.
2. **`POST /v1/me/pin/reset/{id}/otp`** `{"code"}` → the reset, with `otp` gone
   from `steps`.
3. The selfie check, decided at `/dev/liveness` in the prototype. Poll
   **`GET /v1/me/pin/reset/{id}`** until `steps` is empty. Three failures within
   24 hours, counted across restarts, cancel the reset and put a 24-hour security
   hold on the account.
4. **`POST /v1/me/pin/reset/{id}/complete`** `{"new_pin"}` → `204`. The lock and
   the wrong-try count are cleared, and the user is alerted. If the answer is
   lost, read the status: `COMPLETED` means the PIN changed.

| Status | Error |
|---|---|
| `403` | `wrong_password`, `security_hold`, `device_session_required` |
| `404` | `pin_reset_invalid` (unknown, expired, cancelled, completed or someone else's) |
| `409` | `pin_reset_incomplete` |
| `422` | `invalid_code`, `weak_pin` |
| `429` | `too_many_approvals` (5 password checks an hour), `rate_limited` (SMS codes), `too_many_attempts` (wrong codes) |

### `POST /v1/auth/logout`

Revokes the caller's bearer token, or for a device session the whole login
(access and refresh tokens). Returns `204`.

### `POST /v1/auth/logout-all`

Revokes every session and refresh token of the caller. Returns `204`.

### Prototype pages (simulated SMS provider only; refused in production)

- `GET /dev/sms?phone=…`: simulated SMS for one number, newest first.
- `GET /dev/liveness`: new-phone sign-ins and PIN resets waiting for a selfie check, with
  Pass and Fail buttons (`POST /dev/liveness/{id}/pass|fail`).

---

### `POST /v1/kyc`

Submit identity documents for verification. Authenticated.

```json
{ "bvn": "12345678901" }
```

Supply a `bvn` and/or `nin` (each 11 digits), optionally with `first_name`,
`last_name`, `dob` (`YYYY-MM-DD`). On success the user's `kyc_tier` rises
(one document → Tier 1 ─ ₦50k/day; BVN + NIN → Tier 2 ─ ₦500k/day) and the
updated user is returned.

| Status | When |
|---|---|
| `200` | verified; body is the updated user (`kyc_tier`, `kyc_status`) |
| `422` | `invalid_bvn`/`invalid_nin`, `no_documents`, or `verification_failed` |

Tier 0 (unverified) has a daily limit of 0, so unverified users cannot send, top
up or withdraw (`422 kyc_required`) but can still receive P2P. Exceeding the daily
limit → `422 limit_exceeded`; a frozen wallet → `422 wallet_frozen`.

The raw BVN/NIN is never stored — only the last four digits and the provider
reference are kept. `Idempotency-Key` is ignored here, because the replay store
would keep a recoverable hash of the number. A repeat runs the check again and
never lowers the tier.

---

### `POST /v1/topups`

Collect money from the user via Paystack.

**Headers:** `Authorization: Bearer <token>` (required), `Idempotency-Key` (recommended).

**Body**

```json
{
  "amount": 500000,
  "channel": "card",
  "email": "ada@example.com"
}
```

- `amount` — kobo, must be `> 0`.
- `channel` — `card` or `mobile_money`.
- `email` — optional; defaults to `<user-id>@wallet.local`.

**Responses**

| Status | When | Body |
|---|---|---|
| `201` | PSP confirmed synchronously | payment with `state: SUCCEEDED` |
| `202` | PSP outcome unknown | payment with `state: AWAITING_CONFIRMATION` |
| `422` | validation failure | error envelope |

A `202` is **not** a failure. It means "we do not know yet"; the payment is
resolved by the inquiry worker / reconciliation / webhook.

**Example**

```bash
curl -sS -X POST localhost:8080/v1/topups \
  -H 'Content-Type: application/json' \
  -H 'Authorization: Bearer <token>' \
  -H 'Idempotency-Key: topup-2026-11-22-001' \
  -d '{"amount":500000,"channel":"card","email":"ada@example.com"}'
```

```json
{
  "id": "pay_9f2c…",
  "kind": "TOPUP",
  "state": "SUCCEEDED",
  "amount": 500000,
  "currency": "NGN",
  "reference": "pay_9f2c…",
  "created_at": "2026-11-22T10:00:00Z",
  "updated_at": "2026-11-22T10:00:01Z"
}
```

---

### `POST /v1/transfers`

Instant internal P2P transfer. No PSP call on the hot path.

**Body**

```json
{ "recipient_handle": "@chidi", "amount": 250000 }
```

The recipient `@handle` is resolved to a user id; an unknown handle returns
`422 {"error":"unknown_recipient"}`.

A device session must send an approval (see *Approvals and the PIN*). A
password-only session is refused with `403 device_session_required` once the
account has a phone. The same two rules apply to withdrawals, except that a
device session gets `501 withdrawals_unavailable` until the server-side
account-name lookup exists.

**Responses**

| Status | When |
|---|---|
| `201` | transfer settled (state `SUCCEEDED`) |
| `422` | `insufficient_funds`, invalid amount/handle |
| `409` | idempotency key reuse with a different body |
| `401` | missing user |

**Example**

```bash
curl -sS -X POST localhost:8080/v1/transfers \
  -H 'Content-Type: application/json' \
  -H 'Authorization: Bearer <token>' \
  -H 'Idempotency-Key: p2p-001' \
  -d '{"recipient_handle":"@chidi","amount":250000}'
```

---

### `POST /v1/withdrawals`

Pay out to a verified bank account. The wallet is debited (held) immediately.

**Body**

```json
{
  "amount": 100000,
  "account_name": "Ada Okafor",
  "account_number": "0123456789",
  "bank_code": "058"
}
```

**Responses**

| Status | When |
|---|---|
| `202` | accepted / processing (`PENDING`) or outcome unknown (`AWAITING_CONFIRMATION`) |
| `422` | `insufficient_funds`, missing bank fields |

On PSP rejection the hold is reversed and the payment becomes `FAILED`. On
acceptance the payment stays `PENDING` and the **settlement worker** resolves it
via Paystack's transfer-verify endpoint: success → `SUCCEEDED` (emit
`withdrawal.settled`), late failure → the hold is reversed and it becomes
`FAILED`. The transfer webhook drives the same resolution through
`Service.Resolve`.

---

### `GET /v1/payments/{id}`

Returns the caller's payment. `404 not_found` if it does not exist or belongs to
another user (ownership is not leaked).

```bash
curl -sS localhost:8080/v1/payments/pay_9f2c… -H 'Authorization: Bearer <token>'
```

---

### `GET /v1/statements`

Returns ledger entries for the caller's wallet.

**Query params**

| Param | Default | Format |
|---|---|---|
| `from` | now − 30 days | RFC 3339 |
| `to` | now | RFC 3339 |
| `limit` | 50 | integer 1–200 (values above 200 are clamped) |
| `cursor` | — | opaque token from the previous page's `next_cursor` |
| `format` | `json` | `json` or `csv` |

**JSON response**

```json
{
  "account_id": "acct_…",
  "from": "2026-10-23T00:00:00Z",
  "to": "2026-11-22T00:00:00Z",
  "net": 250000,
  "lines": [
    {
      "cursor": "MQ",
      "transaction_id": "txn_…",
      "reference": "pay_…",
      "direction": "credit",
      "amount": 500000,
      "created_at": "2026-11-22T10:00:01Z"
    }
  ],
  "next_cursor": "Mg"
}
```

Lines are oldest first. Pass `cursor=<next_cursor>` to get the next page; the
field is absent on the last page. `limit` above 200 is clamped to 200, and a
malformed cursor returns `400 invalid_cursor`. `net` is `Σ credits − Σ debits`
over the returned page; summing all pages equals the change in balance over the
window.

`format=csv` returns an attachment with header
`created_at,transaction_id,reference,direction,amount` and sets
`X-Next-Cursor` when another page exists.

---

### Admin endpoints

All admin routes require a bearer token **and** the caller's user id to be in
`ADMIN_USER_IDS`; otherwise `403 forbidden`. Every action writes a hash-chained
audit entry.

| Method | Path | Notes |
|---|---|---|
| `POST` | `/v1/admin/wallets/{userID}/freeze` | body `{"reason":"..."}`; sets wallet `FROZEN` |
| `POST` | `/v1/admin/wallets/{userID}/unfreeze` | sets wallet `ACTIVE` |
| `POST` | `/v1/admin/payments/{id}/reverse` | body `{"reason":"..."}`; reverses a succeeded top-up/transfer |
| `GET` | `/v1/admin/audit?limit=N` | recent audit entries, newest first |
| `POST` | `/v1/admin/audit/verify` | walks the hash chain; `409` if tampered |
| `GET` | `/v1/admin/recon/exceptions?limit=N` | open reconciliation exceptions |
| `POST` | `/v1/admin/recon/exceptions/{id}/resolve` | body `{"reason":"..."}`; marks it `RESOLVED` |
| `POST` | `/v1/admin/recon/run` | body `{"date":"YYYY-MM-DD"}` or `{"from":"...","to":"..."}` (max 31 days; blank = yesterday) |
| `POST` | `/v1/admin/users/{userID}/kyc` | body `{"tier":3,"reason":"..."}`; sets the KYC tier manually |
| `POST` | `/v1/admin/totp/enroll` | returns `{"secret":"...","otpauth_uri":"otpauth://..."}` |
| `POST` | `/v1/admin/totp/confirm` | body `{"code":"123456"}`; enables 2FA for the admin |

**Admin 2-factor:** once enabled, every admin call must include the header
`X-TOTP-Code: <current 6-digit code>` (missing/wrong → `401 totp_required`).

**Admin web page:** `GET /admin` serves a small built-in console (log in, enroll
TOTP, freeze/unfreeze, reverse, KYC tier, audit, recon list/resolve/run). It
calls the same `/v1/admin` API.

### User routes: credit alerts

| Method | Path | Notes |
|---|---|---|
| `PUT` | `/v1/triggers/credit-alert` | body `{"threshold_kobo":100000}`; notify when a top-up credit is above this |
| `GET` | `/v1/triggers` | list the caller's triggers |

Reversal posts a **compensating ledger transaction**, moves the payment to
`REVERSED`, emits `payment.reversed` and records the audit entry in one
transaction. Only a `SUCCEEDED` top-up or transfer is reversible; a withdrawal
whose payout already left returns `422 not_reversible`. The ledger reversal is
unguarded, so the wallet may go negative (PRD F-5); the gate blocks further
outbound movement until funds return.

```bash
curl -sS -X POST localhost:8080/v1/admin/payments/pay_9f2c…/reverse \
  -H 'Authorization: Bearer <admin-token>' -H 'Content-Type: application/json' \
  -d '{"reason":"confirmed fraud"}'
```

---

### `POST /v1/webhooks/paystack`

Paystack calls this on charge/transfer events.

- The handler verifies the `x-paystack-signature` header (HMAC-SHA512 of the raw
  body with `PAYSTACK_SECRET_KEY`).
- It then calls `Service.VerifyCharge(reference)`, which **asks Paystack for the
  authoritative status** and resolves the payment through the state machine.
- It never credits based on the webhook body alone.
- A valid signature always yields `200 {"status":"ok"}`; transient settlement
  errors are logged and left to the retry/reconciliation path.

Bad signature → `401 {"error":"invalid_signature"}`.

The endpoint is unauthenticated and therefore rate limited per client IP
(default `20 req/s`, burst `40`; configurable via `WEBHOOK_RATE_LIMIT_PER_SEC`
and `WEBHOOK_RATE_LIMIT_BURST`). Over-budget requests get
`429 {"error":"rate_limited"}` with `Retry-After: 1`.

---

## Payment lifecycle cheat-sheet

The idempotency key is claimed (row created `INITIATED`) before any side effect,
so these are the transitions a client observes:

```
TOPUP success            INITIATED → SUCCEEDED
TOPUP PSP timeout        INITIATED → AWAITING_CONFIRMATION → (verify) SUCCEEDED|FAILED
TOPUP PSP reject         INITIATED → FAILED
TRANSFER                 INITIATED → SUCCEEDED
WITHDRAWAL accepted      INITIATED → PENDING        (settlement worker: → SUCCEEDED)
WITHDRAWAL rejected      INITIATED → FAILED         (hold reversed)
WITHDRAWAL timeout       INITIATED → AWAITING_CONFIRMATION → (verify) SUCCEEDED|FAILED
CLAIM abandoned / 404    INITIATED → FAILED         (worker recovery)
REVERSAL of success      SUCCEEDED → REVERSED
```