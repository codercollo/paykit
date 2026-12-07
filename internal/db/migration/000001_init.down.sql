DROP TABLE IF EXISTS mismatches;
DROP TABLE IF EXISTS outbox;
DROP TABLE IF EXISTS payouts;
DROP TABLE IF EXISTS wallets;

DROP TRIGGER IF EXISTS trg_ledger_entries_balanced ON ledger_entries;
DROP FUNCTION IF EXISTS verify_ledger_txn_balanced();
DROP TRIGGER IF EXISTS trg_ledger_entries_immutable ON ledger_entries;
DROP FUNCTION IF EXISTS prevent_ledger_entry_mutation();

DROP TABLE IF EXISTS ledger_entries;
DROP TABLE IF EXISTS ledger_txns;
DROP TABLE IF EXISTS ledger_accounts;
DROP TABLE IF EXISTS webhook_events;
DROP TABLE IF EXISTS idempotency_keys;
DROP TABLE IF EXISTS order_events;
DROP TABLE IF EXISTS payment_orders;
DROP TABLE IF EXISTS payment_events;

DROP TYPE IF EXISTS ledger_direction;
DROP TYPE IF EXISTS payment_order_status;