-- 0012_users_email_optional.sql — email becomes optional at signup (ADR 0015 §6).
--
-- Phone-first signup creates users without an email. The column becomes
-- nullable, and uniqueness moves from the column constraint to a partial
-- unique index on lower(email) over non-NULL emails. The index keeps the name
-- users_email_key so the identity store's unique-violation mapping
-- (email_taken) keeps working unchanged.
--
-- A later migration narrows uniqueness to verified emails only, when
-- POST /v1/auth/register and unverified-email login are retired (ADR 0015 §3).
--
-- Retention: unchanged.

BEGIN;

ALTER TABLE users ALTER COLUMN email DROP NOT NULL;
ALTER TABLE users DROP CONSTRAINT users_email_key;
CREATE UNIQUE INDEX users_email_key ON users (lower(email)) WHERE email IS NOT NULL;

COMMIT;
