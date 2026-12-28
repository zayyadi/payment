# ADR 0015 — Sessions and device binding for the mobile app

- **Status:** Accepted 2026-12-26 (product owner). The critical-path code still needs human review per AGENTS.md §6.
- **Date:** 2026-12-26 (revised the same day after an adversarial security review)
- **Deciders:** Engineering, product owner
- **Plan:** [`../mobile/PLAN.md`](../mobile/PLAN.md) §3.1, §3.3, §5.1
- **Companion:** ADR 0016 (payment approval and PIN). Read both: the threat model spans them.

## Context

ADR 0008 gives one opaque 256-bit token per login, valid for 30 days, with no
refresh token, no device concept, no session limit and no "log out everywhere".
`POST /v1/auth/register` creates users whose phone and email are never verified,
and `users.email` is `NOT NULL UNIQUE`, so anyone can squat someone else's
address.

The agreed plan requires:

- **One active device per account.** A reported CBN circular (12 March 2026,
  effective 1 July 2026) requires it; we design to the strictest reading until
  counsel confirms.
- **A hardware-held device identity**, never the IMEI.
- **New-device enrollment:** password, SMS code, liveness selfie, then 24 hours
  of reduced limits, with the old device alerted.
- **Short sessions:** about 15-minute access tokens, plus rotating refresh tokens
  bound to the device. Reuse revokes the family. "Log out all devices" is
  available, and a password change revokes everything.
- **Phone-first signup**, with verified phone and email.

### Threat model

| Attacker has | Must NOT be able to |
|---|---|
| A stolen access token (malware, proxy, log leak) | Refresh it, move money, change security settings |
| The above plus a phished password and/or PIN | Move money or take over the account from another machine |
| A SIM swap plus the password | Enroll a device without a liveness match, or act unnoticed |
| A rooted phone or emulator | Count as a hardware-backed device once attestation is enforced (report-only until then; see §8) |
| Insider access to the database | Use token, OTP or PIN material (all stored as hashes or HMACs) |

## Decision

### 1. Two device keys, both ECDSA P-256, verified with the Go standard library

| Key | Created | Unlock | Used for |
|---|---|---|---|
| **Device key** | First launch | No user presence | Proof of possession on login, refresh, enrollment and **every** state-changing request (§4) |
| **Approval key** (ADR 0016) | Device activation | Strong biometrics only | Approving payments and security changes |

- Both keys are non-exportable: iOS Secure Enclave, which supports only P-256;
  Android StrongBox where available, otherwise the TEE.
- The server stores SPKI DER in base64 and verifies ASN.1 DER signatures over
  SHA-256 with `crypto/ecdsa`. **No new dependency.**

### 2. No device-less consumer sessions

- `POST /v1/auth/register` and device-less `POST /v1/auth/login` are
  **removed for consumers** when M1 ships. Every consumer session is
  device-bound.
- At cut-over, all existing `sessions` rows with `device_id IS NULL` are
  revoked.
- **Admin console:** admins (ADMIN_USER_IDS, later the role table) may still
  obtain device-less sessions through `POST /v1/admin/login`, with password and
  mandatory TOTP.
  - Those sessions are accepted **only** on `/v1/admin/*` routes, and are refused
    on every consumer route.
  - An admin cannot move their own money from the console.
- **Accounts created before cut-over** (all test data today; there are no
  production users) have `phone_verified_at IS NULL`. Their first mobile login
  goes through full enrollment, which needs a verified phone:
  - The stored phone gets an SMS code, and KYC'd users must also pass a liveness
    check against their **BVN or NIN photo**, not a selfie on file.
  - If the stored phone cannot receive the code, the account waits for
    support-assisted recovery (§7).
  - If real users ever exist before cut-over, this path must be re-reviewed.

### 3. Schema (one forward-only migration)

```sql
-- Email: optional and unique only once verified, so nobody can squat an address.
ALTER TABLE users ALTER COLUMN email DROP NOT NULL;
ALTER TABLE users DROP CONSTRAINT users_email_key;
CREATE UNIQUE INDEX users_verified_email_idx ON users (lower(email)) WHERE email_verified_at IS NOT NULL;
ALTER TABLE users ADD COLUMN phone_verified_at timestamptz;
ALTER TABLE users ADD COLUMN email_verified_at timestamptz;
ALTER TABLE users ADD COLUMN security_hold_until timestamptz;  -- §6

CREATE TABLE devices (
    id                  text PRIMARY KEY,              -- dev_<hex>; the X-Device-Id header
    user_id             text NOT NULL REFERENCES users (id),
    public_key          text NOT NULL,                 -- device key, SPKI DER base64
    approval_public_key text,                          -- ADR 0016; NULL = no strong biometrics
    platform            text NOT NULL,                 -- ANDROID | IOS
    model               text NOT NULL DEFAULT '',      -- display only
    status              text NOT NULL,                 -- PENDING | ACTIVE | REVOKED
    attestation         text NOT NULL DEFAULT 'UNVERIFIED', -- UNVERIFIED | PASSED | FAILED | UNSUPPORTED
    attestation_detail  jsonb,                         -- verdict only, never PII
    restricted_until    timestamptz,                   -- new-device outflow cap ends (§6)
    created_at          timestamptz NOT NULL DEFAULT now(),
    activated_at        timestamptz,
    revoked_at          timestamptz,
    last_seen_at        timestamptz
);
CREATE UNIQUE INDEX devices_one_active_per_user ON devices (user_id) WHERE status = 'ACTIVE';
CREATE INDEX devices_user_idx ON devices (user_id, created_at DESC);

CREATE TABLE device_enrollments (
    id            text PRIMARY KEY,                    -- enr_<hex>
    user_id       text NOT NULL REFERENCES users (id),
    device_id     text NOT NULL REFERENCES devices (id),
    otp_id        text NOT NULL,
    otp_done_at   timestamptz,
    liveness_required boolean NOT NULL,
    liveness_done_at  timestamptz,
    liveness_failures int NOT NULL DEFAULT 0,
    expires_at    timestamptz NOT NULL,                -- now + 30 min
    completed_at  timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX device_enrollments_user_idx ON device_enrollments (user_id, created_at DESC);

CREATE TABLE refresh_tokens (
    id           text PRIMARY KEY,
    family_id    text NOT NULL,
    user_id      text NOT NULL REFERENCES users (id),
    device_id    text NOT NULL REFERENCES devices (id),
    token_hash   text NOT NULL UNIQUE,                 -- sha256
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    used_at      timestamptz,
    successor_id text,                                  -- set on rotation (§5)
    revoked_at   timestamptz
);
CREATE INDEX refresh_tokens_family_idx ON refresh_tokens (family_id);
CREATE INDEX refresh_tokens_user_idx   ON refresh_tokens (user_id);
CREATE INDEX refresh_tokens_expires_idx ON refresh_tokens (expires_at);

CREATE TABLE otp_challenges (
    id           text PRIMARY KEY,
    purpose      text NOT NULL,                 -- SIGNUP | DEVICE_ENROLL | PIN_RESET | PASSWORD_RESET
    user_id      text REFERENCES users (id),    -- NULL only for SIGNUP
    enrollment_id text REFERENCES device_enrollments (id),
    phone        text NOT NULL,                 -- E.164; logged masked only
    code_hmac    text NOT NULL,                 -- HMAC-SHA256(OTP_HMAC_KEY, id || code)
    attempts     int  NOT NULL DEFAULT 0,
    expires_at   timestamptz NOT NULL,
    consumed_at  timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX otp_challenges_phone_idx   ON otp_challenges (phone, created_at DESC);
CREATE INDEX otp_challenges_expires_idx ON otp_challenges (expires_at);

ALTER TABLE sessions ADD COLUMN device_id text REFERENCES devices (id);
ALTER TABLE sessions ADD COLUMN family_id text;
ALTER TABLE sessions ADD COLUMN kind text NOT NULL DEFAULT 'DEVICE';  -- DEVICE | ADMIN_CONSOLE
CREATE INDEX sessions_family_idx ON sessions (family_id);
```

**Retention:**
- Devices, enrollments and refresh tokens are kept 13 months after they end, as
  fraud evidence, then deleted.
- OTP challenges are deleted 24 hours after expiry, using the expiry index.

### 4. Proof of possession on every state-changing request

- An access token alone is never enough to change state. Every consumer `POST`,
  `PUT`, `PATCH` and `DELETE` carries:

  ```
  X-Device-Id: dev_…
  X-Device-Ts: <unix seconds>
  X-Device-Signature: base64 DER ECDSA over
      "req/v1\n<METHOD>\n<path>\n<X-Device-Ts>\n<Idempotency-Key or ->\n<sha256(body) hex>"
  ```

- Middleware verifies it with the device key of the session's device and refuses
  a mismatch with `401 device_proof_required`.
- A token stolen off the phone or out of a log therefore cannot be used from
  another machine, even with the password and PIN (ADR 0016).
- Reads (`GET`) need only the bearer token. This keeps history scrolling cheap.
  Reads expose no money movement, but they do expose balance and history; see
  open question 1.

**Clock skew.** Cheap phones often have wrong clocks.
- Every response carries `X-Server-Time`, and the app keeps an offset from it.
- A `ts` outside ±5 minutes of the server's injected `Clock` gets
  `401 clock_skew` with `{"server_time":…}`; the app corrects and retries once.
- Replay inside the window is blocked by the Idempotency-Key on mutating
  requests, and by single-use nonces on refresh and login.

### 5. Tokens and rotation

| Token | Lifetime | Stored as |
|---|---|---|
| Access (`sessions`, kind `DEVICE`) | 15 min (`AUTH_ACCESS_TTL`) | sha256 |
| Refresh | 30 days idle (`AUTH_REFRESH_TTL`); family lives at most 90 days | sha256 |

**Refresh:** `POST /v1/auth/refresh {refresh_token, device_id, nonce, signature}`.
- `nonce` comes from `GET /v1/auth/nonce` (single-use, 60 s), so clock skew does
  not matter here.
- The signature is the device key's over
  `"refresh/v1\n<device_id>\n<nonce>\n<sha256(refresh_token)>"`.
- Rotation is `UPDATE refresh_tokens SET used_at = now(), successor_id = $new
  WHERE id = $id AND used_at IS NULL AND revoked_at IS NULL`, so two concurrent
  refreshes cannot both rotate the same token.

**Reuse (`used_at` already set):**
- **Within 60 s, with a valid device signature from the same device:** a lost
  response or a parallel request. The server revokes the unused successor and
  issues a new pair in the same family. The user is not logged out.
- **Anything else:** treated as theft. The whole family is revoked (sessions and
  refresh tokens), `security.token_reuse` goes to the outbox, and the user must
  log in again.

**Ending sessions:**
- `POST /v1/auth/logout` revokes the current family.
- `POST /v1/auth/logout-all` revokes every family.
- A password change (ADR 0016, approval required) revokes everything and
  returns a fresh pair for the calling device only.

### 6. Flows

**Signup**

1. `POST /v1/auth/signup/start {phone}`:
   - normalises to E.164 and accepts Nigerian numbers only;
   - always answers `202 {otp_id}`. An already-registered number gets an SMS
     saying so instead of a code, so the endpoint reveals nothing.
2. `POST /v1/auth/signup/verify {otp_id, code}` returns `{signup_token}`,
   single-use and valid 15 minutes.
3. `POST /v1/auth/signup/complete {signup_token, handle, password, device{public_key, approval_public_key?, platform, model, attestation?}}`:
   - creates the user with `phone_verified_at`;
   - activates the device with no restriction (it is the first device);
   - returns tokens.
4. The PIN is set next (ADR 0016 §4).
5. Email is optional. `POST /v1/me/email` sends a verification link. An address
   becomes unique, usable for login, and used for alerts only once verified.

**Login on the active device:** `POST /v1/auth/login {identifier, password, device_id, nonce, signature}`.
- `identifier` may be the phone, the handle, or a *verified* email.
- The signature is the device key's over `"login/v1\n<device_id>\n<nonce>"`.

**Login on a new device:** same call with `device{…}` instead of `device_id`.
A correct password returns `202 {enrollment_id, steps}`, never tokens.

1. The server creates a `PENDING` device and a `device_enrollments` row, and
   sends the SMS code to the **verified** phone.
2. `POST /v1/devices/enrollments/{id}/otp {code}`.
3. **Liveness:** required for every user who has ever held a balance or is
   tier 1 or higher. Tier 0 users with no balance history skip it, since under
   PLAN §2 they cannot receive or move money.
   - The client calls `POST /v1/devices/enrollments/{id}/liveness {smile_job_id}`.
   - The server confirms with Smile ID that the SmartSelfie matched.
   - After 3 failures the enrollment is cancelled, the account gets a 24-hour
     `security_hold_until`, and support is alerted.
4. Completion runs in one transaction:
   - the old device is set to `REVOKED`, and its sessions and refresh families
     are revoked;
   - the new device becomes `ACTIVE` with `restricted_until = now + NEW_DEVICE_RESTRICTION`
     (default 24 h);
   - a `device.enrolled` outbox event is written;
   - tokens are returned.

**"This wasn't me."**
- The alert to the old device, SMS and email offers a link or button for 72
  hours. The old device may sign one `POST /v1/security/report-compromise` with
  its *revoked* device key; email and SMS links carry a single-use token.
- Either sets `security_hold_until = now + 7 days`: all outgoing money and
  security changes are blocked, the new device is revoked, and a support case
  opens.

**While `restricted_until` or `security_hold_until` is in the future:**
- outgoing money is capped (ADR 0017);
- PIN reset, approval-key replacement, password change, and email or phone
  change are **refused**. An attacker who completes an enrollment cannot entrench
  themselves before the real user notices.

### 7. Recovery without the phone

- **Lost phone, number kept:** the user gets a replacement SIM from the telco,
  which keeps the number, then completes a normal new-device enrollment.
- **Number lost permanently:** in M1 there is no self-service path. Support
  opens a case and the account stays on hold until M5's two-person device reset,
  which re-verifies with liveness against the BVN or NIN photo. This gap is
  accepted for the closed beta and must close before public launch.

### 8. Device attestation (report-only)

- The app sends a Play Integrity token or an App Attest attestation at device
  registration. The server stores it and sets `attestation`.
- Verifying them needs new dependencies (Google's API client, CBOR parsing),
  each needing approval under `AGENTS.md` §8, so verification lands in a
  follow-up ADR.
- **Until verification is enforced, a rooted phone or emulator can register
  software keys** and pass device-key checks. The protection then rests on the
  SMS code, liveness and limits, not on the key being hardware-held. This is the
  known cost of the agreed report-only rollout.

### 9. OTP rules and SMS cost control

- Codes are 6 digits from `crypto/rand`, valid 5 minutes.
- Attempts are counted atomically:
  `UPDATE otp_challenges SET attempts = attempts + 1 WHERE id = $1 AND consumed_at IS NULL AND attempts < 5 RETURNING attempts`.
  No row back means locked. The HMAC is compared only after the increment, in
  constant time.
- **Send limits:**
  - per phone: 3 per 15 minutes and 10 per day;
  - per IP: through the auth limiter;
  - per number prefix: a burst detector;
  - a **global daily SMS budget** (`SMS_DAILY_BUDGET`) with a circuit breaker
    and an ops alert. This stops SMS-pumping fraud with rotating numbers from
    becoming an unbounded bill.
- Once attestation is verified, `signup/start` will require it; until then the
  budget is the backstop.
- The SMS sender is an interface. A Termii implementation (plain REST, no new
  dependency) lands in M1, ahead of ADR 0019.
- Enrollment and OTP endpoints accept an `Idempotency-Key` (`AGENTS.md` §2.4).
  Repeating a verify with the same code returns the same result.

## Consequences

**Positive**

- A stolen access token cannot change state from another machine, a stolen
  refresh token is useless without the device key, and a replayed refresh token
  kills its family.
- One active device is enforced by the database.
- A completed fraudulent enrollment still faces a 24-hour cap, a blocked
  security-change window, and a 72-hour "this wasn't me" kill switch.
- No new dependency.

**Negative / costs**

- Every mutating request costs one ECDSA signature on the phone (under 10 ms in
  hardware) and one verification on the server.
- SMS becomes login-critical in M1. Sender ID registration (about 2–3 weeks) is
  on the critical path.
- Users who lose their number permanently have no recovery path until M5.
- Until attestation is enforced, emulators and rooted phones can pass device-key
  checks.

## Alternatives considered

- **JWT access tokens:** rejected, as in ADR 0008.
- **Hardware identifiers (IMEI, Android ID):** spoofable and restricted by the
  platforms.
- **One key for identity and approval:** a key that needs biometrics on every
  use cannot sign background refreshes, and one that doesn't cannot prove the
  user approved.
- **Bearer-only access tokens with device proof only on refresh:** this was the
  first draft. Rejected after review: a stolen access token plus a phished PIN
  could move money from any machine for 15 minutes.
- **Allowing several devices:** rejected for v1 because of the CBN reading.

## Resolved questions (accepted 2026-12-26)

1. Reads (balance, history) need only the bearer token, not device proof.
   Revisit if read-token theft shows up in fraud data.
2. A refresh family lives at most 90 days.
3. Three liveness failures cancel the enrollment and put a 24-hour
   `security_hold_until` on the account.
4. The M1 gap for permanently lost numbers is accepted for the closed beta and
   must close (M5) before public launch.

## References

- [`../mobile/PLAN.md`](../mobile/PLAN.md)
- [`../research/mobile-security.md`](../research/mobile-security.md), [`../research/mobile-vendors.md`](../research/mobile-vendors.md)
- ADR 0008 (superseded in part), ADR 0009 (Gate; its tier-0 receive rule is superseded by PLAN §2, implemented in ADR 0017), ADR 0016, ADR 0017
