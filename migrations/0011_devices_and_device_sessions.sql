-- 0011_devices_and_device_sessions.sql — device binding, rotating refresh
-- tokens and SMS one-time codes (ADR 0015).
--
-- Additive only: existing flows keep working. Making email optional and unique
-- only once verified (ADR 0015 §3) is deliberately NOT here: the identity store
-- still relies on users_email_key, and that change ships with the migration
-- that retires POST /v1/auth/register and unverified-email login.
--
-- Retention:
--   devices, device_enrollments, refresh_tokens: 13 months after they end
--     (fraud evidence), then deleted by a cleanup job.
--   otp_challenges: 24 hours after expiry (otp_challenges_expires_idx).

BEGIN;

ALTER TABLE users ADD COLUMN phone_verified_at   timestamptz;
ALTER TABLE users ADD COLUMN email_verified_at   timestamptz;
ALTER TABLE users ADD COLUMN security_hold_until timestamptz;

CREATE TABLE devices (
    id                  text PRIMARY KEY,
    user_id             text NOT NULL REFERENCES users (id),
    public_key          text NOT NULL,
    approval_public_key text,
    platform            text NOT NULL CHECK (platform IN ('ANDROID', 'IOS')),
    model               text NOT NULL DEFAULT '',
    status              text NOT NULL CHECK (status IN ('PENDING', 'ACTIVE', 'REVOKED')),
    attestation         text NOT NULL DEFAULT 'UNVERIFIED'
                        CHECK (attestation IN ('UNVERIFIED', 'PASSED', 'FAILED', 'UNSUPPORTED')),
    attestation_detail  jsonb,
    restricted_until    timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    activated_at        timestamptz,
    revoked_at          timestamptz,
    last_seen_at        timestamptz
);
-- One active device per account, enforced by the database (ADR 0015 §3).
CREATE UNIQUE INDEX devices_one_active_per_user ON devices (user_id) WHERE status = 'ACTIVE';
CREATE INDEX devices_user_idx ON devices (user_id, created_at DESC);

CREATE TABLE device_enrollments (
    id                text PRIMARY KEY,
    user_id           text NOT NULL REFERENCES users (id),
    device_id         text NOT NULL REFERENCES devices (id),
    otp_id            text NOT NULL,
    otp_done_at       timestamptz,
    liveness_required boolean NOT NULL,
    liveness_done_at  timestamptz,
    liveness_failures int NOT NULL DEFAULT 0,
    expires_at        timestamptz NOT NULL,
    completed_at      timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX device_enrollments_user_idx ON device_enrollments (user_id, created_at DESC);

CREATE TABLE refresh_tokens (
    id           text PRIMARY KEY,
    family_id    text NOT NULL,
    user_id      text NOT NULL REFERENCES users (id),
    device_id    text NOT NULL REFERENCES devices (id),
    token_hash   text NOT NULL UNIQUE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    used_at      timestamptz,
    successor_id text,
    revoked_at   timestamptz
);
CREATE INDEX refresh_tokens_family_idx  ON refresh_tokens (family_id);
CREATE INDEX refresh_tokens_user_idx    ON refresh_tokens (user_id);
CREATE INDEX refresh_tokens_expires_idx ON refresh_tokens (expires_at);

CREATE TABLE otp_challenges (
    id            text PRIMARY KEY,
    purpose       text NOT NULL CHECK (purpose IN ('SIGNUP', 'DEVICE_ENROLL', 'PIN_RESET', 'PASSWORD_RESET')),
    user_id       text REFERENCES users (id),
    enrollment_id text REFERENCES device_enrollments (id),
    phone         text NOT NULL,
    code_hmac     text NOT NULL,
    attempts      int  NOT NULL DEFAULT 0,
    expires_at    timestamptz NOT NULL,
    consumed_at   timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX otp_challenges_phone_idx   ON otp_challenges (phone, created_at DESC);
CREATE INDEX otp_challenges_created_idx ON otp_challenges (created_at);
CREATE INDEX otp_challenges_expires_idx ON otp_challenges (expires_at);

ALTER TABLE sessions ADD COLUMN device_id text REFERENCES devices (id);
ALTER TABLE sessions ADD COLUMN family_id text;
ALTER TABLE sessions ADD COLUMN kind text NOT NULL DEFAULT 'LEGACY'
    CHECK (kind IN ('LEGACY', 'DEVICE', 'ADMIN_CONSOLE'));
CREATE INDEX sessions_family_idx ON sessions (family_id);

COMMIT;
