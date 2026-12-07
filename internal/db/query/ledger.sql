-- name: UpsertLedgerAccount :one
INSERT INTO ledger_accounts (
    account_id,
    type,
    currency
) VALUES (
    $1, $2, $3
)
ON CONFLICT (account_id) DO UPDATE
SET type = EXCLUDED.type
RETURNING account_id, type, currency;

-- name: GetLedgerAccount :one
SELECT account_id, type, currency
FROM ledger_accounts
WHERE account_id = $1;

-- name: CreateLedgerTxn :one
INSERT INTO ledger_txns (
    source_type,
    source_id
) VALUES (
    $1, $2
)
ON CONFLICT (source_type, source_id) DO NOTHING
RETURNING id, source_type, source_id, created_at;

-- name: GetLedgerTxnBySource :one
SELECT id, source_type, source_id, created_at
FROM ledger_txns
WHERE source_type = $1 AND source_id = $2;

-- name: CreateLedgerEntry :one
INSERT INTO ledger_entries (
    txn_id,
    account_id,
    direction,
    amount_minor,
    currency
) VALUES (
    $1, $2, $3, $4, $5
)
RETURNING id, txn_id, account_id, direction, amount_minor, currency, created_at;

-- name: ListLedgerEntriesByTxn :many
SELECT id, txn_id, account_id, direction, amount_minor, currency, created_at
FROM ledger_entries
WHERE txn_id = $1
ORDER BY id ASC;

-- name: UpsertWallet :one
INSERT INTO wallets (
    seller_account,
    currency,
    available_minor,
    reserved_minor
) VALUES (
    $1, $2, 0, 0
)
ON CONFLICT (seller_account, currency) DO UPDATE
SET updated_at = wallets.updated_at
RETURNING seller_account, currency, available_minor, reserved_minor, updated_at;

-- name: GetWalletForUpdate :one
SELECT seller_account, currency, available_minor, reserved_minor, updated_at
FROM wallets
WHERE seller_account = $1 AND currency = $2
FOR UPDATE;

-- name: CreditWalletAvailable :one
UPDATE wallets
SET available_minor = available_minor + $3,
    updated_at = NOW()
WHERE seller_account = $1 AND currency = $2
RETURNING seller_account, currency, available_minor, reserved_minor, updated_at;

-- name: ReserveWalletFunds :one
UPDATE wallets
SET available_minor = available_minor - $3,
    reserved_minor = reserved_minor + $3,
    updated_at = NOW()
WHERE seller_account = $1
  AND currency = $2
  AND available_minor >= $3
RETURNING seller_account, currency, available_minor, reserved_minor, updated_at;

-- name: SettleWalletReserved :one
UPDATE wallets
SET reserved_minor = reserved_minor - $3,
    updated_at = NOW()
WHERE seller_account = $1
  AND currency = $2
  AND reserved_minor >= $3
RETURNING seller_account, currency, available_minor, reserved_minor, updated_at;

-- name: ReleaseWalletReserved :one
UPDATE wallets
SET available_minor = available_minor + $3,
    reserved_minor = reserved_minor - $3,
    updated_at = NOW()
WHERE seller_account = $1
  AND currency = $2
  AND reserved_minor >= $3
RETURNING seller_account, currency, available_minor, reserved_minor, updated_at;