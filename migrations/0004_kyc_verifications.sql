-- 0004_kyc_verifications.sql — audit trail of KYC document checks.
--
-- We deliberately do NOT store the raw BVN/NIN: only the last four digits are
-- kept, alongside the provider reference, outcome and the tier granted. This
-- keeps sensitive identifiers out of the database (AGENTS.md §4.4 / §9).

BEGIN;

CREATE TABLE kyc_verifications (
    id           text PRIMARY KEY,
    user_id      text NOT NULL REFERENCES users (id),
    id_type      text NOT NULL,          -- BVN | NIN
    id_last4     text NOT NULL,
    provider     text NOT NULL,          -- smileid | fake
    provider_ref text,
    status       text NOT NULL,          -- VERIFIED | REJECTED
    tier         smallint NOT NULL,
    reason       text,
    created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX kyc_verifications_user_idx ON kyc_verifications (user_id, created_at DESC);

COMMIT;