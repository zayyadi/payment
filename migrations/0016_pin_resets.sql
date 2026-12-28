-- 0016_pin_resets.sql — resetting a locked or forgotten transaction PIN
-- (ADR 0016 §5).
--
-- A reset is started with the password on the account's phone, then needs an SMS
-- code and a liveness check before the new PIN is accepted. A user has at most
-- one open reset; starting another cancels it, carrying liveness_failures over
-- so that restarting does not buy more tries.
--
-- Additive only: no existing table is changed.
--
-- Retention: 13 months after they end (fraud evidence), like device_enrollments.

BEGIN;

CREATE TABLE pin_resets (
    id                text PRIMARY KEY,
    user_id           text NOT NULL REFERENCES users (id),
    device_id         text NOT NULL REFERENCES devices (id),
    otp_id            text NOT NULL,
    otp_done_at       timestamptz,
    liveness_done_at  timestamptz,
    liveness_failures int NOT NULL DEFAULT 0,
    expires_at        timestamptz NOT NULL,
    completed_at      timestamptz,
    cancelled_at      timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX pin_resets_user_idx ON pin_resets (user_id, created_at DESC);
CREATE UNIQUE INDEX pin_resets_one_open_idx ON pin_resets (user_id)
    WHERE completed_at IS NULL AND cancelled_at IS NULL;

COMMIT;
