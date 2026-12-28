# Simple Guide — how this system works

This is the "explain it like I'm new" version of the docs. Short sentences,
no jargon.

## What it is

A wallet app for Nigerian Naira (NGN):

- People sign up by phone and verify their identity (KYC).
- They add money by card or mobile money (through Paystack).
- They send money to each other by `@handle` — instantly.
- They withdraw to a bank account (through Paystack).
- The Android app signs payments on the phone with a fingerprint or a 6-digit PIN.
- Admins can freeze wallets, reverse payments, and see an audit log.
- A nightly job checks our records against Paystack's settlement file.

## The big pieces

| Piece | What it does | Folder |
|---|---|---|
| `api` | HTTP routes, request/response JSON, auth checks | `internal/api` |
| `identity` | Sign up, log in, sessions, `@handle` lookup | `internal/identity` |
| `kyc` | Verify BVN/NIN, set tier limits, block frozen wallets | `internal/kyc` |
| `payments` | Payment states and the main money flows | `internal/payments` |
| `ledger` | Double-entry bookkeeping (the source of truth for balances) | `internal/ledger` |
| `events` | Outbox: every state change is saved, then delivered | `internal/events` |
| `admin` / `audit` | Freeze, reverse, and the tamper-evident audit log | `internal/admin`, `internal/audit` |
| `recon` | Compare Paystack settlement with our ledger | `internal/recon` |
| `approvals` | Phone-signed approval of a payment, and the PIN | `internal/approvals` |
| `otp` / `devicekey` | SMS one-time codes and phone keys | `internal/otp`, `internal/devicekey` |
| `webhooks` | Remember webhook event ids so a replay is ignored | `internal/webhooks` |
| `platform` | Config, DB, logging, idempotency, metrics, tracing | `internal/platform` |

## Rules the system follows

1. **Money is always integer kobo.** ₦1 = 100 kobo. No decimals.
2. **The ledger is append-only.** We never edit or delete an entry.
   To fix a mistake, we add a reversal entry.
3. **Every transaction balances.** Money taken from one account is put in
   another; the sum is always zero.
4. **We never guess a Paystack result.** If Paystack times out or errors,
   the payment goes to `AWAITING_CONFIRMATION` and a worker asks Paystack
   again later. It is never marked failed just because we didn't hear back.
5. **Retries are safe.** Send an `Idempotency-Key` header and a repeat
   request returns the same response. Keys belong to the logged-in user.
6. **No double-spend.** A wallet cannot go below zero; a withdrawal or top-up
   claims its key before any money moves.
7. **No double-credit.** Two workers resolving the same payment cannot both
   credit it.
8. **Limits by KYC tier.** Tier 0 = cannot send/add/withdraw (can still
   receive). Tier 1 = ₦50k/day. Tier 2 = ₦500k/day. Tier 3 = ₦5M/day.
9. **Freeze stops money out.** A frozen wallet cannot send, top up, or
   withdraw.
10. **Every admin action is logged.** The audit log is hash-chained, so edits
    are detectable.
11. **A webhook replay is ignored.** Paystack signs each webhook. We also
    remember the event id for 7 days, so the same signed message cannot be
    replayed. If processing fails, the claim is released so Paystack's retry
    works.
12. **The phone approves money out.** On an account with a phone, the phone
    signs the exact payment (fingerprint, or PIN on a phone without one)
    before the money moves.
13. **Long statements come in pages.** Statements return 50 lines by default
    and up to 200. Use `next_cursor` to get the next page.
14. **Old operational rows are cleaned up.** Delivered outbox events (7 days),
    old webhook event ids (7 days), expired approval challenges, and
    resolved reconciliation exceptions (90 days) are deleted by background
    janitors. Open recon exceptions are never deleted.
15. **Alerts reach a person.** Prometheus rules trigger Alertmanager, which
    routes critical alerts sooner than warnings. Grafana shows the dashboard.
16. **Every pull request gets an AI review.** GitHub Actions sends the diff to
    Claude (using your Claude login token from `claude setup-token`, or an API
    key) with the rules from `AGENTS.md`, posts inline comments, and fails the
    `ai-review` check when a critical or high issue is found. It never builds
    the app or merges anything. See [AI_CODE_REVIEW.md](./AI_CODE_REVIEW.md).

## The money flows (in plain words)

- **Top up:** create the payment (claim the key) → ask Paystack to charge →
  if it worked, move money from the settlement account into the user's wallet
  and mark it `SUCCEEDED`.
- **Transfer (P2P):** in one database transaction, take money from the sender's
  wallet, put it in the recipient's wallet, save the payment, and save the
  event. No Paystack call on this path, so it is instant.
- **Withdraw:** claim the key → hold the money (move it to the settlement
  account) → ask Paystack to pay out → wait; a worker asks Paystack again
  later and marks it `SUCCEEDED` or returns the money and marks it `FAILED`.
- **Reverse (admin):** add a compensating ledger transaction, mark the payment
  `REVERSED`, save an event, and write an audit entry — all at once.

## Status words you will see

`INITIATED` → `PENDING` → `SUCCEEDED` / `FAILED` / `REVERSED`, plus
`AWAITING_CONFIRMATION` when Paystack's answer is unknown.

## If the main database dies

Follow [FAILOVER_RUNBOOK.md](./FAILOVER_RUNBOOK.md). Short version: stop the
old API, promote the standby database, start one API against it, check
`/readyz` and the ledger, then reconcile the gap. Rehearse it once a month.

## How to run it and click around

See [TESTING.md](./TESTING.md). In short:

```bash
scripts/local-up.sh
# then open http://localhost:8080/docs (Swagger UI)
# admin console: http://localhost:8080/admin
# metrics stack: podman compose -f ops/observability/docker-compose.yml up -d
```

The local script starts Postgres, a fake Paystack, and the API. Use the Swagger
page to register, verify KYC, top up, transfer, and call admin endpoints.

## Admin actions

Log in as a user whose id is in `ADMIN_USER_IDS`. Then you can:

- freeze or unfreeze a wallet
- reverse a succeeded top-up or transfer
- set a KYC tier by hand (for example Tier 3)
- read and verify the audit log
- list open reconciliation exceptions and mark one resolved
- re-run reconciliation for a day or a date range
- turn on 2-factor (TOTP) for your own admin account

There is a simple built-in admin page at **`/admin`**. Open it in a browser,
log in, and click the buttons. It can do everything in the list above.

## Notifications (email and SMS)

When a payment succeeds, fails, is reversed, or a withdrawal settles, the user
gets an email and an SMS.

- Email goes through **Resend**. SMS goes through **Termii**.
- No API key set? A dev sender just writes a log line, so nothing real is sent.
- Messages are deduped: one send per event per channel, even if the event is
  delivered twice.
- Quiet hours skip non-payment messages (payment messages and security alerts always send).
- A user gets at most **10 SMS per hour**.
- Users can set one rule: "tell me when money coming in is above ₦X" — this
  covers top-ups **and** received P2P transfers (`PUT /v1/triggers/credit-alert`).

## Scheduled jobs (triggers)

- A daily **08:00 WAT** job emails each user a short statement (their balance).
- Each scheduled run is recorded once, so two servers cannot send it twice.
- Users can list their rules with `GET /v1/triggers`.

## Admin 2-factor (TOTP)

1. In the admin page (or API) call **Enroll TOTP**. You get a secret and an
   `otpauth://` link. Add it to an authenticator app (Google Authenticator, etc.).
2. Type the 6-digit code and click **Confirm TOTP**.
3. From then on, every admin API call must send the current code in the
   `X-TOTP-Code` header. The admin page has a box for it.
4. The secret is stored encrypted in the database (key from
   `TOTP_ENCRYPTION_KEY`; a dev key is used in development).
5. To change the encryption key: put the new key in `TOTP_ENCRYPTION_KEY`, put
   the old key in `TOTP_ENCRYPTION_KEY_PREVIOUS`, restart, then run
   `make rotate-totp` (re-encrypts all secrets), then remove the previous key.

## Reconciliation re-run

`POST /v1/admin/recon/run` re-checkes one day (default: yesterday) or a
`from`/`to` range (max 31 days). Re-running the same day does not create
duplicate open exceptions.

## Handy commands

- **Seed demo users:** `DATABASE_URL=... go run ./cmd/seed`
  (or `make seed`). Creates/reuses `ada`, `chidi`, `ngozi` with KYC tier 2 and
  ₦1,000 each. Re-running is safe.
- **Load test:** `scripts/loadtest-run.sh 500 10s 64 50` starts a temporary,
  tuned API and runs the load test; numbers depend heavily on host load (this
  shared dev box varied 190–426 req/s). One wallet only reached ~27 req/s.
- **Backup / restore:** see [BACKUP_AND_RESTORE.md](./BACKUP_AND_RESTORE.md).
- **Check a live provider:** `go run ./cmd/verify-providers -provider resend -to you@example.com`
  (also `termii`, `smileid`, `paystack-settlement`). See
  [PROVIDER_VALIDATION.md](./PROVIDER_VALIDATION.md).
- **Metrics/traces stack:** [OBSERVABILITY.md](./OBSERVABILITY.md) (Prometheus
  alerts + OTel collector configs in `ops/`).
- **Git hook:** `make hooks` enables `.githooks/pre-commit` (lint + tests).

## Health and metrics

- `GET /healthz` — is the process alive.
- `GET /readyz` — can it serve traffic (DB reachable, outbox not backed up).
- `GET /metrics` — Prometheus numbers (requests, Paystack calls, outbox queue).
- `GET /admin` — simple admin web page.

## Tracing

- Set `TRACING_ENABLED=true` to record traces. By default they are printed to
  stdout. Set `OTEL_EXPORTER_OTLP_ENDPOINT=http://host:4318` to send them to an
  OpenTelemetry collector instead.
- Each request has a span (with `request_id`), service calls have spans, and
  each SQL query has a span.

## PSP switch

- `PSP_PROVIDER=paystack` (default) uses Paystack.
- `PSP_PROVIDER=memory` uses a simple in-memory PSP (no network) for dev/tests.
  It shows that the payments code does not depend on Paystack specifically.

## What is not done yet

- The formal 500 TPS / 1,000 TPS burst result on production-sized hardware (the
  harness and script exist; local numbers are host-load dependent).
- Grafana dashboards and Alertmanager routing (configs in `ops/` are ready).
- Live-account validation of Resend/Termii/Smile ID/Paystack settlement needs
  your real or sandbox keys (use `cmd/verify-providers`).
- Termii currently sends on the `generic` channel; switch to the transactional
  route if your account requires it.
