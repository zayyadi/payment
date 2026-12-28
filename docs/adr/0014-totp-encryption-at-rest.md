# ADR 0014 — Encrypt admin TOTP secrets at rest

- **Status:** Accepted
- **Date:** 2026-12-26
- **Deciders:** Engineering

## Context

Admin 2-factor (TOTP) stores a shared secret per admin. A database read would
otherwise let an attacker generate valid codes. The secrets are small strings and
the project already avoids adding dependencies when stdlib is enough.

## Decision

- Use **AES-256-GCM** from the Go standard library (`internal/secrets.Box`).
  Values are stored as `enc:v1:<base64(nonce||ciphertext)>`, so the format can
  evolve.
- The 32-byte key comes from `TOTP_ENCRYPTION_KEY` (base64 or hex). Outside
  `APP_ENV=development` it is **required** (startup fails without it). In
  development an insecure fixed key is used and a warning is logged.
- `identity.SQLStore` encrypts on write (`CreateUser`, `SetTOTP`) and decrypts on
  read (`UserByID`, `UserByHandle`, `UserByLogin`, `ListUsers`). Legacy plaintext
  rows (no `enc:v1:` prefix) are still accepted and get encrypted on the next
  write.
- The plaintext secret only exists in memory where TOTP verification happens; it
  is never returned by API responses or logged.

## Consequences

**Positive**

- A database leak does not directly yield usable TOTP secrets.
- No new dependency.
- Backward compatible with rows written before this change.

**Negative / costs**

- A single key protects all secrets; rotating it needs a re-encrypt step (not
  built yet). Losing the key makes existing secrets unreadable (admins re-enroll).
- The key is in the environment, like the other secrets; a secrets manager is a
  separate hardening item.

## References

- `internal/secrets/box.go`, `internal/identity/store_pg.go`
- `internal/platform/config/config.go` (`TOTP_ENCRYPTION_KEY` validation)
- Tests: `internal/secrets/box_test.go`, `TestPostgresTOTPEncryptedAtRest`