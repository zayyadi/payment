-- 0005_outbox_dead_letter.sql — stop retrying an event after N attempts.
--
-- A poller that keeps failing to deliver an event would otherwise retry forever.
-- MarkFailed stamps dead_lettered_at once attempts reach the configured maximum;
-- Claim ignores dead-lettered rows so an operator can inspect and replay them.

BEGIN;

ALTER TABLE outbox_events ADD COLUMN dead_lettered_at timestamptz;

CREATE INDEX outbox_events_dead_lettered_idx
    ON outbox_events (dead_lettered_at)
    WHERE dead_lettered_at IS NOT NULL;

COMMIT;