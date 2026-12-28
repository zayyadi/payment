-- 0014_approvals_and_pin.sql — signed payment approval and the transaction PIN
-- (ADR 0016).
--
-- An approval challenge is the exact text a phone signs to approve one action.
-- It is consumed in the same transaction as the payment (or security change) it
-- approves, and payments_approval_idx makes a second payment from one approval
-- impossible even if the application code is wrong.
--
-- devices.approval_key_set_at is set when an approval key is replaced after
-- enrollment; PIN-only limits stay in force for 24 hours from then (ADR 0016 §6).
--
-- Additive only: existing payments keep NULL approval columns, and no ledger
-- table is touched. The payments index is a plain CREATE INDEX because the table
-- is still small pre-launch (see 0009).
--
-- Retention: challenges referenced by a payment live as long as the payment
-- (financial records). Unconsumed challenges are deleted by a janitor 7 days
-- after expiry (approval_challenges_expires_idx).

BEGIN;

CREATE TABLE approval_challenges (
    id               text PRIMARY KEY,
    user_id          text NOT NULL REFERENCES users (id),
    device_id        text NOT NULL REFERENCES devices (id),
    action           text NOT NULL CHECK (action IN ('TRANSFER', 'WITHDRAWAL', 'PASSWORD_CHANGE',
                         'PIN_CHANGE', 'APPROVAL_KEY', 'EMAIL_CHANGE', 'PHONE_CHANGE')),
    idempotency_key  text NOT NULL,
    request_hash     text NOT NULL,
    message          text NOT NULL,
    nonce            text NOT NULL,
    expires_at       timestamptz NOT NULL,
    consumed_at      timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX approval_challenges_user_key_idx ON approval_challenges (user_id, action, idempotency_key);
CREATE INDEX approval_challenges_expires_idx ON approval_challenges (expires_at) WHERE consumed_at IS NULL;

ALTER TABLE users ADD COLUMN pin_hash text;
ALTER TABLE users ADD COLUMN pin_failed_attempts int NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN pin_locked_at timestamptz;

ALTER TABLE devices ADD COLUMN approval_key_set_at timestamptz;

ALTER TABLE payments ADD COLUMN approval_id text REFERENCES approval_challenges (id);
ALTER TABLE payments ADD COLUMN approval_method text CHECK (approval_method IN ('BIOMETRIC', 'PIN'));
ALTER TABLE payments ADD COLUMN request_hash text;
CREATE UNIQUE INDEX payments_approval_idx ON payments (approval_id) WHERE approval_id IS NOT NULL;

COMMIT;
