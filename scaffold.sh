#!/usr/bin/env bash

set -euo pipefail

echo "Creating PayKit directory structure..."

# Directories
mkdir -p \
  .github/workflows \
  cmd/paykitd \
  money \
  providers/mock \
  providers/stripe \
  internal/config \
  internal/domain \
  internal/db/migration \
  internal/db/query \
  internal/db/sqlc \
  internal/db/mock \
  internal/service \
  internal/queue \
  internal/worker \
  internal/api \
  internal/auth \
  proto/paykit/v1 \
  pb \
  doc/swagger \
  examples/embedded \
  test/e2e \
  deploy/k8s

# Root files
files=(
  README.md
  spec.md
  go.mod
  Makefile
  sqlc.yaml
  app.env
  Dockerfile
  docker-compose.yaml

  # GitHub Actions
  .github/workflows/ci.yml
  .github/workflows/deploy.yml

  # Entrypoint
  cmd/paykitd/main.go

  # Public API
  paykit.go
  providers.go
  money/money.go
  money/money_test.go
  providers/mock/mock.go
  providers/stripe/stripe.go

  # Configuration
  internal/config/config.go

  # Domain
  internal/domain/order.go
  internal/domain/order_test.go

  # Database
  internal/db/migration/000001_init.up.sql
  internal/db/migration/000001_init.down.sql
  internal/db/migration/embed.go
  internal/db/query/payments.sql
  internal/db/query/ledger.sql
  internal/db/query/ops.sql
  internal/db/store.go
  internal/db/mock/store.go

  # Services
  internal/service/payment.go
  internal/service/idempotency.go
  internal/service/ledger.go
  internal/service/payout.go
  internal/service/reconcile.go
  internal/service/payment_test.go
  internal/service/ledger_test.go
  internal/service/reconcile_test.go

  # Queue
  internal/queue/kafka.go
  internal/queue/outbox.go

  # Worker
  internal/worker/worker.go

  # API
  internal/api/server.go
  internal/api/handlers.go
  internal/api/webhook.go
  internal/api/middleware.go

  # Authentication
  internal/auth/paseto.go

  # Protobuf
  proto/paykit/v1/paykit.proto

  # Documentation
  doc/db.dbml
  doc/swagger/embed.go

  # Examples
  examples/embedded/main.go

  # E2E tests
  test/e2e/payment_test.go

  # Kubernetes
  deploy/k8s/app.yaml
  deploy/k8s/ingress.yaml
)

# Create empty files without overwriting existing files
for file in "${files[@]}"; do
  if [[ ! -e "$file" ]]; then
    touch "$file"
    echo "Created: $file"
  else
    echo "Exists:  $file"
  fi
done

echo
echo "=================================="
echo " PayKit scaffold created!"
echo "=================================="
echo
echo "Files created: ${#files[@]}"
echo "No source code or configuration content added."
echo
