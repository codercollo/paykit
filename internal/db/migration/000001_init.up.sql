CREATE TYPE payment_order_status AS ENUM (
    'NOT_STARTED',
    'EXECUTING',
    'PENDING',
    'SUCCESS',
    'FAILED'
);

CREATE TYPE ledger_direction AS ENUM (
    'D',
    'C'
);

CREATE TABLE payment_events (
    checkout_id     TEXT PRIMARY KEY,
    buyer_id        TEXT NOT NULL,
    redirect_url    TEXT NOT NULL,
    is_payment_done BOOLEAN NOT NULL DEFAULT FALSE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE payment_orders (
    payment_order_id TEXT PRIMARY KEY,
    checkout_id      TEXT NOT NULL REFERENCES payment_events(checkout_id),
    seller_account   TEXT NOT NULL,
    amount_minor     BIGINT NOT NULL CHECK (amount_minor > 0),
    currency         CHAR(3) NOT NULL,
    status           payment_order_status NOT NULL DEFAULT 'NOT_STARTED',
    psp              TEXT,
    psp_token        TEXT,
    failure_code     TEXT,
    wallet_updated   BOOLEAN NOT NULL DEFAULT FALSE,
    ledger_updated   BOOLEAN NOT NULL DEFAULT FALSE,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_payment_orders_checkout_id ON payment_orders(checkout_id);
CREATE INDEX idx_orders_stuck ON payment_orders(status, updated_at);
CREATE UNIQUE INDEX idx_payment_orders_psp_token ON payment_orders(psp, psp_token) WHERE psp_token IS NOT NULL;

CREATE TABLE order_events (
    id               BIGSERIAL PRIMARY KEY,
    payment_order_id TEXT NOT NULL REFERENCES payment_orders(payment_order_id),
    from_status      payment_order_status,
    to_status        payment_order_status NOT NULL,
    source           TEXT NOT NULL,
    detail           JSONB,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE idempotency_keys (
    scope         TEXT NOT NULL,
    key           TEXT NOT NULL,
    request_hash  BYTEA NOT NULL,
    status        TEXT NOT NULL CHECK (status IN ('IN_PROGRESS', 'COMPLETED')),
    response_code INT,
    response_body JSONB,
    expires_at    TIMESTAMPTZ NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope, key)
);

CREATE TABLE webhook_events (
    psp          TEXT NOT NULL,
    psp_event_id TEXT NOT NULL,
    payload      JSONB NOT NULL,
    received_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    processed_at TIMESTAMPTZ,
    PRIMARY KEY (psp, psp_event_id)
);

CREATE TABLE ledger_accounts (
    account_id TEXT PRIMARY KEY,
    type       TEXT NOT NULL CHECK (type IN ('asset', 'liability', 'revenue', 'external')),
    currency   CHAR(3) NOT NULL
);

CREATE TABLE ledger_txns (
    id          BIGSERIAL PRIMARY KEY,
    source_type TEXT NOT NULL,
    source_id   TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_ledger_source UNIQUE (source_type, source_id)
);

CREATE TABLE ledger_entries (
    id           BIGSERIAL PRIMARY KEY,
    txn_id       BIGINT NOT NULL REFERENCES ledger_txns(id),
    account_id   TEXT NOT NULL REFERENCES ledger_accounts(account_id),
    direction    ledger_direction NOT NULL,
    amount_minor BIGINT NOT NULL CHECK (amount_minor > 0),
    currency     CHAR(3) NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_ledger_entries_txn_id ON ledger_entries(txn_id);

CREATE OR REPLACE FUNCTION prevent_ledger_entry_mutation()
RETURNS TRIGGER LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'ledger_entries are immutable'; END; $$;

CREATE TRIGGER trg_ledger_entries_immutable
BEFORE UPDATE OR DELETE ON ledger_entries
FOR EACH ROW EXECUTE FUNCTION prevent_ledger_entry_mutation();

CREATE OR REPLACE FUNCTION verify_ledger_txn_balanced()
RETURNS TRIGGER LANGUAGE plpgsql AS $$ DECLARE v_txn_id BIGINT; v_imbalanced_count INT; BEGIN v_txn_id := COALESCE(NEW.txn_id, OLD.txn_id);      SELECT COUNT(*) INTO v_imbalanced_count FROM ( SELECT currency, SUM(CASE WHEN direction = 'D' THEN amount_minor ELSE 0 END) AS debits, SUM(CASE WHEN direction = 'C' THEN amount_minor ELSE 0 END) AS credits FROM ledger_entries WHERE txn_id = v_txn_id GROUP BY currency HAVING SUM(CASE WHEN direction = 'D' THEN amount_minor ELSE 0 END) <> SUM(CASE WHEN direction = 'C' THEN amount_minor ELSE 0 END) ) bad;      IF v_imbalanced_count > 0 THEN RAISE EXCEPTION 'ledger transaction \% is unbalanced', v_txn_id; END IF;      RETURN NULL; END; $$;

CREATE CONSTRAINT TRIGGER trg_ledger_entries_balanced
AFTER INSERT OR UPDATE OR DELETE ON ledger_entries
DEFERRABLE INITIALLY DEFERRED
FOR EACH ROW EXECUTE FUNCTION verify_ledger_txn_balanced();

CREATE TABLE wallets (
    seller_account  TEXT NOT NULL,
    currency        CHAR(3) NOT NULL,
    available_minor BIGINT NOT NULL DEFAULT 0 CHECK (available_minor >= 0),
    reserved_minor  BIGINT NOT NULL DEFAULT 0 CHECK (reserved_minor >= 0),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (seller_account, currency)
);

CREATE TABLE payouts (
    payout_id      TEXT PRIMARY KEY,
    seller_account TEXT NOT NULL,
    amount_minor   BIGINT NOT NULL CHECK (amount_minor > 0),
    currency       CHAR(3) NOT NULL,
    status         TEXT NOT NULL CHECK (status IN ('REQUESTED', 'RESERVED', 'EXECUTING', 'SUCCESS', 'FAILED')),
    provider_ref   TEXT,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE outbox (
    id            BIGSERIAL PRIMARY KEY,
    topic         TEXT NOT NULL,
    key           TEXT NOT NULL,
    payload       JSONB NOT NULL,
    dispatched_at TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_outbox_undispatched ON outbox(id) WHERE dispatched_at IS NULL;

CREATE TABLE mismatches (
    id               BIGSERIAL PRIMARY KEY,
    business_date    DATE NOT NULL,
    payment_order_id TEXT REFERENCES payment_orders(payment_order_id),
    kind             TEXT NOT NULL CHECK (kind IN ('STATUS_DIFF', 'AMOUNT_DIFF', 'MISSING_INTERNAL', 'MISSING_EXTERNAL', 'LEDGER_WALLET_DIFF')),
    category         TEXT NOT NULL CHECK (category IN ('AUTO', 'MANUAL', 'UNKNOWN')),
    state            TEXT NOT NULL DEFAULT 'OPEN' CHECK (state IN ('OPEN', 'ADJUSTED', 'IN_REVIEW', 'RESOLVED')),
    detail           JSONB NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);