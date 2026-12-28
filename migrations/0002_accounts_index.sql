-- 0002_accounts_index.sql — support the idempotent SQL account resolver.
-- The resolver relies on ON CONFLICT (owner_type, owner_id, code), so this
-- unique index must exist for account creation to be race-safe.

BEGIN;

CREATE UNIQUE INDEX IF NOT EXISTS ledger_accounts_owner_code_idx
    ON ledger_accounts (owner_type, owner_id, code);

COMMIT;
