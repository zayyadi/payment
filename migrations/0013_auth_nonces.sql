-- 0013_auth_nonces.sql — single-use server nonces for device login, refresh and
-- enrollment steps (ADR 0015 §4–§6).
--
-- A nonce is issued by GET /v1/auth/nonce, lives 60 seconds and is consumed by
-- the first signed request that presents it, so a captured signature cannot be
-- replayed and the phone's clock does not matter. Only a SHA-256 of the nonce
-- is stored.
--
-- device_enrollments.cancelled_at records an enrollment ended by repeated
-- liveness failures, distinct from completion.
--
-- Retention: nonces are deleted by a janitor once expired (auth_nonces_expires_idx).

BEGIN;

CREATE TABLE auth_nonces (
    nonce_hash  text PRIMARY KEY,
    expires_at  timestamptz NOT NULL,
    consumed_at timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX auth_nonces_expires_idx ON auth_nonces (expires_at);

ALTER TABLE device_enrollments ADD COLUMN cancelled_at timestamptz;
-- The /dev/liveness queue: enrollments waiting for a liveness decision.
CREATE INDEX device_enrollments_open_idx ON device_enrollments (created_at)
    WHERE completed_at IS NULL AND cancelled_at IS NULL;

COMMIT;
