# PayKit: Payment Backend Package (Go)

A small, embeddable payment backend for e-commerce platforms: pay-in from buyers, pay-out to sellers, a double-entry ledger, and reconciliation.

**Objective:** move money correctly. Never double charge, never lose a payment, always be able to prove where every cent is.

Priorities, in order: correctness, recoverability, auditability, security, performance.

## 1. Delivery Modes

| Mode       | Usage                                                                                  |
| ---------- | -------------------------------------------------------------------------------------- |
| Library    | `import "github.com/yourorg/paykit"` and call `paykit.New(cfg)` inside your Go service |
| Standalone | Run `paykitd` (Docker). gRPC + REST (gRPC-Gateway) + embedded Swagger UI               |

One binary, two roles: `paykitd serve` (API) and `paykitd worker` (Kafka consumers + scheduled jobs).

## 2. Scope

**In (v1)**

- Pay-in via third-party PSP with a hosted payment page (card data never touches PayKit)
- Multi-order checkout (several sellers in one cart)
- Pay-out to sellers via a third-party provider
- Webhook ingestion, delayed-payment handling (3-D Secure, manual review)
- Double-entry ledger, seller wallets
- Nightly reconciliation against PSP settlement files
- Retries, dead-letter handling, idempotency

**Out (v1)**

- Storing card data, FX/multi-currency (schema is ready), Apple/Google Pay, cash payments, own fraud engine, direct card-scheme connections, multi-region DB

**Scale:** 1M transactions/day, about 12 TPS average, about 120 TPS design peak. One PostgreSQL primary is enough. Correctness, not throughput, is the hard part.

## 3. Architecture

```
Client ──▶ API (gRPC + Gateway + Gin) ──▶ Payment service ──▶ PostgreSQL
  │              │ auth · idempotency          │  orders · ledger · wallet · outbox
  │              ▼                             ▼
  │         Webhook handler ───────────▶ Kafka ◀── Outbox relay
  │                                        │
  │                                   Worker (consumers)
  │                                   finalize · payouts · retries · reconcile
  ▼                                        │
PSP hosted page ◀──── PSP / payout provider (external) ◀─┘
```

Payment, ledger, wallet, payout and reconciliation are packages in one deployable that share one database. This lets order status, wallet and ledger updates commit in a **single transaction**. Each stays behind an interface so it can be split into a service later.

## 4. Core Flows

### 4.1 Pay-in

1. `POST /v1/payments` with `Idempotency-Key`.
2. Idempotency check, then risk check.
3. One transaction: insert the payment event and N payment orders (`NOT_STARTED`).
4. For each order, register with the PSP using `payment_order_id` as the nonce. The PSP returns a token.
5. Persist the token, set status `EXECUTING`, return the token to the client.
6. Client opens the PSP-hosted page. The user pays at the PSP.
7. PSP calls the webhook. The handler verifies the signature, dedupes, publishes to Kafka (`psp.webhooks`) and returns `200` immediately.
8. The worker consumes the event and runs **finalize** in one transaction: order status, wallet credit, ledger posting, flags, and `is_payment_done` once all orders succeed.

The redirect URL is never trusted for state. Only a signed webhook or a polled PSP status can move an order to `SUCCESS` or `FAILED`.

### 4.2 Order state machine

```
NOT_STARTED → EXECUTING → SUCCESS
                 ↓  ↑
              PENDING → FAILED
```

- `PENDING` = long-running (3-D Secure, manual review).
- Transitions use compare-and-set: `UPDATE … SET status=$new WHERE id=$id AND status=$expected`. Zero rows means duplicate or illegal.
- Every transition appends a row to `order_events` (append-only).
- `SUCCESS` and `FAILED` are terminal.

### 4.3 Delayed payments

PSP returns `pending` → status `PENDING`, API returns `202`. Resolution by webhook, or by a scheduled poller (every minute) for orders in-flight longer than `PSP_POLL_AFTER`. A stuck-order job alerts when an order stays in-flight past `PAYMENT_STUCK_THRESHOLD`.

### 4.4 Pay-out

1. `POST /v1/payouts` (or a release rule once the order is delivered).
2. Check `available >= amount`, then move `available → reserved` in one transaction.
3. Publish to `payout.requests`. The worker calls the provider with `payout_id` as the idempotency key.
4. Provider result (webhook or poll): `SUCCESS` → settle reservation and post ledger entries. `FAILED` → release the reservation.

Seller bank details live at the provider, referenced by an opaque account reference.

## 5. Reliability

### 5.1 Exactly-once = at-least-once + at-most-once

**Retries (at-least-once).** Failed work goes to the `paykit.retry` topic with headers `attempt` and `not-before`. The retry consumer waits until `not-before`, then redelivers to the original topic. Backoff is exponential with jitter (1s, 2s, 4s … capped). After `MAX_RETRY` the message goes to `paykit.dlq`.

| Error class | Examples                 | Action                        |
| ----------- | ------------------------ | ----------------------------- |
| Retryable   | timeout, PSP 5xx, 429    | retry topic                   |
| Permanent   | invalid card, validation | mark order `FAILED`, no retry |
| Exhausted   | attempts > max           | DLQ + alert                   |

**Idempotency (at-most-once).**

- Client → PayKit: `Idempotency-Key` header, stored in `idempotency_keys` with `PRIMARY KEY (scope, key)`. First insert wins.
  - Same key, same payload, completed → replay stored response.
  - Same key, in progress → `429` with `Retry-After`.
  - Same key, different payload → `422`.
  - Keys expire after `IDEMPOTENCY_TTL`.
- PayKit → PSP: `payment_order_id` is the nonce; the token returned is the PSP-side idempotency key. Double-clicks and retries resolve to the same PSP payment.
- Webhooks: `UNIQUE (psp, psp_event_id)`; duplicates are acknowledged and ignored.
- Ledger postings: `UNIQUE (source_type, source_id)`, so one order can never be posted twice.

### 5.2 Transactional outbox

Business transactions insert into `outbox`. A relay in the worker polls with `FOR UPDATE SKIP LOCKED`, publishes to Kafka, and marks rows dispatched. This avoids "DB committed but message lost". Consumers are idempotent, so at-least-once delivery is safe.

### 5.3 Kafka topics

| Topic             | Producer                | Consumers          | Purpose                                                             |
| ----------------- | ----------------------- | ------------------ | ------------------------------------------------------------------- |
| `psp.webhooks`    | webhook handler         | worker             | verified PSP events awaiting processing                             |
| `payout.requests` | payout service (outbox) | worker             | payout execution                                                    |
| `payment.events`  | outbox relay            | worker + host apps | domain events fan-out (notifications, analytics, billing, shipping) |
| `paykit.retry`    | worker                  | retry consumer     | delayed redelivery                                                  |
| `paykit.dlq`      | retry consumer          | admin API          | exhausted messages for inspection and replay                        |

Key = `payment_order_id` / `payout_id` so events for one entity stay ordered within a partition. Consumers commit offsets only after the database transaction succeeds.

### 5.4 Consistency

- Money-moving reads and writes use the primary. Replicas serve reporting only.
- `READ COMMITTED` plus `SELECT … FOR UPDATE` on wallets and orders; retry on serialization failure.

## 6. Money and Ledger

**Representation**

- Wire: decimal string `"129.00"` plus ISO 4217 `currency`. Never `float`.
- Go: `money.Money{Minor int64, Currency string}`, strict parsing against the currency exponent.
- DB: `BIGINT` minor units + `CHAR(3)`.

**Double-entry rules**

1. A ledger transaction has at least 2 entries; sum(debits) = sum(credits) per currency, enforced in code and by a deferred DB constraint trigger.
2. Entries are immutable. Corrections are reversing transactions.
3. `UNIQUE (source_type, source_id)` makes posting idempotent.
4. Wallet balances are a cached projection of the ledger; reconciliation verifies them.

| Event       | Debit       | Credit          |
| ----------- | ----------- | --------------- |
| Pay-in $10  | `buyer:B1`  | `seller:S1`     |
| Pay-out $10 | `seller:S1` | `platform:bank` |

The chart of accounts is configurable (add fee and PSP clearing accounts as needed).

## 7. Reconciliation

Nightly job (`RECONCILE_CRON`):

1. Parse the PSP settlement file into normalized records (checksum-deduplicated).
2. Match records to orders; compare existence, amount, currency, status.
3. Internal checks: each `SUCCESS` order has exactly one balanced ledger transaction; wallet balance equals ledger-derived balance.
4. Store mismatches with a category:

| Category  | Handling                                                                                                    |
| --------- | ----------------------------------------------------------------------------------------------------------- |
| `AUTO`    | Known cause, automated fix (e.g. missing webhook → sync status from PSP). Registered via `RegisterAdjuster` |
| `MANUAL`  | Known cause, no automation → `manual_review` list for finance                                               |
| `UNKNOWN` | Unknown cause → investigation list + high-severity alert                                                    |

## 8. API

REST is generated from gRPC via gRPC-Gateway (`proto/` is the source of truth). OpenAPI/Swagger is embedded with `go:embed` at `/swagger/`.

- Auth: PASETO bearer tokens. Webhooks authenticate by PSP signature.
- All mutating calls require `Idempotency-Key`.
- Amounts are strings. Errors map gRPC status to HTTP; `Retry-After` on 429/503.

| Method | Path                             | Purpose                        |
| ------ | -------------------------------- | ------------------------------ |
| POST   | `/v1/payments`                   | Create payment (1..N orders)   |
| GET    | `/v1/payments/{checkout_id}`     | Payment with its orders        |
| GET    | `/v1/payment-orders/{id}`        | Single order status            |
| GET    | `/v1/payment-orders/{id}/events` | State history (debugging)      |
| POST   | `/v1/payouts`                    | Request payout                 |
| GET    | `/v1/payouts/{id}`               | Payout status                  |
| GET    | `/v1/wallets/{seller}`           | Balance                        |
| POST   | `/v1/webhooks/{psp}`             | PSP webhook                    |
| GET    | `/v1/admin/mismatches`           | Open reconciliation mismatches |
| POST   | `/v1/admin/dlq:replay`           | Replay dead-lettered messages  |
| GET    | `/healthz` `/readyz` `/metrics`  | Ops                            |

**Create payment**

```json
{
  "checkout_id": "cart-9b2f",
  "buyer_id": "u_123",
  "redirect_url": "https://shop.example.com/result",
  "payment_orders": [
    {
      "payment_order_id": "uuid",
      "seller_account": "seller_77",
      "amount": "129.00",
      "currency": "USD"
    }
  ]
}
```

Response: per-order `status` and `psp_token`. No card data is ever accepted.

## 9. Data Model (PostgreSQL)

One embedded migration creates everything (split later if the schema grows).

```sql
payment_events   (checkout_id PK, buyer_id, redirect_url, is_payment_done, created_at)
payment_orders   (payment_order_id PK, checkout_id FK, seller_account, amount_minor, currency,
                  status, psp, psp_token, failure_code, wallet_updated, ledger_updated,
                  created_at, updated_at)          -- status enum: NOT_STARTED|EXECUTING|PENDING|SUCCESS|FAILED
order_events     (id, payment_order_id FK, from_status, to_status, source, detail, created_at)  -- append-only
idempotency_keys (scope, key, request_hash, status, response_code, response_body, expires_at,
                  PRIMARY KEY (scope, key))
webhook_events   (psp, psp_event_id, payload, processed_at, PRIMARY KEY (psp, psp_event_id))
ledger_accounts  (account_id PK, type, currency)
ledger_txns      (id, source_type, source_id, created_at, UNIQUE (source_type, source_id))
ledger_entries   (id, txn_id FK, account_id FK, direction D|C, amount_minor > 0, currency)
                 -- deferred trigger: sum(D) = sum(C) per txn; no UPDATE/DELETE
wallets          (seller_account, currency, available_minor >= 0, reserved_minor >= 0,
                  PRIMARY KEY (seller_account, currency))
payouts          (payout_id PK, seller_account, amount_minor, currency, status, provider_ref, created_at)
outbox           (id, topic, key, payload, dispatched_at, created_at)
mismatches       (id, business_date, payment_order_id, kind, category, state, detail, created_at)
```

Key indexes: `payment_orders(checkout_id)`, `payment_orders(status, updated_at)` (stuck-order job), `outbox(id) WHERE dispatched_at IS NULL`.

PostgreSQL was chosen over NoSQL for proven stability in financial systems, strong tooling, a deep DBA market, and ACID transactions.

## 10. Extension Interfaces

Defined in the root `paykit` package; adapters live under `providers/`.

```go
type PSP interface {
    Name() string
    // nonce is the PSP idempotency key: same nonce => same token.
    Register(ctx context.Context, r RegisterRequest) (token string, err error)
    Status(ctx context.Context, token string) (Status, error)
    ParseWebhook(r *http.Request, body []byte) (WebhookEvent, error) // verifies signature
    ParseSettlement(ctx context.Context, rd io.Reader) ([]SettlementRecord, error)
}

type PayoutProvider interface {
    Execute(ctx context.Context, r PayoutRequest) (ref string, err error) // PayoutID = idempotency key
    Status(ctx context.Context, ref string) (Status, error)
}

type RiskChecker interface {
    Check(ctx context.Context, in RiskInput) (Decision, error) // Allow | Deny | Review
}
```

Shipped: `providers/mock` (scriptable failures and delays, for tests and local dev) and `providers/stripe`.

**Embedded usage**

```go
pk, err := paykit.New(paykit.Config{
    DB: pool, KafkaBrokers: brokers,
    PSP: stripe.New(key, webhookSecret), Payout: payoutProvider, Risk: paykit.AllowAll{},
})
pk.RegisterRoutes(router.Group("/payments"))   // Gin
go pk.RunWorker(ctx)
res, err := pk.CreatePayment(ctx, input)
```

## 11. Security

| Threat               | Control                                                                                                                       |
| -------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| Eavesdropping / MITM | HTTPS only, TLS at NGINX Ingress (cert-manager + Let's Encrypt)                                                               |
| Tampering            | Signed webhooks with timestamp tolerance; PASETO tokens; immutable ledger                                                     |
| Card theft / PCI     | PSP hosted page + tokenization; no PAN/CVV in code, schema, or logs (zerolog redaction hook); PCI scope stays minimal (SAQ-A) |
| DDoS / abuse         | Ingress rate limits + in-app per-client limiter                                                                               |
| Data loss            | RDS Multi-AZ, snapshots, point-in-time recovery                                                                               |
| Fraud                | `RiskChecker` interface; address/CVV/behavior checks delegated to PSP or risk provider                                        |

Also: `rs/cors` with explicit origins; `bcrypt` for any locally stored credentials; secrets from AWS Secrets Manager; scoped roles (`payments`, `payouts`, `admin`).

## 12. Observability

- zerolog JSON logs with `request_id`, `checkout_id`, `payment_order_id`.
- Prometheus metrics: acceptance rate by PSP, order status counts, PSP latency, retry and DLQ depth, Kafka consumer lag, outbox lag, mismatches by category, stuck orders.
- Alerts: DLQ non-empty, stuck orders, `UNKNOWN` mismatches, ledger imbalance (page).
- Debugging: `/v1/payment-orders/{id}/events` shows full state history.

## 13. Configuration (Viper: `app.env` + env vars)

| Variable                                             | Default                |
| ---------------------------------------------------- | ---------------------- |
| `ENVIRONMENT`                                        | `development`          |
| `HTTP_ADDRESS` / `GRPC_ADDRESS`                      | `:8080` / `:9090`      |
| `DB_SOURCE`                                          | Postgres DSN           |
| `DB_AUTO_MIGRATE`                                    | `true`                 |
| `KAFKA_BROKERS`                                      | `localhost:9092`       |
| `TOKEN_SYMMETRIC_KEY`                                | 32 bytes               |
| `ACCESS_TOKEN_DURATION`                              | `15m`                  |
| `DEFAULT_CURRENCY`                                   | `USD`                  |
| `IDEMPOTENCY_TTL`                                    | `24h`                  |
| `PSP_NAME`, `PSP_API_KEY`, `PSP_WEBHOOK_SECRET`      | `mock`, secret, secret |
| `PSP_POLL_AFTER`                                     | `2m`                   |
| `PAYMENT_STUCK_THRESHOLD`                            | `15m`                  |
| `MAX_RETRY` / `RETRY_BASE_DELAY` / `RETRY_MAX_DELAY` | `8` / `1s` / `10m`     |
| `RATE_LIMIT_RPS`                                     | `50`                   |
| `CORS_ALLOWED_ORIGINS`                               | none                   |
| `RECONCILE_CRON`                                     | `0 3 * * *`            |

## 14. Tooling, Deployment, CI/CD

**Makefile:** `postgres`, `migrateup`, `migratedown`, `sqlc`, `proto`, `mock`, `test`, `lint`, `server`, `worker`, `evans`, `docker-build`.

**Data layer:** `sqlc` (v2, pgx/v5) generates the code; `Store` wraps it with an `ExecTx` helper. Migrations use `golang-migrate`, embedded and auto-run on startup. Schema docs in DBML (`dbdocs`).

**Docker:** multi-stage build. Compose runs Postgres, Kafka (KRaft, single node), and PayKit (API + worker).

**AWS:** ECR (images), EKS (NGINX Ingress + cert-manager), RDS PostgreSQL Multi-AZ, MSK (Kafka), Secrets Manager, Route 53.

**GitHub Actions**

- `ci.yml`: on every push/PR, run Postgres + Kafka services, migrate, verify generated code is current, lint, `go test -race ./...`.
- `deploy.yml`: on `main`, build and push to ECR, fetch secrets, `kubectl apply` to EKS, smoke-test `/readyz`.

## 15. Testing

| Layer          | Tools                    | Verifies                                                       |
| -------------- | ------------------------ | -------------------------------------------------------------- |
| Unit           | `testing` + `testify`    | money parsing, state machine, retry classification, backoff    |
| Service        | GoMock (custom matchers) | orchestration with mocked store, PSP, producer                 |
| DB integration | real Postgres            | queries, CAS transitions, ledger balance trigger, immutability |
| API            | `httptest`, gRPC bufconn | auth, idempotency replay / 429 / 422                           |
| End-to-end     | docker compose + Evans   | pay-in → webhook → finalize → payout                           |

**Mandatory regression tests**

1. Double-click on pay: one PSP call, second request replays or gets 429.
2. PSP succeeded but the response was lost; client retries: same token, no second charge.
3. 100 concurrent requests with one idempotency key: exactly one charge.
4. Webhook never arrives: poller or reconciliation converges to the correct state.
5. Worker killed mid-processing: no lost or duplicated order.
6. Any sequence of postings leaves the ledger balanced.

## 16. Milestones

| #   | Milestone          | Done when                                                              |
| --- | ------------------ | ---------------------------------------------------------------------- |
| 1   | Foundation         | repo, config, migration, sqlc, `Store`, CI green                       |
| 2   | Ledger + wallet    | balanced postings, DB-enforced invariants                              |
| 3   | Pay-in             | create payment, mock PSP, webhook, finalize transaction                |
| 4   | Reliability        | idempotency, outbox, Kafka consumers, retry + DLQ, poller              |
| 5   | Pay-out            | reserve → execute → settle                                             |
| 6   | Reconciliation     | settlement ingest, classification, admin endpoints                     |
| 7   | Stripe + hardening | contract tests on Stripe test mode, metrics, deploy to EKS, v0.1.0 tag |

## 17. Acceptance Criteria

1. Concurrent identical requests produce exactly one PSP charge and one ledger transaction.
2. The ledger sums to zero per currency at all times.
3. Wallet balances match ledger-derived balances after reconciliation.
4. No card number or CVV appears in any table or log.
5. A seller can never be paid more than the available balance, even under concurrent payouts.
6. A developer can integrate in under 30 minutes using the README against the mock PSP.

## 18. Open Questions

- First PSP and payout provider (affects settlement parsers and onboarding).
- Refunds and chargebacks in v1.x (the append-only design supports them without schema changes).
- Multi-currency: FX rate source and rounding policy.
