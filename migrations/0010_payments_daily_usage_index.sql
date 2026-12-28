-- 0010_payments_daily_usage_index.sql — speed up the KYC daily-limit query.
--
-- DailyUsage sums a user's payments for today (user_id + created_at). Without
-- this index that is a growing sequential scan on every money request.

BEGIN;

CREATE INDEX IF NOT EXISTS payments_user_created_idx
    ON payments (user_id, created_at);

COMMIT;