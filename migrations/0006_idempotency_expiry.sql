-- 0006_idempotency_expiry.sql — support periodic cleanup of expired keys.
--
-- The idempotency store deletes rows whose expires_at has passed; without this
-- index that scan is a full table scan once the table grows.

BEGIN;

CREATE INDEX idempotency_keys_expires_idx ON idempotency_keys (expires_at);

COMMIT;