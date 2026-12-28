# Dependencies

Every third-party module the build pulls in, why it is here, and where it is
used. This is the human-readable companion to `go.mod`.

Policy lives in [`../AGENTS.md`](../AGENTS.md) §8: a new dependency needs an ADR,
a licence check (Apache-2.0 / MIT / BSD only), a maintenance check, a CVE check,
and human approval. Everything listed below was already on the approved list;
this document records where each one actually earns its place in the code.

> **Texture:** the codebase is deliberately stdlib-first. Only a small set of
> direct dependencies are not `pgx`. Where the standard library could do the job,
> we used it (see [Why `net/http.ServeMux` is not used](#appendix-why-nethttpservemux-is-not-used)).

---

## 1. Direct dependencies

| Module | Version | Licence | Role in this repo |
|---|---|---|---|
| `github.com/jackc/pgx/v5` | v5.7.1 | MIT | PostgreSQL driver (`database/sql` bridge). |
| `github.com/go-chi/chi/v5` | v5.5.0 | MIT | HTTP router. |
| `github.com/google/uuid` | v1.6.0 | BSD-3-Clause | Request-ID generation. |
| `golang.org/x/time/rate` | v0.16.0 | BSD-3-Clause | Token-bucket rate limiting. |
| `golang.org/x/crypto` | v0.58.0 | BSD-3-Clause | Argon2id password hashing (`argon2`). |
| `github.com/prometheus/client_golang` | v1.25.0 | Apache-2.0 | Prometheus registry, `/metrics` exposition, Go/process collectors. |
| `go.opentelemetry.io/otel/sdk` + `otel/exporters/stdout/stdouttrace` | v1.44.0 | Apache-2.0 | OpenTelemetry SDK + dev stdout span exporter. |
| `go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp` | v1.44.0 | Apache-2.0 | OTLP/HTTP span exporter (used when `OTEL_EXPORTER_OTLP_ENDPOINT` is set). |
| `go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp` | v0.69.0 | Apache-2.0 | HTTP server span instrumentation (was already transitive). |
| `github.com/stretchr/testify` | v1.12.1 | MIT | Test assertions. |
| `pgregory.net/rapid` | v1.3.0 | BSD-3-Clause | Property-based testing. |
| `github.com/testcontainers/testcontainers-go` | v0.45.0 | MIT | Ephemeral Postgres for integration tests. |
| `github.com/testcontainers/testcontainers-go/modules/postgres` | v0.45.0 | MIT | Postgres container module (wait strategies, DSN). |

Only the last two are **test-only** and are pulled in exclusively by files behind
the `integration` build tag.

---

## 2. What each dependency does, and where

### `github.com/jackc/pgx/v5` — PostgreSQL driver

- **What it is:** the current-generation Postgres driver for Go. We use it
  through `database/sql` with `sql.Open("pgx", dsn)`.
- **Why:** AGENTS.md §4.5 mandates pgx and forbids ORMs. It gives us prepared
  statements, `$1` parameter binding, and correct handling of `timestamptz`.
- **Where:** `internal/platform/db/db.go` (registration + pool),
  `internal/ledger/store_pg.go`, `internal/payments/store_pg.go`,
  `internal/payments/accounts_pg.go`, `internal/platform/idempotency/store_pg.go`,
  `internal/events/outbox.go`.
- **File:** `_ "github.com/jackc/pgx/v5/stdlib"` is a blank import in
  `internal/platform/db/db.go`; it registers the driver named `pgx`.

### `github.com/go-chi/chi/v5` — HTTP router

- **What it is:** a small, idiomatic router that composes with `net/http`
  middleware (`func(http.Handler) http.Handler`).
- **Why:** it gives us three things the stdlib mux does not, cleanly:
  1. **Route groups** (`r.Route("/v1", ...)`) so the API prefix is declared once;
  2. **Route-scoped middleware** (`r.With(mw)`) so the rate limiter can wrap the
     webhook *without* touching the global chain;
  3. A stable matching API (`chi.URLParam`) that does not change between Go
     releases.
- **Where:** `internal/api/router.go` (route table + middleware), and
  `internal/api/payments.go` (`chi.URLParam(r, "id")` in `handleGetPayment`).
- **See:** [ADR 0002](./adr/0002-chi-router.md).

### `github.com/google/uuid` — request identifiers

- **What it is:** RFC 4122 UUID generation.
- **Why:** request IDs should be globally unique and collision-resistant.
  `uuid.NewString()` uses `crypto/rand` and never returns an error, which keeps
  the middleware branch-free. It replaced a hand-rolled `crypto/rand` + hex
  helper.
- **Where:** `internal/platform/httpx/middleware.go` (`newRequestID`), used by
  the `RequestID` middleware that sets `X-Request-Id`.

### `golang.org/x/time/rate` — token-bucket limiter

- **What it is:** the canonical Go rate limiter (`rate.Limiter`,
  `AllowN(now, n)`).
- **Why:** AGENTS.md §9.9 requires unauthenticated endpoints to be rate limited.
  The only unauthenticated write path in v1 is the Paystack webhook
  (`POST /v1/webhooks/paystack`), so it is wrapped in a per-client limiter. The
  library handles the token-bucket maths; we own only the per-client map and its
  memory bounds.
- **Where:** `internal/platform/httpx/ratelimit.go` (`RateLimiter`,
  `LimiterConfig`, `ClientKey`, `Middleware`), wired in `cmd/server/main.go` and
  `internal/api/router.go`.
- **See:** [§4 Webhook rate limiting](#4-webhook-rate-limiting).

### `golang.org/x/crypto` — Argon2id password hashing

- **What it is:** the Go project's crypto extensions module. We use only
  `golang.org/x/crypto/argon2` (`argon2.IDKey`).
- **Why:** PRD F-1 requires **Argon2id** for password storage, and the standard
  library has no Argon2 implementation. The module was already in the build
  transitively; this promotes it to a direct dependency rather than adding a new
  one. Licence BSD-3-Clause, maintained by the Go team. Recorded in
  [ADR 0008](./adr/0008-authentication-sessions.md).
- **Where:** `internal/identity/password.go` (`HashPassword`, `VerifyPassword`).

### `github.com/prometheus/client_golang` + OpenTelemetry — observability

- **What they are:** the Prometheus client (registry, text exposition,
  histograms) and the OpenTelemetry SDK with an HTTP instrumentation and a stdout
  exporter.
- **Why:** ROADMAP §4.4 / PRD N-12 require latency histograms, outbox lag,
  payment/recon gauges and request-level traces. Hand-rolling the Prometheus
  exposition format and span propagation is error-prone; these are the standard
  libraries. Recorded in [ADR 0012](./adr/0012-observability.md).
- **Where:** `internal/platform/metrics` (`/metrics`, HTTP middleware, PSP
  observer, scrape-time collectors), `internal/platform/tracing` (`Setup`), and
  `internal/api/router.go` (span attribute), wired in `cmd/server/main.go`.
- **Note:** `otel`/`otelhttp` were already transitive; the SDK and exporter are
  the new additions. Only the Prometheus and OTel *APIs* are linked when metrics/
  tracing are enabled (they are config-gated, not build-gated).

### `github.com/stretchr/testify` — assertions

- **What it is:** `require` (fail-fast) and `assert` (continue) helpers.
- **Why:** integration tests make many assertions in sequence; `require.NoError`
  keeps them readable and stops on the first failure instead of panicking on a
  nil pointer three lines later.
- **Where:** `internal/platform/httpx/ratelimit_test.go`,
  `internal/ledger/store_pg_integration_test.go`.
- **Note:** the older table tests use plain `t.Fatalf`/`t.Errorf`; we did not
  rewrite them. Both styles are acceptable — new tests lean on testify.

### `pgregory.net/rapid` — property-based testing

- **What it is:** QuickCheck-style property testing with automatic **shrinking**
  (a failing case is reduced to the smallest input that still fails).
- **Why:** AGENTS.md §4.6 requires property-based ledger tests via rapid, and
  §4.3 asks for state-machine properties. Money correctness benefits from
  exploring the whole input space, not a handful of examples.
- **Where:** `internal/ledger/ledger_property_test.go`
  (`TestPropertyLedgerConservesValue`, `TestPropertyReversalRestoresBalances`),
  `internal/payments/state_property_test.go`
  (`TestPropertyTransitionMatchesSpec`, `TestPropertyTerminalStatesHaveNoExit`,
  `TestPropertyRandomWalkStaysLegal`).

### `github.com/testcontainers/testcontainers-go` (+ `modules/postgres`) — integration tests

- **What it is:** starts a throwaway container from a test, waits until it is
  ready, hands back a connection string, and tears it down afterwards.
- **Why:** AGENTS.md §4.6 says integration tests must hit a **real** Postgres and
  forbids mocking the DB. This gives us the real engine on any machine with
  Podman or Docker, with no long-lived test database.
- **Where:** `internal/ledger/store_pg_integration_test.go`, gated behind
  `//go:build integration`, run with `make test-integration`.
- **Podman:** see [`OPERATIONS.md`](./OPERATIONS.md) §7.1 — it works via
  `DOCKER_HOST` pointing at the podman API socket.

---

## 3. Indirect (transitive) dependencies

`go.mod` lists a large `// indirect` block. Almost all of it comes from
`testcontainers-go`, which speaks the Docker Engine API and therefore pulls in
the Docker client stack (`github.com/moby/*`, `github.com/containerd/*`,
`github.com/docker/*`), plus OpenTelemetry, `sirupsen/logrus`, and `gopsutil`.

None of these are imported by application code. They are compiled only into test
binaries built with the `integration` tag. The production server binary imports
exactly: `pgx`, `chi`, `uuid`, `golang.org/x/time/rate`, plus stdlib.

To see what the server actually links:

```bash
go build -o /tmp/server ./cmd/server
go version -m /tmp/server      # lists the modules baked into the binary
```

---

## 4. Webhook rate limiting

`internal/platform/httpx/ratelimit.go` implements a per-client token bucket:

- Each **client** (identified by the connection IP — `ClientKey`) gets one
  `rate.Limiter` sized `Rate` tokens/second with capacity `Burst`.
- `Allow(key)` consumes one token. When the bucket is empty the middleware
  replies `429 Too Many Requests` with `Retry-After: 1`.
- Idle buckets are **evicted** after `TTL` (default 10 min) by a sweep that runs
  at most once per TTL, so a large or hostile client set cannot grow memory
  without bound.
- `X-Forwarded-For` is deliberately **ignored** for keying: it is client-spoofable
  and would let an attacker rotate buckets. When a trusted proxy is introduced it
  should terminate the connection, or keying should be revisited.
- `Rate <= 0` or `Burst <= 0` disables limiting (used by tests and local runs).

Tuning (env, see [`.env.example`](../.env.example)):

| Variable | Default | Meaning |
|---|---|---|
| `WEBHOOK_RATE_LIMIT_PER_SEC` | `20` | sustained requests/second per client IP |
| `WEBHOOK_RATE_LIMIT_BURST` | `40` | back-to-back requests allowed |

**Scaling note:** the limiter is in-process. For a single-instance v1 that is
correct and free. Behind multiple instances, each instance enforces its own
budget; if a global limit is ever needed, keep the `httpx.Middleware` seam and
swap the backing store (tracked in [`ROADMAP.md`](./ROADMAP.md) §4.5).

---

## 5. Tooling that is intentionally not vendored

These are developer tools, not compiled dependencies. **They are not `go
install`ed as part of this repo**, per instruction, and nothing in the build
requires them.

| Tool | Purpose | How it is expected to be installed |
|---|---|---|
| `golangci-lint` | Runs the rules in [`.golangci.yml`](../.golangci.yml). | From the upstream release binary or a package manager. |
| `govulncheck` | CVE scan required by AGENTS.md §8.4 before adding a dep. | Upstream release / `go run golang.org/x/vuln/cmd/govulncheck@latest`. |
| `gofmt` / `goimports` | Formatting (gofmt is part of the Go toolchain). | Ships with Go. |

`.golangci.yml` is committed so the rule set is reproducible, but wiring it into
CI is a follow-up (see [`ROADMAP.md`](./ROADMAP.md) §4.7) so this change does not
turn a previously-green pipeline red.

---

## 6. Updating dependencies

```bash
go get -u ./...        # or -u=patch for patch-only
go mod tidy
go test ./...
go vet ./...
make test-integration  # if a DB-touching change
govulncheck ./...
```

Then update this file's version table and note the change in
[`CHANGELOG.md`](./CHANGELOG.md). Any *new* module still needs an ADR + human
approval per AGENTS.md §8.

---

## Appendix: why `net/http.ServeMux` is no longer used

The router used the Go 1.22 `ServeMux` method-pattern syntax
(`mux.HandleFunc("POST /v1/topups", ...)`) before this change. It was replaced by
chi because the webhook rate limiter needed to attach to **one route only**;
`ServeMux` has no per-route middleware and the workaround (wrapping the single
handler at registration) is fine but does not scale to the route groups the API
is growing into. The migration is behaviour-preserving and covered by the
existing `internal/api` tests. Rationale and alternatives are in
[ADR 0002](./adr/0002-chi-router.md).
