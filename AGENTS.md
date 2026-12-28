# AGENTS.md

Guidance for AI coding agents working in this repository. Read this before making changes. This document is the operational contract between humans and agents on this codebase.

> **If you are an AI agent (Claude, GPT, Copilot, Cursor, etc.):** Follow the rules here. When in doubt, **ask** rather than guess. The domain is money — a subtle bug is a real financial loss.

---

## 1. Project Overview

- **What:** NGN wallet + P2P payment platform (Go + Postgres + Paystack).
- **Monorepo:** Single Go module, package-per-bounded-context.
- **Team:** 3 engineers. Operational simplicity is a hard constraint — no Kafka, no Kubernetes, no Temporal in v1.
- **Canonical docs:**
  - `docs/PRD.md` — product requirements
  - `docs/SYSTEM_DESIGN.md` — architecture & component deep dives
  - `docs/adr/` — architecture decision records
  - `api/openapi.yaml` — API contract
  - `docs/RUNBOOK.md` — operational procedures

---

## 2. Golden Rules (Non-Negotiable)

1. **Never mutate the ledger.** `postings` is append-only. No `UPDATE`, no `DELETE`. Corrections are new reversal transactions. If you find code doing otherwise, stop and open an issue.
2. **Balanced at write time.** Every `ledger.Post()` call must validate `SUM(amount_minor) = 0` per currency **inside the transaction**, before commit. A deferred constraint trigger re-checks at commit as a safety net.
3. **Never guess a PSP outcome.** On timeout or 5xx, transition to `AWAITING_CONFIRMATION` and let the inquiry worker resolve. Do not infer success or failure from a timeout.
4. **Idempotency is mandatory** on all mutating endpoints and all PSP calls. `Idempotency-Key` header for HTTP; persisted UUID for PSP.
5. **Outbox for events.** Never write to a message broker outside a Postgres transaction. Events are inserted into `outbox_events` in the same txn as the business write.
6. **No silent failures.** Wrap errors with `%w`; return structured errors to clients; log with `request_id` and `txn_id`.
7. **No `panic()` in request paths.** Only `panic()` in `main()` for unrecoverable config errors.
8. **No `context.Background()` in request-scoped code.** Propagate `ctx` from the handler down; respect cancellation and deadlines.
9. **Money is `int64` minor units** (kobo). Never `float64`. Never parse strings to float for money.
10. **Time is UTC in DB; WAT (Africa/Lagos) in user-facing text.** Use `time.Time` with `time.UTC`; format for display only at the edge.

---

## 3. Repository Layout
payments/
├── cmd/
│ └── server/ # main entrypoint; wires everything
├── internal/
│ ├── ledger/ # double-entry core
│ │ ├── post.go # the critical Post() function
│ │ ├── post_test.go
│ │ ├── invariants.go # continuous checker
│ │ └── types.go
│ ├── payments/ # state machine + PSP
│ │ ├── state.go # state machine + valid transitions
│ │ ├── service.go
│ │ ├── psp/
│ │ │ ├── client.go # PSPClient interface
│ │ │ └── paystack/ # Paystack implementation
│ │ ├── inquiry/ # status-inquiry worker
│ │ └── api/ # HTTP handlers
│ ├── events/ # outbox + poller + consumers
│ ├── notifications/ # channel abstraction
│ ├── triggers/ # cron + durable timers + event rules
│ ├── recon/ # daily reconciliation
│ ├── users/ # registration, KYC
│ ├── admin/ # admin actions (freeze, reverse)
│ └── platform/ # cross-cutting: config, db, log, http middleware
├── migrations/ # .sql files, go:embed
├── api/
│ └── openapi.yaml
├── docs/
│ ├── PRD.md
│ ├── SYSTEM_DESIGN.md
│ ├── RUNBOOK.md
│ └── adr/
├── docker-compose.yml # local dev: postgres only
├── Makefile
├── go.mod
└── AGENTS.md # this file

text

**Rules:**
- `internal/` packages may import `internal/platform/` and each other only along the dependency direction: `ledger ← payments ← events ← notifications/triggers/recon`. Never the reverse.
- `ledger` must not import `payments`, `events`, `notifications`, `triggers`, or `recon`. It is the dependency-free core.
- HTTP handlers live in `<package>/api/` and delegate to a `<package>.Service`.
- SQL migrations are sequential and never edited after merge; new changes are new migration files.

---

## 4. Coding Standards

### 4.1 Go Style
- Go version: 1.22+.
- Run `gofmt` and `goimports` before every commit. CI enforces.
- Run `golangci-lint` with the repo's `.golangci.yml`.
- No global state. Dependencies are injected via constructors (`NewX(deps...)`).
- Exported functions have doc comments starting with the function name.
- Interfaces live at the **consumer** side, not the producer, unless the producer owns a stable contract (`PSPClient` is an exception — it's a boundary contract).

### 4.2 Error Handling
- Wrap errors: `fmt.Errorf("payments: transition %s->%s: %w", from, to, err)`.
- Use `errors.Is` / `errors.As` for control flow, never string matching.
- Define sentinel errors in each package (`var ErrInsufficientFunds = errors.New(...)`).
- HTTP layer maps sentinels to status codes in one place (`payments/api/errors.go`).
- Never log and return the same error (double logging). Log at the boundary (handler, worker), return from internal functions.

### 4.3 Context
- Every DB call, HTTP call, and worker loop takes `ctx context.Context` as first arg.
- Respect `ctx.Done()` in loops; use `select { case <-ctx.Done(): return; case <-ticker.C: ... }`.
- HTTP handlers use `r.Context()`; never `context.Background()`.

### 4.4 Logging
- Use `log/slog` (stdlib) with JSON handler.
- Fields on every log line: `request_id`, `txn_id` (if applicable), `user_id` (if applicable), `payment_id` (if applicable).
- Log levels: `DEBUG` (dev only), `INFO` (state transitions, external calls), `WARN` (retries, degraded), `ERROR` (failed operations requiring attention).
- **Never log PII:** no PAN, no CVV, no BVN, no NIN, no full phone numbers (mask), no passwords, no tokens. Log `user_id`, not `user_email`.

### 4.5 Database
- Use `pgx` v5 directly. No ORM.
- Queries in `.sql` files or inline strings; use `pgx.NamedArgs` for clarity.
- Every txn that writes takes `BEGIN ... COMMIT` explicitly; no implicit transactions for multi-statement writes.
- `synchronous_commit=on` in production; never override.
- Migrations applied via `go:embed` + a `schema_migrations` table; no external tool dependency in prod.
- New tables need: primary key, `created_at`, appropriate indexes for known queries, and a comment explaining retention policy.

### 4.6 Testing
- **Ledger:** property-based tests via `pgregory.net/rapid`. 1,000 iterations minimum in CI.
- **Payments state machine:** table-driven tests for every transition (valid + invalid).
- **Integration:** `testcontainers-go` with Postgres. Tests that hit the DB are `//go:build integration`.
- **Unit tests:** `go test ./...` must pass in < 30s; integration in < 5 min.
- **Coverage targets:** ledger ≥ 95%, payments ≥ 85%, others ≥ 70%.
- **No mocks for the DB.** Use `testcontainers`. Mocks for PSP (use `httptest`).

### 4.7 API
- REST + JSON. `Content-Type: application/json`.
- Errors: `{"error": "code", "message": "human-readable", "details": {...}}`.
- Success: the resource itself, or `{"data": ...}` if paginated.
- Pagination: cursor-based (`?cursor=...&limit=...`), default limit 50, max 200.
- Timestamps: RFC 3339 UTC (`2026-11-21T09:14:02Z`).
- Amounts: `amount_kobo` (int64) in requests/responses. Document this in OpenAPI.
- Every mutating endpoint requires `Idempotency-Key` header.
- Auth: `Authorization: Bearer <jwt>`.

### 4.8 Migrations
- One migration per PR if changing schema.
- File naming: `NNNN_description.sql` (e.g., `0007_add_recon_exceptions.sql`).
- Forward-only; no rollbacks in v1 (we fix forward).
- Test migration on a fresh DB and on a copy of prod-shape data before merge.
- Long-running migrations (adding index on large table) use `CREATE INDEX CONCURRENTLY`.

---

## 5. Workflow for Agents

### 5.1 Before You Start
1. Read this file.
2. Read the relevant section of `docs/SYSTEM_DESIGN.md` for the area you're touching.
3. Check `docs/adr/` for decisions affecting your change.
4. Check open issues / PRs to avoid duplication.

### 5.2 Making a Change
1. **Write the test first** for any logic change. For ledger and payments, this is non-negotiable.
2. **Small, focused PRs.** One logical change per PR.
3. **Run locally:** `make test && make lint && make build`.
4. **Run integration tests** if touching DB: `make test-integration`.
5. **If the change affects the ledger, payments state machine, or PSP calls:** request human review explicitly. Do not auto-merge.
6. **Update docs** if you change a contract (API, event schema, DB schema).

### 5.3 PR Description Template
What
<one paragraph>
Why
<link to issue/ADR>
How
<technical summary>
Tests
<what you added, how you ran it>

Risks
<anything reviewers should scrutinize>
Checklist
□ make test passes
□ make lint passes
□ Integration tests pass (if DB-touching)
□ Docs updated (if contract change)
□ No PII in logs
□ Migration tested on fresh DB (if schema change)
text

### 5.4 When to Stop and Ask
**Stop and ask a human if:**
- You need to change a ledger invariant or posting rule.
- You need to add a new payment state or transition.
- You need a new external dependency (new library, new service).
- You're unsure whether a timeout should be `FAILED` or `AWAITING_CONFIRMATION`.
- You need to change an API contract in a breaking way.
- You need to change the event schema in a way that affects existing consumers.
- A test reveals behavior you didn't expect (do not "fix the test"; investigate).

### 5.5 When You Can Proceed
- Adding a new endpoint that follows existing patterns.
- Adding a new notification channel.
- Adding a new event consumer that doesn't change the schema.
- Refactoring within a package with tests passing.
- Fixing a bug with a regression test.
- Adding tests, docs, or comments.

---

## 6. Critical Code Paths — Extra Scrutiny

These files are **high-risk**. Changes here require human review even if tests pass:

| File | Why |
|---|---|
| `internal/ledger/post.go` | Money correctness. One bug = wrong balances. |
| `internal/ledger/invariants.go` | The safety net. If it's broken, drift goes undetected. |
| `internal/payments/state.go` | State machine. An illegal transition can strand funds. |
| `internal/payments/psp/paystack/*.go` | PSP contract. Misreading a response = wrong outcome. |
| `internal/payments/inquiry/*.go` | Resolves unknown outcomes. A bug here = user sees wrong state. |
| `internal/recon/*.go` | Reconciliation. A bug here = mismatches go unnoticed. |
| `migrations/*.sql` | Schema. A bad migration can corrupt data. |

**Before touching any of these:**
1. Write a test that fails (or add a property test).
2. Implement the fix.
3. Verify all existing tests still pass.
4. Run the invariant checker manually against a seeded DB.
5. Request human review with a note: "Touched a critical path: <reason>."

---

## 7. Anti-Patterns (Do Not Do)

| Anti-pattern | Why | Do this instead |
|---|---|---|
| `UPDATE postings SET amount = ...` | Violates immutability | Insert a reversal transaction |
| `float64` for money | Rounding errors | `int64` minor units (kobo) |
| `time.Now()` inside business logic | Untestable, timezone bugs | Inject `Clock` interface; use UTC |
| `context.Background()` in request path | Breaks cancellation | Propagate `ctx` |
| `panic()` on validation error | Crashes the process | Return a sentinel error |
| Logging PII (email, phone, PAN) | Compliance violation | Log `user_id` |
| Writing to broker outside txn | Lost/phantom events | Transactional outbox |
| Inferring success from timeout | Wrong balance | `AWAITING_CONFIRMATION` + inquiry |
| Catching errors and ignoring | Silent failures | Wrap and return, or log with reason |
| `SELECT *` | Fragile, slow | Explicit columns |
| N+1 queries | Slow at scale | Batch or join |
| `defer tx.Rollback()` without checking commit error | Silent lost commit | Explicit `if err := tx.Commit(); err != nil { ... }` |
| `http.Get` without timeout | Hangs forever | `http.Client{Timeout: 10 * time.Second}` |
| Retry without jitter | Thundering herd | Exponential backoff + jitter |
| New dependency without discussion | Bloat, supply chain risk | Ask first; justify in PR |

---

## 8. Dependencies Policy

**Current approved dependencies** (all now in `go.mod` — see
[`docs/DEPENDENCIES.md`](docs/DEPENDENCIES.md) for where each is used):
- `github.com/jackc/pgx/v5` — Postgres driver (`internal/platform/db`, `*_pg.go`)
- `github.com/go-chi/chi/v5` — Router (`internal/api/router.go`)
- `github.com/google/uuid` — UUIDs (`internal/platform/httpx`, request IDs)
- `github.com/stretchr/testify` — Assertions (new tests)
- `pgregory.net/rapid` — Property-based testing (`*_property_test.go`)
- `github.com/testcontainers/testcontainers-go` — Integration tests (`//go:build integration`)
- `golang.org/x/time/rate` — Rate limiting (`internal/platform/httpx/ratelimit.go`)

**Adding a new dependency requires:**
1. An ADR explaining why stdlib or an existing dep is insufficient.
2. A check of the license (Apache 2.0, MIT, BSD OK; GPL not OK).
3. A check of maintenance status (commits in last 12 months, open issues triaged).
4. A check of supply chain (no known CVEs via `govulncheck`).
5. Human approval in the PR.

**Forbidden:**
- ORMs (GORM, ent) — we use `pgx` directly.
- Heavy frameworks (Buffalo, Go-Kit) — chi + stdlib is enough.
- Kafka clients (until v3).
- Temporal (until 100× scale).
- Anything requiring CGO in production.

---

## 9. Security Rules for Agents

1. **Never commit secrets.** No API keys, no passwords, no tokens. Use env vars; document in `.env.example` (with dummy values).
2. **Never log secrets or PII.** See §4.4.
3. **Never disable TLS verification** (`InsecureSkipVerify: true`) except in tests with a comment.
4. **Never interpolate user input into SQL.** Use parameterized queries (`$1`, `$2`).
5. **Never `eval` or exec shell commands** with user input.
6. **Validate all input at the API boundary.** Reject early with `400`.
7. **Use `crypto/subtle.ConstantTimeCompare` for HMAC verification**, never `==`.
8. **Verify PSP webhooks** with HMAC before any side effect.
9. **Rate-limit unauthenticated endpoints** (login, registration, webhook).
10. **Rotate secrets** via env var change + restart; never hardcode rotation logic.

---

## 10. Observability Rules

Every new code path that:
- **Calls an external service:** emit a span (`otel.Tracer("paystack").Start(ctx, "charge")`), record latency, log result.
- **Writes to DB:** wrapped in the request's span automatically via pgx instrumentation.
- **Is a background worker:** log a heartbeat every N iterations with queue depth.
- **Handles money:** log `payment_id`, `ledger_txn_id`, `amount_minor`, `state` transition.

**Metrics every component must expose (Prometheus format):**
- Request count by endpoint, status.
- Request duration histogram by endpoint.
- Error count by type.
- Outbox lag (oldest unpublished row age).
- Inquiry backlog (count of `AWAITING_CONFIRMATION` older than 5 min).
- Recon exceptions (count, last run time).

---

## 11. Definition of Done (per PR)

A PR is done when:
- [ ] Code is implemented and tested (unit + integration where applicable).
- [ ] `make test`, `make lint`, `make build` pass locally and in CI.
- [ ] New code has doc comments for exported identifiers.
- [ ] No new PII in logs (verified by grep for `email`, `phone`, `bvn`, `nin` in log lines).
- [ ] If schema changed: migration tested on fresh DB; `openapi.yaml` updated if API changed.
- [ ] If a contract changed: `docs/SYSTEM_DESIGN.md` or ADR updated.
- [ ] If a critical path: human review requested and approved.
- [ ] PR description complete (see template).
- [ ] CI green on the latest commit.

---

## 12. Glossary (quick reference)

- **Double-entry:** Every transaction has ≥2 postings that sum to zero per currency.
- **Immutable ledger:** Postings are append-only; corrections are reversals.
- **Transactional outbox:** Business write + event write in the same DB txn; separate poller publishes.
- **Dual-write:** Writing to DB and broker in separate txns. **Wrong — do not use.**
- **At-least-once:** Delivery guaranteed, duplicates possible; consumers must be idempotent.
- **Idempotency:** Same request → same effect, safe to retry.
- **Saga:** Sequence of local txns with compensating actions, for cross-service flows.
- **Orchestration vs choreography:** Orchestration = one coordinator drives; choreography = each reacts to events.
- **Hot account contention:** Many concurrent txns on the same account row; mitigated by lock ordering and short hold time.
- **Read-your-writes:** A client sees its own writes on subsequent reads.
- **AWAITING_CONFIRMATION:** Unknown PSP outcome state; resolved by inquiry or recon, never guessed.
- **Status inquiry:** Polling the PSP's verify endpoint to resolve an unknown outcome.
- **Reconciliation:** Matching our ledger against PSP settlement to find mismatches.

---

## 13. Escalation

If you are an agent and encounter any of the following, **stop and write a comment in the PR describing the situation**, then wait:
- A test failure you don't understand.
- A behavior that contradicts this document.
- A need to change a critical path.
- A security or money-correctness concern.
- An ambiguity in the spec.

**Human on-call:** see `docs/RUNBOOK.md#contacts`.

**Do not push to `main` directly.** All changes go through PR with at least one human approval for critical paths, CI green for everything else.

---

## 14. Versioning & Changelog

This AGENTS.md is versioned in git. Changes to it require a PR with an ADR explaining why. See `docs/adr/` for history.
