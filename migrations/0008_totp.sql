-- 0008_totp.sql — admin 2-factor (TOTP) state on users.
--
-- totp_secret is the base32 shared secret; totp_enabled becomes true after the
-- admin confirms a valid code. Never return the secret from normal API responses.

BEGIN;

ALTER TABLE users ADD COLUMN totp_secret text NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN totp_enabled boolean NOT NULL DEFAULT false;

COMMIT;