# Package & Symbol Reference

This is the "read the code without reading the code" document. Every package,
file, exported type and function is listed with its signature, what it does, who
calls it, and any caveats.

Conventions:

- *Signature* is the Go signature.
- *Called by* names the internal caller(s) or `external` for HTTP clients.
- *Caveat* flags a known gap (also tracked in [`ROADMAP.md`](./ROADMAP.md)).

---

## `cmd/server`

### `main.go`

| Symbol | Signature | Description |
|---|---|---|
| `main` | `func main()` | Calls `run()`. On error prints `fatal: <err>` to stderr and exits 1. |
| `run` | `func run() error` | Builds and runs the process. Steps: load config; create logger; signal-aware context; open DB + ping; run migrations if `MIGRATE_ON_START`; construct `ledger.SQLStore`, `ledger.Ledger`, `events.SQLOutbox`, `payments.SQLAccountResolver`, `payments.SQLStore`, `psp.PaystackClient`, `idempotency.SQLStore`, `payments.Service`; start the outbox poller, the inquiry worker, the settlement worker and the ledger `Checker` (all on `ctx`); build `api.NewRouter`; start `http.Server`; wait for a server error or `SIGINT`/`SIGTERM`; `Shutdown` with a 20s timeout. |

`http.Server` timeouts: `ReadHeaderTimeout=5s`, `ReadTimeout=15s`,
`WriteTimeout=30s`, `IdleTimeout=60s`.

---

## `cmd/migrate`

### `main.go`

| Symbol | Signature | Description |
|---|---|---|
| `main` | `func main()` | Calls `run()`; prints `fatal: <err>` and exits 1 on failure. |
| `run` | `func run() error` | Loads config, opens the pool, calls `db.Migrate`, prints `migrations applied`, and returns (closes the pool via defer). |

This is the exact same runner the server uses at startup, exposed as a one-shot
command so CI and deploy scripts can migrate without serving traffic.

## `cmd/seed`

`main.go` creates/reuses demo users (`-handles`, default `ada,chidi,ngozi`),
sets their KYC tier (`-tier 2`) and funds empty wallets (`-fund 100000`). Safe to
re-run. `make seed`.

## `cmd/loadtest`

`main.go` registers many sender wallets (`-senders`), KYC-verifies and tops them
up, then drives `POST /v1/transfers` at `-tps` for `-duration` and prints
achieved req/s and p50/p95/p99 latency. `make loadtest` / `scripts/loadtest-run.sh`.

## `cmd/verify-providers`

One live call to a provider with real/sandbox keys: `-provider
resend|termii|smileid|paystack-settlement`. See `docs/PROVIDER_VALIDATION.md`.

## `cmd/rotate-totp`

Re-encrypts every stored TOTP secret with the current `TOTP_ENCRYPTION_KEY`
(decrypting with the current + `TOTP_ENCRYPTION_KEY_PREVIOUS` ring). `make rotate-totp`.

---

## `internal/platform/config`

### `config.go`

| Symbol | Signature | Description |
|---|---|---|
| `Config` | struct | Root configuration: `Env`, `HTTPAddr`, `DatabaseURL`, `LogLevel`, `MigrateOnStart`, `Paystack`, `Outbox`, `Webhook`, `Workers`, `Auth`, `KYC`, `Recon`, `Idempotency`, `AdminUserIDs`, `Notifications`, `Readiness`, `UserRateLimit`, `TOTPEncryptionKey`, `TracingOTLPEndpoint`, `PSPProvider`, `DBMaxOpenConns`. |
| `IdempotencyConfig` | struct | `TTL`, `CleanupInterval`. |
| `ObservabilityConfig` | struct | `MetricsEnabled`, `TracingEnabled`. |
| `ReadinessConfig` | struct | `MaxOutboxLag` — `/readyz` returns 503 above this lag. |
| `UserRateLimitConfig` | struct | `RatePerSec`, `Burst` — per-user limit on logged-in routes. |
| `NotificationsConfig` | struct | `ResendAPIKey`/`ResendFrom`/`ResendBaseURL`, `TermiiAPIKey`/`TermiiSenderID`/`TermiiBaseURL`. |
| `KYCConfig` | struct | `Provider` (`fake`/`smileid`) and `SmileIDBaseURL`/`SmileIDAPIKey`/`SmileIDPartnerID`. |
| `ReconConfig` | struct | `Enabled`, `Interval`, `SettlementFile` (CSV file, else Paystack API). |
| `AuthConfig` | struct | `SessionTTL` (bearer-token lifetime) and `RatePerSec`/`Burst` (register/login throttle per client IP). |
| `PaystackConfig` | struct | `SecretKey`, `BaseURL`. |
| `OutboxConfig` | struct | `PollInterval`, `BatchSize`, `MaxAttempts` (dead-letter cap), `ClaimTimeout` (visibility timeout), `Retention` (delivered-event purge window). |
| `WebhookConfig` | struct | `RatePerSec float64`, `Burst int` — tuning for the webhook rate limiter. |
| `WorkersConfig` | struct | `InquiryInterval/InquiryMinAge/InquiryBatch`, `SettlementInterval/SettlementMinAge/SettlementBatch`, `IntegrityInterval` — tuning for the lifecycle workers and the ledger checker. |
| `Load` | `func Load() (*Config, error)` | Reads env with defaults; returns an error when `DATABASE_URL` is blank. |
| `env` | `func env(key, fallback string) string` | `os.LookupEnv` with fallback. |
| `intEnv` | `func intEnv(key string, fallback int) int` | Parses an int or returns fallback. |
| `floatEnv` | `func floatEnv(key string, fallback float64) float64` | Parses a float (rates per second) or returns fallback. |
| `boolEnv` | `func boolEnv(key string, fallback bool) bool` | Parses a bool or returns fallback. |
| `durationEnv` | `func durationEnv(key string, fallback time.Duration) time.Duration` | Parses a Go duration (`1s`, `500ms`) or returns fallback. |

Environment variables: `APP_ENV`, `HTTP_ADDR`, `DATABASE_URL`, `LOG_LEVEL`,
`AUTH_SESSION_TTL`, `AUTH_RATE_LIMIT_PER_SEC`, `AUTH_RATE_LIMIT_BURST`,
`KYC_PROVIDER`, `SMILE_ID_BASE_URL`, `SMILE_ID_API_KEY`, `SMILE_ID_PARTNER_ID`,
`ADMIN_USER_IDS`, `RECON_ENABLED`, `RECON_INTERVAL`, `RECON_SETTLEMENT_FILE`,
`MIGRATE_ON_START`, `PAYSTACK_SECRET_KEY`, `PAYSTACK_BASE_URL`,
`OUTBOX_POLL_INTERVAL`, `OUTBOX_BATCH_SIZE`, `OUTBOX_MAX_ATTEMPTS`,
`OUTBOX_CLAIM_TIMEOUT`, `OUTBOX_RETENTION`, `IDEMPOTENCY_TTL`,
`IDEMPOTENCY_CLEANUP_INTERVAL`,
`METRICS_ENABLED`, `TRACING_ENABLED`, `READY_MAX_OUTBOX_LAG`,
`USER_RATE_LIMIT_PER_SEC`, `USER_RATE_LIMIT_BURST`,
`TOTP_ENCRYPTION_KEY`, `OTEL_EXPORTER_OTLP_ENDPOINT`, `PSP_PROVIDER`,
`DB_MAX_OPEN_CONNS`,
`RESEND_API_KEY`, `RESEND_FROM`, `RESEND_BASE_URL`, `TERMII_API_KEY`,
`TERMII_SENDER_ID`, `TERMII_BASE_URL`,
`WEBHOOK_RATE_LIMIT_PER_SEC`,
`WEBHOOK_RATE_LIMIT_BURST`, `INQUIRY_POLL_INTERVAL`, `INQUIRY_MIN_AGE`,
`INQUIRY_BATCH_SIZE`, `SETTLEMENT_POLL_INTERVAL`, `SETTLEMENT_MIN_AGE`,
`SETTLEMENT_BATCH_SIZE`, `INTEGRITY_CHECK_INTERVAL`.

*Caveat:* `Load` does not require a Paystack key. Top-ups will fail at runtime
if it is empty (the client sends `Bearer ` and Paystack rejects it).

---

## `internal/platform/logging`

### `logging.go`

| Symbol | Signature | Description |
|---|---|---|
| `New` | `func New(level, env string) *slog.Logger` | JSON handler on stdout. Adds `env` as a constant attribute. Blank level defaults to `debug` in development, `info` otherwise. |
| `parseLevel` | `func parseLevel(level string) slog.Level` | Maps `debug|warn|error` to slog levels; anything else is `info`. |

---

## `internal/platform/metrics`

Prometheus metrics (ADR 0012). A private registry per process.

| Symbol | Description |
|---|---|
| `Registry`, `New()` | Registry with Go/process collectors and HTTP/PSP instruments. |
| `Handler()` | `promhttp` handler for `/metrics`. |
| `Middleware` | Records `payments_http_requests_total`, `..._duration_seconds` (by chi route pattern + status) and in-flight. Reads the route after the handler runs (chi populates it during routing). |
| `Observe(operation, outcome, d)` | Implements `psp.Observer`: increments `payments_psp_operations_total` and observes latency. |
| `RegisterOutbox(fn)` | Registers a scrape-time collector for outbox pending/lag/dead-letters/attempts (backed by `Outbox.Stats`). |
| `RegisterDB(db)` | Registers scrape-time collectors for `payments_payment_state_count{kind,state}` and `payments_recon_open_exceptions`. |

## `internal/platform/tracing`

| Symbol | Description |
|---|---|
| `Setup(ctx, service, env, otlpEndpoint)` | Installs an OTel `TracerProvider` and returns `Shutdown`. Exports via OTLP/HTTP when `otlpEndpoint` is set, else stdout. Gated by `TRACING_ENABLED`. |

The router copies `request_id` onto the current span; `otelhttp` creates the
HTTP server span, `payments.Service` creates service spans, and `internal/platform/db`
attaches a pgx query tracer that creates one `db.query` span per SQL statement
(SQL text only, never bound args).

## `internal/platform/db`

### `db.go`

| Symbol | Signature | Description |
|---|---|---|
| `Open` | `func Open(ctx context.Context, dsn string, opts ...OpenOption) (*sql.DB, error)` | Parses the DSN, attaches the OTel query tracer (`db.query` spans), opens the pool (pool size via `WithMaxOpenConns`), pings with a 5s timeout, closes on failure. |

Constants: `maxOpenConns=25`, `maxIdleConns=25`, `connMaxLifetime=30m`,
`pingTimeout=5s`. The pgx stdlib driver is registered by a blank import:
`_ "github.com/jackc/pgx/v5/stdlib"`.

### `migrate.go`

| Symbol | Signature | Description |
|---|---|---|
| `Migrate` | `func Migrate(ctx context.Context, database *sql.DB) error` | Takes a Postgres advisory lock (dedicated connection), creates `schema_migrations`, lists embedded `.sql` files, sorts them, applies unapplied ones. Safe when instances start at once. |
| `migrationApplied` | `func migrationApplied(ctx, database, version) (bool, error)` | `SELECT EXISTS (...)` against `schema_migrations`. |
| `applyMigration` | `func applyMigration(ctx, database, version, body) error` | Runs one file and records it in a single transaction. `defer` rolls back on error. |

Notes:

- Migrations are lexicographically ordered, so prefix with zero-padded numbers.
- There are no down migrations.
- The runner does not take an advisory lock; two instances starting together can
  race. Tracked in the roadmap.

### `uow.go`

The transaction seam that lets the payment service write the payment row, the
ledger movement and the outbox event atomically (roadmap §2.2).

| Symbol | Signature | Description |
|---|---|---|
| `Querier` | interface | `ExecContext`, `QueryContext`, `QueryRowContext`, `PrepareContext` — the surface shared by `*sql.DB` and `*sql.Tx`. |
| `UnitOfWork` | interface | `WithinTx(ctx, fn func(ctx, Querier) error) error` — runs fn in one transaction, commits on nil, rolls back on error. |
| `SQLDB` | struct | `Pool *sql.DB`; the production `UnitOfWork` adapter. |

---

## `internal/platform/httpx`

### `middleware.go`

| Symbol | Signature | Description |
|---|---|---|
| `Middleware` | `type Middleware func(http.Handler) http.Handler` | Standard middleware shape. |
| `Chain` | `func Chain(h http.Handler, mws ...Middleware) http.Handler` | Applies in reverse so the first argument is outermost. |
| `RequestID` | `func RequestID(next http.Handler) http.Handler` | Uses inbound `X-Request-Id` or generates a UUID; stores in context; echoes header. |
| `RequestIDFrom` | `func RequestIDFrom(ctx context.Context) string` | Reads the id from context. |
| `newRequestID` | `func newRequestID() string` | `uuid.NewString()` (`crypto/rand`-backed, never errors). |
| `Recover` | `func Recover(log *slog.Logger) Middleware` | Recovers panics, logs with request id, writes `500 internal_error`. |
| `Logging` | `func Logging(log *slog.Logger) Middleware` | Wraps the writer to capture status/bytes, logs one JSON line per request. |
| `statusRecorder` | struct | Embeds `http.ResponseWriter`; records `status`, `written`. |

### `ratelimit.go`

Per-client token-bucket limiter, used to protect the unauthenticated webhook
(AGENTS.md §9.9). See [`DEPENDENCIES.md`](./DEPENDENCIES.md) §4 for the design.

| Symbol | Signature | Description |
|---|---|---|
| `LimiterConfig` | struct | `Rate rate.Limit`, `Burst int`, `TTL time.Duration`. `Rate<=0` or `Burst<=0` disables limiting. |
| `RateLimiter` | struct | Holds the config, a `map[string]*clientBucket`, an injectable `now`, and `lastGC`. |
| `clientBucket` | struct | One client's `*rate.Limiter` + `lastSeen`. |
| `NewRateLimiter` | `func NewRateLimiter(cfg LimiterConfig) *RateLimiter` | Builds a limiter; defaults `TTL` to 10 min. |
| `RateLimiter.Allow` | `func (rl *RateLimiter) Allow(key string) bool` | Consumes one token from the client's bucket; creates the bucket lazily; runs the eviction sweep. |
| `RateLimiter.gcLocked` | func | Evicts buckets idle longer than `TTL`; runs at most once per `TTL` (called under the lock). |
| `RateLimiter.Middleware` | `func (rl *RateLimiter) Middleware() Middleware` | Rejects over-budget requests with `429 rate_limited` + `Retry-After: 1`. |
| `ClientKey` | `func ClientKey(r *http.Request) string` | The connection IP (`RemoteAddr`). Deliberately ignores `X-Forwarded-For` (spoofable). |

Tests (`ratelimit_test.go`, testify): burst allow, per-client isolation, disabled
config, `429` via the middleware, idle-bucket eviction, and `X-Forwarded-For`
being ignored.

### `respond.go`

| Symbol | Signature | Description |
|---|---|---|
| `ErrorBody` | struct | `{"error": string, "data": any}`; `data` omitted when empty. |
| `WriteJSON` | `func WriteJSON(w http.ResponseWriter, status int, body any)` | Sets JSON content type, writes status, encodes body. |
| `WriteError` | `func WriteError(w http.ResponseWriter, status int, code string)` | Shorthand for `WriteJSON(..., ErrorBody{Error: code})`. |

---

## `internal/platform/idempotency`

### `idempotency.go`

| Symbol | Signature | Description |
|---|---|---|
| `Record` | struct | `Key`, `RequestHash`, `ResponseCode`, `ResponseBody []byte`. |
| `Store` | interface | `Get(ctx,key) (Record,bool,error)`, `Put(ctx,Record) error`. |
| `Middleware` | `func Middleware(store Store, userID func(context.Context) string) httpx.Middleware` | Idempotent replay for mutating requests carrying `Idempotency-Key`. `userID` (called after auth) is folded into the hash so keys are user-scoped. |
| `isMutating` | `func isMutating(method string) bool` | `POST|PUT|PATCH|DELETE`. |
| `hashRequest` | `func hashRequest(r *http.Request, body []byte, userID string) string` | SHA-256 over `userID`, `method`, `RequestURI`, body. |
| `capture` | struct | Buffers response bytes and status for storage. |

Middleware behavior, in order:

1. No key or non-mutating method → pass through untouched.
2. Read body (max 1 MiB) and restore it.
3. If a record exists: hash match → replay stored status/body and set
   `Idempotency-Replayed: true`; hash mismatch → `409 idempotency_key_reuse`.
4. Otherwise run the handler with a capturing writer; store the response only
   when the status is 2xx.

The middleware runs **inside the authenticated route groups** (after `requireAuth`),
so the user id is available for the hash. Non-2xx responses are deliberately not
stored (a failed request is not frozen for the TTL).

### `store_pg.go`

| Symbol | Signature | Description |
|---|---|---|
| `SQLStore` | struct | Wraps `*sql.DB` + the replay TTL. |
| `NewSQLStore` | `func NewSQLStore(db *sql.DB, ttl time.Duration) *SQLStore` | Constructor; non-positive `ttl` → `DefaultTTL` (24h). |
| `Get` | `func (s *SQLStore) Get(ctx, key) (Record, bool, error)` | Selects a non-expired row; `sql.ErrNoRows` → `(zero,false,nil)`. |
| `Put` | `func (s *SQLStore) Put(ctx, rec) error` | Inserts with `expires_at = now() + ttl`, `ON CONFLICT (key) DO NOTHING`. Body is passed as `string` because the column is `jsonb`. |
| `DeleteExpired` | `func (s *SQLStore) DeleteExpired(ctx) (int64, error)` | Deletes rows past `expires_at`; run by the hourly janitor. |

---

## `internal/approvals`

Signed payment approval and the transaction PIN (ADR 0016). It decides whether
an action is approved and never moves money.

| Symbol | Description |
|---|---|
| `Request` / `Request.Hash` | The action, resolved from server-side data, and the hash a retry is compared with. |
| `Service.Create` | Returns the live challenge for a request, creating it if needed. |
| `Service.Authorize` | Checks a `Proof` (fingerprint, or PIN plus device key) and returns an `Authorization`. |
| `Authorization.Consume` | Uses the approval up inside the caller's transaction and enforces the PIN-only daily cap. |
| `Service.SetPIN` / `ChangePIN` / `ReplaceApprovalKey` | PIN and approval-key lifecycle. |
| `PINResets` | Resets a locked, forgotten or never-set PIN: `Start` (password, sends a code), `VerifyCode`, `DecideLiveness`, `Complete`. |
| `Service.HasActiveDevice` | Whether the account is bound to a phone, so password-only sessions cannot move its money. |

---

## `internal/identity`

Registration, password authentication, server-side sessions and `@handle`
resolution (PRD F-1). Passwords are Argon2id hashes; a session hands the client
an opaque bearer token and stores only its SHA-256 hash.

### `identity.go`

| Symbol | Signature | Description |
|---|---|---|
| `ErrNotFound` | error | No user matches the lookup. |
| `ErrInvalidCredentials` | error | Login failure (unknown identifier or wrong password), deliberately indistinguishable. |
| `ErrSessionInvalid` | error | Missing / revoked / expired session. |
| `ErrHandleTaken` / `ErrEmailTaken` / `ErrPhoneTaken` | error | Registration uniqueness violations. |
| `User` | struct | `ID`, `Handle`, `Email`, `Phone`, `PasswordHash`, `KYCTier`, `KYCStatus`, `CreatedAt`, `UpdatedAt`. |
| `Session` | struct | `ID`, `UserID`, `TokenHash`, `CreatedAt`, `ExpiresAt`, `RevokedAt`. |
| `Store` | interface | `CreateUser`, `UserByID`, `UserByHandle`, `UserByLogin`, `CreateSession`, `SessionByTokenHash`, `RevokeSession`, `SetKYC`, `WalletStatus`, `SetWalletStatus`. |
| `ValidationError` | struct | `{Field, Reason}` → `422 invalid_<field>` with a message. |

### `password.go`

| Symbol | Signature | Description |
|---|---|---|
| `ErrPasswordMismatch` | error | Returned by `VerifyPassword` on a wrong password. |
| `HashPassword` | `func(password string) (string, error)` | Argon2id hash in the standard `$argon2id$v=19$m=...,t=...,p=...$salt$key` form. |
| `VerifyPassword` | `func(encoded, password string) error` | Constant-time verify; params are read from the hash so costs can be raised later. |

### `service.go`

| Symbol | Description |
|---|---|
| `DefaultSessionTTL` | 30 days. |
| `Service`, `NewService(store, opts...)` | Constructor; `WithClock`, `WithSessionTTL`. |
| `RegisterInput` | `{Handle, Email, Phone, Password}`. |
| `Service.Register` | Validate + normalise, hash the password, create the user, issue a session. Returns `(*User, token, error)`. |
| `Service.Login` | Find by email/phone/handle, verify password, issue a session. Unknown user and wrong password both yield `ErrInvalidCredentials`. |
| `Service.ResolveSession` | Token → `*User`, or `ErrSessionInvalid`. Checks revoked/expiry. |
| `Service.ResolveHandle` | `@handle` → user id (normalised: `@Ada` == `ada`). |
| `Service.Logout` | Revoke the token's session. |
| normalisers/validators | `normalizeHandle`, `normalizeEmail`, `normalizePhone`, `validatePassword`, `normalizeIdentifier`; token helpers `newToken`, `hashToken`, `newID`. |

### `store_pg.go` / `store_mem.go`

`SQLStore` (Postgres, maps unique violations to the typed taken errors via
`pgconn`) and `MemoryStore` (unit tests, same uniqueness rules).

### Tests

`password_test.go` (round trip, salting, malformed hash), `service_test.go`
(register/session, duplicates, validation, login by each identifier, expiry,
logout), `store_pg_integration_test.go` (`//go:build integration`:
register → resolve → login → uniqueness → logout against real Postgres).

---

## `internal/kyc`

Identity verification (BVN/NIN), the KYC tier model, and the policy gate that
enforces daily limits and wallet freeze on money movement (PRD F-1 / F-8). Raw
documents are never stored — only `id_last4` and the provider reference.

### `kyc.go`

| Symbol | Description |
|---|---|
| `Tier` + consts | `TierUnverified`(0) … `Tier3`(3); `Tier.DailyLimit()` → kobo (0 / ₦50k / ₦500k / ₦5M). |
| `Status` consts | `PENDING`, `VERIFIED`, `REJECTED` (stored on `users.kyc_status`). |
| `IDType` | `BVN`, `NIN`. |
| `ErrNotVerified`, `ErrNoDocuments` | Sentinels. |
| `ValidationError` | `{Field, Reason}` → `422 invalid_<field>`. |
| `VerifyRequest` / `VerifyResult` | Provider input (one document) / verdict. |
| `Provider` | `Name()` + `Verify(ctx, req)`. Implemented by `SmileIDClient` and `FakeProvider`. |
| `Verification` | One audit row (`IDLast4`, `Provider`, `ProviderRef`, `Status`, `Tier`). |
| `Store` | `RecordVerification`. |
| `UserStore` | `UserByID`, `SetKYC` (satisfied by `identity.SQLStore`/`MemoryStore`). |

### `service.go`

| Symbol | Description |
|---|---|
| `Service`, `NewService(users, store, provider, opts...)` | `WithClock`. |
| `SubmitInput` | `{UserID, BVN, NIN, FirstName, LastName, DOB}`. |
| `Service.Submit` | Validates (11-digit BVN/NIN), verifies each document, grants tier 1 (one doc) or tier 2 (both), never downgrades, records each check, returns the updated user. Any rejection → `ErrNotVerified`, tier unchanged. |

### `gate.go`

`Gate` implements `payments.Gate`. `Authorize(ctx, userID, kind, amount)`:
frozen wallet → `payments.ErrWalletFrozen`; tier 0 → `payments.ErrKYCRequired`;
`used + amount > DailyLimit` → `payments.ErrLimitExceeded`. `used` comes from
`Store.DailyUsage` since 00:00 **WAT** (`startOfDayWAT`, a fixed UTC+1 zone).

### `fake.go` / `smileid.go`

`FakeProvider` verifies any non-zero number (dev/test). `SmileIDClient` is the
production adapter (HMAC-signed Enhanced KYC call); its contract mapping must be
validated against Smile ID's sandbox before production use.

### `store_pg.go`

`SQLStore.RecordVerification` appends to `kyc_verifications` (last four digits
only).

### Tests

`service_test.go` (tier grant, no-downgrade, rejection, validation, limits),
`gate_test.go` (unverified, frozen, daily limit, WAT day start), `smileid_test.go`
(`httptest`: result-code mapping, signature, 5xx),
`store_pg_integration_test.go` (`//go:build integration`).

---

## `internal/audit`

Append-only, hash-chained audit log of administrative actions (PRD F-8 / N-14).

### `audit.go`

| Symbol | Description |
|---|---|
| `Entry` | `ID`, `Actor`, `Action`, `Reason`, `Target`, `Detail`, `PrevHash`, `Hash`, `CreatedAt` (JSON-tagged). |
| `Store` | `Record`, `RecordWith(ctx, q, e)` (inside a caller's tx), `List`, `Verify`. |
| `ComputeHash` | `sha256(prev|actor|action|reason|target|detail|created_at)` — binds every field. |
| `ErrChainBroken` | Returned by `Verify` on tampering. |

### `store_pg.go`

`SQLStore` writes `audit_log` (`prev_hash`, `hash`, `detail` as JSON). Appends take
`pg_advisory_xact_lock` so the chain cannot fork; `CreatedAt` is truncated to
microseconds so the recomputed hash matches the stored one. `List` is newest-first;
`Verify` walks the chain in `id` order.

### Tests

`audit_test.go` (hash determinism + field sensitivity) and
`store_pg_integration_test.go` (`//go:build integration`: chain verifies, tamper →
`ErrChainBroken`).

---

## `internal/admin`

Privileged operations (PRD F-8): freeze/unfreeze, payment reversal, audit reads.

### `admin.go`

| Symbol | Description |
|---|---|
| `ErrNotReversible` | Payment is not a succeeded top-up/transfer. |
| `WalletStore` | Narrow identity surface (`UserByID`, `WalletStatus`, `SetWalletStatus`, `SetKYC`, `SetTOTP`). |
| `Service`, `NewService(payments, ledger, uow, recorder, audit, wallets)` | Wires the service; detects the transaction-capable payment store. |
| `FreezeWallet` / `UnfreezeWallet` | Set `wallets.status` and record a `wallet.freeze`/`wallet.unfreeze` audit entry. |
| `ReversePayment` | In one transaction: compensating ledger reversal + payment → `REVERSED` + `payment.reversed` event + `payment.reverse` audit. Only `SUCCEEDED` top-ups/transfers; withdrawals are rejected. The ledger reversal is unguarded so the books balance (the wallet may go negative). |
| `ListAudit` / `VerifyAudit` | Delegate to the audit store. |
| `ReconStore` / `WithReconStore` | Optional recon-exception reader/writer (`List`, `MarkResolved`). |
| `ListReconExceptions` | Returns open `recon.StoredException`s. |
| `ResolveReconException` | Marks an exception resolved and writes a `recon.resolve` audit entry. |
| `GrantTier` | Sets a user's KYC tier (1..3) to `VERIFIED` and writes a `kyc.grant` audit entry. |
| `EnrollTOTP` / `ConfirmTOTP` | Generate/return a TOTP secret + otpauth URI; confirm a code and enable 2FA (audited). |
| `ReconRunner` / `WithReconRunner` / `RunRecon` | Manual re-run/backfill over `[from, to]` (max 31 days), audited (`recon.run`). |

### Tests

`admin_test.go` (freeze/unfreeze + audit, unknown user, reversal rejection) and
`admin_integration_test.go` (`//go:build integration`: reversal restores balances,
emits the event, audits atomically; freeze updates the wallet and audits).

---

## `internal/ledger`

### `ledger.go`

| Symbol | Signature | Description |
|---|---|---|
| `ErrTooFewEntries` etc. | `error` vars | Validation sentinels: `ErrTooFewEntries`, `ErrNonPositiveAmount`, `ErrUnbalanced`, `ErrMissingReversalOf`, `ErrDuplicateEntrySide`, plus `ErrInsufficientFunds` (guarded append), `ErrTransactionNotFound`, and `ErrTxUnsupported` (a transaction was requested but the store cannot enlist). |
| `Direction` | `type Direction string` | `Debit` / `Credit`. |
| `Direction.Opposite` | `func (d Direction) Opposite() Direction` | Flips the side. |
| `Direction.valid` | `func (d Direction) valid() bool` | True for the two known values. |
| `Entry` | struct | `AccountID`, `Direction`, `Amount int64` (kobo). |
| `Transaction` | struct | `ID`, `Reference`, `Description`, `ReversalOf`, `Entries`, `CreatedAt`. |
| `Transaction.Validate` | `func (t *Transaction) Validate() error` | Enforces ≥2 entries, positive amounts, valid directions, debits == credits. |
| `Transaction.Imbalance` | `func (t *Transaction) Imbalance() int64` | `credits - debits`. |
| `Ledger` | struct | Holds a `Store`, clock and id generator. |
| `Option` | `type Option func(*Ledger)` | Test hooks. |
| `WithClock` | `func WithClock(now func() time.Time) Option` | Overrides time. |
| `WithIDGenerator` | `func WithIDGenerator(newID func() string) Option` | Overrides ids. |
| `New` | `func New(store Store, opts ...Option) *Ledger` | Constructor; defaults to `time.Now` and `defaultID`. |
| `Ledger.prepare` | `func (l *Ledger) prepare(t *Transaction) error` | Validates then fills id/created-at; shared by `Post` and `TransferGuarded`. |
| `Ledger.Post` | `func (l *Ledger) Post(ctx, t *Transaction) error` | `prepare` then `store.AppendTransaction`. |
| `Ledger.Transfer` | `func (l *Ledger) Transfer(ctx, from, to string, amount int64, ref string) (*Transaction, error)` | Builds and posts a two-entry transaction. Rejects non-positive amounts. No balance check. |
| `Ledger.TransferTx` | `func (l *Ledger) TransferTx(ctx, q db.Querier, from, to string, amount int64, ref string) (*Transaction, error)` | `Transfer` writing through a caller's transaction. `ErrTxUnsupported` for the memory store. |
| `Ledger.TransferGuarded` | `func (l *Ledger) TransferGuarded(ctx, from, to string, amount int64, ref string) (*Transaction, error)` | Like `Transfer`, but appends via `AppendTransactionGuarded`, so it returns `ErrInsufficientFunds` instead of overdrawing. The primitive used by P2P and withdrawal holds. |
| `Ledger.TransferGuardedTx` | `func (l *Ledger) TransferGuardedTx(ctx, q db.Querier, from, to string, amount int64, ref string) (*Transaction, error)` | `TransferGuarded` writing through a caller's transaction; the row lock is held until commit. |
| `pair` | `func pair(from, to string, amount int64, ref string) (*Transaction, error)` | Builds the balanced two-entry transaction shared by all transfer variants. |
| `Ledger.Reverse` | `func (l *Ledger) Reverse(ctx, original *Transaction, ref string) (*Transaction, error)` | Posts a compensating transaction with `ReversalOf=original.ID`. Requires a posted original. |
| `Ledger.ReverseTx` | `func (l *Ledger) ReverseTx(ctx, q db.Querier, original *Transaction, ref string) (*Transaction, error)` | `Reverse` writing through a caller's transaction. |
| `buildReversal` | `func buildReversal(original *Transaction, ref string) (*Transaction, error)` | Shared reversal construction (flipped entries, `ReversalOf`). |
| `Ledger.ReverseByReference` | `func (l *Ledger) ReverseByReference(ctx, reference, reversalReference string) (*Transaction, error)` | Loads the original by reference and reverses it; used by the settlement worker to undo a hold. `ErrTransactionNotFound` when absent. |
| `Ledger.ReverseByReferenceTx` | `func (l *Ledger) ReverseByReferenceTx(ctx, q db.Querier, reference, reversalReference string) (*Transaction, error)` | `ReverseByReference` writing the load and the reversal through one transaction. |
| `Ledger.Balance` | `func (l *Ledger) Balance(ctx, accountID) (int64, error)` | Delegates to `store.Balance`. |
| `Ledger.TransactionByReference` | `func (l *Ledger) TransactionByReference(ctx, reference string) (*Transaction, error)` | Returns the posted transaction with that reference, or `ErrTransactionNotFound`. Used by recovery to check whether a withdrawal's hold committed. |

### `store.go`

| Symbol | Signature | Description |
|---|---|---|
| `Store` | interface | `AppendTransaction`, `AppendTransactionGuarded(ctx,*Transaction,debitAccount) error`, `Balance`, `TransactionByReference(ctx,reference) (*Transaction,error)`. |
| `defaultID` | `func defaultID() string` | `txn_` + 16 random bytes hex. |

### `store_mem.go`

| Symbol | Signature | Description |
|---|---|---|
| `MemoryStore` | struct | Mutex-guarded slice of transactions + balance map. |
| `NewMemoryStore` | `func NewMemoryStore() *MemoryStore` | Constructor. |
| `AppendTransaction` | method | Deep-copies the transaction, appends it, updates balances (`credit +`, `debit -`). |
| `AppendTransactionGuarded` | method | Under the lock, computes the debit account's post-debit balance and returns `ErrInsufficientFunds` when it would go negative; otherwise appends. Mirrors the SQL row lock. |
| `Balance` | method | Returns the net position. |
| `TransactionByReference` | method | Most recent transaction with the reference, or `ErrTransactionNotFound`. |
| `Transactions` | `func (s *MemoryStore) Transactions() []*Transaction` | Snapshot of recorded transactions (tests). |
| `UnbalancedTransactions` / `LedgerTotals` | methods | `IntegrityReader` implementation for the checker. |

### `store_pg.go`

| Symbol | Signature | Description |
|---|---|---|
| `SQLStore` | struct | Wraps `*sql.DB`. |
| `NewSQLStore` | `func NewSQLStore(db *sql.DB) *SQLStore` | Constructor. |
| `AppendTransaction` | method | Re-validates, opens a tx, inserts the parent + entries, commits. Rolls back on any error. |
| `AppendTransactionTx` | method | `Querier`-taking variant used inside a caller's transaction. |
| `AppendTransactionGuarded` | method | Opens a tx, `SELECT id FROM ledger_accounts WHERE id = $1 FOR NO KEY UPDATE` on the debit account, recomputes its balance, returns `ErrInsufficientFunds` when the debit would overdraw, else inserts. Only the debit account is locked (deadlock-free for two-way transfers). |
| `AppendTransactionGuardedTx` | method | `Querier`-taking variant of the guarded append; the row lock is held until the caller commits. |
| `Balance` | method | `SUM(CASE credit +amount ELSE -amount END)` for the account. |
| `TransactionByReference` / `...Tx` | methods | Loads the newest transaction with the reference + its entries, or `ErrTransactionNotFound`; the `Tx` form reads inside the caller's transaction. |
| `insertTransaction` | func | Shared parent + entries insert used by every append variant; takes a `db.Querier`. |
| `UnbalancedTransactions` / `LedgerTotals` | methods | `IntegrityReader`: a `HAVING debit<>credit` group-by, and entry/txn counts + the signed net. |

### `check.go`

Continuous ledger invariant checker (PRD N-6).

| Symbol | Signature | Description |
|---|---|---|
| `UnbalancedTransaction` | struct | `ID`, `Reference`, `Imbalance` (debits − credits). |
| `LedgerTotals` | struct | `Transactions`, `Entries`, `NetMinor` (must be 0). |
| `IntegrityReader` | interface | `UnbalancedTransactions(ctx,limit)`, `LedgerTotals(ctx)`. Implemented by `MemoryStore` and `SQLStore`. |
| `IntegrityViolation` / `IntegrityReport` | structs | A problem / a run's totals + violations; `Healthy()` reports none. |
| `ViolationUnbalanced`, `ViolationNonZeroNet` | consts | Violation kinds. |
| `Checker`, `NewChecker(reader, interval, log)` | | Interval defaults to 5 min; nil logger → `slog.Default()`. |
| `Checker.Check(ctx) (IntegrityReport, error)` | method | Runs every invariant once. |
| `Checker.Run(ctx)` | method | Ticker loop until `ctx` cancels; logs drift at ERROR, a clean pass at DEBUG. |

### `statement.go`

| Symbol | Signature | Description |
|---|---|---|
| `StatementLine` | struct | `TransactionID`, `Reference`, `Direction`, `Amount`, `CreatedAt`. |
| `SQLStore.Statement` | `func (s *SQLStore) Statement(ctx, accountID string, from, to time.Time) ([]StatementLine, error)` | Joins entries to transactions for `[from,to)`, ordered by entry id. |

### `ledger_test.go`

| Test | What it proves |
|---|---|
| `TestTransferMovesFunds` | Sender −2500, recipient +2500. |
| `TestPostRejectsUnbalanced` | 100 debit vs 90 credit is rejected. |
| `TestReverseIsCompensating` | After transfer + reversal both wallets are 0. |
| `TestPropertyEveryTransactionBalances` | 1000 randomised transfers; every transaction has zero imbalance and the global sum is zero. |
| `TestTransferGuardedRejectsOverdraft` | A guarded debit beyond the balance returns `ErrInsufficientFunds`; the balance is untouched. |
| `TestGuardedTransferConcurrentNoOverdraft` | 10 concurrent guarded debits of 200 against a 1000 balance: exactly 5 succeed, 5 get `ErrInsufficientFunds`, no negative wallet (PRD F-3). |
| `TestReverseByReference` | Locates a posted transaction by business reference and reverses it; missing reference → `ErrTransactionNotFound`. |
| `TestIntegrityCheckerHealthy` | A clean ledger yields no violations and net 0. |
| `TestIntegrityCheckerDetectsDrift` | A fake reader reporting imbalance produces both violation kinds. |

### `ledger_property_test.go` (rapid)

| Test | Property |
|---|---|
| `TestPropertyLedgerConservesValue` | For random transfer sequences: every transaction balances and the whole ledger nets to zero. Shrinks failures. |
| `TestPropertyReversalRestoresBalances` | For any amount, transfer + reversal returns the account to its prior balance. |

### `store_pg_integration_test.go` (`//go:build integration`)

Runs against a real Postgres via `testcontainers-go` (see
[`OPERATIONS.md`](./OPERATIONS.md) §7.1). `startPostgres` boots the container,
applies the embedded migrations, and returns the pool.

| Test | What it proves |
|---|---|
| `TestPostgresLedgerRoundTrip` | Transfer posts, balances derive correctly, a reversal is a new row with `reversal_of` set, and the store is append-only (row counts). |
| `TestPostgresUnbalancedRejectedAtWriteTime` | An unbalanced transaction is rejected by the core and persists nothing. |
| `TestPostgresMigrateIsIdempotent` | `db.Migrate` is safe to run twice. |

---

## `internal/payments`

### `state.go`

| Symbol | Signature | Description |
|---|---|---|
| `State` | `type State string` | `INITIATED`, `PENDING`, `AWAITING_CONFIRMATION`, `SUCCEEDED`, `FAILED`, `REVERSED`. |
| `ErrInvalidTransition` | struct | Carries `From`, `To`. |
| `transitions` | `map[State][]State` | The allowed edge table. |
| `State.CanTransitionTo` | method | Table lookup. |
| `State.Terminal` | method | True when the edge list is empty (`FAILED`, `REVERSED`). |
| `Transition` | `func Transition(from, to State) error` | No-op if equal; error if not allowed. |
| `Kind` | `type Kind string` | `TOPUP`, `TRANSFER`, `WITHDRAWAL`, `REFUND`. |

### `payment.go`

| Symbol | Signature | Description |
|---|---|---|
| `Payment` | struct | Aggregate root: ids, kind, state, user, counterparty, amount, currency, reference, provider ref, failure reason, reversal link, idempotency key, timestamps. |
| `Payment.apply` | `func (p *Payment) apply(to State, now time.Time) error` | Validates the transition, then mutates state + `UpdatedAt`. Never bypassed. |
| `Payment.Reverse` | `func (p *Payment) Reverse(now time.Time) error` | Exported `SUCCEEDED → REVERSED` transition used by admin reversal (any other state is rejected by the state machine). |

### `store.go`

| Symbol | Signature | Description |
|---|---|---|
| `Store` | interface | `Create`, `Get`, `Update`, `ByReference`, `ByIdempotencyKey`, `ListAwaitingConfirmation(ctx, olderThan, limit)`, `ListUnsettledWithdrawals(ctx, olderThan, limit)`, `DailyUsage(ctx, userID, since)`. |
| `AccountResolver` | interface | `UserWallet(ctx,userID)`, `PSPSettlement(ctx)`. |

### `store_pg.go`

| Symbol | Description |
|---|---|
| `ErrNotFound` | `payments: not found`, matched by the API error mapper. |
| `ErrDuplicatePayment` | Returned by `Create` when the idempotency key already exists (the loser of a race); the service re-reads the winner. |
| `SQLStore`, `NewSQLStore` | Postgres store. |
| `paymentColumns` | Shared column list. |
| `Create` | `INSERT ... ON CONFLICT (idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING`; zero rows affected → `ErrDuplicatePayment`. Empty strings become `NULL` via `nullable`. Delegates to `CreateTx` with the pool. |
| `CreateTx` | `Querier`-taking variant used inside the service transaction. |
| `Update` | Updates `state`, `provider_ref`, `failure_reason`, `updated_at`. Delegates to `UpdateTx`. |
| `UpdateTx` | `Querier`-taking variant used inside the service transaction. |
| `Get` / `ByReference` / `ByIdempotencyKey` | Row lookups; the last returns `(nil,false,nil)` when absent. |
| `GetForUpdateTx` | Loads a payment by id `FOR UPDATE` inside the caller's transaction. `atomicUpdate` uses it to turn every state update into a compare-and-set, so two concurrent resolves cannot both credit and recovery cannot finalize underneath the owning request (roadmap §4.3 / §2.2). |
| `ListAwaitingConfirmation` | Top-ups in `INITIATED` or `AWAITING_CONFIRMATION` last updated ≤ cutoff, oldest first. |
| `ListUnsettledWithdrawals` | Withdrawals in `INITIATED`/`PENDING`/`AWAITING_CONFIRMATION` last updated ≤ cutoff, oldest first. |
| `DailyUsage` | `SUM(amount)` of the user's top-ups/transfers/withdrawals in `SUCCEEDED`/`PENDING`/`AWAITING_CONFIRMATION` since `since` — the KYC daily-limit input. |
| `list` | Shared query + scan for the two list methods. |
| `rowScanner` | Minimal `Scan` interface satisfied by `*sql.Row`. |
| `scanPayment` | Maps nullable strings and converts kind/state. |
| `nullable` | `"" → nil`. |

### `accounts_pg.go`

| Symbol | Description |
|---|---|
| `CodeUserWallet`, `CodePSPSettlement`, `SystemOwnerID` | Account codes (`USER_WALLET`, `PSP_SETTLEMENT`, `system`). |
| `SQLAccountResolver`, `NewSQLAccountResolver` | Resolver backed by `ledger_accounts`. |
| `UserWallet` | Resolves/creates `user/<id>/USER_WALLET`. |
| `PSPSettlement` | Resolves/creates `system/system/PSP_SETTLEMENT`. |
| `ensure` | CTE upsert: `INSERT ... ON CONFLICT DO NOTHING RETURNING id` UNION fallback `SELECT`. Ids are `acct_` + `randomHex()`. Requires migration 0002's unique index. |

### `service.go`

| Symbol | Signature | Description |
|---|---|---|
| `ErrInsufficientFunds`, `ErrKYCRequired`, `ErrLimitExceeded`, `ErrWalletFrozen` | error | Mapped to HTTP 422 (`insufficient_funds` / `kyc_required` / `limit_exceeded` / `wallet_frozen`). The last three come from the `Gate`. |
| `Gate` | interface | `Authorize(ctx, userID, kind, amount) error` — consumer-side seam for KYC limits + wallet freeze; implemented by `kyc.Gate`. |
| `Service` | struct | `store Store`, `ledger *ledger.Ledger`, `psp psp.Client`, `events events.Recorder`, `accounts AccountResolver`, `uow db.UnitOfWork`, `gate Gate`, `now`, `newID`. |
| `Option`, `WithClock` | | Test hooks. |
| `WithUnitOfWork` | `func WithUnitOfWork(uow db.UnitOfWork) Option` | Wires the transaction manager that makes payment + ledger + outbox atomic (§2.2). Nil falls back to per-statement writes (in-memory tests only). |
| `WithGate` | `func WithGate(g Gate) Option` | Wires the KYC/freeze policy gate consulted before money moves. Nil disables enforcement (tests, pre-KYC). |
| `authorize` | method | Consults the gate (no-op when nil); called at the top of `Transfer`/`TopUp`/`Withdraw` after the idempotency check. |
| `txPaymentStore` | interface | `CreateTx`/`UpdateTx` — implemented only by `SQLStore`. |
| `NewService` | `func NewService(store, ldg, client, recorder, accounts, opts...) *Service` | Constructor. |
| `TransferInput` | struct | Sender/recipient user ids, amount, idempotency key. |
| `Service.Transfer` | method | Idempotency check → resolve wallets → inside `WithinTx`: guarded debit + create + `payment.succeeded` event. Returns `ErrInsufficientFunds` when short. On a lost create race the transaction rolls back (SQL) or the debit is reversed (memory), and the winner is returned. |
| `TopUpInput` | struct | User, email, amount, channel, key. |
| `Service.TopUp` | method | `claim` the key (create `INITIATED`, loser returns winner) → `psp.Charge`. Indeterminate → `AWAITING_CONFIRMATION`. Error / non-success → `FAILED`. Success → one transaction credits settlement→wallet, writes `SUCCEEDED` and emits. |
| `WithdrawalInput` | struct | User, amount, bank fields, key. |
| `Service.Withdraw` | method | Resolve accounts → `claim` the key (create `INITIATED`, loser returns winner) → `ledger.TransferGuarded` hold (wallet→settlement) → `psp.Transfer`. Then one transaction writes the final row + event (and reverses the hold on rejection). Indeterminate → `AWAITING_CONFIRMATION`; rejected → `FAILED`; accepted → `PENDING`. Insufficient funds marks the claimed row `FAILED` and returns `ErrInsufficientFunds`. |
| `Service.Get` | method | `store.Get`. |
| `Service.Resolve` | method | Loads by reference and dispatches on kind: `TOPUP` → `VerifyCharge`, `WITHDRAWAL` → `SettleWithdrawal`, else unchanged. The single entry point for webhooks and workers. |
| `Service.VerifyCharge` | method | Load by reference; resolve only an unsettled top-up (`INITIATED`/`PENDING`/`AWAITING_CONFIRMATION`) — any other state is returned unchanged; `psp.Verify`; indeterminate → unchanged; `psp.ErrNotFound` → `FAILED` (charge never submitted); success → one transaction credits + sets `SUCCEEDED` + emits; failed → `FAILED` + emits. Idempotent for repeated/duplicate webhooks. Excludes `SUCCEEDED` because it can still become `REVERSED`. |
| `Service.SettleWithdrawal` | method | Load; not unsettled → unchanged. For an `INITIATED` claim: no committed ledger hold ⇒ `FAILED` (nothing moved); hold present ⇒ fall through. `psp.VerifyTransfer`; success → `SUCCEEDED` + `withdrawal.settled`; failure → reversal of the hold + `FAILED` + `payment.failed` (atomic); `ErrNotFound` on an `INITIATED` claim → reverse hold + `FAILED`; indeterminate → unchanged. Idempotent. |
| `claim` | method | Creates the payment row (`INITIATED`) to reserve its idempotency key before any side effect; returns `(winner, false)` on `ErrDuplicatePayment`. Closes the concurrent same-key payout/charge race. |
| `failAfterClaim` | method | Marks a claimed-but-unfinished payment `FAILED` and emits `payment.failed` (e.g. insufficient funds after claiming a withdrawal). |
| `withdrawalHeld` | method | Reports whether a ledger transaction exists with the withdrawal's reference (i.e. whether the hold committed). Used by recovery. |
| `atomicUpdate` | method | One transaction: when the store locks, re-read the payment `FOR UPDATE` and abort (return the settled row) unless it is still unsettled; else optional `extra` → update row → record event. The compare-and-set that closes the concurrent-resolve and claim/recovery races. |
| `lockedPaymentStore` | interface | Optional store capability (`GetForUpdateTx`). Implemented only by `SQLStore`; the memory store skips the guard. |
| `withinTx` | method | Runs the closure in `uow`, or directly with a nil `Querier` when no UoW is wired. |
| `moveGuarded` / `move` / `reverseByRef` | methods | Dispatch a ledger guarded debit / credit / reversal to the transaction-aware or standalone ledger method. |
| `insertPayment` / `updatePayment` | methods | Dispatch to `CreateTx`/`UpdateTx` or the plain store methods. |
| `creditFromPSP` | method | `ledger.Transfer(settlement → wallet)`, inside the caller's transaction when given. |
| `recordEvent` | method | Builds the payload and writes via `events.RecordWith` (in a transaction) or `events.Recorder.Record`. Returns errors instead of dropping events. |
| `byIdempotencyKey` | method | Skips lookup for an empty key. |
| `idempotencyWinner` | method | Re-reads the payment that won a create race. |
| `newPayment` | method | Fills id, `INITIATED`, `NGN`, reference, timestamps. |
| `topicForState` | func | Maps a state to its event topic. |
| `newPaymentID`, `newEventID`, `randomHex` | helpers | `pay_`, `evt_`, 16-byte hex. |

*Caveats:* (1) `Withdraw` holds funds and calls the PSP before creating the
payment row, so a concurrent same-key withdrawal can submit a payout whose row is
later discarded; claiming the key before side effects is a separate follow-up;
(2) the hold in `Withdraw` is left in place on an indeterminate outcome (correct:
the payout may still succeed, and `SettleWithdrawal` finalises it).

### `worker.go`

Background workers that resolve payments the request path left in flight. Each
has a `Run(ctx)` ticker loop and a `Tick(ctx)` single pass for deterministic
tests.

| Symbol | Description |
|---|---|
| `InquiryWorker`, `NewInquiryWorker(svc, interval, minAge, batch, log)` | Polls `ListAwaitingConfirmation` and calls `Resolve` on each. Defaults: 30s / 30s / 100. |
| `SettlementWorker`, `NewSettlementWorker(...)` | Polls `ListUnsettledWithdrawals` and calls `SettleWithdrawal` on each. Same defaults. |
| `InquiryWorker.Tick` / `SettlementWorker.Tick` | One pass; logs resolved transitions and per-payment failures. |

### `service_test.go`

In-memory fakes (`memPaymentStore`, `fakePSP`, `capturingRecorder`,
`testAccounts`) drive the real `Service` + `ledger.MemoryStore`.

| Test | What it proves |
|---|---|
| `TestTransferRejectsInsufficientFunds` | Over-balance transfer → `ErrInsufficientFunds`. |
| `TestTransferConcurrentNoOverdraft` | 10 concurrent transfers of 200 against 1000: 5 succeed, 5 are insufficient, wallet never negative. |
| `TestResolveDispatchesWithdrawalToTransferVerify` | `Resolve` routes a withdrawal to `VerifyTransfer` (not the charge path) and emits `withdrawal.settled`. |
| `TestSettleWithdrawalFailureReversesHold` | A late payout failure reverses the hold, returns the money, and emits `payment.failed`. |
| `TestWithdrawFailureReversesHold` | A synchronous withdrawal rejection reverses the hold and emits `payment.failed`. |
| `TestWithdrawIndeterminateKeepsHold` | An indeterminate payout keeps the funds held in `AWAITING_CONFIRMATION` and emits `payment.pending`. |
| `TestInquiryWorkerResolvesAwaitingTopUp` | One worker `Tick` with a late-success PSP moves an `AWAITING_CONFIRMATION` top-up to `SUCCEEDED` and credits once. |
| `TestVerifyChargeDoesNotRecreditSucceededTopUp` | Resolving an already-`SUCCEEDED` top-up again (a duplicate webhook) does **not** call the PSP or credit a second time — the regression for the double-credit bug. |
| `TestCreateRaceReturnsWinner` | A `ErrDuplicatePayment` on create makes the service return the winner by idempotency key. |
| `TestTransferLostRaceReversesLedgerMove` | A transfer that loses the race reverses its own debit, leaving the sender whole. |
| `TestServiceUsesUnitOfWork` | With a `UnitOfWork` wired, the transfer runs through it and the transaction-aware ledger/store methods. |
| `TestServicePropagatesUnitOfWorkFailure` | A transaction failure aborts the transfer and writes no payment. |
| `TestVerifyChargeConcurrentResolverDoesNotRecredit` | When the store reports the payment already settled at lock time (another resolver won), the resolve credits nothing and emits no event. |
| `TestWithdrawClaimRaceDoesNotSubmitPayout` | A withdrawal that loses the claim race returns the winner and never calls the PSP. |
| `TestWithdrawInsufficientFundsFailsClaim` | A claimed withdrawal that cannot cover the hold is recorded `FAILED` and reports insufficient funds. |
| `TestSettleWithdrawalRecoversClaimedWithoutHold` | A claimed withdrawal with no ledger hold is failed with nothing moved and no PSP call. |
| `TestSettleWithdrawalRecoversClaimedHoldNotAtPSP` | A claimed withdrawal with a hold but a 404 at the PSP has its hold reversed and fails. |
| `TestVerifyChargeRecoversClaimedTopUpNotAtPSP` | A claimed top-up whose charge 404s at the PSP fails without crediting. |
| `TestVerifyChargeRecoversClaimedTopUpSuccess` | A claimed top-up whose charge succeeded is credited exactly once by the inquiry path. |

### `service_pg_integration_test.go` (`//go:build integration`)

Runs against a real Postgres via `testcontainers-go` (see
[`OPERATIONS.md`](./OPERATIONS.md) §7.1), using the same `startPostgres` harness
as the ledger tests.

| Test | What it proves |
|---|---|
| `TestDemonstrateAtomicWriteLifecycle` | Verbose four-step walkthrough: fund, commit, idempotent retry, forced rollback — prints the four pipeline tables and wallet balances at each step. |
| `TestDemonstrateConcurrentGuardedDebit` | 20 transfers race on a 10,000-kobo wallet: exactly 6 succeed, the rest get `ErrInsufficientFunds`, the balance never goes negative, money is conserved, and rejected attempts leave no rows. |
| `TestDemonstrateTopUpLifecycle` | Top-up walkthrough: success, idempotent retry, indeterminate → inquiry resolves once, re-verify is a no-op, decline credits nothing. |
| `TestPostgresAtomicWriteRollsBackAllRows` | A `UnitOfWork` that rolls back after the writes leaves no payment, ledger or outbox row and does not move the balance — the §2.2 acceptance. |
| `TestPostgresAtomicWriteCommitsAllRows` | The happy path commits all three rows and moves the balances exactly once. |
| `TestPostgresCreateConflictReturnsDuplicate` | `ON CONFLICT DO NOTHING` returns `ErrDuplicatePayment` and the first row wins. |
| `TestPostgresWorkerListQueries` | `ListAwaitingConfirmation` / `ListUnsettledWithdrawals` filter by kind/state and cutoff. |
| `TestPostgresConcurrentResolveCreditsOnce` | 8 concurrent resolves of one `AWAITING_CONFIRMATION` top-up credit the wallet exactly once (one row, one ledger txn, one event) — the row-locked compare-and-set. |
| `TestPostgresConcurrentWithdrawClaimsOnce` | 8 concurrent same-key withdrawals submit exactly one payout and take exactly one hold. |
| `TestPostgresConcurrentTopUpChargesOnce` | 8 concurrent same-key top-ups charge and credit exactly once. |
| `TestPostgresRecoversClaimedWithdrawalWithoutHold` | The settlement worker fails a claimed (`INITIATED`) withdrawal with no hold, moving nothing. |

### `state_test.go`

Covers legal edges, illegal edges, and terminal states.

### `state_property_test.go` (rapid)

| Test | Property |
|---|---|
| `TestPropertyTransitionMatchesSpec` | `Transition` accepts exactly the edges in the independent `specEdges` oracle (plus self-transitions). |
| `TestPropertyTerminalStatesHaveNoExit` | From `FAILED`/`REVERSED`, no state other than itself is accepted. |
| `TestPropertyRandomWalkStaysLegal` | A random sequence of requested transitions never leaves the legal graph. |

---

## `internal/payments/psp`

### `psp.go`

| Symbol | Description |
|---|---|
| `ErrIndeterminate` | Sentinel meaning "outcome unknown". Callers must not map it to FAILED. |
| `ErrNotFound` | Sentinel for HTTP 404: the PSP never saw the reference. Recovery treats a verify-404 as "operation never submitted" and fails safely. |
| `Observer` / `WithObserver` / outcome consts | Optional metrics hook: `Observe(operation, outcome, d)` with outcomes `success`/`error`/`indeterminate`/`not_found`. |
| `Status` + consts | `SUCCEEDED`, `FAILED`, `PENDING`, `UNKNOWN`. |
| `Channel` + consts | `card`, `mobile_money`, `bank_transfer`. |
| `ChargeRequest` | Reference, user, email, amount, currency, channel, callback URL. |
| `ChargeResult` | Status, reference, provider ref, message. |
| `TransferRequest` | Payout details. |
| `TransferResult` | Status, reference, provider ref, message. |
| `Client` | `Charge`, `Verify`, `Transfer`, `VerifyTransfer`. |

### `paystack.go`

| Symbol | Description |
|---|---|
| `PaystackClient` | `secretKey`, `baseURL`, `*http.Client` (10s timeout), optional `Observer`. |
| `NewPaystackClient` | Constructor. |
| `Charge` | `POST /charge` with reference/email/amount/currency/channel. |
| `Verify` | `GET /transaction/verify/{reference}`. |
| `Transfer` | `POST /transfer` with a `nuban` recipient object. |
| `VerifyTransfer` | `GET /transfer/verify/{reference}` — confirms a payout's true status for the settlement worker and webhook. |
| `MemoryClient` / `NewMemoryClient` | In-memory adapter (no network) selected with `PSP_PROVIDER=memory`; proves the `psp.Client` seam. |
| `paystackResponse[T]` | Generic `{status,message,data}` envelope. |
| `do` | Builds the request, sets `Authorization: Bearer` and JSON content type, maps network errors and 5xx to `ErrIndeterminate`, maps a 404 to `ErrNotFound`, other 4xx to a plain error. Body read capped at 1 MiB. |
| `VerifyWebhook` | Constant-time HMAC-SHA512 comparison of the raw body against `x-paystack-signature`. |
| `normalize` | Maps Paystack status strings to `Status`. Unknown → `UNKNOWN`. |
| `ErrNotImplemented` | Placeholder for future providers. |

---

## `internal/events`

### `events.go`

| Symbol | Description |
|---|---|
| Topic constants | `payment.initiated`, `payment.pending`, `payment.succeeded`, `payment.failed`, `payment.reversed`, `withdrawal.settled`. |
| `Event` | Id, topic, aggregate type/id, payload (`json.RawMessage`), attempts, createdAt. |
| `Recorder` | `Record(ctx,Event) error` — implemented by `SQLOutbox`. |
| `Handler` | `Handle(ctx,Event) error`. |
| `HandlerFunc` | Function adapter. |

### `outbox.go`

| Symbol | Description |
|---|---|
| `ErrNoEvents` | Returned by `Claim` when nothing is pending. |
| `Outbox` | `Record`, `Claim`, `MarkDelivered`, `MarkFailed`. |
| `SQLOutbox`, `NewSQLOutbox(db, opts...)`, `DB` | Postgres implementation. `WithMaxAttempts(n)` sets the dead-letter cap (`DefaultMaxAttempts` = 10); `WithClaimTimeout(d)` sets the visibility timeout (`DefaultClaimTimeout` = 5m). |
| `Record` | Delegates to `RecordWith(ctx, o.db, e)`. |
| `Execer` | Interface satisfied by `*sql.DB` and `*sql.Tx`. |
| `RecordWith` | Inserts with `available_at = created_at`; empty payload becomes `{}`. Enables enlisting the outbox in a caller's transaction. |
| `Claim` | One `UPDATE … FROM (SELECT … FOR UPDATE SKIP LOCKED LIMIT $1) RETURNING …` that stamps `claimed_at` and returns the batch, ordered by **`created_at, id`**. A row is re-claimable only after the visibility timeout, so concurrent pollers never double-claim (ADR 0013). |
| `MarkDelivered` | Sets `delivered_at = now()`. |
| `MarkFailed` | Increments attempts, stores the error, schedules a linear-backoff retry, and **dead-letters** (`dead_lettered_at = now()`) once attempts reach the cap. |
| `Stats` / `StatsReader` | Queue health: pending, oldest lag, dead-lettered, total attempts. |
| `PurgeDelivered` | Deletes delivered events older than a cutoff (retention). |
| `newEventID` | `evt_` + hex. |

### `poller.go`

| Symbol | Description |
|---|---|
| `Poller` | Outbox + handler + interval + batch + logger. |
| `NewPoller` | Defaults: 1s interval, batch 100, `slog.Default()`. |
| `Run` | Ticker loop until context cancellation. |
| `Drain` | One batch: claim; for each, `handler.Handle`; success → `MarkDelivered`, failure → log + `MarkFailed`; then `logStats`. |
| `logStats` | When the outbox is a `StatsReader`, logs a heartbeat (pending, oldest lag, dead-lettered, attempts) at most every 30s. |

---

## `internal/notifications`

| Symbol | Description |
|---|---|
| `Channel` | `email`, `sms`. |
| `Message` | User, channel, template, recipient, subject, body, dedupe key. |
| `Sender` | `Send(ctx,Message) error` (provider adapter). |
| `Preferences` | Email/SMS booleans, quiet-hour window. |
| `Store` | `Preferences`, `Seen`, `MarkSeen(Message)`, `SMsLastHour`. |
| `ErrDuplicate` / `ErrRateLimited` | Dedupe suppression / SMS hourly cap reached. |
| `Dispatcher` | Applies preferences, quiet hours (non-transactional only), dedupe, ≤10 SMS/hour, then sends. |
| `NewDispatcher`, `Dispatch` | Constructor + pipeline. |
| `Render` | Template → subject/body (`payment.succeeded/failed/reversed`, `withdrawal.settled`, `credit.alert`, `statement.daily`); kobo formatted without floats. |
| `ResendSender` / `TermiiSender` / `LogSender` | Email (Resend), SMS (Termii), dev log sender. |
| `SQLStore` | `notification_preferences` + `notifications` (dedupe/audit + SMS count). |
| `Service`, `NewService`, `HandleEvent`, `SendStatement` | Event → email+SMS consumer (deduped per event+channel); evaluates credit-alert rules. |
| `Recipient`, `UserLookup`, `CreditRuleLookup` | Narrow interfaces the consumer needs. |

---

## `internal/secrets`

`Box` encrypts small secrets (TOTP secrets) with AES-256-GCM. `NewBox(key)` /
`NewBoxRing(primary, previous...)` need 32-byte keys; `ParseKey` accepts base64 or
hex; `DevBox`/`DevKey` are a fixed dev key. `Encrypt` writes
`enc:v2:<key-id>:<base64>`; `Decrypt` reads v2, legacy v1 (trying each ring key),
and plaintext (no `enc:` prefix), and rejects tampering. Rotation:
`TOTP_ENCRYPTION_KEY_PREVIOUS` + `make rotate-totp` (ADR 0015).

---

## `internal/totp`

RFC 6238 TOTP with the standard library only (30s step, 6 digits, HMAC-SHA1).
`GenerateSecret`, `Code`, `Verify` (±1 step skew, constant-time), `ProvisioningURI`.

---

## `internal/triggers`

| Symbol | Description |
|---|---|
| `Kind` | `cron`, `event`. |
| `Trigger` | Id, kind, name, user, config (JSON), enabled. |
| `Action` | `Execute(ctx, Trigger) error`. |
| `Locker` | `Acquire(ctx, triggerID, slot) (bool, error)` — once per slot across instances. |
| `Store` | `Due(ctx, now) ([]Trigger, error)`. |
| `Runner`, `NewRunner`, `Run`, `Tick` | Daily cron runner; computes a per-trigger WAT slot (`CronSlot`), claims it via the locker, executes if won. |
| `CronSlot`, `Due` | Daily schedule helpers in WAT (`{"hour":8,"minute":0}`). |
| `SQLStore` | `Due`, `Acquire` (inserts `trigger_runs` with unique `(trigger_id, fired_at)`), `EnsureDailyStatement` (seeds 08:00 WAT), `SetCreditAlert`, `EventTriggers`, `ListForUser`. |

---

## `internal/recon`

Nightly reconciliation of Paystack settlement against the ledger (PRD F-9 / US-7).

### `recon.go`

| Symbol | Description |
|---|---|
| Exception kinds | `MISSING_IN_LEDGER`, `MISSING_IN_SETTLEMENT`, `AMOUNT_MISMATCH`, `STATUS_MISMATCH`. |
| `SettlementRow` / `LedgerRow` | Reference, amount, status/state, timestamp. |
| `Exception` / `Report` | One discrepancy / run summary (`Matched`, `AutoResolved`, exceptions). |
| `SettlementSource` / `LedgerReader` / `ExceptionStore` / `Resolver` | Ports. |
| `Reconciler`, `New(..., WithResolver(r))` | Orchestrator; the optional resolver auto-resolves `STATUS_MISMATCH`. |
| `Run` | Indexes ledger rows by reference; equal amount+status → matched; **status differs → auto-resolve via `Resolver`, else `STATUS_MISMATCH`**; amount differs → `AMOUNT_MISMATCH`; one-sided → `MISSING_*`; saves exceptions. |
| `canonicalStatus` | Maps PSP statuses / payment states to comparable tokens (`success`/`SUCCEEDED`/`completed` → `SUCCEEDED`, etc.). |

### `source_file.go` / `source_paystack.go`

`FileSettlementSource` + `ParseSettlementCSV` read
`reference,amount,status,settled_at` (kobo, RFC 3339). `PaystackSettlementClient`
calls the settlement API (contract to be validated against Paystack's sandbox).

### `store_pg.go`

`SQLStore` implements `LedgerReader` (reads `TOPUP`/`WITHDRAWAL` payments for the
day) and `ExceptionStore` (`recon_exceptions`); `List` backs the admin view
(`StoredException`, open only) and `MarkResolved` marks one `RESOLVED`.

### `job.go`

`Job.Run` reconciles the previous **WAT** day at startup and every `interval`
(default 24h); `RunOnce` is exported for tests.

### Tests

`recon_test.go` (matching, `STATUS_MISMATCH` with/without resolver, canonical
status, CSV parsing, WAT window) and `store_pg_integration_test.go`
(`//go:build integration`: ledger fetch + end-to-end reconcile + persistence).

---

## `internal/api`

### `router.go`

| Symbol | Description |
|---|---|
| `Deps` | `Log`, `Payments *payments.Service`, `Accounts payments.AccountResolver`, `Statements StatementReader`, `Identity Identity`, `KYC KYC`, `Admin Admin`, `AdminUserIDs map[string]struct{}`, `OpenAPISpec []byte`, `Metrics *metrics.Registry`, `Readiness ReadinessCheck`, `UserLimiter *httpx.RateLimiter`, `Idempotency idempotency.Store`, `WebhookSecret string`, `WebhookLimiter *httpx.RateLimiter`, `AuthLimiter *httpx.RateLimiter` (nil disables limiting). |
| `NewRouter(d Deps) http.Handler` | Builds a chi router: global middleware chain, `/healthz` + `/readyz`, and a `/v1` route group whose authenticated routes carry `requireAuth` when `Identity` is set. |
| `handleHealthz` | `200 {"status":"ok"}`. |
| `handleReadyz` | Calls `Readiness` (DB ping + outbox lag); `200 {"status":"ready","details":…}` or `503 {"status":"unavailable",…}`. |

Routing is chi (`github.com/go-chi/chi/v5`); see
[ADR 0002](./adr/0002-chi-router.md). Middleware order (outermost first):
`RequestID → Recover → Logging → Idempotency`. The webhook route additionally
carries the rate-limiter middleware via `r.With(...)`, so only that route is
throttled.

Routes:

```
GET  /healthz
GET  /readyz
GET  /docs                       (public)
GET  /openapi.yaml               (public)
GET  /metrics                    (public; restrict at the proxy)
POST /v1/auth/register           (public)
POST /v1/auth/login              (public)
POST /v1/auth/logout             (auth)
POST /v1/kyc                     (auth)
POST /v1/topups                  (auth)
POST /v1/transfers               (auth)
POST /v1/withdrawals             (auth)
GET  /v1/payments/{id}           (auth)
GET  /v1/statements              (auth)
POST /v1/webhooks/paystack       (public, HMAC + rate limited)

POST /v1/admin/wallets/{userID}/freeze    (auth + admin)
POST /v1/admin/wallets/{userID}/unfreeze  (auth + admin)
POST /v1/admin/payments/{id}/reverse      (auth + admin)
GET  /v1/admin/audit                      (auth + admin)
POST /v1/admin/audit/verify               (auth + admin)
GET  /v1/admin/recon/exceptions           (auth + admin)
POST /v1/admin/recon/exceptions/{id}/resolve (auth + admin)
POST /v1/admin/recon/run                  (auth + admin)
POST /v1/admin/users/{userID}/kyc         (auth + admin)
POST /v1/admin/totp/enroll                (auth + admin)
POST /v1/admin/totp/confirm               (auth + admin)
PUT  /v1/triggers/credit-alert            (auth)
GET  /v1/triggers                         (auth)
GET  /admin                               (public page; calls the API)
```

### `auth.go`

| Symbol | Description |
|---|---|
| `Identity` | Interface the API needs: `Register`, `Login`, `ResolveSession`, `ResolveHandle`, `Logout`. Satisfied by `*identity.Service`. |
| `handleRegister` | `201 {token, user}`; validation → `422`, collisions → `409`. |
| `handleLogin` | `200 {token, user}`; bad credentials → `401 invalid_credentials`. |
| `handleLogout` | Revokes the bearer token; `204`. |
| `requireAuth` | Bearer token → `ResolveSession` → user id in context; missing/invalid → `401`. |
| `writeAuthError` | Maps identity sentinels/`ValidationError` to status codes in one place. |
| `bearerToken` | Extracts the token from `Authorization: Bearer …`. |
| `withUserID` / `UserIDFrom` | Request-context user id set by `requireAuth`. |

### `kyc.go`

| Symbol | Description |
|---|---|
| `KYC` | Interface: `Submit(ctx, kyc.SubmitInput) (*identity.User, error)`. Satisfied by `*kyc.Service`. |
| `handleKYC` | `POST /v1/kyc`: auth → decode → `KYC.Submit` → updated user (`200`); `501 kyc_unavailable` if unwired. |
| `writeKYCError` | Maps `kyc.ValidationError` → `422 invalid_<field>`, `ErrNoDocuments` → `422 no_documents`, `ErrNotVerified` → `422 verification_failed`. |

### `admin.go`

| Symbol | Description |
|---|---|
| `Admin` | Interface: `FreezeWallet`, `UnfreezeWallet`, `ReversePayment`, `ListAudit`, `VerifyAudit`. Satisfied by `*admin.Service`. |
| `handleFreezeWallet` / `handleUnfreezeWallet` | `POST /v1/admin/wallets/{userID}/{freeze,unfreeze}`; optional `{reason}` body. |
| `handleReversePayment` | `POST /v1/admin/payments/{id}/reverse`; returns the reversed payment. |
| `handleListAudit` / `handleVerifyAudit` | `GET /v1/admin/audit?limit=`, `POST /v1/admin/audit/verify`. |
| `handleListReconExceptions` | `GET /v1/admin/recon/exceptions?limit=` → open recon exceptions. |
| `handleResolveReconException` | `POST /v1/admin/recon/exceptions/{id}/resolve` → marks it resolved. |
| `handleGrantTier` | `POST /v1/admin/users/{userID}/kyc` → sets a KYC tier (1–3). |
| `handleTOTPEnroll` / `handleTOTPConfirm` | `POST /v1/admin/totp/{enroll,confirm}` for admin 2FA. `requireAdmin` enforces `X-TOTP-Code` once enabled. |
| `handleReconRun` | `POST /v1/admin/recon/run` → one date or from/to range. |
| `triggers.go` | `Triggers` interface + `handleSetCreditAlert` (`PUT /v1/triggers/credit-alert`) and `handleListTriggers` (`GET /v1/triggers`). |
| `admin_ui.go` | `handleAdminUI` serves the minimal admin console at `GET /admin`. |
| `writeAdminError` | `ErrNotReversible → 422 not_reversible`, `audit.ErrChainBroken → 409`, not-found → 404. |

`requireAdmin` (in `auth.go`) rejects with `403 forbidden` unless the caller's
user id is in `AdminUserIDs`. It never matches on email (emails are unverified).

### `dto.go`

`topUpRequest`, `transferRequest`, `withdrawalRequest`, `kycRequest`,
`adminActionRequest`,
`paymentResponse`, `toPaymentResponse`, `registerRequest`, `loginRequest`,
`authResponse`, `userResponse`, `toUserResponse`. Amounts stay `int64` kobo.

### `payments.go`

| Symbol | Description |
|---|---|
| `handleTopUp` | Auth → decode → validate amount → `Service.TopUp`; `201` on success, `202` when `AWAITING_CONFIRMATION`. Default email is `<user>@wallet.local`. |
| `handleTransfer` | Auth → decode → resolve `@handle` via `Identity.ResolveHandle` (`422 unknown_recipient` if absent) → `Service.Transfer`; `201`. |
| `handleWithdrawal` | Auth → decode → `Service.Withdraw`; `202`. |
| `handleGetPayment` | `Service.Get`; `200`, or `404` when missing or owned by another user. |
| `decodeJSON` | Body capped at 1 MiB; `400 invalid_json`. |
| `userFromRequest` | Reads the authenticated user id from the context (`UserIDFrom`); `401 unauthenticated` if absent. |
| `writeServiceError` | `ErrInsufficientFunds → 422 insufficient_funds`; `ErrNotFound → 404 not_found`; else logs + `500 internal_error`. |

### `statements.go`

| Symbol | Description |
|---|---|
| `StatementReader` | `Statement(ctx, accountID, from, to)`. |
| `handleStatement` | Auth → parse range → resolve wallet → read lines → compute `net` → JSON or CSV. `501` if the reader/resolver is absent. |
| `parseRange` | Defaults to last 30 days; RFC3339 `from`/`to`; `to < from` → `400 invalid_range`. |
| `writeStatementCSV` | Streams `created_at,transaction_id,reference,direction,amount` as an attachment. |

### `webhooks.go`

| Symbol | Description |
|---|---|
| `handlePaystackWebhook` | Reads ≤1 MiB, verifies HMAC-SHA512, parses `data.reference`, calls `Service.Resolve` (kind-aware: charge → top-up, transfer → withdrawal), always returns `200` after a valid signature (so Paystack does not hammer on transient errors; recon is the backstop). Bad signature → `401`. |

### `api_test.go`

Uses in-memory fakes (`memPayStore` — which also implements
`ListAwaitingConfirmation`/`ListUnsettledWithdrawals`, `stubAccounts`,
`stubPSP`, `stubEvents`, `memIdem`) and real `payments.Service` +
`ledger.MemoryStore` + `identity.NewService(identity.NewMemoryStore())`. A
`register` helper creates an account and returns its bearer token. Covers:
register→login, duplicate-handle 409, validation 422, top-up→transfer with
`@handle` resolution, unknown recipient, insufficient funds, protected-route 401,
logout revocation, owner-scoped `GET /v1/payments/{id}`, idempotent replay, and a
rejected webhook signature. `newKYCHandler` additionally wires `kyc.Service` + the
gate: `TestKYCVerificationAndTierLimit` (unverified → `kyc_required`, verify →
tier 1, over-limit → `limit_exceeded`) and `TestFrozenWalletBlocked`.

### `ratelimit_test.go`

`TestRouterRateLimitsWebhook`: with a `Burst: 1` limiter attached, the first
webhook request reaches the handler (`401` on a bad signature) and the second is
rejected with `429`, proving the limiter is scoped to the webhook route.
`TestRouterRateLimitsAuth`: the same for register/login (`201` then `429`).

---

## `migrations`

| File | Purpose |
|---|---|
| `embed.go` | `//go:embed *.sql` exposing `migrations.FS`. |
| `0001_init.sql` | All core tables (identity, ledger, payments, idempotency, outbox, notifications, triggers, recon, audit). |
| `0002_accounts_index.sql` | Unique index `(owner_type, owner_id, code)` required by the account resolver. |
| `0003_sessions.sql` | `sessions` table for bearer-token auth (stores the token SHA-256, not the token). |
| `0004_kyc_verifications.sql` | `kyc_verifications` audit table (last four digits only, never the raw BVN/NIN). |
| `0005_outbox_dead_letter.sql` | `outbox_events.dead_lettered_at` + partial index. |
| `0006_idempotency_expiry.sql` | Index on `idempotency_keys(expires_at)` for cleanup. |
| `0007_outbox_claim.sql` | `outbox_events.claimed_at` + index — persisted claims with a visibility timeout. |
| `0008_totp.sql` | `users.totp_secret` + `users.totp_enabled` for admin 2-factor. |
| `0010_payments_daily_usage_index.sql` | Index `payments(user_id, created_at)` for the daily-limit query (speeds up 500 TPS runs). |

---

## Root files

| File | Purpose |
|---|---|
| `go.mod` / `go.sum` | Module `payments`, Go 1.27. Direct deps: `pgx`, `chi`, `uuid`, `x/time/rate`, `x/crypto` (Argon2id), `testify`, `rapid`, `testcontainers-go` (+ `modules/postgres`). See [`DEPENDENCIES.md`](./DEPENDENCIES.md). |
| `Dockerfile` | Multi-stage: `golang:1.27-alpine` build → `alpine:3.20` runtime, non-root `app` user, `CMD /app/server`. |
| `docker-compose.yml` | `postgres:16-alpine` with a healthcheck + the app, which waits for it. |
| `Makefile` | Go targets + podman/docker compose targets (see [`OPERATIONS.md`](./OPERATIONS.md)); `make test-integration` runs the tagged DB suite. |
| `api/openapi.yaml` | OpenAPI 3.0.3 contract. |
| `.golangci.yml` | Linter rule set referenced by AGENTS.md §4.1 (binary not vendored). |
| `.env.example` | Every supported environment variable. |
| `.github/workflows/ci.yml` | gofmt, build, vet, race tests, coverage artifact, compose validation, image build. |