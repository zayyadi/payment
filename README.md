# Payments — NGN Wallet & P2P Platform

Go implementation of the platform described in [`PRD.MD`](./PRD.MD).

- **P2P transfers settle instantly** — an internal ledger move, no PSP call on the hot path.
- **Every movement is double-entry** — append-only ledger, balances derived, corrections by reversal only.
- **Unknown PSP outcomes are never guessed** — they become `AWAITING_CONFIRMATION`, resolved by verification and reconciliation.
- **Events are never lost** — transactional outbox + concurrent-safe poller.
- **Mutating endpoints are idempotent** — `Idempotency-Key` replay for 24h, `409` on misuse.

> Full documentation lives in [`docs/`](./docs/README.md). Start with
> [`docs/ARCHITECTURE.md`](./docs/ARCHITECTURE.md) for the design or
> [`docs/OPERATIONS.md`](./docs/OPERATIONS.md) to run it.

## Project layout

```
cmd/
  server/main.go       # process: config → logging → db → domain → HTTP + workers
  migrate/main.go      # apply embedded migrations and exit
internal/
  api/                 # router, DTOs, handlers, auth middleware, webhook, error mapping
  identity/            # registration, Argon2id, sessions, @handle resolution
  kyc/                 # BVN/NIN verification, tiers, limits, wallet-freeze gate
  admin/               # freeze/unfreeze, payment reversal
  audit/               # append-only, hash-chained audit log + verifier
  ledger/              # double-entry core (Post, Transfer, Reverse, Balance, Statement)
  payments/            # state machine + service; psp/ = Paystack boundary
  events/              # transactional outbox + poller
  notifications/       # email/SMS dispatch, preferences, quiet hours, dedup
  triggers/            # cron + event rules, exactly-once via locker
  recon/               # settlement vs ledger matching → recon_exceptions
  platform/            # config, logging, db (+ migrations), httpx middleware, idempotency
migrations/            # plain .sql files, embedded via go:embed
api/openapi.yaml       # HTTP API contract
docs/                  # architecture, package reference, data model, API, ops, roadmap
docker-compose.yml     # postgres + app for local dev
Makefile               # build / run / test / podman-docker targets
```

## Quick start (Podman)

Compose-free, no compose provider needed:

```bash
make db             # podman run postgres:16-alpine on :5432
export DATABASE_URL="postgres://payments:payments@localhost:5432/payments?sslmode=disable"
make migrate        # apply embedded SQL
make run            # API on :8080
curl -s localhost:8080/healthz
# {"status":"ok"}
make db-stop
```

Or with compose (`podman compose`; use `make up COMPOSE="podman-compose"` if
needed):

```bash
make up             # postgres + app, migrations on startup
make logs
make down
```

Docker works too: `make up CONTAINER_ENGINE=docker`.

See [`docs/OPERATIONS.md`](./docs/OPERATIONS.md) for the full matrix
(including building/running the image and troubleshooting), and
[`docs/API.md`](./docs/API.md) for request/response examples.

## API (v1)

| Method | Path | Notes |
|---|---|---|
| `GET` | `/healthz` | liveness |
| `GET` | `/readyz` | readiness |
| `GET` | `/metrics` | Prometheus metrics (`METRICS_ENABLED`) |
| `GET` | `/docs` | Swagger UI (spec at `/openapi.yaml`) |
| `POST` | `/v1/auth/register` | create account, returns a session token |
| `POST` | `/v1/auth/login` | log in by email/phone/@handle |
| `POST` | `/v1/auth/logout` | revoke the current session |
| `POST` | `/v1/kyc` | submit BVN/NIN, raises KYC tier |
| `POST` | `/v1/topups` | `201` synchronous success, `202` if `AWAITING_CONFIRMATION` |
| `POST` | `/v1/admin/wallets/{id}/{freeze,unfreeze}` | admin: freeze/unfreeze a wallet |
| `POST` | `/v1/admin/payments/{id}/reverse` | admin: reverse a top-up/transfer |
| `GET` | `/v1/admin/audit` · `POST /v1/admin/audit/verify` | admin: read/verify the audit chain |
| `GET` | `/v1/admin/recon/exceptions` | admin: view open recon exceptions |
| `POST` | `/v1/admin/recon/exceptions/{id}/resolve` | admin: mark a recon exception resolved |
| `POST` | `/v1/admin/users/{id}/kyc` | admin: set a KYC tier manually (e.g. Tier 3) |
| `POST` | `/v1/admin/totp/{enroll,confirm}` | admin: set up 2-factor (TOTP) |
| `POST` | `/v1/admin/recon/run` | admin: re-run reconciliation for a date or range |
| `PUT` | `/v1/triggers/credit-alert` · `GET /v1/triggers` | set/list "alert me on credit > ₦X" |
| `GET` | `/admin` | simple admin web page |
| `POST` | `/v1/transfers` | instant P2P, `201` |
| `POST` | `/v1/withdrawals` | async payout, `202` |
| `GET` | `/v1/payments/{id}` | fetch a payment |
| `GET` | `/v1/statements` | JSON or CSV from ledger entries |
| `POST` | `/v1/webhooks/paystack` | HMAC-verified, re-fetches status |

Auth: register or log in and send `Authorization: Bearer <token>` (opaque
server-side sessions, Argon2id password hashing). KYC: verify a BVN/NIN via
`POST /v1/kyc`; tier limits and wallet freeze are enforced on every money
movement. Mutating calls accept `Idempotency-Key`.

## Configuration

Environment-driven; see [`.env.example`](./.env.example). Required:
`DATABASE_URL`. Important: `PAYSTACK_SECRET_KEY`, `PAYSTACK_BASE_URL`,
`MIGRATE_ON_START`, `OUTBOX_POLL_INTERVAL`, `OUTBOX_BATCH_SIZE`, `LOG_LEVEL`,
`WEBHOOK_RATE_LIMIT_PER_SEC`, `WEBHOOK_RATE_LIMIT_BURST`, the worker/checker
knobs (`INQUIRY_*`, `SETTLEMENT_*`, `INTEGRITY_CHECK_INTERVAL`), auth
(`AUTH_SESSION_TTL`, `AUTH_RATE_LIMIT_*`), KYC (`KYC_PROVIDER`, `SMILE_ID_*`),
the admin allowlist (`ADMIN_USER_IDS`), reconciliation (`RECON_ENABLED`,
`RECON_INTERVAL`, `RECON_SETTLEMENT_FILE`), the outbox (`OUTBOX_MAX_ATTEMPTS`,
`OUTBOX_CLAIM_TIMEOUT`, `OUTBOX_RETENTION`), idempotency (`IDEMPOTENCY_TTL`,
`IDEMPOTENCY_CLEANUP_INTERVAL`), observability (`METRICS_ENABLED`,
`TRACING_ENABLED`), readiness (`READY_MAX_OUTBOX_LAG`), per-user limits
(`USER_RATE_LIMIT_PER_SEC`, `USER_RATE_LIMIT_BURST`), notifications
(`RESEND_API_KEY`, `RESEND_FROM`, `TERMII_API_KEY`, `TERMII_SENDER_ID`),
security (`TOTP_ENCRYPTION_KEY`, `PSP_PROVIDER`, `DB_MAX_OPEN_CONNS`), and
tracing (`OTEL_EXPORTER_OTLP_ENDPOINT`).

## Tools & ops

- `make seed` — create demo users (KYC tier 2, funded).
- `scripts/loadtest-run.sh 500 10s 64 50` — tuned load test (temporary API + `cmd/loadtest`).
- `go run ./cmd/verify-providers -provider resend|termii|smileid|paystack-settlement` —
  one live provider check with your keys (see [`docs/PROVIDER_VALIDATION.md`](./docs/PROVIDER_VALIDATION.md)).
- `ops/observability/docker-compose.yml` — local Prometheus (with alert rules in
  `ops/prometheus/`) + OpenTelemetry collector (`ops/otel/collector.yaml`); see
  [`docs/OBSERVABILITY.md`](./docs/OBSERVABILITY.md).
- `make rotate-totp` — re-encrypt TOTP secrets after a key change
  (`TOTP_ENCRYPTION_KEY_PREVIOUS`).
- `make hooks` — enable `.githooks/pre-commit` (lint + tests).

## Tests & CI

```bash
make test             # unit + API tests (no database needed)
make test-race        # same, with the race detector (needs a C compiler)
make test-integration # real Postgres in a container (Podman/Docker)
make lint             # vet + gofmt check
make cover            # HTML coverage
```

CI (`.github/workflows/ci.yml`) runs gofmt, build, vet, race tests with coverage,
validates the compose file, and builds the image.

The default test suite needs no database and no container (fakes + in-memory
ledger). Integration tests live behind the `integration` build tag and use
`testcontainers-go` to start a throwaway `postgres:16-alpine`; with Podman see
[`docs/OPERATIONS.md`](./docs/OPERATIONS.md) §7.1.

## Dependencies

The build is stdlib-first. Beyond the Postgres driver (`pgx`) there are seven
direct modules, each wired into a concrete place. Every module, its licence, its
purpose, and the reasoning behind it (including the two ADRs) is documented in
[`docs/DEPENDENCIES.md`](./docs/DEPENDENCIES.md). Test-only dependencies
(`testcontainers`) are excluded from the production binary by build tags.

## Status

Implemented: ledger (double-entry, append-only, with atomic guarded debits and a
continuous invariant checker), state machine, P2P/top-up/withdrawal flows,
inquiry + payout-settlement workers, Paystack client (charge/verify/transfer) and
webhook verification, outbox, idempotency (create-race fix, plus
claim-before-side-effect for withdrawals/top-ups with worker-based recovery),
row-locked resolution (no double credit), authentication (Argon2id passwords,
server-side bearer sessions, `@handle` resolution), HTTP handlers, statements,
migrations, CI.

The P0 correctness slice from the roadmap is closed: no overdraft under
concurrent transfers, in-flight payments always converge, a payment cannot be
credited or paid out twice, ledger drift is detected, and the payment row, ledger
movement and outbox event commit in one transaction. See [`docs/CHANGELOG.md`](./docs/CHANGELOG.md) and the
[ADRs](./docs/adr/).

Also built: notifications (Resend/Termii) and triggers (daily statement +
credit alerts), admin 2-factor (TOTP, secrets encrypted at rest) + a simple admin
web page (`/admin`), reconciliation (nightly + manual re-run/backfill +
exceptions view), observability (`/metrics`, HTTP/service/DB traces, optional
OTLP exporter), a seed command, a load-test command, and an in-memory second PSP
adapter.

Not built yet: the formal 500 TPS / 1,000 TPS burst result on production
hardware (harness + script are ready), Grafana dashboards / Alertmanager
routing, and live-account validation of Resend/Termii/Smile ID/Paystack
settlement (use `cmd/verify-providers` with your keys). Down migrations are
intentionally not supported (fix forward); see
[`docs/BACKUP_AND_RESTORE.md`](./docs/BACKUP_AND_RESTORE.md). The complete,
prioritized gap list is in [`docs/ROADMAP.md`](./docs/ROADMAP.md).

## Key invariants

- A transaction is posted only when debits equal credits and it has ≥ 2 positive entries.
- `ledger_entries` are append-only; reversals are new rows with `reversal_of` set.
- Money is always integer kobo (`₦1 = 100`); no floats.
- `AWAITING_CONFIRMATION` is a first-class state, never collapsed into `FAILED`.
- Idempotent replay: same key + same body → original response; same key +
  different body → `409`.