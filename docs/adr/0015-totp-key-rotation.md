# ADR 0015 — TOTP encryption key rotation

- **Status:** Accepted
- **Date:** 2026-12-26
- **Deciders:** Engineering

## Context

ADR 0014 encrypts admin TOTP secrets with one key (`TOTP_ENCRYPTION_KEY`).
Changing that key would make existing secrets unreadable, which would lock out
admins using 2FA.

## Decision

- Ciphertext now embeds a key id: `enc:v2:<key-id>:<base64(nonce||ct)>`, where
  `<key-id>` is the first 4 bytes of SHA-256(key) in hex. Legacy `enc:v1:` values
  (no key id) are still decrypted by trying every key in the ring.
- `secrets.NewBoxRing(primary, previous...)` encrypts with the primary key and
  decrypts with the primary or any previous key.
- New config `TOTP_ENCRYPTION_KEY_PREVIOUS` (comma-separated) is loaded into the
  ring alongside the current key.
- Rotation procedure:
  1. Set `TOTP_ENCRYPTION_KEY` = new key, `TOTP_ENCRYPTION_KEY_PREVIOUS` = old
     key, and restart. Old secrets still decrypt.
  2. Run `make rotate-totp` (`cmd/rotate-totp`): reads every user (decrypting with
     the ring) and rewrites their secret (encrypted with the new primary).
  3. Remove `TOTP_ENCRYPTION_KEY_PREVIOUS` and restart.

## Consequences

**Positive**

- Key rotation needs no downtime and no manual re-enrollment.
- The ciphertext is self-describing (key id), so a missing/old key produces a
  clear error instead of a vague decrypt failure.

**Negative / costs**

- Losing both the current and previous keys still makes secrets unreadable.
- Rotation is an explicit command, not automatic on read.

## References

- `internal/secrets/box.go`
- `cmd/rotate-totp/main.go`
- `internal/platform/config/config.go` (`TOTP_ENCRYPTION_KEY_PREVIOUS`)
- Tests: `internal/secrets/box_test.go` (`TestKeyRingRotation`)
