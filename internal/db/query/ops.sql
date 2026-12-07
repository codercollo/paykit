-- name: UpsertIdempotencyKey :one
INSERT INTO idempotency_keys (
    scope,
    key,
    request_hash,
    status,
    expires_at
) VALUES (
    $1, $2, $3, 'IN_PROGRESS', $4
)
ON CONFLICT (scope, key) DO NOTHING
RETURNING scope, key, request_hash, status, response_code, response_body, expires_at, created_at;

-- name: GetIdempotencyKey :one
SELECT scope, key, request_hash, status, response_code, response_body, expires_at, created_at
FROM idempotency_keys
WHERE scope = $1 AND key = $2;

-- name: CompleteIdempotencyKey :one
UPDATE idempotency_keys
SET status = 'COMPLETED',
    response_code = $3,
    response_body = $4
WHERE scope = $1 AND key = $2
RETURNING scope, key, request_hash, status, response_code, response_body, expires_at, created_at;

-- name: CreateWebhookEvent :one
INSERT INTO webhook_events (
    psp,
    psp_event_id,
    payload
) VALUES (
    $1, $2, $3
)
ON CONFLICT (psp, psp_event_id) DO NOTHING
RETURNING psp, psp_event_id, payload, received_at, processed_at;

-- name: EnqueueOutbox :one
INSERT INTO outbox (
    topic,
    key,
    payload
) VALUES (
    $1, $2, $3
)
RETURNING id, topic, key, payload, dispatched_at, created_at;