-- 0001_init.sql — core schema for the NGN wallet & P2P payments platform.
-- Money is stored as integer minor units (kobo): ₦1 = 100.

BEGIN;

-- ---------------------------------------------------------------------------
-- Identity
-- ---------------------------------------------------------------------------
CREATE TABLE users (
    id             text PRIMARY KEY,
    handle         text NOT NULL UNIQUE,
    email          text NOT NULL UNIQUE,
    phone          text NOT NULL UNIQUE,
    password_hash  text NOT NULL,               -- Argon2id
    kyc_tier       smallint NOT NULL DEFAULT 0, -- 0 unverified, 1..3
    kyc_status     text NOT NULL DEFAULT 'PENDING',
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE wallets (
    id          text PRIMARY KEY,
    user_id     text NOT NULL REFERENCES users (id),
    currency    char(3) NOT NULL DEFAULT 'NGN',
    status      text NOT NULL DEFAULT 'ACTIVE', -- ACTIVE | FROZEN | CLOSED
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, currency)
);

-- ---------------------------------------------------------------------------
-- Double-entry ledger (append-only)
-- ---------------------------------------------------------------------------
CREATE TABLE ledger_accounts (
    id          text PRIMARY KEY,
    owner_type  text NOT NULL,              -- user | system
    owner_id    text,
    code        text NOT NULL,              -- e.g. USER_WALLET, PSP_SETTLEMENT
    currency    char(3) NOT NULL DEFAULT 'NGN',
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE ledger_transactions (
    id           text PRIMARY KEY,
    reference    text NOT NULL,
    reversal_of  text REFERENCES ledger_transactions (id),
    description  text,
    created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE ledger_entries (
    id              bigserial PRIMARY KEY,
    transaction_id  text NOT NULL REFERENCES ledger_transactions (id),
    account_id      text NOT NULL REFERENCES ledger_accounts (id),
    direction       text NOT NULL CHECK (direction IN ('debit', 'credit')),
    amount          bigint NOT NULL CHECK (amount > 0),
    currency        char(3) NOT NULL DEFAULT 'NGN',
    created_at      timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX ledger_entries_account_idx ON ledger_entries (account_id, id);
CREATE INDEX ledger_entries_txn_idx     ON ledger_entries (transaction_id);

-- ---------------------------------------------------------------------------
-- Payments (state machine)
-- ---------------------------------------------------------------------------
CREATE TABLE payments (
    id                  text PRIMARY KEY,
    kind                text NOT NULL,   -- TOPUP | TRANSFER | WITHDRAWAL | REFUND
    state               text NOT NULL,   -- INITIATED | PENDING | AWAITING_CONFIRMATION | SUCCEEDED | FAILED | REVERSED
    user_id             text NOT NULL REFERENCES users (id),
    counterparty_user_id text,
    amount              bigint NOT NULL CHECK (amount > 0),
    currency            char(3) NOT NULL DEFAULT 'NGN',
    reference           text NOT NULL UNIQUE,
    provider_ref        text,
    failure_reason      text,
    reversal_of         text REFERENCES payments (id),
    idempotency_key     text,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX payments_idempotency_idx
    ON payments (idempotency_key)
    WHERE idempotency_key IS NOT NULL;
CREATE INDEX payments_state_idx ON payments (state);

-- ---------------------------------------------------------------------------
-- Idempotency
-- ---------------------------------------------------------------------------
CREATE TABLE idempotency_keys (
    key           text PRIMARY KEY,
    request_hash  text NOT NULL,
    response_code int NOT NULL,
    response_body jsonb NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    expires_at    timestamptz NOT NULL
);

-- ---------------------------------------------------------------------------
-- Transactional outbox
-- ---------------------------------------------------------------------------
CREATE TABLE outbox_events (
    id             text PRIMARY KEY,
    topic          text NOT NULL,
    aggregate_type text NOT NULL,
    aggregate_id   text NOT NULL,
    payload        jsonb NOT NULL,
    attempts       int NOT NULL DEFAULT 0,
    available_at   timestamptz NOT NULL DEFAULT now(),
    delivered_at   timestamptz,
    last_error     text,
    created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX outbox_events_pending_idx
    ON outbox_events (available_at)
    WHERE delivered_at IS NULL;

-- ---------------------------------------------------------------------------
-- Notifications
-- ---------------------------------------------------------------------------
CREATE TABLE notification_preferences (
    user_id    text PRIMARY KEY REFERENCES users (id),
    email      boolean NOT NULL DEFAULT true,
    sms        boolean NOT NULL DEFAULT true,
    quiet_from smallint,  -- hour 0..23, WAT
    quiet_to   smallint
);

CREATE TABLE notifications (
    id            text PRIMARY KEY,
    user_id       text NOT NULL REFERENCES users (id),
    channel       text NOT NULL,   -- email | sms
    template      text NOT NULL,
    dedupe_key    text NOT NULL,
    status        text NOT NULL DEFAULT 'PENDING',
    provider_ref  text,
    error         text,
    sent_at       timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (dedupe_key)
);

-- ---------------------------------------------------------------------------
-- Triggers (cron + event rules)
-- ---------------------------------------------------------------------------
CREATE TABLE triggers (
    id          text PRIMARY KEY,
    kind        text NOT NULL,   -- cron | event
    name        text NOT NULL,
    user_id     text REFERENCES users (id),
    config      jsonb NOT NULL,
    enabled     boolean NOT NULL DEFAULT true,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE trigger_runs (
    id          text PRIMARY KEY,
    trigger_id  text NOT NULL REFERENCES triggers (id),
    fired_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (trigger_id, fired_at)
);

-- ---------------------------------------------------------------------------
-- Reconciliation
-- ---------------------------------------------------------------------------
CREATE TABLE recon_exceptions (
    id              text PRIMARY KEY,
    business_date   date NOT NULL,
    kind            text NOT NULL,   -- MISSING_IN_LEDGER | MISSING_IN_SETTLEMENT | AMOUNT_MISMATCH | STATUS_MISMATCH
    reference       text,
    expected_amount bigint,
    actual_amount   bigint,
    detail          jsonb,
    status          text NOT NULL DEFAULT 'OPEN',  -- OPEN | RESOLVED
    created_at      timestamptz NOT NULL DEFAULT now()
);

-- ---------------------------------------------------------------------------
-- Audit log (append-only, hash-chained)
-- ---------------------------------------------------------------------------
CREATE TABLE audit_log (
    id          bigserial PRIMARY KEY,
    actor       text NOT NULL,
    action      text NOT NULL,
    reason      text,
    target      text,
    detail      jsonb,
    prev_hash   text,
    hash        text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);

COMMIT;
