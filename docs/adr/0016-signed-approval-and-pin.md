# ADR 0016 — Signed payment approval and the transaction PIN

- **Status:** Accepted 2026-12-26 (product owner). The critical-path code still needs human review per AGENTS.md §6.
- **Date:** 2026-12-26 (revised the same day after an adversarial security review)
- **Deciders:** Engineering, product owner
- **Plan:** [`../mobile/PLAN.md`](../mobile/PLAN.md) §3.2, §4
- **Depends on:** ADR 0015 (device keys, device proof on every mutating request, security holds)

## Context

Today a valid bearer token can move money. The agreed plan:

- Every transfer, withdrawal and security change is **approved on the phone**.
  The approval covers the exact amount, payee and payee name shown, and the
  server checks it.
- A **6-digit transaction PIN** is the fallback, with lockout after 5 wrong tries.
- Enrolling a new fingerprint or face disables biometric approval until the PIN
  is entered again.
- A retry after a timeout must never charge twice and never ask the user to
  approve twice.

The first draft let a stolen access token plus a phished PIN move money from any
machine, let the same attacker replace the approval key, and had a retry race
that could pay twice. This revision closes all three.

## Decision

### 1. Approval proofs

Every approval is bound to the enrolled phone **and** to the user:

| Method | Proof sent | When offered |
|---|---|---|
| **Biometric** (default) | Approval-key signature over the challenge message. The key unlocks only after strong biometrics. | Device has an `approval_public_key` |
| **PIN** (fallback) | PIN **plus** a device-key signature over the same message | Only when the device has no approval key, or the key was just invalidated (§4). Never as a free alternative. |

ADR 0015 §4 already requires a device-key signature on every mutating request,
so a PIN typed on another machine is useless. PIN-approved outgoing money is
capped at `PIN_ONLY_DAILY_CAP` (default ₦50,000, config), and every PIN approval
sends a push and an SMS alert.

**Key setup:**
- **iOS:** Secure Enclave key with `.biometryCurrentSet`.
- **Android:** Keystore key with `setUserAuthenticationRequired(true)`,
  `BIOMETRIC_STRONG` and `setInvalidatedByBiometricEnrollment(true)`, used
  through `BiometricPrompt` with a `CryptoObject`.
- **A cancelled or failed biometric prompt is not invalidation.** Only
  `KeyPermanentlyInvalidatedException`, or an iOS key-access error for a missing
  item, counts. A cancel simply returns to the review screen. This avoids
  re-registration loops.

### 2. Schema

```sql
CREATE TABLE approval_challenges (
    id               text PRIMARY KEY,        -- apc_<hex>
    user_id          text NOT NULL REFERENCES users (id),
    device_id        text NOT NULL REFERENCES devices (id),
    action           text NOT NULL,           -- TRANSFER | WITHDRAWAL | PASSWORD_CHANGE | PIN_CHANGE | APPROVAL_KEY | EMAIL_CHANGE | PHONE_CHANGE
    idempotency_key  text NOT NULL,           -- the key the money request will carry
    request_hash     text NOT NULL,           -- sha256 of the normalised request it approves
    message          text NOT NULL,           -- exact canonical text to sign (§3)
    nonce            text NOT NULL,
    expires_at       timestamptz NOT NULL,    -- now + APPROVAL_TTL (default 3 min)
    consumed_at      timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX approval_challenges_user_key_idx ON approval_challenges (user_id, action, idempotency_key);
CREATE INDEX approval_challenges_expires_idx ON approval_challenges (expires_at);

ALTER TABLE users ADD COLUMN pin_hash text;                         -- Argon2id; NULL = not set
ALTER TABLE users ADD COLUMN pin_failed_attempts int NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN pin_locked_at timestamptz;

-- Audit and idempotency hardening on payments (critical path; human review).
ALTER TABLE payments ADD COLUMN approval_id text REFERENCES approval_challenges (id);
ALTER TABLE payments ADD COLUMN approval_method text;               -- BIOMETRIC | PIN
ALTER TABLE payments ADD COLUMN request_hash text;
CREATE UNIQUE INDEX payments_approval_idx ON payments (approval_id) WHERE approval_id IS NOT NULL;
```

**Retention:** challenges referenced by a payment are kept as long as the
payment (financial records; `payments.approval_id` is a foreign key).
Unconsumed challenges are deleted 7 days after expiry, using the expiry index.

### 3. The challenge and the canonical message

**Request:** `POST /v1/approvals {action, idempotency_key, details}`, with ADR
0015 device proof and a rate limit of 30 an hour per user.

- The server validates `details` the way the real endpoint will, and resolves
  everything the user must see from **server-side** data:
  - **Transfer:** the recipient's user id and KYC-verified full name.
  - **Withdrawal:** the account from a prior `POST /v1/bank-accounts/resolve`,
    referenced by `resolution_id`. The bank-supplied name is stored server-side;
    the client's `account_name` is never used.
  - **Fee and total debit:** always 0 and the amount in v1, but included so fees
    cannot slip in unseen later.
- It stores `request_hash = sha256(normalised request fields)` and answers
  `{challenge_id, message, display{…}, methods, expires_at}`.
- **Idempotent:** the same `(user, action, idempotency_key)` returns the same
  live challenge. A request with the same key and different details gets
  `422 idempotency_key_reused`.

**Canonical message:** UTF-8, one field per line.
- The server refuses to build a message if any field contains a control
  character. KYC names are stored with control characters stripped.
- Length prefixes are not used, because no field can contain `\n`.

```
approve/v1
<challenge_id>
<nonce>
<action>
<user_id>
<device_id>
<idempotency_key>
<amount_kobo>
NGN
<fee_kobo>
<total_debit_kobo>
<payee_user_id, or bank_code:account_number>
<payee display: @handle, or bank name>
<payee name exactly as displayed>
```

The recipient is bound by **user id**, not handle, so a handle reassigned
mid-approval cannot redirect the money.

### 4. Verification order on a money endpoint

Every money endpoint (`POST /v1/transfers`, `POST /v1/withdrawals`) carries an
`Idempotency-Key`, `X-Approval-Id`, and `X-Approval-Signature` or
`X-Approval-Pin`. It runs in this order:

1. **Device proof** (ADR 0015 §4): the session's device signed this exact request.
2. **Idempotent replay.** The payment lookup is per user and kind (migration 0009).
   - If the stored payment's `request_hash` equals this request's, return it.
     No approval is re-checked, so a retry never prompts twice.
   - If it differs, return `422 idempotency_key_reused`.
3. **Challenge.** It must belong to this user and device, have the matching
   action and `idempotency_key`, carry a `request_hash` equal to this request's,
   and be unexpired.
   - **Already consumed** with the same key and hash means the first request is
     still running: answer `409 payment_in_progress` with `Retry-After: 2`.
     The app retries **with the same key** and never mints a new key or asks
     for a new approval until it has a final outcome (PLAN §4).
4. **Proof.**
   - **Biometric:** verify the signature against `approval_public_key`.
   - **PIN:** only when the method was offered (§1).
     - The attempt is counted **before** checking:
       `UPDATE users SET pin_failed_attempts = pin_failed_attempts + 1 WHERE id = $1 AND pin_locked_at IS NULL RETURNING pin_failed_attempts`.
       No row back means locked. If the check then fails and the count has
       reached 5, `pin_locked_at` is set and `security.pin_locked` is emitted.
     - Then Argon2id-verify, reusing `identity.VerifyPassword`; success resets
       the counter to 0.
     - The `users` row lock serialises parallel guesses, so 50 concurrent wrong
       PINs cannot all see a count of 0.
     - Argon2 work per user is rate-limited to 10 an hour.
5. **Consume and record together.** Consuming the challenge
   (`UPDATE … SET consumed_at = now() WHERE id = $1 AND consumed_at IS NULL`)
   and inserting the payment row with `approval_id`, `approval_method` and
   `request_hash` happen in **one transaction** through the existing UnitOfWork
   (ADR 0007). The unique `payments_approval_idx` makes a second payment from
   one approval impossible even if the code is wrong.
   - In practice the API handler passes the approval to `payments.Service`,
     which writes the extra columns. That is a store change on a critical path
     and needs human review. The ledger, posting rules and state machine do not
     change.

These checks live in a new `internal/approvals` package (challenges, proofs and
PIN logic), called from the API handlers. The `payments` package only stores the
audit fields and enforces their uniqueness.

**Redaction:** `X-Approval-Pin` is removed from every log line, trace attribute
and error. The request-logging middleware and the OTel HTTP instrumentation must
drop it explicitly, and a unit test asserts that it never appears.

### 5. PIN lifecycle

- **Set:** `POST /v1/me/pin {pin}`, allowed **once**, only when `pin_hash IS NULL`,
  only on a device-bound session, and only within 30 minutes of signup
  completion or enrollment completion.
  - Weak PINs are rejected: one repeated digit, straight runs, and the last 6
    digits of the phone number.
- **Change:** `PUT /v1/me/pin {new_pin}` with an approval for `PIN_CHANGE`.
- **Reset when locked or forgotten:** password, SMS code and, for users with
  balance history or tier 1 or higher, liveness. This is the same proof as a new
  device (ADR 0015 §6). Reset clears the lock and counter and alerts all channels.
- **During a security hold** (`restricted_until` or `security_hold_until` in the
  future): PIN reset and change are refused.

### 6. Replacing the approval key

After biometric invalidation, `PUT /v1/devices/{id}/approval-key {public_key}`
requires:

- an approval for action `APPROVAL_KEY`, made with the PIN plus device-key
  signature (§1), whose message includes the new public key's SHA-256;
- no active security hold.

On success:

- the old approval key is replaced;
- PIN-only limits stay in force for 24 hours (`APPROVAL_KEY_COOLDOWN`);
- push, SMS and email alerts go out with the "This wasn't me" link (ADR 0015 §6).

### 7. Which actions need approval

| Action | Approval | Blocked during a security hold |
|---|---|---|
| Transfer, withdrawal | Always | Capped (ADR 0017), not blocked |
| Password change, PIN change, email or phone change, approval-key replacement | Always | Yes |
| Top-up | No: money moves in, and Paystack's checkout authenticates the card | No |
| Reads, logout, logout-all | Never | No |

### 8. Tier 0 and liveness

PLAN §2 says Tier 0 accounts cannot receive money, which supersedes ADR 0009's
"unverified users can receive P2P"; ADR 0017 implements it. In addition:

- every KYC tier upgrade runs Smile ID **Biometric KYC**, which matches the
  selfie against the **BVN or NIN photo**. An attacker's own face can never
  become the reference.
- a tier upgrade within 7 days of a device enrollment is queued for manual review.

## Consequences

**Positive**

- Money moves only with something from the enrolled phone's hardware, plus
  biometrics or the PIN. Stolen tokens, phished PINs and phished passwords are
  each insufficient alone or together from another machine.
- The approval is tied to what executes: amount, recipient user id, resolved
  name, fee, total and idempotency key.
- No double payment: replays compare request hashes, an in-flight retry gets
  `409 payment_in_progress` rather than a fresh approval, and the database
  forbids two payments per approval.
- No new dependency, and no change to the ledger, posting rules or state machine.

**Negative / costs**

- An extra round trip per payment (`POST /v1/approvals`). The review screen
  prefetches it.
- `payments` gains three columns and a unique index. This is a critical-path
  schema change and needs human review.
- PIN-only users, on phones without strong biometrics, live with a lower daily
  cap.
- Until attestation is enforced (ADR 0015 §8), a rooted phone's "hardware" keys
  may be software. Liveness, SMS codes and limits remain the backstop.

## Alternatives considered

- **Signing the HTTP body:** rejected. JSON canonicalisation is fragile, and the
  user would be approving bytes rather than the resolved payee.
- **PIN as an equal alternative to biometrics:** this was the first draft.
  Rejected: it let token plus PIN bypass the biometric key.
- **Consuming the challenge before the payment, in a separate step:** this was
  the first draft. Rejected: a timeout retry saw "consumed" with no payment yet,
  and a client that then minted a new key would pay twice.
- **Approval checks inside `payments.Service`:** rejected. Authentication logic
  stays out of the money path; `payments` only records and enforces uniqueness.

## Resolved questions (accepted 2026-12-26)

1. No dual-factor (biometric plus PIN) threshold for withdrawals in v1;
   revisit with beta fraud data.
2. `PIN_ONLY_DAILY_CAP` defaults to ₦50,000.
3. Challenges live 3 minutes.
4. A PIN lockout does not block biometric approvals; it alerts the user.

## References

- [`../mobile/PLAN.md`](../mobile/PLAN.md)
- [`../research/mobile-security.md`](../research/mobile-security.md)
- ADR 0006 and migration 0009 (idempotency), ADR 0007 (UnitOfWork), ADR 0009 (Gate), ADR 0015, ADR 0017
