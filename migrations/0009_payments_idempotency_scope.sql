-- 0009_payments_idempotency_scope.sql — scope payment idempotency keys to
-- (user, kind) instead of making them globally unique.
--
-- With a global index, a key reused by a second user (or by the same user on a
-- different endpoint) matched the first payment: the lookup returned someone
-- else's payment and the second request silently never ran. Keys are
-- client-chosen, so they must only be unique within the caller's own requests.
--
-- The new index is strictly weaker than the old one (any rows unique on
-- idempotency_key are also unique on (user_id, kind, idempotency_key)), so it
-- builds without conflicts on existing data. It is a plain CREATE INDEX inside
-- the transaction: the payments table is still small pre-launch. On a large
-- table this would need CREATE INDEX CONCURRENTLY in its own migration.
--
-- Deploy note: code from before this migration uses ON CONFLICT
-- (idempotency_key) and fails once the old index is gone. Apply this migration
-- and the matching code in the same release, with no old instances still
-- serving writes.
--
-- Retention: unchanged; payment rows are kept indefinitely (financial records).

BEGIN;

CREATE UNIQUE INDEX payments_user_kind_idempotency_idx
    ON payments (user_id, kind, idempotency_key)
    WHERE idempotency_key IS NOT NULL;

DROP INDEX payments_idempotency_idx;

COMMIT;
