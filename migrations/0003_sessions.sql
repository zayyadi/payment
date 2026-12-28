-- 0003_sessions.sql — server-side sessions for bearer-token authentication.
--
-- A session token is a random 256-bit value handed to the client; only its
-- SHA-256 hash is stored, so a database leak does not expose usable tokens.
-- Sessions are revoked by stamping revoked_at and expire at expires_at.

BEGIN;

CREATE TABLE sessions (
    id          text PRIMARY KEY,
    user_id     text NOT NULL REFERENCES users (id),
    token_hash  text NOT NULL UNIQUE,
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL,
    revoked_at  timestamptz
);

CREATE INDEX sessions_user_idx ON sessions (user_id);
CREATE INDEX sessions_expires_idx ON sessions (expires_at);

COMMIT;
