# ADR 0008 — Authentication: Argon2id passwords and server-side bearer sessions

- **Status:** Accepted
- **Date:** 2026-12-11
- **Deciders:** Engineering

## Context

Until this change there was **no authentication**: every user-scoped endpoint
trusted an `X-User-Id` header (`api.userFromRequest`), so any caller could act as
any user. PRD F-1 requires registration with phone + email + password, passwords
hashed with **Argon2id**, and a way to authenticate subsequent requests. The
`users` table (with `password_hash`, `kyc_tier`, `kyc_status`) already existed;
`wallets` and the ledger are keyed by user id but were created lazily.

We needed to choose a session mechanism. Constraints from `AGENTS.md`:

- §8: a new third-party dependency needs an ADR, a licence check and human
  approval. No JWT library is currently approved.
- §4.4/§9: never log secrets or PII; use constant-time comparison for secrets.

## Decision

### Passwords: Argon2id via `golang.org/x/crypto/argon2`

- `identity.HashPassword` produces the standard encoded form
  `$argon2id$v=19$m=65536,t=1,p=4$<salt>$<key>` with a 16-byte random salt.
- `identity.VerifyPassword` re-derives the key and compares with
  `crypto/subtle.ConstantTimeCompare`. The cost parameters are read **from the
  hash**, so they can be raised later without invalidating existing hashes.
- `golang.org/x/crypto` was already in the module graph transitively; this change
  promotes it to a direct dependency. It is BSD-3-Clause and maintained by the Go
  team, and the standard library has no Argon2 implementation. No other new
  dependency is introduced.

### Sessions: opaque, server-side bearer tokens (not JWT)

- A login/registration issues a 256-bit random token (hex). The client sends it as
  `Authorization: Bearer <token>`.
- Only `sha256(token)` is stored, in a new `sessions` table
  (`migration 0003_sessions.sql`): `id`, `user_id`, `token_hash UNIQUE`,
  `created_at`, `expires_at`, `revoked_at`.
- `identity.Service.ResolveSession` looks up the hash, rejects unknown / revoked /
  expired sessions, and returns the user.
- `api.requireAuth` applies this on the authenticated route group and puts the
  user id in the request context; `userFromRequest` reads it from there. The
  `X-User-Id` placeholder is gone.
- Sessions expire after `AUTH_SESSION_TTL` (default 30 days); `POST
  /v1/auth/logout` stamps `revoked_at`.

### Handle resolution

`identity.Service.ResolveHandle` normalises `@Ada` → `ada` and maps it to a user
id. `api.handleTransfer` uses it, so P2P transfers address real users instead of
treating the handle as a user id.

## Consequences

**Positive**

- Passwords are never stored or logged in a reversible form; a database leak
  yields hashes and session-token hashes, not usable credentials.
- Sessions are trivially revocable (logout, compromise) without rotating a global
  signing key — a property JWTs lack without a revocation store.
- No new dependency: the only promotion is `x/crypto`, already in the build.
- The `Identity` interface in `api` keeps handlers testable with an in-memory
  store.

**Negative / costs**

- Every authenticated request does one indexed `sessions.token_hash` lookup (plus
  the user lookup). Acceptable at v1 scale; a cache is a later optimisation.
- Session rows accumulate; an expiry-based cleanup job is a follow-up (the
  `sessions_expires_idx` index supports it).
- Opaque tokens mean clients cannot introspect claims offline (no JWT). That is
  fine for a first-party API.

## Scope and follow-ups

**Covered:** registration, login (email/phone/handle), logout, session
resolution, `@handle` resolution, unique handle/email/phone, Argon2id hashing.

**Not covered (next increment):** KYC — Smile ID BVN/NIN verification, tier
limits (₦50k/₦500k/₦5M daily) enforced on transfers/top-ups/withdrawals, and the
wallet-freeze check before debits. Smile ID is a new external service and needs
its own approval (AGENTS.md §5.4). Tracked in `ROADMAP.md` §3.1.

## Alternatives considered

- **JWT (HS256/RS256).** Rejected for now: requires a signing-key lifecycle and,
  for revocation, still a server-side denylist — which is exactly the session
  table, without the opaque-token simplicity. Revisit if third-party services need
  to validate tokens offline.
- **Store the raw token.** Rejected: a read-only database leak would grant live
  sessions. Storing only the hash costs one SHA-256 per request.
- **bcrypt / scrypt.** PRD F-1 names Argon2id specifically; Argon2id is also the
  current OWASP first choice.
- **Basic auth.** Rejected: sends the password on every request and gives no
  logout.

## References

- [`../ROADMAP.md`](../ROADMAP.md) §3.1
- [`../API.md`](../API.md) — Authentication, `/v1/auth/*`
- `internal/identity/` (`identity.go`, `password.go`, `service.go`,
  `store_pg.go`, `store_mem.go`)
- `internal/api/auth.go`, `internal/api/router.go`
- `migrations/0003_sessions.sql`