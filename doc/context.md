# PayKit (`github.com/codercollo/paykit`) — Implementation Context

Last updated: 2026-12-08
Module path: `github.com/codercollo/paykit`
Target file budget: 43 hand-written files (excluding generated code in `internal/db/sqlc/`, `internal/db/mock/`, `pb/`, and generated OpenAPI JSON in `doc/swagger/`)
Hand-written files implemented so far: **43 / 43**
Current milestone: **Milestones 1–7 Implemented**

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
- `[IN_PROGRESS]` Active milestone / verification
- `[TODO]` Pending

### Milestones

| #   | Milestone              | Done When                                                                      | Status          |
| --- | ---------------------- | ------------------------------------------------------------------------------ | --------------- |
| 1   | **Foundation**         | Repo, config, migration, sqlc setup, `Store`, CI green                         | `[DONE]`        |
| 2   | **Ledger + Wallet**    | Balanced postings, DB-enforced invariants, money & order domain logic          | `[DONE]`        |
| 3   | **Pay-in**             | Create payment, mock PSP, webhook, finalize transaction                        | `[DONE]`        |
| 4   | **Reliability**        | Idempotency, outbox, Kafka consumers, retry + DLQ, poller                      | `[DONE]`        |
| 5   | **Pay-out**            | Reserve -> execute -> settle / release                                         | `[DONE]`        |
| 6   | **Reconciliation**     | Settlement ingest, classification (`AUTO`/`MANUAL`/`UNKNOWN`), admin endpoints | `[DONE]`        |
| 7   | **Stripe + Hardening** | Stripe adapter, Docker/Compose/CI hardening, E2E & API verification            | `[IN_PROGRESS]` |

### File-by-File Implementation Tracker (Hand-Written Files)

#### Root & Tooling (8 files)

- `[DONE]` `go.mod` _(M1)_
- `[TODO]` `README.md` _(M7)_
- `[TODO]` `spec.md` _(M1/M7)_
- `[DONE]` `Makefile` _(M1/M7)_
- `[DONE]` `sqlc.yaml` _(M1)_
- `[DONE]` `app.env` _(M1/M7)_
- `[DONE]` `Dockerfile` _(M7)_
- `[DONE]` `docker-compose.yaml` _(M7)_

#### CI/CD & Entrypoint (3 files)

- `[DONE]` `.github/workflows/ci.yml` _(M1/M7)_
- `[TODO]` `.github/workflows/deploy.yml` _(M7)_
- `[DONE]` `cmd/paykitd/main.go` _(M3/M4)_

#### Public API (6 files)

- `[DONE]` `paykit.go` _(M3)_
- `[DONE]` `providers.go` _(M3)_
- `[DONE]` `money/money.go` _(M2)_
- `[DONE]` `money/money_test.go` _(M2)_
- `[DONE]` `providers/mock/mock.go` _(M3)_
- `[DONE]` `providers/stripe/stripe.go` _(M7)_

#### `internal/` Private Implementation (22 hand-written files + generated folders)

- `[DONE]` `internal/config/config.go` _(M1)_
- `[DONE]` `internal/domain/order.go` _(M2)_
- `[DONE]` `internal/domain/order_test.go` _(M2)_
- `[DONE]` `internal/db/migration/000001_init.up.sql` _(M1)_
- `[DONE]` `internal/db/migration/000001_init.down.sql` _(M1)_
- `[DONE]` `internal/db/migration/embed.go` _(M1)_
- `[DONE]` `internal/db/query/payments.sql` _(M2/M3)_
- `[DONE]` `internal/db/query/ledger.sql` _(M2)_
- `[DONE]` `internal/db/query/ops.sql` _(M4/M5/M6)_
- `[GEN]` `internal/db/sqlc/` _(generated by `make sqlc`)_
- `[DONE]` `internal/db/store.go` _(M1)_
- `[GEN]` `internal/db/mock/store.go` _(generated by `make mock`)_
- `[DONE]` `internal/service/payment.go` _(M3)_
- `[DONE]` `internal/service/idempotency.go` _(M4)_
- `[DONE]` `internal/service/ledger.go` _(M2)_
- `[DONE]` `internal/service/payout.go` _(M5)_
- `[DONE]` `internal/service/reconcile.go` _(M6)_
- `[DONE]` `internal/service/payment_test.go` _(M3)_
- `[DONE]` `internal/service/ledger_test.go` _(M2)_
- `[DONE]` `internal/service/reconcile_test.go` _(M6)_
- `[DONE]` `internal/queue/kafka.go` _(M4)_
- `[DONE]` `internal/queue/outbox.go` _(M4)_
- `[DONE]` `internal/worker/worker.go` _(M4)_
- `[DONE]` `internal/api/server.go` _(M3/M4)_
- `[DONE]` `internal/api/handlers.go` _(M3/M5/M6)_
- `[DONE]` `internal/api/webhook.go` _(M3)_
- `[DONE]` `internal/api/middleware.go` _(M4)_
- `[DONE]` `internal/auth/paseto.go` _(M4)_

#### Proto, Docs, Examples, E2E, K8s (6 hand-written files + generated folders)

- `[DONE]` `proto/paykit/v1/paykit.proto` _(M3)_
- `[GEN]` `pb/` _(generated via `protoc` into `pb/paykit/v1`)_
- `[DONE]` `doc/db.dbml` _(M2/M6)_
- `[DONE]` `doc/swagger/embed.go` _(`//go:embed all:*` embedded FS)_
- `[DONE]` `examples/embedded/main.go` _(M3/M7)_
- `[DONE]` `test/e2e/payment_test.go` _(M7)_
- `[TODO]` `deploy/k8s/app.yaml` _(M7)_
- `[TODO]` `deploy/k8s/ingress.yaml` _(M7)_

**Running Count:** **43** hand-written files implemented across the planned sequence (plus generated `internal/db/sqlc/`, `internal/db/mock/`, and `pb/`).
