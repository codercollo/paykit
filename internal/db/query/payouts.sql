-- name: CreatePayout :one
INSERT INTO payouts (
    payout_id,
    seller_account,
    amount_minor,
    currency,
    status
) VALUES (
    $1, $2, $3, $4, 'RESERVED'
)
ON CONFLICT (payout_id) DO NOTHING
RETURNING payout_id, seller_account, amount_minor, currency, status, provider_ref, created_at;

-- name: GetPayout :one
SELECT payout_id, seller_account, amount_minor, currency, status, provider_ref, created_at
FROM payouts
WHERE payout_id = $1;

-- name: SetPayoutStatus :one
UPDATE payouts
SET status = sqlc.arg(to_status),
    provider_ref = COALESCE(sqlc.narg(provider_ref), provider_ref)
WHERE payout_id = sqlc.arg(payout_id)
  AND status = sqlc.arg(from_status)
RETURNING payout_id, seller_account, amount_minor, currency, status, provider_ref, created_at;

-- name: GetWallet :one
SELECT seller_account, currency, available_minor, reserved_minor, updated_at
FROM wallets
WHERE seller_account = $1 AND currency = $2;