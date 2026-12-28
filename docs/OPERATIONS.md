# Operations & Local Development

Everything here is podman-first. Docker works identically — the Makefile is
engine-agnostic (`CONTAINER_ENGINE ?= podman`).

```bash
make help          # list every target
```

---

## 1. Prerequisites

| Tool | Version | Why |
|---|---|---|
| Go | 1.27+ | build, test, run |
| Podman (or Docker) | 4+ | Postgres container / image |
| A compose provider | `podman-compose` or Docker Compose | `make up` only |
| A C compiler | `gcc` | only for `make test-race` |
| Make | any | target runner |

`make up` runs `podman compose` by default. If your podman installation has no
compose provider, either install one:

```bash
pipx install podman-compose        # or: pip install --user podman-compose
make up COMPOSE="podman-compose"
```

…or skip compose entirely and use the compose-free quickstart in §3.

---

## 2. Configuration

All configuration is environment-driven (see [`.env.example`](../.env.example)).

| Variable | Default | Required | Meaning |
|---|---|---|---|
| `APP_ENV` | `development` | no | environment label; affects default log level |
| `HTTP_ADDR` | `:8080` | no | listen address |
| `DATABASE_URL` | — | **yes** | Postgres DSN |
| `LOG_LEVEL` | `info` (`debug` in dev) | no | `debug|info|warn|error` |
| `MIGRATE_ON_START` | `true` | no | run embedded migrations at boot |
| `PAYSTACK_SECRET_KEY` | — | for payments | PSP secret; also used to verify webhooks |
| `PAYSTACK_BASE_URL` | `https://api.paystack.co` | no | PSP base URL |
| `OUTBOX_POLL_INTERVAL` | `1s` | no | outbox poll cadence |
| `OUTBOX_BATCH_SIZE` | `100` | no | events claimed per poll |
| `WEBHOOK_RATE_LIMIT_PER_SEC` | `20` | no | sustained requests/second per client IP on the Paystack webhook |
| `WEBHOOK_RATE_LIMIT_BURST` | `40` | no | back-to-back webhook requests allowed per client IP |
| `INQUIRY_POLL_INTERVAL` | `30s` | no | top-up inquiry worker poll cadence |
| `INQUIRY_MIN_AGE` | `30s` | no | only resolve `AWAITING_CONFIRMATION` top-ups older than this |
| `INQUIRY_BATCH_SIZE` | `100` | no | top-ups resolved per inquiry poll |
| `SETTLEMENT_POLL_INTERVAL` | `30s` | no | withdrawal settlement worker poll cadence |
| `SETTLEMENT_MIN_AGE` | `30s` | no | only settle withdrawals older than this |
| `SETTLEMENT_BATCH_SIZE` | `100` | no | withdrawals settled per poll |
| `INTEGRITY_CHECK_INTERVAL` | `5m` | no | ledger invariant checker cadence (PRD N-6) |

Local DSN used throughout:

```
postgres://payments:payments@localhost:5432/payments?sslmode=disable
```

---

## 3. Quickstart A — compose-free (recommended with podman)

This needs no compose provider at all.

**Terminal 1 — start Postgres**

```bash
make db
```

This runs:

```bash
podman run -d --name payments-postgres \
  -e POSTGRES_USER=payments \
  -e POSTGRES_PASSWORD=payments \
  -e POSTGRES_DB=payments \
  -p 5432:5432 postgres:16-alpine
```

**Terminal 2 — migrate and run the API**

```bash
export DATABASE_URL="postgres://payments:payments@localhost:5432/payments?sslmode=disable"
make migrate      # applies embedded SQL, exits
make run          # starts the server on :8080
```

Verify:

```bash
curl -s localhost:8080/healthz
# {"status":"ok"}
```

Stop:

```bash
# Ctrl-C the server, then:
make db-stop
```

> The standalone container has **no volume**, so `make db-stop` discards data.
> Use compose (§4) for a persistent named volume.

### Port already in use?

If `5432` is taken, run the container on `5433` and adjust the DSN:

```bash
podman run -d --name payments-postgres -p 5433:5432 \
  -e POSTGRES_USER=payments -e POSTGRES_PASSWORD=payments -e POSTGRES_DB=payments \
  postgres:16-alpine

export DATABASE_URL="postgres://payments:payments@localhost:5433/payments?sslmode=disable"
```

---

## 4. Quickstart B — compose (Postgres + app together)

```bash
make up        # podman compose up --build -d
make ps        # list services
make logs      # follow app logs
make down      # stop (named volume survives)
```

Override the engine/provider:

```bash
make up CONTAINER_ENGINE=docker
make up COMPOSE="podman-compose"
```

The compose file:

- starts `postgres:16-alpine` with a `pg_isready` healthcheck,
- starts the app only after Postgres is healthy,
- sets `MIGRATE_ON_START=true`, so the schema is created automatically,
- exposes `5432` (Postgres) and `8080` (app),
- persists data in the named volume `pgdata`.

Wipe everything including data:

```bash
podman compose -f docker-compose.yml down -v
```

Check the app inside compose:

```bash
curl -s localhost:8080/healthz
podman compose -f docker-compose.yml logs app
```

---

## 5. Quickstart C — build and run the image

```bash
make image                     # podman build -t payments:dev -f Dockerfile .
make image-run                 # runs with --network host
```

`image-run` expects a reachable Postgres at `DATABASE_URL` (defaults to
`localhost`). Because it uses host networking, it can talk to the container
started by `make db`.

---

## 6. Migrations

- Embedded at compile time via `migrations/embed.go` (`//go:embed *.sql`).
- Applied by `db.Migrate`, either at server startup (`MIGRATE_ON_START=true`) or
  by the dedicated command:

```bash
make migrate
# or
DATABASE_URL="..." go run ./cmd/migrate
```

- Applied versions are recorded in `schema_migrations`.
- Files are ordered lexicographically; keep the `NNNN_name.sql` prefix.
- There are **no down migrations**. To reset locally, drop the database/volume.
- The runner does not take an advisory lock; do not start many migration
  processes simultaneously (roadmap).

---

## 7. Tests, vet, formatting

```bash
make test            # go test -count=1 ./...        (no DB)
make test-race       # go test -race (CGO_ENABLED=1, needs a C compiler)
make test-integration # go test -tags=integration ./...  (needs Podman/Docker)
make cover           # coverage.out + coverage.html
make vet             # go vet ./...
make fmt             # gofmt
make lint            # vet + gofmt check
make tidy            # go mod tidy
```

`make test-race` requires cgo and a C compiler; on a minimal box without `gcc`
use `make test`, or install a toolchain. CI runs the race build on
`ubuntu-latest`, which has one.

Current suite. Everything in the default run needs **no** database — all fakes:

| Package | Test |
|---|---|
| `internal/ledger` | transfer, unbalanced rejection, reversal, 1000-iteration randomised test, plus rapid property tests (value conservation, reversal restores balance) |
| `internal/payments` | state-machine legal/illegal edges, terminal states, plus rapid property tests (implementation matches the spec, terminals have no exit, random walks stay legal) |
| `internal/platform/httpx` | rate limiter: burst allow, per-client isolation, 429, idle eviction, `X-Forwarded-For` ignored |
| `internal/recon` | match + three exception kinds |
| `internal/platform/idempotency` | replay, conflict, no-key bypass |
| `internal/api` | top-up→transfer, insufficient funds, auth, replay, webhook signature, **webhook rate limiting** |

### 7.1 Integration tests (real Postgres, Podman or Docker)

`internal/ledger/store_pg_integration_test.go` and
`internal/payments/service_pg_integration_test.go` are tagged
`//go:build integration` and therefore excluded from `make test`. They use
`testcontainers-go` to start a throwaway `postgres:16-alpine`, apply the embedded
migrations, and exercise the durable ledger and the payment service's atomic
write, worker queries and idempotency-create path.

With **Docker Desktop / a running Docker daemon** nothing extra is needed:

```bash
make test-integration
```

With **rootless Podman** you must expose the Podman API socket and point
testcontainers at it (Podman speaks the Docker Engine API):

```bash
# 1. start the API service (leave it running; it needs no root)
mkdir -p "$XDG_RUNTIME_DIR/podman"
podman system service --time=0 "unix://$XDG_RUNTIME_DIR/podman/podman.sock" &

# 2. point the Docker-compatible clients at it
export DOCKER_HOST="unix://$XDG_RUNTIME_DIR/podman/podman.sock"

# 3. disable the resource-reaper sidecar: it cannot mount the podman socket
#    under rootless podman and will otherwise fail container startup
export TESTCONTAINERS_RYUK_DISABLED=true

# 4. run
make test-integration
```

Notes:

- The first run pulls `postgres:16-alpine` (~40 MB).
- If your Podman setup enables the socket at boot
  (`systemctl --user enable --now podman.socket`), step 1 is unnecessary.
- `TESTCONTAINERS_RYUK_DISABLED=true` means stopped containers are not always
  reaped if a test crashes; `podman ps -a` and `podman rm -f <id>` clean up.
- Set `DOCKER_HOST` in your shell profile if you run this often.

---

## 8. Poking the API

```bash
# top-up (sync)
curl -sS -X POST localhost:8080/v1/topups \
  -H 'Content-Type: application/json' -H 'X-User-Id: alice' \
  -H 'Idempotency-Key: t1' \
  -d '{"amount":500000,"channel":"card"}'

# P2P transfer
curl -sS -X POST localhost:8080/v1/transfers \
  -H 'Content-Type: application/json' -H 'X-User-Id: alice' \
  -d '{"recipient_handle":"@bob","amount":250000}'

# fetch a payment
curl -sS localhost:8080/v1/payments/pay_xxx -H 'X-User-Id: alice'

# statement (JSON, then CSV)
curl -sS 'localhost:8080/v1/statements' -H 'X-User-Id: alice'
curl -sS 'localhost:8080/v1/statements?format=csv' -H 'X-User-Id: alice' -o statement.csv
```

Without a real Paystack key, `POST /v1/topups` returns a `FAILED`/`AWAITING_CONFIRMATION`
payment depending on the failure mode, while transfers work fully (they never
call the PSP).

### Simulating a Paystack webhook

The handler verifies HMAC-SHA512 over the raw body. To test locally, compute it:

```bash
BODY='{"event":"charge.success","data":{"reference":"pay_xxx"}}'
SIG=$(printf '%s' "$BODY" | openssl dgst -sha512 -hmac "$PAYSTACK_SECRET_KEY" | awk '{print $NF}')
curl -sS -X POST localhost:8080/v1/webhooks/paystack \
  -H "x-paystack-signature: $SIG" -d "$BODY"
```

---

## 9. Logs & observability

- Structured JSON to stdout via `log/slog`.
- Every request logs `request_id`, `method`, `path`, `status`, `bytes`,
  `duration_ms`.
- The `X-Request-Id` response header lets a client correlate a report with a log
  line. IDs are UUIDs (`github.com/google/uuid`).
- Rate-limited requests return `429` with `Retry-After: 1`; the limiter is
  per client IP and in-process (see [`DEPENDENCIES.md`](./DEPENDENCIES.md) §4).
- No metrics endpoint or tracing yet (roadmap).

```bash
make logs
podman logs -f payments-postgres
```

---

## 10. Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| `fatal: config: DATABASE_URL is required` | env not set | export `DATABASE_URL` |
| `db: ping: connection refused` | Postgres not up / wrong port | `make db`, or check the port mapping |
| `make up` → "no compose providers" | podman has no compose provider | `make up COMPOSE="podman-compose"` or use §3 |
| `bind: address already in use` | 5432/8080 taken | map another port, or stop the other process |
| migrations not applied | `MIGRATE_ON_START=false` | `make migrate` |
| `401 unauthenticated` | missing `X-User-Id` | add the header |
| `501 statements_unavailable` | statements not wired | run the server via `main.go` (it wires the reader) |
| top-up always fails | no/invalid `PAYSTACK_SECRET_KEY` | set a valid key, or test transfers instead |
| `429 rate_limited` on the webhook | client exceeded `WEBHOOK_RATE_LIMIT_PER_SEC`/`BURST` | raise the limits, or expect it (it is a protection, not a bug) |
| `make test-integration` → "Cannot connect to the Docker daemon" | no engine socket / `DOCKER_HOST` unset | start Docker, or see §7.1 for rootless Podman |
| testcontainers hangs/fails creating containers under Podman | ryuk cannot mount the socket | `export TESTCONTAINERS_RYUK_DISABLED=true` |
| permission denied on rootless port < 1024 | rootless cannot bind privileged ports | use `:8080` (default) |

SELinux note: this setup uses a named volume, not a bind mount, so `:Z` labels
are not needed. If you switch to a bind mount, add `:Z`.