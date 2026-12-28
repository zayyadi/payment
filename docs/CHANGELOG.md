# Changelog

Reverse-chronological. Each entry lists **what changed**, **why**, **how to
verify**, and **what is still outstanding**. This is written to be readable by
someone who wants to understand the code, not just the diff.

---

## 2026-12-28 (M1) — Parallel correct PINs no longer lock

### Summary
Six or more payments approved at the same moment with the correct PIN could get one
refused as `pin_locked`, and one wrong PIN among them could lock the PIN early.
Attempts were counted in one transaction and cleared in another, so correct ones
piled up in between.

### Code changes, file by file
| File | Change |
|---|---|
| `internal/approvals/store_pg.go` | `tryPIN` counts, checks and records the outcome in one transaction. Replaces `countPINAttempt`, `resetPINAttempts` and `lockPIN`. |
| `internal/approvals/approvals.go` | `checkPIN` uses it. The 5-try limit and the order in ADR 0016 §4 are unchanged. An attempt finishes even if the client disconnects, so the guess still counts, and gives up after 5 seconds. |

### How to verify
`TestParallelCorrectPINsDoNotLock`, `TestDisconnectedPINAttemptIsCounted` and
`TestPINLifecycle` (`internal/api`, integration).

### Outstanding
A waiting attempt holds a database connection for up to 5 seconds. The limit of 10
attempts an hour per user bounds this, but it is kept in memory, so it applies per
server instance.

---

## 2026-12-28 (M1) — PIN reset (ADR 0016 §5)

### Summary
A locked, forgotten or never-set PIN can be reset from the account's phone with the
password, an SMS code and a selfie check. Before this, a locked PIN stayed locked,
and a phone without a fingerprint could no longer send money.

**Touched a critical path, human review required (AGENTS.md §6):**
`migrations/0016` (additive: one new table).

### Code changes, file by file
| File | Change |
|---|---|
| `migrations/0016_pin_resets.sql` | `pin_resets`, with at most one open reset per user. |
| `internal/approvals/pinreset.go`, `pinreset_pg.go` | New. `PINResets`: start, code, liveness, complete. |
| `internal/api/pinreset.go`, `router.go` | `/v1/me/pin/reset` routes, outside the idempotency store because they carry a password and a PIN. |
| `internal/api/device_auth.go` | `/dev/liveness` also lists and decides PIN resets. |
| `internal/events`, `internal/notifications` | `security.pin_reset` event and alert. **Fix:** security alerts are no longer dropped during a user's quiet hours. |
| `mobile/` | "Forgot PIN" flow; the selfie-wait screen is shared with new-phone sign-in. |

### Decisions and deviations
- **The selfie check is always required**, as for new phones. ADR 0016 would exempt
  tier 0 users with no balance history.
- **Restarting a reset keeps its failed selfie checks**, so three failures within a
  day always hold the account.
- A user who missed the 30-minute window to create a PIN can use the same flow.

### How to verify
`TestPINReset` and `TestPINResetHoldsAndLiveness` (`internal/api`, integration);
`mobile/test/pin_reset_test.dart` and `api_e2e_test.dart`.

### Outstanding
Nothing deletes old `pin_resets` or `device_enrollments` rows yet (13-month retention).

---

## 2026-12-28 (later) — Automated AI code review on pull requests

### Summary
Every pull request now gets an automated AI review before merge. The workflow
runs from the trusted base branch, reads the PR diff via the GitHub API, sends
it to an LLM with the `AGENTS.md` rules, and posts inline comments plus a
summary. Critical/high findings fail the `ai-review` check and request changes.

### Code changes
| File | Change |
|---|---|
| `.github/workflows/ai-review.yml` | `pull_request` workflow (drafts skipped, concurrency-cancelled). Grants `contents: read`, `pull-requests: write`; installs Claude Code CLI when `CLAUDE_CODE_OAUTH_TOKEN` is set; skips with a warning when no login/key is configured. |
| `scripts/ai_review.py` | Stdlib-only reviewer: PR/file fetching with pagination, critical-path diff prioritisation and truncation, `claude-cli` (Claude subscription OAuth via `claude setup-token`), OpenAI and Anthropic providers, strict JSON parsing and validation, new-side line mapping for inline comments, review posting with body-only fallback, fork-PR summary fallback, step summary, skip markers. |
| `scripts/test_ai_review.py` | 16 unit tests: JSON extraction, diff line mapping, file selection, provider calls, thresholds, skip markers, formatting. |
| `.github/workflows/ci.yml` | Runs the AI review script's unit tests in the existing test job. |
| `docs/AI_CODE_REVIEW.md`, `docs/{README,SIMPLE_GUIDE,ROADMAP}.md` | Setup, secrets/variables, required-check instructions, security notes and troubleshooting in simple language. |

### How to verify
`python3 -m unittest discover -s scripts -p 'test_*.py'` (20 tests pass).
Add `CLAUDE_CODE_OAUTH_TOKEN` (from `claude setup-token`) or an OpenAI /
Anthropic API key as a repository secret to enable the review. GitHub Models
was retired on 30 July 2026, so it is not used.

### Security
The workflow uses the standard `pull_request` event: fork PRs get a read-only
token and no secrets, while same-repo PRs can comment. Only the diff +
`AGENTS.md` are sent to the model. It never approves or merges PRs.

### Outstanding
- Add the `CLAUDE_CODE_OAUTH_TOKEN` repository secret (from `claude setup-token`)
  or an API key secret to enable the review, and optionally make the
  `ai-review` check required in branch protection/rulesets.

---

## 2026-12-28 — Remaining hardening, ops configs, and docs

### Summary
Closed the remaining tractable roadmap items without touching ledger rules or
the payment state machine:
- Statement pagination (default 50 lines, max 200, opaque cursor).
- Webhook replay dedupe by derived event id (migration `0015`).
- Retention for RESOLVED reconciliation exceptions (default 90 days).
- Termii transactional route is configurable (`TERMII_CHANNEL`, default `dnd`).
- Grafana dashboard, Alertmanager severity routing, and an expanded local
  observability compose stack.
- Improved admin console at `/admin`.
- Failover runbook and monthly game-day checklist.

### Code changes, file by file
| File | Change |
|---|---|
| `internal/ledger/statement.go` | `StatementPage` with `afterID` cursor and limit; `StatementLine.EntryID`; `Statement` kept as the unpaged helper. |
| `internal/api/statements.go`, `statements_test.go` | `limit` / `cursor` query params, `next_cursor` in JSON, `X-Next-Cursor` for CSV, 400 `invalid_cursor` / `invalid_limit`; page net. |
| `internal/webhooks/webhooks.go`, migration `0015_webhook_deliveries.sql` | SQL and in-memory `Deduper`: `Claim`, `Forget`, `Purge`. Retention: 7 days. |
| `internal/api/webhooks.go`, `router.go`, `webhooks_test.go` | Derives a stable event id (`event:data.id`, else reference, else body hash); claims before resolve; duplicate returns 200 `{"status":"duplicate"}`; resolve failure releases the claim and returns 503 so Paystack retries. |
| `internal/recon/store_pg.go`, `store_pg_integration_test.go` | `PurgeResolved` deletes only RESOLVED exceptions before a cutoff business date. |
| `internal/platform/config/config.go`, `.env.example` | `WEBHOOK_DEDUPE_RETENTION` (168h), `RECON_EXCEPTION_RETENTION` (2160h), `TERMII_CHANNEL` (`dnd` or `generic`, validated for Termii). |
| `cmd/server/main.go` | Wires the webhook deduper, two retention janitors, and passes `TERMII_CHANNEL` to both alert and OTP senders. |
| `internal/api/admin_ui.go` | API health pill, clearer layout, logout, destructive-action confirmations, coloured result panel, Enter-to-login. |
| `ops/alertmanager/alertmanager.yml`, `ops/grafana/**`, `ops/prometheus/prometheus.yml`, `ops/observability/docker-compose.yml` | Severity routing to a placeholder webhook, provisioned dashboard, Prometheus → Alertmanager link, Grafana + Alertmanager services. |
| `docs/FAILOVER_RUNBOOK.md`, `docs/{API,OBSERVABILITY,DATA_MODEL,SIMPLE_GUIDE,ROADMAP}.md` | Failover steps and game-day checklist; updated docs in simple language. |

### How to verify
- `go test ./internal/api ./internal/ledger ./internal/recon ./internal/webhooks ./internal/platform/config`
- Integration: `TestPostgresStatementPagination`, `TestPostgresWebhookDedupeAndPurge`,
  updated `TestPostgresReconcile` retention assertions.
- YAML/JSON validation of `api/openapi.yaml` and every `ops/**` config.

### Outstanding
- Velocity/fraud rules and new-payee limits (mobile M3 / ADR 0017).
- Cross-instance rate limiter backend; secrets manager integration.
- Real WAL archiving / streaming replica setup and monthly game day (runbook provided).
- Formal 500 TPS sustained / 1,000 TPS burst run on production hardware.
- Live-account validation for Resend, Termii, Smile ID and Paystack settlement.

---

## 2026-12-26 (fixes) — Ledger deadlock; recoverable BVN hash

### Summary
Two bugs found while building ADR 0016. Both fixes were approved by the owner.

**Touched a critical path, human review required:** `internal/ledger/store_pg.go`.

| File | Change |
|---|---|
| `internal/ledger/store_pg.go` | The guarded debit locks the payer's account `FOR NO KEY UPDATE` instead of `FOR UPDATE`. Two users paying each other at the same moment used to deadlock, and one got a `500` (no money was lost). Debits on one account are still serialised, so ADR 0003's overdraft guarantee holds. |
| `internal/api/router.go` | `POST /v1/kyc` no longer goes through the idempotency store, which kept a plain SHA-256 of the request for 24 hours. An 11-digit BVN or NIN could be recovered from it. |

### How to verify
`TestCrossedTransfersDoNotDeadlock` and `TestKYCLeavesNoRecoverableHash`
(`internal/api`, integration). Both failed before the fixes.

### Outstanding
Hashes already stored expire after `IDEMPOTENCY_TTL` (24 hours by default) and
the janitor deletes them.

---

## 2026-12-26 (M1) — Signed payment approval and the PIN (ADR 0016)

### Summary
A transfer from the app now needs a fingerprint, or the PIN on a phone without
one. The phone signs the exact payment; the server consumes the approval in the
same transaction as the payment.

**Touched critical paths, human review required (AGENTS.md §6):**
`migrations/0014`, `internal/payments/service.go` and `store_pg.go`. The ledger,
posting rules and state machine are unchanged.

### Code changes, file by file
| File | Change |
|---|---|
| `migrations/0014_approvals_and_pin.sql` | `approval_challenges`; PIN columns on `users`; approval columns and a one-payment-per-approval unique index on `payments`; `devices.approval_key_set_at`. |
| `internal/approvals` | New. Challenges, signature and PIN checks, lockout, PIN-only daily cap, approval-key replacement. |
| `internal/payments` | `TransferInput.Approval` is consumed first inside the transfer's transaction and recorded on the row. `list` now shares `scanPayment`. |
| `internal/api/approvals.go`, `router.go`, `payments.go` | `POST /v1/approvals`, `POST`/`PUT /v1/me/pin`, `PUT /v1/devices/{id}/approval-key`; the PIN is taken out of the headers before logging or tracing. |
| `internal/notifications` | Alerts for a locked PIN, a changed PIN and a replaced approval key. |
| `internal/platform/config` | `APPROVAL_TTL`, `PIN_ONLY_DAILY_CAP_KOBO`. |
| `mobile/` | System fingerprint prompt, PIN screens, a checked signing text, and a send screen that handles unknown outcomes. |

### Decisions and deviations
- **Password-only sessions cannot move money on an account that has a phone**
  (`403 device_session_required`). Without this, a stolen password bypassed
  approval.
- **Withdrawals on device sessions return `501`** until the server looks up the
  account name itself (ADR 0016 §3). The app has no withdrawal screen yet.
- PIN and approval routes skip the idempotency store. It keeps an unkeyed SHA-256
  of each request, from which a 6-digit PIN could be recovered.
- With a PIN, the device key signs the challenge too, and that signature is
  checked before the attempt is counted, so a thief cannot lock the owner out.
- The payee name shown and signed is the `@handle`: KYC stores no legal name yet.

### How to verify
`make test && make lint && make test-integration`; the app: `mobile/README.md`.

### Outstanding
- PIN reset (password, SMS code, liveness) is not built: a locked PIN stays
  locked. Fingerprint approval keeps working.
- New-device spending caps and new-payee rules (ADR 0017).

---

## 2026-12-26 (M1 + app) — Device login, refresh, new-phone enrollment; Android app

### Summary
The rest of ADR 0015, plus the first Android app (`mobile/`).
- **Device login:** a password plus a signature from the phone's device key.
  On a new phone the password alone gets no tokens. It starts an enrollment:
  SMS code, then a selfie check passed or failed by hand at `/dev/liveness`,
  then the old phone is signed out and the new one is limited for 24 hours.
- **Refresh tokens** rotate on every use. A retry within 60 seconds is
  forgiven; any other reuse revokes the login.
- **Every state-changing request on a device session is signed** by the device
  key, so a stolen access token is useless off the phone.

### Code changes, file by file
| File | Change |
|---|---|
| `internal/identity/device_auth.go` | `DeviceAuth`: nonces, `Login` (active or new device), `Refresh` (rotation, grace, reuse → revoke + `security.token_reuse`), `Logout`/`LogoutAll`, enrollment (`EnrollmentOTP`, `DecideLiveness`, `CompleteEnrollment` → `device.enrolled`), `VerifyRequest` (±5 min skew). The signed-message formats are exported, so client and server share one definition. |
| `internal/identity/device_store_pg.go` | Postgres `DeviceStore`; every multi-row change is one transaction. Concurrent retries in the grace window are serialised by a row lock (a race the integration test caught: two retries could revoke the whole login). |
| `internal/identity/service.go` | `ResolveSessionDetail` (session kind and device for request proof). `User.SecurityHoldUntil`. |
| `internal/api/device_auth.go`, `router.go`, `auth.go`, `dto.go` | `GET /v1/auth/nonce`, `POST /v1/auth/refresh`, device fields on `POST /v1/auth/login`, `/v1/devices/enrollments/{id}[/otp\|/complete]`, `POST /v1/auth/logout-all`, `GET /v1/me` (with balance); request-proof middleware on user and admin routes; `X-Server-Time` on every response; `/dev/liveness`. |
| `migrations/0013_auth_nonces.sql` | `auth_nonces`; `device_enrollments.cancelled_at`; index for open enrollments. |
| `cmd/server` | Wiring; nonce cleanup job; `/dev/liveness` only with the simulated SMS provider. |
| `mobile/` | Flutter Android app with a native Kotlin Keystore module. See `mobile/README.md`. |

### Decisions and deviations
- A liveness check is required for **every** new device. The ADR's tier-0
  exemption isn't wired yet; that is stricter, not weaker.
- Legacy sessions still work without request signatures until the cut-over
  migration that retires `/v1/auth/register`.
- "This wasn't me" and the outflow cap during `restricted_until` (ADR 0017) are
  not built yet. The restriction is stored but nothing enforces it.

### How it was verified
- Postgres integration tests:
  - nonce single use and expiry;
  - login and wrong key or password;
  - rotation, the grace-window retry, and reuse revoking the family and writing
    the outbox event;
  - a stolen refresh token without the key;
  - 8 parallel refreshes (5 repeated runs);
  - full new-phone enrollment, with the old phone locked out and the restriction
    set;
  - 3 liveness failures putting the account on hold;
  - request proof (tampered body, clock skew), and logout.
- An HTTP integration test of the whole flow.
- The full unit and integration suites pass. The only exception is the known
  intermittent `internal/secrets` test, which is unrelated.
- The app's API client (`mobile/test/api_e2e_test.dart`) passed signup, BVN,
  top-up, an idempotent transfer, refresh, silent refresh, re-login, new-phone
  enrollment and logout against the real server. Signing used JCA calls
  identical to the Keystore module's.
- A Java-generated P-256 key and signature verify in Go.
- **Not tested on a device:** the build machine has no virtualization for an
  emulator.

---

## 2026-12-26 (prototype) — No external services: simulated SMS inbox

### Summary
This is a prototype, so it must run with no vendor accounts. SMS now defaults to
an in-house simulated provider: nothing is sent, and messages (signup codes and
payment alerts) appear at `/dev/sms?phone=…`. `docs/mobile/PLAN.md` §0 lists the
in-house stand-in for every planned vendor.

### Code changes
| File | Change |
|---|---|
| `internal/simsms` | In-memory inbox (newest 1,000 messages); implements `otp.SMS` and `notifications.Sender`. |
| `internal/api/devsms.go`, `router.go` | `GET /dev/sms`: messages for one number, newest first, auto-refresh, HTML-escaped, `no-store`. Registered only with the simulated provider. |
| `internal/platform/config` | `SMS_PROVIDER` = `simulated` (default without a Termii key) or `termii`; simulated is refused when `APP_ENV=production`. |
| `cmd/server` | One inbox serves signup and notifications; signup is always on (no more 501); codes are no longer written to the server log. |

### How it was verified
Unit tests for the inbox (per-number, newest first, bounded), the page (filters
by number, escapes HTML, absent without the provider) and the config rules; full
unit and integration suites; an end-to-end run where the code appeared on
`/dev/sms` and not in the log.

---

## 2026-12-26 (M1, signup) — Phone-first signup with a device key

### Summary
The mobile app can now create an account: prove a Nigerian mobile number with an
SMS code, then register the phone's device key and get device-bound tokens
(ADR 0015 §6). Existing endpoints are unchanged; `/v1/auth/register` and
password login keep working until the mobile login ships.

### Code changes, file by file
| File | Change |
|---|---|
| `internal/identity/signup.go` | `Signup`: `Start` (E.164 normalisation, code or "already registered" notice, same answer either way), `Verify` (15-minute HMAC-signed signup token), `Complete` (user + ACTIVE device + DEVICE session + refresh token). `NormalizeNigerianPhone`. |
| `internal/identity/devices.go` | `Device`, `RefreshToken`, `TokenPair`, `AccountStore`; device-key validation (P-256, distinct approval key, known platform, printable model). |
| `internal/identity/store_pg.go`, `store_mem.go` | `CreateAccount` in one transaction; `ActiveDevice`; NULL email, `phone_verified_at`, session `kind`/`device_id`/`family_id`. |
| `internal/otp/otp.go` | `Notify`: send a notice under the same limits, with an id no code verifies. `DefaultTTL`. |
| `internal/api/signup.go`, `router.go`, `dto.go` | `POST /v1/auth/signup/{start,verify,complete}`, IP-throttled; `email` omitted from the user object when empty. |
| `internal/notifications/termii.go` | Optional `Channel` (default `generic`); codes use `dnd` so they reach do-not-disturb numbers. |
| `internal/platform/config` | `OTP_HMAC_KEY`, `SIGNUP_TOKEN_KEY` (required outside development, must differ), `OTP_DAILY_BUDGET`. |
| `cmd/server/signup.go`, `main.go` | Wiring; hourly purge of expired codes; signup disabled (501) in production without an SMS provider; in development, codes go to the log. |
| `migrations/0012_users_email_optional.sql` | `users.email` nullable; uniqueness becomes a case-insensitive partial index with the same name. |

### Operator actions
- Set `OTP_HMAC_KEY` and `SIGNUP_TOKEN_KEY` (two different keys) before deploying
  outside development, or the server will not start.
- Migration `0012` makes email uniqueness case-insensitive. Before deploying,
  check for existing duplicates:
  `SELECT lower(email), count(*) FROM users GROUP BY 1 HAVING count(*) > 1;`
  The migration fails if any exist.
- Confirm Termii's `dnd` route is enabled on the account (it needs a registered
  sender ID).

### How it was verified
- Unit tests: signup happy path, notice for registered numbers, token tampering,
  expiry and reuse, device-key validation, cross-purpose codes, phone formats;
  HTTP tests for all three endpoints and their errors.
- Postgres integration tests: atomic `CreateAccount` (a collision leaves nothing
  behind), NULL emails, case-insensitive email uniqueness. Full unit and
  integration suites pass.
- End-to-end run of the server in development mode against Postgres 16:
  start → code from the log → verify → complete (201), access token accepted,
  replay refused (409), registered number gets the notice; the log contains no
  password, token or phone number.

### Still to do in M1
Refresh rotation; login on the active device and new-device enrollment; the
device-proof middleware; approvals and the PIN (ADR 0016).

---

## 2026-12-26 (M1 start) — Mobile plan, ADRs 0015/0016, device keys, one-time codes

### Summary
The mobile app plan is agreed (`docs/mobile/PLAN.md`) and M1 has started.
ADR 0015 (sessions and device binding) and ADR 0016 (signed payment approval and
PIN) are accepted after an adversarial security review. This change adds the
first building blocks; no endpoint uses them yet, so behaviour is unchanged.

### Code changes, file by file
| File | Change |
|---|---|
| `internal/devicekey` | Parse ECDSA P-256 SPKI keys and verify DER signatures over SHA-256 (standard library only). |
| `internal/otp` | Issue and verify SMS codes: HMAC-only storage, atomic attempt counting (5 max), per-phone limits (3 per 15 min, 10 per day), global daily SMS budget. Memory and Postgres stores. |
| `migrations/0011_devices_and_device_sessions.sql` | Additive: `devices` (one ACTIVE per user, enforced by a unique index), `device_enrollments`, `refresh_tokens`, `otp_challenges`; new columns on `users` and `sessions`. |
| `docs/adr/0015`, `0016`, `docs/mobile/PLAN.md`, `docs/research/*` | Design and research. |

### Design decisions recorded
- Email uniqueness is not relaxed yet: the identity store still maps
  `users_email_key` to `email_taken`. That change ships with the migration that
  retires `POST /v1/auth/register`.
- Existing sessions default to `kind = 'LEGACY'`.

### How it was verified
- `internal/devicekey`: 100% coverage, including a property test that a
  signature never verifies after any one-byte change.
- `internal/otp`: unit tests (expiry, single use, lockout, 50 parallel guesses,
  send limits, budget) and Postgres integration tests (concurrent guesses
  against the real row lock; migration 0011 invariants).

### What I will still do (M1)
Signup by phone and SMS code; devices and new-device enrollment; refresh
rotation; the device-proof middleware; approvals and the PIN (ADR 0016).

---

## 2026-12-26 (latest) — Security fixes: payment idempotency scope, admin takeover

### Summary
Two security bugs found while mapping the API for the mobile app are fixed.

1. **Payment idempotency keys were global.** `payments.idempotency_key` had a
   global unique index and `ByIdempotencyKey` looked up by key alone. When the
   HTTP replay layer had no record (the first try returned non-2xx, or 24h had
   passed), a key reused by another user returned *that user's payment* and the
   caller's own request never ran. The same happened for one user reusing a key
   across endpoints (a top-up returned an earlier transfer).
2. **Admin takeover via unverified email.** `requireAdmin` matched the caller's
   email against `ADMIN_EMAILS`, and emails are never verified. If a listed
   address was not yet registered, anyone could register it, become an admin,
   and even enrol their own TOTP.

### Code changes, file by file
| File | Change |
|---|---|
| `migrations/0009_payments_idempotency_scope.sql` | New unique index `(user_id, kind, idempotency_key)`; drops the global one. |
| `internal/payments/store.go`, `store_pg.go` | `ByIdempotencyKey(ctx, userID, kind, key)`; `ON CONFLICT (user_id, kind, idempotency_key)`. |
| `internal/payments/service.go` | Lookups and race-winner re-reads pass the caller's user id and the payment kind. |
| `internal/platform/config` | `ADMIN_USER_IDS` replaces `ADMIN_EMAILS`; a set `ADMIN_EMAILS`, or an id not starting `usr_`, fails startup. |
| `internal/api/auth.go`, `router.go`, `cmd/server/main.go` | Admin gate keyed on user id (`Deps.AdminUserIDs`). |
| `scripts/local-up.sh`, `.env.example`, docs | Updated for `ADMIN_USER_IDS`; ADR 0010 amended. |

### Operator action required
- Before deploying: register each admin (if not already), collect their `usr_`
  ids, set `ADMIN_USER_IDS`, and **remove `ADMIN_EMAILS`** (startup fails if it
  is still set).
- Deploy migration `0009` and this code together; old instances use
  `ON CONFLICT (idempotency_key)`, which fails once the old index is dropped.
- Audit existing admins: check the audit log for actions by any account that
  registered with an admin-listed email but was not meant to be an admin.

### How it was verified
- New failing-first unit tests: `TestIdempotencyKeyIsScopedToUser`,
  `TestIdempotencyKeyIsScopedToKind`, `TestIdempotencyKeyReplaysForSameUserAndKind`,
  `TestAdminEmailAloneDoesNotGrantAdmin`; config tests for the new checks.
- New integration test `TestPostgresIdempotencyKeyScopedToUserAndKind` against
  Postgres 16 (testcontainers via Podman); all payments, ledger and db
  integration tests pass with migration `0009` applied.

### What I will still do
- Replace the allowlist with an admin role table and two-person control (M5).
- Consider rejecting a same-key retry whose amount/recipient differs from the
  stored payment (today it replays the original payment).

---

## 2026-12-26 (final) — Provider validation, ops configs, hooks, TOTP key rotation, load harness

### What changed (plain words)

- **Provider validation.** Added contract tests for Resend, Termii and the
  Paystack settlement client (plus the existing Smile ID tests), and a CLI
  `cmd/verify-providers` that makes one **real** call with your keys
  (`-provider resend|termii|smileid|paystack-settlement`). See
  [`PROVIDER_VALIDATION.md`](./PROVIDER_VALIDATION.md).
- **Observability configs.** `ops/prometheus/prometheus.yml` + `alerts.yml`
  (API down, 5xx rate, outbox lag, dead letters, PSP errors, open recon
  exceptions, p99 latency), `ops/otel/collector.yaml`, and
  `ops/observability/docker-compose.yml` to run Prometheus + the OTel collector
  locally. See [`OBSERVABILITY.md`](./OBSERVABILITY.md).
- **Pre-commit hook.** `.githooks/pre-commit` runs `make lint` and `make test`;
  enable with `make hooks` (sets `core.hooksPath`).
- **TOTP key rotation.** Ciphertext now carries a key id (`enc:v2:<id>:...`);
  new `TOTP_ENCRYPTION_KEY_PREVIOUS` lets old secrets still decrypt; `make
  rotate-totp` re-encrypts all secrets with the current key. Legacy `enc:v1:` and
  plaintext values still work. See [ADR 0015](./adr/0015-totp-key-rotation.md).
- **Tuned load-test script.** `scripts/loadtest-run.sh [tps] [duration] [workers]
  [senders]` starts a temporary API with rate limits off, DB pool 100 and slow
  outbox polling, then runs `cmd/loadtest`. Example:
  `scripts/loadtest-run.sh 500 10s 64 50`.
- **Tracing no-op cost fixed.** The pgx query tracer now does no SQL formatting
  when tracing is off.

### Load test results on this shared dev box

The 6-core host was under heavy external load (load average ~34 during the last
runs), so numbers vary widely:

- 500 TPS target, 50 senders, 64 workers: **426 req/s** (p99 388ms) measured
  earlier at lower host load; **337 req/s** and **193 req/s** on later busy runs.
- 1,000 TPS burst target: **179 req/s** during the busy period (p99 > 3s).

The harness and script are ready; the formal 500 TPS sustained / 1,000 TPS burst
result still needs a run on production-sized hardware with a quiet host.

### Notes

- Termii currently uses `channel: "generic"`; switch to the transactional route
  if your account requires it for alerts.
- Smile ID and Paystack settlement still need a live/sandbox check through
  `verify-providers`.

---

## 2026-12-26 (latest) — Finish the remaining P2 items

### What changed (plain words)

- **Credit alerts now cover incoming P2P transfers too.** Top-ups were already
  watched; now when someone receives a transfer above their threshold, they get
  the alert. Event payloads include `counterparty_user_id`.
- **TOTP secrets are encrypted at rest.** They are stored with AES-256-GCM
  (`enc:v1:` prefix, key from `TOTP_ENCRYPTION_KEY`; a dev key is used in
  development with a warning). Old plaintext rows still work and are encrypted
  on the next write.
- **Fuller tracing.** HTTP spans already existed; now payments service calls
  (`Transfer`, `TopUp`, `Withdraw`, `Resolve`, ...) and every SQL statement
  (via a pgx tracer) get spans too. Set `OTEL_EXPORTER_OTLP_ENDPOINT` (e.g.
  `http://localhost:4318`) to send traces with OTLP/HTTP instead of stdout.
- **Seed command** (`go run ./cmd/seed` / `make seed`): creates demo users, sets
  their KYC tier, and funds their wallets. Safe to re-run.
- **Load test command** (`go run ./cmd/loadtest` / `make loadtest`): creates
  many sender wallets and drives transfers at a target rate, printing achieved
  req/s and p50/p95/p99.
- **Second PSP adapter**: `psp.MemoryClient` (in-memory), selected with
  `PSP_PROVIDER=memory`. It proves the `psp.Client` seam with no domain code
  changes.
- **Migration checksums + restore doc.** `schema_migrations` records a SHA-256
  of each file; editing an applied migration now fails startup. Added
  `docs/BACKUP_AND_RESTORE.md` (fix forward; backup/restore commands).
- **Daily-usage index** (migration `0010`): speeds up the KYC daily-limit
  query (`payments(user_id, created_at)`).
- **Configurable DB pool**: `DB_MAX_OPEN_CONNS` (default 25).

### Local load-test result (honest numbers)

On this dev machine (API + Postgres on the same host), 500 TPS target, 10s,
50 sender wallets, 64 workers, 1-kobo transfers, DB pool 80, outbox poll 100ms:

```
requests=4497 success=4497 achieved=426.0 req/s
latency: p50=116ms p95=263ms p99=388ms max=554ms
```

A single sender wallet only reached ~27 req/s — the guarded debit serialises on
that wallet's row lock. Spread across many wallets it reaches ~426 req/s here;
hitting 500 TPS with p99 < 300 ms needs production-sized CPU/DB (and the
harness/rate limits raised). See `docs/SIMPLE_GUIDE.md`.

### How to verify

```
go test -count=1 ./internal/secrets/ ./internal/notifications/ ./...
DOCKER_HOST=... TESTCONTAINERS_RYUK_DISABLED=true \
  go test -tags=integration -run 'TestPostgresTOTPEncryptedAtRest|TestPostgresConcurrentMigrate' -v \
  ./internal/identity/ ./internal/platform/db/
DATABASE_URL=... go run ./cmd/seed
go run ./cmd/loadtest -tps 500 -duration 10s -workers 64 -senders 50 -amount 1
```

### Notes

- The OTLP exporter adds `go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp`
  (Apache-2.0, same OTel version as the SDK).
- `MemoryClient` is a dev adapter, not a second real provider; a real provider
  can be added the same way.
- TOTP encryption uses a single key; rotating it needs a re-encrypt step (not
  built yet).

---

## 2026-12-26 (later) — Notifications, triggers, admin 2FA + web page, manual recon run

### What changed (plain words)

- **Notifications are now wired.** When a payment succeeds, fails, is reversed, or
  a withdrawal settles, the user gets an email and an SMS. Email goes through
  **Resend**, SMS through **Termii**. If no API key is set, a dev sender just
  writes a log line (no real message). Preferences, quiet hours (non-transaction
  only), dedupe (one send per event+channel) and the **≤10 SMS per user per hour**
  cap are enforced. The outbox poller runs the notification consumer.
- **Triggers work.** A daily **08:00 WAT** job emails each user a short statement
  (balance). Users can set one "notify me when a top-up credit is above X" rule
  (`PUT /v1/triggers/credit-alert`, `GET /v1/triggers`). A unique DB row per
  `(trigger, slot)` makes sure the daily job runs once even with many servers.
- **Admin 2-factor (TOTP) and a web page.** Admins can enroll in an authenticator
  app (`POST /v1/admin/totp/enroll`), confirm a code
  (`POST /v1/admin/totp/confirm`), and after that every admin API call needs the
  `X-TOTP-Code` header. There is a simple built-in admin page at **`GET /admin`**:
  log in, enroll/confirm TOTP, freeze/unfreeze, reverse a payment, set a KYC tier,
  view/verify audit, list/resolve recon exceptions, and run reconciliation.
- **Manual reconciliation re-run/backfill.** `POST /v1/admin/recon/run` runs
  reconciliation for one date (default: yesterday WAT) or a `from`/`to` range
  (max 31 days). Re-runs do **not** create duplicate open exceptions.

### Small additive change

- Outbox event payloads now include `user_id` so notifications know who to tell.

### New tests

- `internal/totp/totp_test.go` — code generate/verify, skew window, bad input, URI.
- `internal/notifications/notifications_test.go` — dedupe, quiet hours, SMS cap,
  template formatting, event handling + credit alert.
- `internal/triggers/triggers_test.go` — 08:00 WAT slot, once-per-slot locker.
- `internal/admin/admin_test.go` — TOTP enroll/confirm.
- `internal/api/api_test.go` — TOTP gate (401 without code, 200 with code),
  trigger endpoints, manual recon run.
- Integration: `TestPostgresNotificationStore`, `TestPostgresTriggersStore`, and
  recon re-run dedupe in `TestPostgresReconcile`.

### How to verify

```
go test -count=1 ./internal/totp/ ./internal/notifications/ ./internal/triggers/ ./internal/admin/ ./internal/api/ ./...
DOCKER_HOST=... TESTCONTAINERS_RYUK_DISABLED=true \
  go test -tags=integration -run 'TestPostgresNotificationStore|TestPostgresTriggersStore|TestPostgresReconcile' -v \
  ./internal/notifications/ ./internal/triggers/ ./internal/recon/
```

Then open <http://localhost:8080/admin>.

### Notes / limits

- Resend and Termii are called over HTTP as documented; check their live API
  against your account before production.
- The daily statement is a simple balance email (no PDF attachment).
- "Credit > ₦X" watches top-up credits (not incoming P2P transfers yet).
- TOTP secrets are stored in the database (not encrypted at rest yet).

---

## 2026-12-26 — Hardening batch: readiness, config checks, migration lock, per-user limits, admin extras

### What changed (plain words)

- **Readiness (`GET /readyz`).** It now pings the database and reports the
  outbox queue (pending count, oldest pending age, dead letters). It returns
  `503` when the database is down or the oldest pending event is older than
  `READY_MAX_OUTBOX_LAG` (default 5 minutes).
- **Config checks.** The server refuses to start if a setting is wrong: missing
  `DATABASE_URL`, empty `HTTP_ADDR`, a `PAYSTACK_BASE_URL` that is not `http(s)`,
  no `PAYSTACK_SECRET_KEY` outside `APP_ENV=development`, or a non-positive
  poll interval / batch size / TTL.
- **Migration lock.** Two servers starting at the same time can no longer race:
  `db.Migrate` takes a Postgres advisory lock on its own connection. Tested with
  5 concurrent migrators.
- **Per-user rate limit.** Logged-in routes (top-up, transfer, withdrawal, KYC,
  statements, payments) are throttled per user id. Defaults: 10/sec, burst 20
  (`USER_RATE_LIMIT_PER_SEC`, `USER_RATE_LIMIT_BURST`). Over the limit returns
  `429 {"error":"rate_limited"}`.
- **Admin extras.** `POST /v1/admin/users/{userID}/kyc` sets a KYC tier manually
  (e.g. Tier 3). `POST /v1/admin/recon/exceptions/{id}/resolve` marks an open
  recon exception resolved. Both write an audit entry.

### New tests

- `internal/platform/config/config_test.go` — valid dev config and every
  rejection case.
- `internal/api/api_test.go` — `/readyz` 200/503, per-user 429, admin grant-tier,
  admin resolve-recon.
- `internal/platform/db/migrate_integration_test.go` — 5 concurrent migrations
  all succeed and record each migration once.

### How to verify

```
go test -count=1 ./internal/platform/config/ ./internal/api/ ./...
DOCKER_HOST=... TESTCONTAINERS_RYUK_DISABLED=true \
  go test -tags=integration -run TestPostgresConcurrentMigrate -v ./internal/platform/db/
curl -s localhost:8080/readyz
```

### Still open

- TOTP/MFA for admins; admin UI.
- 500 TPS load test; service/DB trace spans + OTLP exporter.
- Notifications (Resend/Termii) and triggers (need provider choices / wiring).
- Recon manual backfill/run, down migrations/checksum, seed command, second PSP
  adapter, pre-commit hook.

---

## 2026-12-12 — Testing push: fix outbox double-claim, add integration/property/fuzz tests, CI

### Summary

Closed most of roadmap §4.3 and §4.7. Adding the missing outbox concurrency test
**revealed a real bug**: `Claim` committed its transaction (releasing the row
locks) before the handler ran, so a second poller could re-claim and deliver the
same events. Delivery now persists an in-progress claim with a visibility
timeout. On top of that: `SQLAccountResolver` integration tests, an outbox
property test, fuzz targets for the webhook verifier and JSON decoder, and CI jobs
for integration tests and lint.

### The bug

`Claim` used `SELECT ... FOR UPDATE SKIP LOCKED` inside a transaction and
committed immediately. `SKIP LOCKED` only protects while the transaction is open;
after commit the rows are unlocked and still undelivered, so concurrent/later
pollers could claim them again → double delivery.

### The fix (see [ADR 0013](./adr/0013-outbox-claim-visibility.md))

- New `outbox_events.claimed_at` column (migration `0007`).
- `Claim` is now a single `UPDATE ... FROM (SELECT ... FOR UPDATE SKIP LOCKED)
  RETURNING ...` that atomically stamps `claimed_at`. A row is re-claimable only
  after `OUTBOX_CLAIM_TIMEOUT` (default 5m), so a crashed poller does not strand
  it.
- `MarkFailed` clears `claimed_at`.
- `OUTBOX_CLAIM_TIMEOUT` config; `events.WithClaimTimeout`.

### Tests added

- `internal/payments/accounts_pg_integration_test.go` — `SQLAccountResolver`
  stability and 20-way concurrent resolution (exactly one account row).
- `internal/events/outbox_pg_integration_test.go` — `TestPostgresOutboxClaimConcurrent`
  (4 pollers, disjoint claims) and the ordering/dead-letter test updated for the
  new claim semantics.
- `internal/events/outbox_property_test.go` — `TestPropertyPostgresOutboxAtMostOnce`
  (rapid): random event batches + random delivery outcomes; no event delivered
  twice; every event ends delivered XOR dead-lettered.
- `internal/payments/psp/paystack_fuzz_test.go` — `FuzzVerifyWebhook`: never
  panics; a correct HMAC always verifies.
- `internal/api/fuzz_test.go` — `FuzzDecodeJSON`: the body decoder never panics.

### CI (`.github/workflows/ci.yml`)

- **integration** job: `go test -tags=integration ./...` on GitHub runners
  (Docker present; Ryuk disabled for stability).
- **lint** job: `golangci-lint-action` against `.golangci.yml` (v2 config). It is
  **advisory** (`continue-on-error`) until the baseline is clean, then should be
  made required.

### How to verify

```
go test -count=1 ./...
DOCKER_HOST=... TESTCONTAINERS_RYUK_DISABLED=true \
  go test -tags=integration -run 'TestPostgresOutbox|TestPropertyPostgresOutbox|TestPostgresAccountResolver' -v \
  ./internal/events/ ./internal/payments/
go test -run '^$' -fuzz FuzzVerifyWebhook -fuzztime 30s ./internal/payments/psp/
go test -run '^$' -fuzz FuzzDecodeJSON -fuzztime 30s ./internal/api/
```

### Still outstanding

- **500 TPS / 1000 TPS load test + p99 histogram** (PRD N-4) — needs a load
  harness and environment; not run here.
- Fuzz targets run their seed corpus in `go test`; long `-fuzztime` runs belong
  in a scheduled job.
- The lint job is advisory until the pre-existing baseline is cleaned.

---

## 2026-12-12 — Observability: Prometheus `/metrics` + OpenTelemetry traces

### Summary

Added first-class observability (roadmap §4.4 / PRD N-12). The server exposes a
Prometheus `/metrics` endpoint covering HTTP requests, PSP operations, outbox
lag/dead-letters, payment state counts and open recon exceptions, and can emit
OpenTelemetry spans with the `request_id` attached. Both are config-gated.

### Why

- AGENTS.md §10 requires request counts/durations, error counts, outbox lag,
  inquiry backlog, recon exceptions and heartbeats.
- PRD N-12 requires 100% of requests traceable by `request_id`.

### What changed

| Area | Change |
|---|---|
| `internal/platform/metrics` (new) | Private registry, `/metrics` handler, HTTP middleware (by chi route pattern), PSP observer, outbox/DB scrape-time collectors |
| `internal/platform/tracing` (new) | OTel `TracerProvider` (stdout exporter), gated by `TRACING_ENABLED` |
| `internal/payments/psp` | `Observer` interface + `WithObserver`; the Paystack client records operation/outcome/latency |
| `internal/api/router.go` | Mounts `/metrics`; metrics middleware; copies `request_id` onto the span |
| `internal/platform/config`, `cmd/server/main.go` | `METRICS_ENABLED`/`TRACING_ENABLED`; wires the registry, collectors, PSP observer, and `otelhttp` handler |
| `go.mod` | `prometheus/client_golang`, `otel/sdk` + stdout exporter; `otelhttp` promoted to direct — see [ADR 0012](./adr/0012-observability.md) |

### Metrics exposed

- `payments_http_requests_total{method,route,status}`,
  `payments_http_request_duration_seconds{method,route}`,
  `payments_http_requests_in_flight`.
- `payments_psp_operations_total{operation,outcome}`,
  `payments_psp_operation_duration_seconds{operation}`.
- `payments_outbox_pending`, `payments_outbox_oldest_pending_seconds`,
  `payments_outbox_dead_lettered`, `payments_outbox_total_attempts`.
- `payments_payment_state_count{kind,state}`, `payments_recon_open_exceptions`.
- Go runtime and process collectors.

### How to verify

```
curl -s localhost:8080/metrics | grep '^payments_'
go test -count=1 ./internal/platform/metrics/ ./internal/platform/tracing/ ./...
```

Unit tests cover the HTTP middleware (route-pattern label), the outbox collector
and the PSP observer. With `TRACING_ENABLED=true`, each request logs a span to
stdout carrying `request_id`.

### Still outstanding

- **DB/pgx spans** (HTTP → service → DB) need a pgx OTel hook; traces are
  HTTP-boundary only for now.
- **OTLP exporter + collector** for production (the stdout exporter is dev-only).
- **Prometheus scrape config / alert rules** and dashboards are deployment
  concerns, not in this repo yet.
- `/readyz` still does not probe the DB/outbox (roadmap §3.6).

---

## 2026-12-12 — P2: outbox ordering/dead-letter + user-scoped idempotency

### Summary

Hardened event delivery and idempotency (roadmap §4.1–§4.2). The outbox now
claims in deterministic order, **dead-letters** an event after N failed attempts,
reports queue stats, and purges delivered rows. The `Idempotency-Key` request hash
is now scoped to the **authenticated user**, the replay TTL is configurable, and
expired keys are purged on a schedule.

### Why

- §4.1: strict per-aggregate ordering; stop retrying a poison event forever;
  bound table growth; make outbox lag observable.
- §4.2: a leaked or guessed key must not replay another user's response; expired
  keys must not accumulate; the non-2xx replay question needed a decision.

### What changed

| Area | Change |
|---|---|
| `internal/events/outbox.go` | `Claim` orders by `created_at, id` and skips dead-lettered rows; `MarkFailed` dead-letters at `maxAttempts`; new `Stats`/`StatsReader` and `PurgeDelivered`; `NewSQLOutbox(db, WithMaxAttempts(n))` |
| `internal/events/poller.go` | Logs an outbox health heartbeat (latency + dead-letter + attempts) at most every 30s |
| `migrations/0005_outbox_dead_letter.sql` | `dead_lettered_at` column + partial index |
| `internal/platform/idempotency` | `Middleware(store, userID)` folds the caller into the hash; `SQLStore(db, ttl)` with `DeleteExpired`; non-2xx decision documented |
| `migrations/0006_idempotency_expiry.sql` | Index on `idempotency_keys(expires_at)` for cleanup |
| `internal/api/router.go` | Idempotency runs **after auth** (inside the authenticated and admin groups) so the hash is user-scoped |
| `internal/platform/config`, `cmd/server/main.go` | `OUTBOX_MAX_ATTEMPTS`, `OUTBOX_RETENTION`, `IDEMPOTENCY_TTL`, `IDEMPOTENCY_CLEANUP_INTERVAL`; janitor goroutines |

### Behaviour changes

- **Idempotency moved from global to the authenticated groups.** Register/login
  and the webhook are no longer wrapped (they were only idempotent if a client
  sent a key anyway). The same key + body from a **different user** now returns
  `409 idempotency_key_reuse` instead of replaying the first user's response.
- **Dead-lettering.** An event that fails delivery `OUTBOX_MAX_ATTEMPTS` times
  (default 10) is stamped `dead_lettered_at` and no longer claimed, instead of
  retrying forever.
- **Non-2xx decision:** only 2xx responses are stored and replayed, so a failed
  request is not frozen for the TTL (a retry with the same key re-executes).

### How to verify

```
go test -count=1 ./internal/events/ ./internal/platform/idempotency/ ./internal/api/ ./...
DOCKER_HOST=... TESTCONTAINERS_RYUK_DISABLED=true \
  go test -tags=integration -run 'TestPostgresOutboxOrderingDeadLetterAndPurge|TestPostgresIdempotencyTTLAndCleanup' -v \
  ./internal/events/ ./internal/platform/idempotency/
```

The outbox integration test proves `created_at, id` ordering (including the id
tie-breaker), dead-lettering after the cap, that a dead letter is never claimed
again, and purging. The idempotency test proves the configurable TTL and cleanup.
A unit test proves user-scoped keys conflict across users.

### Still outstanding

- **Metrics**: queue stats are logged, not yet exposed on `/metrics` (roadmap
  §4.4).
- **Outbox partitioning** for very high volume (retention + partial index are in
  place; partitioning is a later step).
- Property-based outbox idempotency tests and the load test remain (§4.3).

---

## 2026-12-12 — Reconciliation: settlement vs ledger, exceptions, auto-resolve

### Summary

Implemented the nightly reconciliation job (roadmap §3.3). It matches Paystack
settlement rows against the ledger's PSP movements (top-ups and withdrawals) by
reference, records discrepancies in `recon_exceptions`, **auto-resolves
STATUS_MISMATCH** by converging the payment to the PSP's true state, and exposes
open exceptions at `GET /v1/admin/recon/exceptions`.

### Why

- PRD F-9 / US-7: every settlement row is either matched or in
  `recon_exceptions`; status mismatches are auto-resolved while amount mismatches
  need a human. N-11: finish within 15 min of the file.
- The prior `recon` package had matching logic but declared `STATUS_MISMATCH`
  without producing it, and had no source, store, or scheduler.

### What changed

| Area | Change |
|---|---|
| `internal/recon/recon.go` | Produces `STATUS_MISMATCH` (canonical status compare); optional `Resolver` auto-resolves it; `Report.AutoResolved`. |
| `internal/recon/source_file.go` (new) | CSV settlement source (`reference,amount,status,settled_at`). |
| `internal/recon/source_paystack.go` (new) | HTTP settlement client (config-driven). |
| `internal/recon/store_pg.go` (new) | `LedgerReader` over `payments` (TOPUP/WITHDRAWAL), `ExceptionStore` over `recon_exceptions`, `List` for the admin view. |
| `internal/recon/job.go` (new) | Daily job reconciling the previous WAT day. |
| `internal/admin`, `internal/api` | `ListReconExceptions` + `GET /v1/admin/recon/exceptions`. |
| `internal/platform/config`, `cmd/server/main.go` | `RECON_ENABLED`/`RECON_INTERVAL`/`RECON_SETTLEMENT_FILE`; wires the job and auto-resolver. |

### Design (see [ADR 0011](./adr/0011-reconciliation.md))

- Match by **our reference** (we send it to Paystack as the transaction reference).
- Only **PSP-relevant kinds** (`TOPUP`, `WITHDRAWAL`) are read from the ledger;
  internal transfers have no settlement and are excluded.
- Window `[day, day + 24h)`; the business date is the previous **WAT** calendar
  day.
- **Auto-resolve:** on a status mismatch the reconciler calls `Service.Resolve`
  (which asks the PSP for the true status). If that succeeds it counts as
  `AutoResolved` and is not persisted; otherwise a `STATUS_MISMATCH` exception is
  recorded.
- Amount mismatches, and references present on only one side, become exceptions
  for human review.

### How to verify

```
go test -count=1 ./internal/recon/ ./internal/admin/ ./internal/api/ ./...
DOCKER_HOST=... TESTCONTAINERS_RYUK_DISABLED=true \
  go test -tags=integration -run TestPostgresReconcile -v ./internal/recon/
```

Unit tests cover matching, `STATUS_MISMATCH` with/without a resolver, the
canonical status map, CSV parsing, and the WAT previous-day window. The
integration test seeds top-up/withdrawal payments, runs the reconciler against a
settlement stub, and asserts matched/exception counts and persistence.

### Still outstanding

- **Validate the Paystack settlement endpoint/response** against their docs and a
  sandbox; the CSV file source is the safe default until then.
- **No backfill/retry** for a missed day — a failed run is logged and retried on
  the next interval. A manual `POST /v1/admin/recon/run?date=` is a follow-up.
- **No exception resolve workflow** — the admin view lists `OPEN` exceptions only;
  marking them resolved/ignored is a follow-up.
- **No run-to-run dedupe** — running the same date twice records duplicate
  exceptions (manual for now).

---

## 2026-12-11 — Admin API: wallet freeze, payment reversal, hash-chained audit log

### Summary

Added `internal/admin` and `internal/audit` and the `/v1/admin` routes (roadmap
§3.5). Ops can freeze/unfreeze a wallet, reverse a succeeded top-up or transfer
via a compensating ledger transaction, and read/verify an append-only,
hash-chained audit log. Every admin action is audited. TOTP/MFA is deferred
(needs a new dependency) to before public beta.

### Why

- PRD F-8 / US-6: freeze a wallet, reverse a fraudulent txn with a reason, audit
  every action; N-14: audit log hash-chained and verifiable.
- AGENTS.md §6: reversal touches the ledger/state machine, so it is written and
  tested as a critical path.

### What changed

| Area | Change |
|---|---|
| `internal/audit` (new) | `Entry`, `Store` (Record/RecordWith/List/Verify), `ComputeHash`, `SQLStore`, `ErrChainBroken` |
| `internal/admin` (new) | `Service` with `FreezeWallet`/`UnfreezeWallet`/`ReversePayment`/`ListAudit`/`VerifyAudit` |
| `internal/payments/payment.go` | exported `Payment.Reverse(now)` |
| `internal/identity` | `Store.SetWalletStatus` (+ SQL/memory) |
| `internal/api` | `/v1/admin/*` handlers, `requireAdmin` (email allowlist), `UserFrom` context |
| `internal/platform/config` | `ADMIN_EMAILS` (comma-separated allowlist) |
| `cmd/server/main.go` | wires the audit store and admin service |

### Design (see [ADR 0010](./adr/0010-admin-and-audit-log.md))

- **Admin authorisation:** after bearer auth, `requireAdmin` checks the caller's
  email against `ADMIN_EMAILS` (empty disables the routes). No migration needed;
  the actor recorded in the audit log is the admin's user id.
- **Freeze:** writes `wallets.status` (`ACTIVE`/`FROZEN`/`CLOSED`), which the KYC
  gate already checks before every debit.
- **Reversal:** only a `SUCCEEDED` top-up or transfer; a withdrawal whose payout
  left via the PSP is rejected. In one transaction it posts the compensating
  ledger reversal (`ReverseByReferenceTx`), flips the payment to `REVERSED`,
  emits `payment.reversed` and writes the audit entry. The ledger reversal is
  deliberately **unguarded**, so the books always balance and the wallet may go
  negative (PRD F-5); the gate then blocks further outbound movement.
- **Audit chain:** each entry stores `prev_hash` and
  `sha256(prev|actor|action|reason|target|detail|created_at)`; appends take a
  Postgres advisory transaction lock so the chain cannot fork. `Verify` walks the
  chain and reports `ErrChainBroken` on any tampering. Detail is stored as JSON,
  never raw PII.

### API

```
POST /v1/admin/wallets/{userID}/freeze    {reason?}
POST /v1/admin/wallets/{userID}/unfreeze  {reason?}
POST /v1/admin/payments/{id}/reverse      {reason?}
GET  /v1/admin/audit?limit=N
POST /v1/admin/audit/verify
```

Non-admin → `403 forbidden`; not reversible → `422 not_reversible`;
a tampered chain on verify → `409 audit_chain_broken`.

### How to verify

```
go test -count=1 ./internal/admin/ ./internal/audit/ ./internal/api/ ./...
DOCKER_HOST=... TESTCONTAINERS_RYUK_DISABLED=true \
  go test -tags=integration -run 'TestPostgresAuditChain|TestPostgresReversePayment|TestPostgresFreezeWallet' -v ./internal/audit/ ./internal/admin/
```

Unit tests cover the audit hash sensitivity, admin authorisation (401/403/200),
freeze, and reversal rejection. Integration proves the chain verifies and detects
tampering, and that a reversal restores balances, emits the event and audits
atomically.

### Still outstanding

- **TOTP/MFA for admins** before public beta (new dependency; deferred).
- **Recon exceptions listing** — the `/v1/admin/recon` view needs the recon job
  wired (roadmap §3.3).
- **Admin UI** (roadmap §3.5 / PRD open question 4).

---

## 2026-12-11 — KYC: BVN/NIN verification, tier limits, wallet-freeze enforcement

### Summary

Added `internal/kyc` and enforced KYC policy on money movement. Users submit a
BVN and/or NIN; the documents are verified through a provider (Smile ID in
production, a deterministic fake in development), the user's `kyc_tier` is raised,
and a policy **gate** now blocks unverified users, daily over-limit movements and
frozen wallets before any money moves. This closes the KYC half of roadmap §3.1
(the auth foundation shipped separately today).

### Why

- PRD F-1: BVN/NIN verification, tier limits (₦50k/₦500k/₦5M daily), unverified
  users can receive P2P but not send/top up/withdraw.
- PRD F-8 / AGENTS.md §9: a frozen wallet must not be debited.
- AGENTS.md §4.4/§9: never store or log raw BVN/NIN — we keep only the last four
  digits and the provider reference.

### What changed

| Area | Change |
|---|---|
| `internal/kyc` (new) | `kyc.go` (tiers, limits, `Provider`, types), `service.go` (`Submit`), `gate.go` (enforces limits + freeze), `fake.go`, `smileid.go`, `store_pg.go` |
| `migrations/0004_kyc_verifications.sql` (new) | audit table; stores `id_last4`, never the raw number |
| `internal/payments` | `Gate` interface + `WithGate`; `ErrKYCRequired`/`ErrLimitExceeded`/`ErrWalletFrozen`; `Store.DailyUsage`; authorization calls in `Transfer`/`TopUp`/`Withdraw` |
| `internal/identity` | `Store.SetKYC` and `Store.WalletStatus` (+ SQL/memory implementations) |
| `internal/api` | `POST /v1/kyc`; maps the new errors to `422 kyc_required` / `limit_exceeded` / `wallet_frozen` |
| `internal/platform/config` | `KYCConfig` (`KYC_PROVIDER`, `SMILE_ID_*`) |
| `cmd/server/main.go` | wires the provider, `kyc.Service` and `kyc.Gate` |

### Design (see [ADR 0009](./adr/0009-kyc-tiers-and-provider.md))

- **Tiers:** one document verified → Tier 1 (₦50k/day); BVN + NIN → Tier 2
  (₦500k/day); Tier 3 (₦5M/day) is an administrative upgrade, never auto-granted.
  Tier 0 has a daily limit of 0, so unverified users cannot send/top up/withdraw
  (they can still receive).
- **Gate:** a consumer-side `payments.Gate` implemented by `kyc.Gate` — checks
  wallet freeze, then the tier, then `used + amount <= daily limit`, where `used`
  is the sum of today's non-failed top-ups/transfers/withdrawals (`Store.DailyUsage`).
  "Today" is the WAT (UTC+1) calendar day.
- **No raw PII:** only `id_last4` and the provider reference are stored.
- **Provider seam:** `kyc.Provider`; `FakeProvider` is the dev default, and
  `SmileIDClient` is config-driven. The Smile ID request/response/signature
  mapping is documented as needing validation against Smile ID's sandbox before
  production use.

### API

`POST /v1/kyc` (authenticated) with `{ "bvn": "12345678901" }` and/or
`{ "nin": "..." }`; returns the updated user with the new `kyc_tier`/`kyc_status`.
Invalid documents → `422 invalid_bvn`/`invalid_nin`; a failed check →
`422 verification_failed`; no document → `422 no_documents`.

### How to verify

```
go test -count=1 ./internal/kyc/ ./internal/api/ ./...
DOCKER_HOST=unix://$XDG_RUNTIME_DIR/podman/podman.sock \
  TESTCONTAINERS_RYUK_DISABLED=true \
  go test -tags=integration -run TestPostgresKYCSubmit -v ./internal/kyc/
```

Unit tests cover the tier model, fake verification, tier upgrade and no-downgrade,
rejection, WAT day start, limit enforcement, freeze, and the Smile ID adapter
(result-code mapping, signature header, 5xx). API tests prove the gate: unverified
→ `kyc_required`, verify → tier 1, over-limit → `limit_exceeded`, frozen →
`wallet_frozen`. Integration proves migration `0004` and the SQL audit row.

### Still outstanding

- **Validate the Smile ID adapter** against their sandbox/docs (signature, path,
  `ResultCode` semantics) before enabling `KYC_PROVIDER=smileid` in production.
- **Daily limit is enforced as a pre-check**, not a serialized counter: concurrent
  requests can each pass and collectively exceed the limit by a burst. A strict
  per-user daily counter is a follow-up.
- **No admin API yet** to freeze wallets or grant Tier 3 (the data + checks are
  in place; the endpoints are roadmap §3.5).
- Tier 3 auto-upgrade and address/other documents are out of scope.

---

## 2026-12-11 — Authentication foundation: Argon2id, bearer sessions, @handle resolution

### Summary

Added the `internal/identity` package and wired real authentication into the API,
replacing the `X-User-Id` placeholder that let any caller act as any user. Users
can register, log in (by email, phone or `@handle`), and log out; every
user-scoped endpoint now requires `Authorization: Bearer <token>`, and P2P
transfers resolve the recipient's `@handle` to a real user. This is the first half
of roadmap §3.1; **KYC (Smile ID, tier limits, wallet freeze) remains open**.

### Why

- PRD F-1: registration with phone + email + password (Argon2id), and an
  authenticated identity for every subsequent request.
- AGENTS.md §9: never log secrets/PII, use constant-time comparison for secrets.
- §9.9: rate-limit unauthenticated endpoints — register/login are now throttled
  per client IP, like the webhook.

### What changed

| Area | Change |
|---|---|
| `internal/identity` (new) | `password.go` (Argon2id hash/verify), `identity.go` (models, sentinels, `Store`), `service.go` (register/login/session/handle), `store_pg.go`, `store_mem.go` |
| `migrations/0003_sessions.sql` (new) | `sessions` table storing `sha256(token)` only |
| `internal/api/auth.go` (new) | `handleRegister`, `handleLogin`, `handleLogout`, `requireAuth`, `writeAuthError`, bearer-token + context helpers |
| `internal/api/router.go` | auth routes; authenticated `/v1` group; `AuthLimiter` for register/login |
| `internal/api/payments.go` | `userFromRequest` reads the auth context; `handleTransfer` resolves `@handle` |
| `internal/api/dto.go` | `registerRequest`, `loginRequest`, `authResponse`, `userResponse` |
| `internal/platform/config/config.go` | `AuthConfig{SessionTTL, RatePerSec, Burst}` |
| `cmd/server/main.go` | wires `identity.NewSQLStore` + `identity.NewService`, auth limiter |
| `go.mod` | `golang.org/x/crypto` promoted to a direct dependency (Argon2id) — ADR 0008 |

### Design (see [ADR 0008](./adr/0008-authentication-sessions.md))

- **Passwords:** Argon2id (`m=64MiB, t=1, p=4`), salt per hash, params encoded in
  the hash so they can be raised later.
- **Sessions:** opaque 256-bit bearer tokens; only the SHA-256 is stored, so a
  database leak does not grant sessions. Revocable via `revoked_at`; TTL default
  30 days (`AUTH_SESSION_TTL`). Chosen over JWT to avoid a new dependency and a
  signing-key/revocation lifecycle.
- **Uniqueness:** handle/email/phone collisions map to `409 handle_taken` /
  `email_taken` / `phone_taken`; login failures are an indistinguishable `401`.

### API

New: `POST /v1/auth/register`, `POST /v1/auth/login`, `POST /v1/auth/logout`.
All other `/v1` routes (except the webhook) now require the bearer token.
`GET /v1/payments/{id}` is additionally scoped to its owner (another user's
payment is `404`). `openapi.yaml` gained a `bearerAuth` security scheme and the
auth paths; `docs/API.md` documents the flow.

### How to verify

```
go test -count=1 ./internal/identity/ ./internal/api/ ./...
DOCKER_HOST=unix://$XDG_RUNTIME_DIR/podman/podman.sock \
  TESTCONTAINERS_RYUK_DISABLED=true \
  go test -tags=integration -run TestPostgresIdentityLifecycle -v ./internal/identity/
```

Unit tests cover password round-trip/salting, registration uniqueness and
validation, login by each identifier, session expiry and logout. The integration
test proves migration `0003` and the SQL store against real Postgres.

### Still outstanding

- **KYC:** Smile ID BVN/NIN verification, tier limits (₦50k/₦500k/₦5M daily)
  enforced on transfers/top-ups/withdrawals, wallet-freeze check before debits,
  and "unverified may receive but not send" (PRD F-1). Needs Smile ID approval
  (AGENTS.md §5.4).
- Expired-session cleanup job (index in place).
- Per-user (not just per-IP) request limits once there is a stable subject.

---

## 2026-12-10 — Claim the idempotency key before side effects (withdrawals + top-ups)

### Summary

`Withdraw` and `TopUp` now reserve the idempotency key by creating the payment
row (state `INITIATED`) **before** moving money or calling the PSP. Previously
two concurrent same-key requests could both pass the idempotency check and both
submit a payout (withdrawal) or a charge (top-up); the loser's payment row was
discarded but its side effect had already happened. This closes that
double-side-effect race (roadmap §2.2) and adds recovery for a claim whose
request died before finalizing.

### The bug

`Withdraw` held funds then called `psp.Transfer` before creating the payment row;
`TopUp` called `psp.Charge` before creating the row. The `ON CONFLICT` guard on
`Create` only prevented a duplicate *row* — it could not prevent a duplicate
*payout* or *charge*, because the PSP call happened first.

### The fix

- `Service.claim` creates the `INITIATED` row (autocommit) and returns the
  existing winner on `ErrDuplicatePayment`. A loser returns immediately, holding
  nothing and calling no PSP.
- The operation then proceeds (withdrawal: hold → PSP → atomic update; top-up:
  charge → atomic update). The state machine already allows
  `INITIATED → {PENDING, SUCCEEDED, FAILED, AWAITING_CONFIRMATION}`.
- Insufficient funds after the claim marks the row `FAILED` (keeping the key
  replayable) and still returns `ErrInsufficientFunds` (HTTP 422).
- Recovery: the worker list queries now include `INITIATED`, and the resolvers
  handle a claimed-but-unfinished payment.
  - `SettleWithdrawal`: no committed ledger hold ⇒ nothing moved ⇒ `FAILED`; a
    hold present ⇒ verify the transfer; PSP `ErrNotFound` (404) ⇒ the payout was
    never submitted ⇒ reverse the hold and fail.
  - `VerifyCharge`: ask the PSP; `ErrNotFound` ⇒ the charge was never submitted ⇒
    `FAILED`; success ⇒ credit once.
- `atomicUpdate` is now a general compare-and-set over all unsettled states
  (`INITIATED`, `PENDING`, `AWAITING_CONFIRMATION`), so recovery and the owning
  request cannot both finalize the same payment.
- `psp.ErrNotFound` distinguishes a 404 (reference never seen) from a generic
  rejection — that is what makes "never submitted ⇒ fail safely" sound.

### Why

- AGENTS.md golden rule #4 (idempotency mandatory) and the money bar: a duplicate
  payout or charge is real loss.
- Roadmap §2.2 named this the remaining caveat and requires a recovery path for a
  committed hold with no PSP call.

### How to verify

```
go test -count=1 ./internal/payments/ ./internal/api/ ./internal/ledger/
DOCKER_HOST=unix://$XDG_RUNTIME_DIR/podman/podman.sock \
  TESTCONTAINERS_RYUK_DISABLED=true \
  go test -tags=integration -run 'ConcurrentWithdrawClaimsOnce|ConcurrentTopUpChargesOnce|RecoversClaimedWithdrawal' -v ./internal/payments/
```

New unit tests: `TestWithdrawClaimRaceDoesNotSubmitPayout`,
`TestWithdrawInsufficientFundsFailsClaim`,
`TestSettleWithdrawalRecoversClaimedWithoutHold`,
`TestSettleWithdrawalRecoversClaimedHoldNotAtPSP`,
`TestVerifyChargeRecoversClaimedTopUpNotAtPSP`,
`TestVerifyChargeRecoversClaimedTopUpSuccess`. New integration tests:
`TestPostgresConcurrentWithdrawClaimsOnce`,
`TestPostgresConcurrentTopUpChargesOnce`,
`TestPostgresRecoversClaimedWithdrawalWithoutHold`.

### Assumption (documented on the recovery paths)

Recovery relies on the worker `minAge` (default 30s) exceeding the PSP client
timeout (10s): a claim is only recovered once its owning request is certainly
dead, so concluding "never submitted" from a 404 is safe.

### Files

`internal/payments/service.go` (`claim`, `failAfterClaim`, `withdrawalHeld`,
generalized `atomicUpdate`/`unsettled`, reworked `TopUp`/`Withdraw`/
`VerifyCharge`/`SettleWithdrawal`), `internal/payments/store_pg.go`
(`ListAwaitingConfirmation`/`ListUnsettledWithdrawals` include `INITIATED`),
`internal/payments/psp/{psp,paystack}.go` (`ErrNotFound`),
`internal/ledger/ledger.go` (`TransactionByReference`), plus tests.

### Still outstanding

- The HTTP idempotency middleware still only replays 2xx responses, so a replay
  of an insufficient-funds withdrawal returns the recorded `FAILED` payment
  (202) rather than the original 422. Pre-existing non-2xx-replay gap (roadmap
  §4.2).
- Recovery's not-found→fail path assumes the owning request is dead; a request
  that somehow outlives `minAge` could race it. Mitigated by `minAge` ≫ PSP
  timeout.

---

## 2026-12-10 — Fix concurrent-resolve double-credit (row-locked compare-and-set)

### Summary

Two *simultaneous* resolves of the same in-flight payment could both credit it.
`VerifyCharge`/`SettleWithdrawal` read the payment, asked the PSP, then credited,
with no lock between the read and the credit. A Paystack webhook and the inquiry
worker firing at once could both observe `AWAITING_CONFIRMATION`, both see a PSP
success, and both run the credit — double-funding the wallet. This closes that
race (roadmap §4.3).

### The bug

The state re-check (`p.State != PENDING && p.State != AWAITING_CONFIRMATION`)
was an ordinary read, taken before the settle transaction. Two resolvers running
concurrently could both pass it, because neither had committed its state change
yet. Sequential duplicate webhooks were already fixed (2026-11-27-later); the
concurrent case was not.

### The fix

Resolving is now a compare-and-set. `Service.atomicUpdate` re-reads the payment
row `FOR UPDATE` inside the settle transaction (new
`SQLStore.GetForUpdateTx`) and aborts with an internal `errSuperseded`
sentinel unless it is still in `PENDING`/`AWAITING_CONFIRMATION`. (The sentinel
was later generalised to `INITIATED` and renamed in the claim-ordering entry
above.) The row lock
serialises committed results: the winner applies its credit/reversal + state +
event and commits; the loser, once unblocked, sees the terminal state, does
nothing, and returns the settled payment. Because the guard only engages for a
transaction-capable store, the in-memory test path is unchanged.

### Why

- AGENTS.md golden rule #4 (idempotency mandatory) and the money-correctness
  bar: a duplicate resolve must not move money twice.
- Roadmap §4.3 named this fix explicitly (`SELECT ... FOR UPDATE` on the payment
  row around the settle). Escalated as a critical-path money fix.

### How to verify

```
go test -count=1 -run TestVerifyChargeConcurrentResolverDoesNotRecredit ./internal/payments/
DOCKER_HOST=unix://$XDG_RUNTIME_DIR/podman/podman.sock \
  TESTCONTAINERS_RYUK_DISABLED=true \
  go test -tags=integration -run TestPostgresConcurrentResolveCreditsOnce -v ./internal/payments/
```

The unit test reports the payment as already `SUCCEEDED` at lock time and asserts
no second credit and no event. The integration test releases 8 concurrent
`Resolve` calls on one `AWAITING_CONFIRMATION` top-up and asserts the wallet is
credited exactly once, with one payment row, one ledger transaction and one
outbox event.

### Files

`internal/payments/service.go` (`lockedPaymentStore`, `atomicUpdate` guard), `internal/payments/store_pg.go`
(`GetForUpdateTx`), `internal/payments/service_test.go`,
`internal/payments/service_pg_integration_test.go`.

### Still outstanding

- Withdrawal and top-up claim ordering — closed by the entry directly above
  (claim the key before side effects, plus recovery).

---

## 2026-11-27 (later) — Fix double-credit on a duplicate top-up webhook; add walkthroughs

### Summary

A walkthrough test found a **money bug**: resolving an already-succeeded top-up
again credited the wallet a second time. This entry fixes it, adds a regression
test, and adds three executable end-to-end walkthroughs against real Postgres.

### The bug

`Service.VerifyCharge` guarded with `if p.State.Terminal() { return p, nil }`.
But `StateSucceeded` is **not** `Terminal()` — the state graph still allows
`SUCCEEDED -> REVERSED`, so `Terminal()` is false for a succeeded payment. A
second `VerifyCharge` therefore skipped the guard, asked the PSP again, and ran
the success branch: another `settlement -> wallet` credit and another event.

This is reachable in production: `POST /v1/webhooks/paystack` calls
`Service.Resolve` on **every** delivery, and PSP webhooks are retried. A duplicate
`charge.success` for an already-settled top-up double-funded the wallet. The
doc comment claimed the method was idempotent; it was not.

### The fix

`Service.VerifyCharge` now resolves only a top-up that is still in flight:

```go
if p.State != StatePending && p.State != StateAwaitingConfirmation {
    return p, nil
}
```

This mirrors `SettleWithdrawal`, which already used the state allowlist. It
matters that the check is on the exact resolvable states rather than
`Terminal()`, because `SUCCEEDED` can still transition to `REVERSED`.

### Why

- AGENTS.md golden rule #4 (idempotency mandatory) and #6 (no silent failures).
- A duplicate webhook must not move money twice. Escalated as a critical-path
  money fix; it needs human review.

### How to verify

```
go test -count=1 -run TestVerifyChargeDoesNotRecreditSucceededTopUp ./internal/payments/
```

The regression test fails before the fix (`alice balance = 6000`, two PSP verify
calls) and passes after (3000, one call).

### Walkthroughs (new)

`internal/payments/service_pg_integration_test.go` gains three verbose,
assertion-backed demos that print the four pipeline tables (`payments`,
`ledger_transactions`, `ledger_entries`, `outbox_events`) and wallet balances at
each step:

- `TestDemonstrateAtomicWriteLifecycle` — fund → committed transfer →
  idempotent retry → crash-before-commit (forced rollback).
- `TestDemonstrateConcurrentGuardedDebit` — 20 concurrent transfers of 1,500 kobo
  against a 10,000-kobo wallet. Exactly 6 succeed, 14 get
  `ErrInsufficientFunds`, the balance never goes negative, money is conserved, and
  the rejected attempts leave no payment/event rows.
- `TestDemonstrateTopUpLifecycle` — success, idempotent retry, indeterminate charge
  resolved once by the inquiry path, re-verify as a no-op, and a decline that
  credits nothing. Its step 5 is the regression that exposed the bug above.

Run one with:

```
DOCKER_HOST=unix://$XDG_RUNTIME_DIR/podman/podman.sock \
TESTCONTAINERS_RYUK_DISABLED=true \
go test -tags=integration -run TestDemonstrateAtomicWriteLifecycle -v ./internal/payments/
```

### Still outstanding

- **Concurrent resolve race.** Two *simultaneous* resolves of the same in-flight
  payment can both observe `AWAITING_CONFIRMATION` and both credit, because the
  state re-check is not a row-locked compare-and-set. Sequential duplicate
  webhooks are safe now. Closing the concurrent case needs `SELECT ... FOR UPDATE`
  on the payment row around the settle; tracked in `ROADMAP.md` §4.3.
- The withdrawal claim-ordering caveat from the §2.2 entry is unchanged.

---

## 2026-11-27 — Close the last P0 item: atomic payment + ledger + outbox write (§2.2)

### Summary

The payment row, its ledger movement and its outbox event are now written in a
single Postgres transaction. This closes roadmap §2.2, the final correctness item
before real money.

1. **Transaction seam.** `internal/platform/db/uow.go` adds `Querier` (the
   shared surface of `*sql.DB` and `*sql.Tx`) and `UnitOfWork` /
   `SQLDB.WithinTx`, which runs a closure inside one transaction.
2. **Transaction-aware stores.** `ledger.SQLStore` gained
   `AppendTransactionTx`, `AppendTransactionGuardedTx` and
   `TransactionByReferenceTx`; `payments.SQLStore` gained `CreateTx` /
   `UpdateTx`. The existing methods delegate to them, so there is still one SQL
   path.
3. **Transaction-aware ledger API.** `Ledger.TransferGuardedTx`,
   `TransferTx`, `ReverseTx`, `ReverseByReferenceTx`.
4. **Service commits atomically.** `payments.WithUnitOfWork` makes `Transfer`,
   `TopUp`, `VerifyCharge`, `SettleWithdrawal` and `Withdraw`'s persist step run
   the payment write, any adjacent ledger movement and the event in one
   transaction. `cmd/server/main.go` wires `db.SQLDB{Pool: database}`.
5. **No dropped events.** `recordEvent` returns marshal/insert errors (the old
   `emit` swallowed them), so an outbox failure aborts the transaction.
6. **Race losers roll back.** A transfer that loses the idempotency-key race now
   has its debit rolled back with the transaction (the memory path keeps the
   explicit reversal). A losing top-up can no longer double-credit.

### Why

- `AGENTS.md` golden rule #5: events are inserted in the same transaction as the
  business write.
- Roadmap §2.2: a crash between writes must leave either all three rows or none.
- Golden rule #6: no silent failures — event insert errors are no longer ignored.

### How it works

`db.SQLDB.WithinTx` begins a `*sql.Tx` and passes it to the caller's closure as
a `db.Querier`. The service hands that querier to the ledger, payment and outbox
stores, so their statements all run on the same connection and commit together.
See [ADR 0007](./adr/0007-atomic-write-unit-of-work.md) for the design and the
alternatives considered. In-memory test stores have no transaction; the service
runs the same closure directly and falls back to its previous behaviour.

### Verify

```
go test ./...                                              # no DB needed
go test -tags=integration ./internal/payments/...          # needs container
```

New tests: `TestServiceUsesUnitOfWork`,
`TestServicePropagatesUnitOfWorkFailure`,
`TestPostgresAtomicWriteRollsBackAllRows` (the fault-injection acceptance),
`TestPostgresAtomicWriteCommitsAllRows`,
`TestPostgresCreateConflictReturnsDuplicate`, and
`TestPostgresWorkerListQueries` (which also covers the previously-open §4.3
integration gaps). Verified locally against Podman with `postgres:16-alpine`.

### Still outstanding

- **Withdrawal claim ordering.** `Withdraw` still holds funds and calls the PSP
  before creating the payment row (the PSP round-trip cannot live inside a DB
  transaction). A concurrent same-key withdrawal can submit a payout whose row
  is discarded. Claiming the key before side effects needs a recovery path for a
  committed hold with no PSP call; documented on `Service.Withdraw`.
- Outbox `Claim` under concurrency and `SQLAccountResolver` still lack
  integration coverage; load/fuzz tests are still open.

---

## 2026-11-22 (later) — Close the P0 correctness slice (§2.1–§2.6)

### Summary

Implemented the correctness work that separates a demo from something safe to
move real money. Five of the six P0 items from
[`ROADMAP.md`](./ROADMAP.md) §2 are now closed; the sixth (single-transaction
outbox, §2.2) is documented as the remaining step.

1. **Atomic guarded debits.** No wallet can be overdrawn by concurrent
   transfers, no matter how many race.
2. **Inquiry worker.** Top-ups stuck in `AWAITING_CONFIRMATION` are resolved on a
   schedule instead of waiting for a webhook that may never come.
3. **Settlement worker + `VerifyTransfer`.** An accepted withdrawal now reaches
   `SUCCEEDED` (emitting `withdrawal.settled`) or, on a late PSP failure, has its
   hold reversed and becomes `FAILED`.
4. **Continuous ledger invariant checker.** Every 5 minutes the whole ledger is
   checked for unbalanced transactions and a non-zero net, logged at ERROR.
5. **Idempotency create race.** `SQLStore.Create` uses `ON CONFLICT ... DO
   NOTHING` and returns a typed duplicate signal instead of a raw unique
   violation; a `Transfer` that loses the race reverses its own ledger move so
   the sender is not debited twice.

No schema change, no breaking API change, and the default `make test` suite
still needs no database or container.

### Why

- `ROADMAP.md` §2 was the explicit "correctness before real money" list.
- `AGENTS.md` golden rules: never guess a PSP outcome (§2.3), idempotency
  mandatory (§2.4), no silent failures (§2.6), balanced/immutable ledger.
- The PRD treats "unknown PSP outcome" as a first-class state (G6 / F-2) and
  requires drift detection (N-6) and no overdraft (F-3).

### Code changes, file by file

| File | Change | Why it matters |
|---|---|---|
| `internal/ledger/ledger.go` | New `ErrInsufficientFunds`, `ErrTransactionNotFound`; `prepare`; `TransferGuarded`; `ReverseByReference`. | The guarded primitive and the by-reference reversal the workers need. |
| `internal/ledger/store.go` | `Store` gains `AppendTransactionGuarded` and `TransactionByReference`. | The interface the SQL and memory stores must satisfy. |
| `internal/ledger/store_mem.go` | Implements the two new methods; adds `UnbalancedTransactions`/`LedgerTotals`. | Same no-overdraft semantics for tests, no DB needed. |
| `internal/ledger/store_pg.go` | `FOR UPDATE` row lock on the debit account inside the posting tx; by-reference load; `IntegrityReader` queries. | Atomic check-and-append; drift detection for the checker. |
| `internal/ledger/check.go` *(new)* | `IntegrityReader`, `Checker`, `Run`/`Check`, violation kinds. | Continuous invariant verification (PRD N-6). |
| `internal/payments/psp/psp.go` | `Client` gains `VerifyTransfer`. | The payout counterpart to `Verify`. |
| `internal/payments/psp/paystack.go` | `VerifyTransfer` → `GET /transfer/verify/{reference}`. | Resolves a payout's true status. |
| `internal/payments/store.go` | `Store` gains `ListAwaitingConfirmation`, `ListUnsettledWithdrawals`. | Inputs for the two workers. |
| `internal/payments/store_pg.go` | `Create` uses `ON CONFLICT ... DO NOTHING` + `ErrDuplicatePayment`; the two list queries. | Kills the idempotency race; feeds the workers. |
| `internal/payments/service.go` | `Transfer`/`Withdraw` use `TransferGuarded`; `Transfer` reverses its own move when it loses the idempotency race; adds `Resolve`, `SettleWithdrawal`, `persist`/`create` race handling. | Atomic debits; correct, idempotent settlement; no stray debit on a lost race. |
| `internal/payments/worker.go` *(new)* | `InquiryWorker`, `SettlementWorker` with `Run`/`Tick`. | The schedulers behind verification and settlement. |
| `internal/api/webhooks.go` | Calls `Service.Resolve` (kind-aware) instead of `VerifyCharge`. | A transfer webhook now settles a withdrawal too. |
| `internal/platform/config/config.go` | `WorkersConfig` + env wiring. | Workers and checker are tunable centrally. |
| `cmd/server/main.go` | Starts the inquiry worker, settlement worker and ledger checker. | Wires everything into the real server. |
| `.env.example` | Documents the new worker/checker variables. | Discoverability. |

### Tests added

| Test | Proves |
|---|---|
| `ledger.TestTransferGuardedRejectsOverdraft` | A debit beyond the balance is refused. |
| `ledger.TestGuardedTransferConcurrentNoOverdraft` | 10 concurrent guarded debits of 200 vs a 1000 balance → exactly 5 succeed, no overdraft (PRD F-3). |
| `ledger.TestReverseByReference` | Locate-and-reverse by business reference. |
| `ledger.TestIntegrityCheckerHealthy` / `...DetectsDrift` | The checker passes a clean ledger and flags drift. |
| `payments.TestTransferRejectsInsufficientFunds` | Service-level mapping to `ErrInsufficientFunds`. |
| `payments.TestTransferConcurrentNoOverdraft` | The no-overdraft property through the full service. |
| `payments.TestResolveDispatchesWithdrawalToTransferVerify` | A withdrawal resolves via `VerifyTransfer`, emits `withdrawal.settled`. |
| `payments.TestSettleWithdrawalFailureReversesHold` | Late failure reverses the hold and emits `payment.failed`. |
| `payments.TestInquiryWorkerResolvesAwaitingTopUp` | A worker tick settles a stuck top-up exactly once. |
| `payments.TestCreateRaceReturnsWinner` | The losing side of an idempotency race returns the winner. |
| `payments.TestTransferLostRaceReversesLedgerMove` | A transfer that loses the race leaves no stray debit. |

Run: `go test ./...` (no database). `make lint` (vet + gofmt) stays clean.

### Still outstanding

- **§2.2** — payment row + outbox row in one transaction (`events.RecordWith`
  already accepts a `*sql.Tx`; the store seam is the work).
- Integration coverage for the new list queries and the `ON CONFLICT` create
  path against real Postgres.
- Metrics/tracing for worker backlog and checker drift (PRD §10 / N-12).

---

## 2026-11-22 — Adopt approved dependencies; wire tests, routing, and webhook throttling

### Summary

Added the `AGENTS.md` §8 approved dependencies to the build and put each one to
work in a concrete place:

1. **Property tests** for the payment state machine and the ledger (`rapid`).
2. **Postgres integration tests** behind the `integration` build tag, running
   against a real Postgres in a container (`testcontainers-go`, Podman/Docker).
3. **Per-client rate limiting** of the unauthenticated Paystack webhook
   (`golang.org/x/time/rate`).
4. **chi** router adoption, which is what lets the limiter attach to a single
   route.
5. **`uuid`** request IDs and **`testify`** assertions in the new tests.
6. A committed linter config (`.golangci.yml`) — no linter binary installed.
7. Extensive documentation (this file, `DEPENDENCIES.md`, two ADRs, and updates
   to `README`, `ROADMAP`, `OPERATIONS`, `PACKAGES`, `ARCHITECTURE`).

No schema changed, no API contract changed, no ledger invariant changed, and the
`make test` suite still needs **no** database or container.

### Why

- `AGENTS.md` §4.6 mandates `rapid` property tests and `testcontainers`
  integration tests; neither was runnable because only `pgx` was in `go.mod`.
- `AGENTS.md` §9.9 mandates rate limiting on unauthenticated endpoints; the
  webhook was unthrottled.
- `ROADMAP.md` §4.3 listed both test suites as missing; §4.5 listed the limiter.

### Dependency changes (`go.mod` / `go.sum`)

Direct additions (all previously approved):

| Module | Version |
|---|---|
| `github.com/go-chi/chi/v5` | v5.5.0 |
| `github.com/google/uuid` | v1.6.0 |
| `github.com/stretchr/testify` | v1.12.1 |
| `github.com/testcontainers/testcontainers-go` (+ `modules/postgres`) | v0.45.0 |
| `golang.org/x/time` | v0.16.0 |
| `pgregory.net/rapid` | v1.3.0 |

Indirect upgrades pulled in transitively: `golang.org/x/crypto`, `x/sync`,
`x/sys`, `x/text`. The `testcontainers` Docker/OTel stack is indirect and only
compiled into `integration`-tagged test binaries.

Full catalogue and rationale: [`DEPENDENCIES.md`](./DEPENDENCIES.md).

### Code changes, file by file

| File | Change | Why it matters |
|---|---|---|
| `internal/platform/httpx/ratelimit.go` *(new)* | `RateLimiter`, `LimiterConfig`, `ClientKey`, `Middleware`. Per-client token bucket with TTL eviction. | Satisfies §9.9; protects the webhook. |
| `internal/platform/httpx/ratelimit_test.go` *(new)* | Testify tests: burst allow, per-client isolation, 429, idle eviction, XFF ignored. | Proves the limiter's behaviour, including the anti-spoofing choice. |
| `internal/platform/httpx/middleware.go` | `newRequestID` now returns `uuid.NewString()`. | Simpler, error-free, standard-shaped IDs. |
| `internal/api/router.go` | Rewritten on chi; adds `Deps.WebhookLimiter`; webhook route wrapped with `r.With(limiter)`. | Route groups + route-scoped middleware without touching the global chain. |
| `internal/api/payments.go` | `handleGetPayment` reads `chi.URLParam(r, "id")`. | Required by the router change. |
| `internal/api/ratelimit_test.go` *(new)* | Asserts the webhook returns 401 then 429; other routes unaffected. | Proves the limiter is scoped to the webhook. |
| `internal/platform/config/config.go` | Adds `WebhookConfig{RatePerSec, Burst}`, `floatEnv`, and env wiring. | Makes the throttle tunable and validated centrally. |
| `cmd/server/main.go` | Constructs the `RateLimiter` from config and passes it to `api.Deps`. | Wires the throttle into the real server. |
| `internal/ledger/ledger_property_test.go` *(new)* | rapid properties: value conservation and reversal restores balances. | Shrinking turns any future ledger bug into a minimal repro. |
| `internal/payments/state_property_test.go` *(new)* | rapid properties: implementation matches an independent spec; terminals have no exit; random walks stay legal. | Locks the state machine to the spec. |
| `internal/ledger/store_pg_integration_test.go` *(new, `//go:build integration`)* | Real-Postgres round trip, unbalanced rejection, idempotent migration. | First DB integration test; runs on Podman/Docker. |
| `Makefile` | Adds `test-integration` target; includes it in `.PHONY`. | One command for the DB suite. |
| `.env.example` | Documents `WEBHOOK_RATE_LIMIT_PER_SEC`, `WEBHOOK_RATE_LIMIT_BURST`. | Discoverability. |
| `.golangci.yml` *(new)* | Rule set referenced by AGENTS §4.1. | Reproducible linting; binary not installed. |

### Design decisions recorded

- [ADR 0001](./adr/0001-adopt-approved-dependencies.md) — the dependency set and
  each justification.
- [ADR 0002](./adr/0002-chi-router.md) — chi over `ServeMux`, alternatives, and
  the behaviour-preservation argument.

Key behavioural choices, spelled out:

- **Webhook limiter key = connection IP, never `X-Forwarded-For`.** XFF is
  client-spoofable; trusting it would let an attacker rotate buckets and defeat
  the limit. Documented in the code and in `DEPENDENCIES.md` §4.
- **In-memory, per-instance limiter.** Correct and free for single-instance v1;
  the `httpx.Middleware` seam remains for a shared backend later.
- **Test-only dependencies stay behind the `integration` tag.** The production
  binary links only `pgx`, `chi`, `uuid`, `x/time/rate`, and stdlib.

### How it was verified

```bash
cd /opt/usr/devs/payments
gofmt -l .                 # no output
go build ./...             # ok
go vet ./...               # ok
go vet -tags=integration ./...   # ok (compiles the DB tests)
go test ./...              # all packages ok, no DB required
```

Integration suite against rootless Podman 4.9.3:

```bash
# 1. start the podman API socket
mkdir -p "$XDG_RUNTIME_DIR/podman"
podman system service --time=0 "unix://$XDG_RUNTIME_DIR/podman/podman.sock" &

# 2. point testcontainers at it
export DOCKER_HOST="unix://$XDG_RUNTIME_DIR/podman/podman.sock"
export TESTCONTAINERS_RYUK_DISABLED=true   # ryuk cannot mount under rootless podman

# 3. run
go test -tags=integration -run TestPostgres -v ./internal/ledger/
```

Result: `TestPostgresLedgerRoundTrip` ✅ (23s),
`TestPostgresUnbalancedRejectedAtWriteTime` ✅ (10s),
`TestPostgresMigrateIsIdempotent` ✅ (8.6s). Postgres image `postgres:16-alpine`.

### What I will still do (not done in this change)

Nothing here is required to keep the tree green; they are the logical next steps,
also reflected in [`ROADMAP.md`](./ROADMAP.md).

1. **Wire `golangci-lint` into CI.** The config is committed; add a
   `golangci-lint-action` step (uses a release binary, **not** `go install`).
   Left out so this change does not turn a previously-green pipeline red on
   pre-existing findings.
2. **Add a CI job for `make test-integration`.** GitHub runners ship Docker, so
   it needs no Podman setup; add a `//go:build integration` job and keep it
   non-blocking until it is proven stable.
3. **Rate-limit the other unauthenticated/abuse-prone endpoints** as the identity
   milestone adds them (registration, login) — same middleware, different keys.
4. **`P0` correctness items** in `ROADMAP.md` §2, especially the atomic transfer
   debit (2.1) and the transactional outbox coupling (2.2). These are unaffected
   by this change but are the highest-value next work.
5. **Metrics/tracing** (`ROADMAP.md` §4.4) — include limiter rejections
   (`429` count) in the request metrics once a metrics endpoint exists.
6. **Consider `x/time/rate` for inbound API throttling per user**, once auth
   provides a stable subject to key on.

---

## Format for future entries

```
## YYYY-MM-DD — <title>

### Summary
### Why
### Dependency changes
### Code changes, file by file
### Design decisions recorded
### How it was verified
### What I will still do
```

Every schema change must also touch `DATA_MODEL.md`; every API change must touch
`API.md` and `api/openapi.yaml` (AGENTS.md §5.2.6).
