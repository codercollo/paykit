# PayKit

A small, embeddable payment backend in Go. It handles buyer **pay-in**, seller **pay-out**, a **double-entry ledger**, and nightly **reconciliation** for e-commerce platforms and marketplaces.

**Goal:** move money correctly. No double charges, no lost payments, every cent accounted for.

## What it does

- **Pay-in:** multi-seller checkout through a third-party PSP using a hosted payment page. Card data never touches PayKit.
- **Pay-out:** reserves a seller's balance, then pays through a payout provider.
- **Ledger and wallets:** immutable double-entry postings (debits equal credits, enforced by the database), with seller balances derived from them.
- **Reliability:** idempotency keys, a transactional outbox, Kafka retries with backoff, and a dead-letter topic.
- **Reconciliation:** compares PSP settlement files against internal records and sorts mismatches into auto-fix, manual review, or unknown.

## Two ways to use it

| Mode       | How                                                                                    |
| ---------- | -------------------------------------------------------------------------------------- |
| Library    | `import "github.com/yourorg/paykit"` and call `paykit.New(cfg)` inside your Go service |
| Standalone | Run `paykitd` (gRPC + REST + Swagger UI) and call it from any language                 |

## Stack

Go · Gin · gRPC + gRPC-Gateway · PostgreSQL (pgx/v5, sqlc, golang-migrate) · Kafka · Viper · zerolog · PASETO · Docker · Kubernetes (EKS) · GitHub Actions

## Quickstart

```bash
make postgres && make migrateup      # database
docker compose up -d kafka           # message queue
make server                          # API on :8080 (gRPC :9090)
make worker                          # consumers + scheduled jobs
```

Swagger UI: `http://localhost:8080/swagger/`

Create a payment (mock PSP by default):

```bash
curl -X POST localhost:8080/v1/payments \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: cart-9b2f" \
  -d '{
    "checkout_id": "cart-9b2f",
    "buyer_id": "u_123",
    "redirect_url": "https://shop.example.com/result",
    "payment_orders": [
      {"payment_order_id": "0b1d-uuid", "seller_account": "seller_77",
       "amount": "129.00", "currency": "USD"}
    ]
  }'
```

The response includes a PSP token for the hosted payment page. The order moves to `SUCCESS` or `FAILED` only when the signed PSP webhook arrives.

## Embedding

```go
pk, err := paykit.New(paykit.Config{
    DB: pool, KafkaBrokers: brokers,
    PSP: stripe.New(key, webhookSecret),
    Payout: payoutProvider,
    Risk: paykit.AllowAll{},
})
pk.RegisterRoutes(router.Group("/payments"))
go pk.RunWorker(ctx)
```

Plug in your own PSP, payout provider, or risk checker by implementing the interfaces in `providers.go`.

## Design rules

- Amounts are decimal strings on the wire and integer minor units in the database. Never floats.
- Every mutating call needs an `Idempotency-Key`. Retries and double-clicks produce one charge.
- Order status, wallet and ledger update in one database transaction.
- Ledger entries are append-only. Fixes are reversing transactions.

## Docs

- `spec.md`: full design (flows, schema, topics, security, tests)
- `project-structure.txt`: folder layout

## Status

Draft v0.1. Not production-ready until the milestones in `spec.md` are complete.
