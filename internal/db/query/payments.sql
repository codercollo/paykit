-- name: CreatePaymentEvent :one
INSERT INTO payment_events (
    checkout_id,
    buyer_id,
    redirect_url,
    is_payment_done
) VALUES (
    $1, $2, $3, FALSE
)
RETURNING checkout_id, buyer_id, redirect_url, is_payment_done, created_at;

-- name: CreatePaymentOrder :one
INSERT INTO payment_orders (
    payment_order_id,
    checkout_id,
    seller_account,
    amount_minor,
    currency,
    status,
    psp
) VALUES (
    $1, $2, $3, $4, $5, $6, $7
)
RETURNING payment_order_id, checkout_id, seller_account, amount_minor, currency,
          status, psp, psp_token, failure_code, wallet_updated, ledger_updated,
          created_at, updated_at;

-- name: GetPaymentOrder :one
SELECT payment_order_id, checkout_id, seller_account, amount_minor, currency,
       status, psp, psp_token, failure_code, wallet_updated, ledger_updated,
       created_at, updated_at
FROM payment_orders
WHERE payment_order_id = $1;

-- name: TransitionPaymentOrderCAS :one
UPDATE payment_orders
SET status = $2,
    psp_token = COALESCE(NULLIF($3, ''), psp_token),
    failure_code = COALESCE(NULLIF($4, ''), failure_code),
    updated_at = NOW()
WHERE payment_order_id = $1
  AND status = $5
RETURNING payment_order_id, checkout_id, seller_account, amount_minor, currency,
          status, psp, psp_token, failure_code, wallet_updated, ledger_updated,
          created_at, updated_at;

-- name: MarkPaymentOrderFinalized :one
UPDATE payment_orders
SET wallet_updated = $2,
    ledger_updated = $3,
    updated_at = NOW()
WHERE payment_order_id = $1
RETURNING payment_order_id, checkout_id, seller_account, amount_minor, currency,
          status, psp, psp_token, failure_code, wallet_updated, ledger_updated,
          created_at, updated_at;

-- name: MarkPaymentEventDoneIfComplete :exec
UPDATE payment_events pe
SET is_payment_done = TRUE
WHERE pe.checkout_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM payment_orders po
      WHERE po.checkout_id = pe.checkout_id
        AND po.status <> 'SUCCESS'
  );          

-- name: AppendOrderEvent :one
INSERT INTO order_events (
    payment_order_id,
    from_status,
    to_status,
    source,
    detail
) VALUES (
    $1, $2, $3, $4, $5
)
RETURNING id, payment_order_id, from_status, to_status, source, detail, created_at;