# PayKit (`github.com/codercollo/paykit`) — Implementation Context

Last updated: 2026-12-07
Module path: `github.com/codercollo/paykit`
Target file budget: ~40 hand-written files (excluding generated code in `internal/db/sqlc/`, `internal/db/mock/`, `pb/`, and `doc/swagger/`)
Hand-written files implemented so far: **10 / ~40**
Current milestone: **Milestone 2 — Ledger + Wallet** (Milestone 1 complete)

---

## 1. Core Objective & Priorities

Move money for e-commerce platforms (buyer pay-ins, seller payouts, double-entry ledger, and nightly PSP settlement reconciliation) with strict guarantees:

1. **Correctness** (never double charge, never lose a payment, never over-pay available wallet balance)
2. **Recoverability** (transactional outbox, exponential backoff + jitter retry topic, DLQ, poller + stuck-order alerts)
3. **Auditability** (append-only `order_events`, immutable `ledger_entries`, deferred DB balance trigger, `mismatches`)
4. **Security** (no PAN/CVV in code/DB/logs; hosted PSP page; signed webhooks; PASETO auth; scoped roles)
5. **Performance** (1M txns/day, ~12 TPS avg, ~120 TPS peak; single PostgreSQL primary; `READ COMMITTED` + `SELECT ... FOR UPDATE`)

---

## 2. Non-Negotiable Architecture Rules

- **Boundary rule:** Public packages (`root`, `money/`, `providers/`) must **never** import `internal/`.
- **Service cohesion:** Keep business logic in `internal/service` as one package; split ledger/wallet out only if genuinely needed.
- **Queue & scheduling:** Retry and DLQ live in `internal/queue` (`paykit.retry`, `paykit.dlq`). **No Redis/Asynq in v1**—Kafka is the only queue, and background jobs use worker tickers.
- **Money representation:** Wire uses decimal strings (e.g., `"129.00"`) + ISO 4217 currency; Go uses `money.Money{Minor int64, Currency string}`; DB uses `BIGINT` minor units + `CHAR(3)`. Never use `float` for money.
- **State machine authority:** Redirect URLs are never trusted for state. Transitions use compare-and-set (`UPDATE ... WHERE id=$id AND status=$expected`), append to `order_events`, and treat `SUCCESS` and `FAILED` as terminal.
- **Double-entry invariant:** Every ledger transaction has >= 2 entries, balances per currency (`sum(D) = sum(C)` enforced in code and via deferred DB constraint trigger), entries are immutable, and postings are idempotent via `UNIQUE (source_type, source_id)`.

### Kafka Topics

- `psp.webhooks` — verified PSP events -> worker
- `payout.requests` — payout execution
- `payment.events` — domain events fan-out (analytics, billing, notifications)
- `paykit.retry` — delayed redelivery (`attempt`, `not-before` headers)
- `paykit.dlq` — exhausted messages for inspection and replay

---

## 3. Milestone Tracker & File Ledger

### Status Legend

- `[DONE]` Implemented
- `[IN_PROGRESS]` Active milestone
- `[TODO]` Pending

### Milestones

| #   | Milestone              | Done When                                                                      | Status          |
| --- | ---------------------- | ------------------------------------------------------------------------------ | --------------- |
| 1   | **Foundation**         | Repo, config, migration, sqlc setup, `Store`, CI green                         | `[DONE]`        |
| 2   | **Ledger + Wallet**    | Balanced postings, DB-enforced invariants, money & order domain logic          | `[IN_PROGRESS]` |
| 3   | **Pay-in**             | Create payment, mock PSP, webhook, finalize transaction                        | `[TODO]`        |
| 4   | **Reliability**        | Idempotency, outbox, Kafka consumers, retry + DLQ, poller                      | `[TODO]`        |
| 5   | **Pay-out**            | Reserve -> execute -> settle / release                                         | `[TODO]`        |
| 6   | **Reconciliation**     | Settlement ingest, classification (`AUTO`/`MANUAL`/`UNKNOWN`), admin endpoints | `[TODO]`        |
| 7   | **Stripe + Hardening** | Stripe test-mode contract tests, metrics, EKS deploy, `v0.1.0` tag             | `[TODO]`        |

### File-by-File Implementation Tracker (Hand-Written Files)

#### Root & Tooling (8 files)

- `[DONE]` `go.mod` _(M1)_
- `[TODO]` `README.md` _(M7)_
- `[TODO]` `spec.md` _(M1/M7)_
- `[DONE]` `Makefile` _(M1)_
- `[DONE]` `sqlc.yaml` _(M1)_
- `[DONE]` `app.env` _(M1)_
- `[TODO]` `Dockerfile` _(M7)_
- `[TODO]` `docker-compose.yaml` _(M7)_

#### CI/CD & Entrypoint (3 files)

- `[DONE]` `.github/workflows/ci.yml` _(M1)_
- `[TODO]` `.github/workflows/deploy.yml` _(M7)_
- `[TODO]` `cmd/paykitd/main.go` _(M3/M4)_

#### Public API (5 files)

- `[TODO]` `paykit.go` _(M3)_
- `[TODO]` `providers.go` _(M3)_
- `[TODO]` `money/money.go` _(M2)_
- `[TODO]` `money/money_test.go` _(M2)_
- `[TODO]` `providers/mock/mock.go` _(M3)_
- `[TODO]` `providers/stripe/stripe.go` _(M7)_
  _(Note: 6 files listed under Public API)_

#### `internal/` Private Implementation (22 hand-written files + generated folders)

- `[DONE]` `internal/config/config.go` _(M1)_
- `[TODO]` `internal/domain/order.go` _(M2)_
- `[TODO]` `internal/domain/order_test.go` _(M2)_
- `[DONE]` `internal/db/migration/000001_init.up.sql` _(M1)_
- `[DONE]` `internal/db/migration/000001_init.down.sql` _(M1)_
- `[DONE]` `internal/db/migration/embed.go` _(M1)_
- `[TODO]` `internal/db/query/payments.sql` _(M2/M3)_
- `[TODO]` `internal/db/query/ledger.sql` _(M2)_
- `[TODO]` `internal/db/query/ops.sql` _(M4/M5/M6)_
- `[GEN]` `internal/db/sqlc/` _(generated by `make sqlc`)_
- `[DONE]` `internal/db/store.go` _(M1)_
- `[GEN]` `internal/db/mock/store.go` _(generated by `make mock`)_
- `[TODO]` `internal/service/payment.go` _(M3)_
- `[TODO]` `internal/service/idempotency.go` _(M4)_
- `[TODO]` `internal/service/ledger.go` _(M2)_
- `[TODO]` `internal/service/payout.go` _(M5)_
- `[TODO]` `internal/service/reconcile.go` _(M6)_
- `[TODO]` `internal/service/payment_test.go` _(M3)_
- `[TODO]` `internal/service/ledger_test.go` _(M2)_
- `[TODO]` `internal/service/reconcile_test.go` _(M6)_
- `[TODO]` `internal/queue/kafka.go` _(M4)_
- `[TODO]` `internal/queue/outbox.go` _(M4)_
- `[TODO]` `internal/worker/worker.go` _(M4)_
- `[TODO]` `internal/api/server.go` _(M3/M4)_
- `[TODO]` `internal/api/handlers.go` _(M3/M5/M6)_
- `[TODO]` `internal/api/webhook.go` _(M3)_
- `[TODO]` `internal/api/middleware.go` _(M4)_
- `[TODO]` `internal/auth/paseto.go` _(M4)_

#### Proto, Docs, Examples, E2E, K8s (6 hand-written files + generated folders)

- `[TODO]` `proto/paykit/v1/paykit.proto` _(M3)_
- `[GEN]` `pb/` _(generated by `make proto`)_
- `[TODO]` `doc/db.dbml` _(M2/M6)_
- `[GEN]` `doc/swagger/` _(generated openapi json + `embed.go`)_
- `[TODO]` `examples/embedded/main.go` _(M3/M7)_
- `[TODO]` `test/e2e/payment_test.go` _(M7)_
- `[TODO]` `deploy/k8s/app.yaml` _(M7)_
- `[TODO]` `deploy/k8s/ingress.yaml` _(M7)_

**Running Count:** **10** hand-written files created in Milestone 1 out of **42** hand-written files mapped across the tree (staying right around the ~40-file target).

---

## 4. Project Structure Tree

```text
paykit/                              # module: [github.com/codercollo/paykit](https://github.com/codercollo/paykit)
│
├── README.md                        # quickstart: embedded + standalone
├── spec.md
├── go.mod
├── Makefile                         # postgres, migrateup, sqlc, proto, mock, test, lint, server, worker, evans
├── sqlc.yaml                        # sqlc v2, pgx/v5
├── app.env                          # local dev only
├── Dockerfile                       # multi-stage build
├── docker-compose.yaml              # postgres + kafka (KRaft) + paykit
│
├── .github/workflows/
│   ├── ci.yml                       # postgres + kafka services, migrate, generated-code check, lint, test -race
│   └── deploy.yml                   # build -> ECR -> secrets -> kubectl apply (EKS)
│
├── cmd/paykitd/
│   └── main.go                      # subcommands: serve | worker   (errgroup + graceful shutdown)
│
│ ───────────── PUBLIC API (what library users import) ─────────────
├── paykit.go                        # New(Config), CreatePayment, RegisterRoutes, RunWorker
├── providers.go                     # PSP, PayoutProvider, RiskChecker interfaces + shared types
├── money/
│   ├── money.go                     # Money{Minor, Currency}, strict string parse/format
│   └── money_test.go
├── providers/
│   ├── mock/mock.go                 # scriptable PSP + payout (tests, local dev)
│   └── stripe/stripe.go             # Stripe adapter (register, status, webhook, settlement)
│
│ ───────────── PRIVATE IMPLEMENTATION ─────────────
├── internal/
│   ├── config/
│   │   └── config.go                # Viper: app.env + env vars -> typed Config
│   │
│   ├── domain/
│   │   ├── order.go                 # entities, status enum, state machine (CanTransition)
│   │   └── order_test.go
│   │
│   ├── db/
│   │   ├── migration/
│   │   │   ├── 000001_init.up.sql   # all tables, ledger trigger, indexes
│   │   │   ├── 000001_init.down.sql
│   │   │   └── embed.go             # go:embed, auto-migrate on startup
│   │   ├── query/
│   │   │   ├── payments.sql         # events, orders (CAS update), order_events
│   │   │   ├── ledger.sql           # accounts, txns, entries, wallets
│   │   │   └── ops.sql              # idempotency, webhook_events, outbox, payouts, mismatches
│   │   ├── sqlc/                    # GENERATED by `make sqlc`
│   │   ├── store.go                 # Store interface + pgx implementation + ExecTx
│   │   └── mock/store.go            # GENERATED by `make mock`
│   │
│   ├── service/                     # all business logic, one package
│   │   ├── payment.go               # create, register with PSP, finalize (one tx)
│   │   ├── idempotency.go           # first / replay / 429 / 422 logic
│   │   ├── ledger.go                # balanced, idempotent posting + wallet credit/reserve/release
│   │   ├── payout.go                # request -> reserve -> execute -> settle / release
│   │   ├── reconcile.go             # settlement ingest, matching, classification, adjusters
│   │   ├── payment_test.go          # incl. double-click + lost-response scenarios
│   │   ├── ledger_test.go           # incl. property test: ledger always balanced
│   │   └── reconcile_test.go
│   │
│   ├── queue/
│   │   ├── kafka.go                 # producer + consumer, topics, retry/backoff, DLQ routing
│   │   └── outbox.go                # relay: outbox rows -> Kafka (SKIP LOCKED)
│   │
│   ├── worker/
│   │   └── worker.go                # consumers (webhooks, payouts, retry, dlq) + tickers (poller, stuck-order, reconcile, key purge)
│   │
│   ├── api/
│   │   ├── server.go                # gRPC + gRPC-Gateway + Gin (health, webhook) + embedded swagger
│   │   ├── handlers.go              # payments, payouts, wallets, admin RPCs + error mapping
│   │   ├── webhook.go               # verify signature -> dedupe -> publish to Kafka -> 200
│   │   └── middleware.go            # auth (PASETO), idempotency, rate limit, CORS, zerolog logger
│   │
│   └── auth/
│       └── paseto.go                # token maker/verifier (o1egl/paseto)
│
├── proto/paykit/v1/
│   └── paykit.proto                 # service + messages + google.api.http annotations
├── pb/                              # GENERATED by `make proto`
│
├── doc/
│   ├── db.dbml                      # dbdocs source
│   └── swagger/                     # GENERATED openapi json + embed.go
│
├── examples/embedded/
│   └── main.go                      # host app using PayKit with Gin + mock PSP
│
├── test/e2e/
│   └── payment_test.go              # pay-in -> webhook -> finalize -> payout, concurrency, crash recovery
│
└── deploy/k8s/
    ├── app.yaml                     # api + worker Deployments, Service, HPA
    └── ingress.yaml                 # NGINX Ingress + cert-manager ClusterIssuer
```
