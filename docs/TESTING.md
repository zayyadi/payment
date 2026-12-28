# Local testing with Swagger UI

This guide stands up the API locally, lets you exercise every flow from the
built-in Swagger UI, and lists the exact payloads to paste.

## 1. What is running

| Component | Address | Notes |
|---|---|---|
| API | <http://localhost:8080> | the Go server |
| **Swagger UI** | <http://localhost:8080/docs> | same origin as the API (no CORS issues) |
| OpenAPI document | <http://localhost:8080/openapi.yaml> | served by the server |
| Admin web page | <http://localhost:8080/admin> | simple console: login, TOTP, freeze, reverse, KYC tier, audit, recon |
| Postgres | `localhost:55432` | container `payments-postgres-dev` |
| Mock Paystack | `127.0.0.1:9999` | `scripts/mock-paystack.py` |

The server was started with:

```
DATABASE_URL=postgres://payments:payments@127.0.0.1:55432/payments?sslmode=disable
PAYSTACK_SECRET_KEY=sk_test_mock
PAYSTACK_BASE_URL=http://127.0.0.1:9999
KYC_PROVIDER=fake
ADMIN_USER_IDS=usr_...   # the id returned when you register the admin user
MIGRATE_ON_START=true
```

`PAYSTACK_BASE_URL` points at the mock, so charges and payouts succeed without
real Paystack credentials. `KYC_PROVIDER=fake` verifies any BVN/NIN that isn't
all zeroes. Register the admin user (e.g. `boss@example.com`) first, copy the `id` from the
response into `ADMIN_USER_IDS`, then restart the API; that user is the only admin.

### Demo data from the smoke test

A verification run already created these accounts (password `password1`):

| Handle | Email | State |
|---|---|---|
| `ada` | `ada@example.com` | KYC tier 1, ₦500 topped up, one transfer reversed |
| `chidi` | `chidi@example.com` | recipient |
| `boss` | `boss@example.com` | **admin** |

You can log in as any of them, or register new ones. To start from a clean slate
(destructive — deletes all local data):

```bash
podman exec payments-postgres-dev psql -U payments -d payments \
  -c 'DROP SCHEMA public CASCADE; CREATE SCHEMA public;'
make migrate DATABASE_URL='postgres://payments:payments@127.0.0.1:55432/payments?sslmode=disable'
```

## 2. Restart / one-command launcher

If the stack is not running (or you reset it):

```bash
scripts/local-up.sh
```

It starts the Postgres container on `:55432`, applies migrations, starts the mock
Paystack on `:9999`, and runs the API on `:8080`. `Ctrl-C` stops the API and the
mock; the Postgres container is left running (stop it with
`podman stop payments-postgres-dev`).

## 3. Using Swagger UI

1. Open <http://localhost:8080/docs>.
2. Call **`POST /v1/auth/register`** (or `/login`), copy the `token` from the response.
3. Click **Authorize** (top right). Paste the token **without** the `Bearer `
   prefix and click Authorize. Swagger sends `Authorization: Bearer <token>`.
4. Run any authenticated endpoint with **Try it out** → **Execute**.

> All amounts are **kobo** integers: `₦1 = 100`, so `50000` = ₦500.

## 4. Walkthrough

### 4.1 Register and log in

`POST /v1/auth/register`

```json
{ "handle": "ada", "email": "ada@example.com", "phone": "+2348010000001", "password": "password1" }
```

`201` → `{"token":"…","user":{…}}`. Copy `token`, click **Authorize**, paste it.

`POST /v1/auth/login` (identifier can be email, phone or `@handle`):

```json
{ "identifier": "ada@example.com", "password": "password1" }
```

### 4.2 Verify identity (KYC)

Unverified users (tier 0) **cannot** send, top up or withdraw. Verify first.

`POST /v1/kyc`

```json
{ "bvn": "12345678901" }
```

- One document → **tier 1** (₦50,000/day).
- BVN **and** NIN → **tier 2** (₦500,000/day):

```json
{ "bvn": "12345678901", "nin": "10987654321" }
```

An all-zero number (e.g. `"00000000000"`) is rejected by the fake provider →
`422 verification_failed`. The response includes `kyc_tier` and `kyc_status`.

### 4.3 Top up

`POST /v1/topups` (optional `Idempotency-Key` header)

```json
{ "amount": 50000, "channel": "card" }
```

`201` with `state: SUCCEEDED` (the mock Paystack confirms immediately). `channel`
is `card` or `mobile_money`.

### 4.4 Send money (P2P)

Register a recipient first (e.g. `chidi`), then:

`POST /v1/transfers`

```json
{ "recipient_handle": "@chidi", "amount": 20000 }
```

`201`, `state: SUCCEEDED`. The sender's wallet is debited instantly; no PSP call.

Errors you may hit: `422 insufficient_funds`, `422 unknown_recipient`,
`422 kyc_required`, `422 limit_exceeded`, `422 wallet_frozen`.

### 4.5 Withdraw

`POST /v1/withdrawals`

```json
{ "amount": 10000, "account_name": "Ada Okafor", "account_number": "0123456789", "bank_code": "058" }
```

Returns `202` with `state: PENDING`. The **settlement worker** asks the mock PSP
and moves it to `SUCCEEDED` within ~30–60s (default `SETTLEMENT_POLL_INTERVAL` /
`SETTLEMENT_MIN_AGE`). Re-fetch with `GET /v1/payments/{id}` to watch it settle.

### 4.6 Read payments and statements

- `GET /v1/payments/{id}` — only the owner can read it (another user gets `404`).
- `GET /v1/statements` — JSON; add `?format=csv` for CSV, `?from=&to=` (RFC 3339)
  to narrow the window. `net` is credits − debits.

### 4.7 Admin actions (log in as `boss@example.com`)

Every admin call requires the bearer token of a user whose id is in
`ADMIN_USER_IDS`.

| Endpoint | Body | Effect |
|---|---|---|
| `POST /v1/admin/wallets/{userID}/freeze` | `{"reason":"fraud"}` | blocks all debits |
| `POST /v1/admin/wallets/{userID}/unfreeze` | `{"reason":"cleared"}` | re-enables |
| `POST /v1/admin/payments/{id}/reverse` | `{"reason":"fraud"}` | compensating ledger txn + `REVERSED` |
| `GET /v1/admin/audit?limit=50` | — | audit entries, newest first |
| `POST /v1/admin/audit/verify` | — | verifies the hash chain |
| `GET /v1/admin/recon/exceptions` | — | open recon exceptions |

To reverse something, first copy a payment `id` from a top-up or transfer
response. Reversal only works on a `SUCCEEDED` top-up or transfer; a withdrawal
returns `422 not_reversible`.

A frozen wallet then fails money movement with `422 wallet_frozen` (you can
freeze `chidi` and have `ada` try to send to them — actually the gate is on the
**sender**, so freeze `ada` instead).

### 4.8 Webhook (optional, not via Swagger)

`POST /v1/webhooks/paystack` verifies an HMAC-SHA512 signature of the raw body with
`PAYSTACK_SECRET_KEY`; a wrong signature returns `401`. It is hard to call from
Swagger because of the exact-body signature, so exercise it with curl if needed.

## 5. curl equivalents

```bash
B=http://localhost:8080

# register
curl -s -X POST $B/v1/auth/register -H 'Content-Type: application/json' \
  -d '{"handle":"ada","email":"ada@example.com","phone":"+2348010000001","password":"password1"}'

# (copy the token) then:
TOKEN=...

curl -s -X POST $B/v1/kyc -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"bvn":"12345678901"}'

curl -s -X POST $B/v1/topups -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -H 'Idempotency-Key: tu-1' \
  -d '{"amount":50000,"channel":"card"}'

curl -s -X POST $B/v1/transfers -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -H 'Idempotency-Key: tr-1' \
  -d '{"recipient_handle":"@chidi","amount":20000}'

curl -s $B/v1/statements -H "Authorization: Bearer $TOKEN"
```

## 6. Caveats

- The mock Paystack always succeeds; it does not exercise timeouts or declines.
  Use the integration tests for the `AWAITING_CONFIRMATION` paths.
- The Smile ID and Paystack **settlement** adapters are not validated against the
  real providers; this local setup uses the fake KYC provider and the settled
  mock. Reconciliation is disabled (`RECON_ENABLED=false`).
- Swagger UI loads its bundle from unpkg, so the browser needs internet access.
- Admin TOTP is optional per admin; admin access is the `ADMIN_USER_IDS` allowlist.

## 7. Teardown

```bash
podman stop payments-postgres-dev      # keep the data
podman rm -f payments-postgres-dev     # delete the container (data too)
```