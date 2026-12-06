# PayKit System Design

## 1. Components

```mermaid
flowchart LR
    C[Client checkout page]
    API[PayKit API<br/>gRPC + REST + Gin]
    DB[(PostgreSQL)]
    K[[Kafka]]
    W[Worker]
    PSP[PSP<br/>hosted payment page]
    PO[Payout provider]

    C -->|1 POST /v1/payments| API
    API -->|2 orders + outbox, one tx| DB
    API -->|3 register payment| PSP
    C -.->|4 user pays| PSP
    PSP -->|5 webhook| API
    API -->|6 verified event| K
    DB -->|outbox relay| K
    K --> W
    W -->|7 finalize tx| DB
    W -->|payout| PO
```

| Component | Responsibility |
|---|---|
| API | Auth (PASETO), idempotency, risk check, order creation, webhook verification |
| PostgreSQL | Single source of truth: orders, ledger, wallets, outbox |
| Kafka | Webhook events, payouts, domain events, retry, DLQ |
| Worker | Finalize payments, execute payouts, poll PSP, stuck-order alerts, reconciliation |
| PSP / payout provider | External. PSP owns card data; provider moves money to sellers |

## 2. Pay-in sequence

```mermaid
sequenceDiagram
    participant C as Client
    participant A as API
    participant D as PostgreSQL
    participant P as PSP
    participant K as Kafka
    participant W as Worker

    C->>A: POST /v1/payments (Idempotency-Key)
    A->>D: insert idempotency key (first wins)
    A->>D: tx: payment_event + orders (NOT_STARTED)
    A->>P: register(nonce = payment_order_id)
    P-->>A: token
    A->>D: save token, status = EXECUTING
    A-->>C: 200 + token
    C->>P: pay on hosted page
    P->>A: webhook (signed)
    A->>D: dedupe webhook_events
    A->>K: publish psp.webhooks
    A-->>P: 200 immediately
    K->>W: consume event
    W->>D: tx: order SUCCESS, wallet +, ledger post, flags
```

## 3. Payment order states

```mermaid
stateDiagram-v2
    [*] --> NOT_STARTED
    NOT_STARTED --> EXECUTING: token saved
    EXECUTING --> SUCCESS: webhook / poll
    EXECUTING --> PENDING: 3-D Secure / review
    EXECUTING --> FAILED: declined / permanent error
    PENDING --> SUCCESS: resolved
    PENDING --> FAILED: resolved
    SUCCESS --> [*]
    FAILED --> [*]
```

Each transition is a compare-and-set update and appends a row to `order_events`.

## 4. Pay-out sequence

```mermaid
sequenceDiagram
    participant H as Host app
    participant A as API
    participant D as PostgreSQL
    participant K as Kafka
    participant W as Worker
    participant P as Payout provider

    H->>A: POST /v1/payouts
    A->>D: tx: check available, move to reserved, outbox
    D-->>K: relay publishes payout.requests
    K->>W: consume
    W->>P: execute(payout_id)
    P-->>W: result (webhook or poll)
    alt success
        W->>D: settle reservation + ledger post
    else failed
        W->>D: release reservation
    end
```

## 5. Retry and dead letter

```mermaid
flowchart LR
    T[Topic consumer] -->|ok| OK[Commit offset]
    T -->|retryable error| R[paykit.retry<br/>attempt + not-before]
    R -->|wait, redeliver| T
    T -->|permanent error| F[Mark order FAILED]
    R -->|attempts exhausted| D[paykit.dlq]
    D --> A[Admin replay + alert]
```

Backoff is exponential with jitter (1s, 2s, 4s, capped). Offsets are committed only after the database transaction succeeds.

## 6. Kafka topics

| Topic | Producer | Consumer | Key |
|---|---|---|---|
| `psp.webhooks` | webhook handler | worker | `payment_order_id` |
| `payout.requests` | outbox relay | worker | `payout_id` |
| `payment.events` | outbox relay | worker, host apps | `payment_order_id` |
| `paykit.retry` | worker | retry consumer | original key |
| `paykit.dlq` | retry consumer | admin API | original key |

## 7. Failure handling

| Failure | Result |
|---|---|
| Double-click or client retry | Same idempotency key: replay stored response or `429` |
| PSP succeeded, response lost | Retry reuses nonce, PSP returns same token, one charge |
| Webhook never arrives | Poller checks PSP status; nightly reconciliation catches the rest |
| Duplicate webhook | `UNIQUE (psp, psp_event_id)`: acknowledged, ignored |
| DB commit but Kafka down | Outbox row stays undispatched; relay publishes later |
| Worker crash mid-message | Offset not committed; message redelivered; handlers are idempotent |
| Ledger posted twice | `UNIQUE (source_type, source_id)` rejects it |

## 8. Deployment

```mermaid
flowchart TB
    U[Users] --> R53[Route 53]
    R53 --> ING[NGINX Ingress<br/>cert-manager TLS]
    subgraph EKS
        ING --> API[API pods x2+]
        WK[Worker pods x2+]
    end
    API --> RDS[(RDS PostgreSQL<br/>Multi-AZ)]
    WK --> RDS
    API --> MSK[[MSK Kafka]]
    WK --> MSK
    SM[Secrets Manager] -.-> API
    SM -.-> WK
    GH[GitHub Actions] --> ECR[ECR] --> EKS
```
