-- 0007_outbox_claim.sql — persist an in-progress claim so concurrent pollers
-- cannot re-claim the same event between Claim and MarkDelivered/MarkFailed.
--
-- A claimed event is reclaimed only after the visibility timeout, so a poller
-- that crashes mid-delivery does not strand the event forever.

BEGIN;

ALTER TABLE outbox_events ADD COLUMN claimed_at timestamptz;

CREATE INDEX outbox_events_claimed_idx
    ON outbox_events (claimed_at)
    WHERE delivered_at IS NULL AND dead_lettered_at IS NULL;

COMMIT;