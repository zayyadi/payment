-- 0015_webhook_deliveries.sql — webhook replay dedupe (ROADMAP §4.5).
--
-- HMAC proves a webhook came from Paystack, but a captured request can be
-- replayed. Each delivered event id is claimed here before it is processed, so
-- an exact replay is acknowledged and ignored. A failed resolve releases the
-- claim so Paystack's retry is processed.
--
-- Retention: 7 days by default (WEBHOOK_DEDUPE_RETENTION), removed by a janitor.
-- Rows hold only the derived event id and timestamps, never raw payloads or PII.

BEGIN;

CREATE TABLE webhook_deliveries (
    event_id   text PRIMARY KEY,
    provider   text NOT NULL DEFAULT 'paystack',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX webhook_deliveries_created_idx ON webhook_deliveries (created_at);

COMMIT;
