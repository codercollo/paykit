DB_URL ?= postgres://paykit:paykit@localhost:5432/paykit?sslmode=disable

.PHONY: postgres migrateup migratedown sqlc proto mock test lint server worker evans docker-build

postgres:
	docker run --name paykit-postgres -e POSTGRES_USER=paykit -e POSTGRES_PASSWORD=paykit -e POSTGRES_DB=paykit -p 5432:5432 -d postgres:17-alpine

migrateup:
	MSYS_NO_PATHCONV=1 docker run --rm --network container:paykit-postgres \
		-v "$(CURDIR)/internal/db/migration:/migrations" \
		migrate/migrate -path=/migrations -database "$(DB_URL)" -verbose up

migratedown:
	MSYS_NO_PATHCONV=1 docker run --rm --network container:paykit-postgres \
		-v "$(CURDIR)/internal/db/migration:/migrations" \
		migrate/migrate -path=/migrations -database "$(DB_URL)" -verbose down 1

sqlc:
	sqlc generate

proto:
	protoc --proto_path=proto --go_out=pb --go_opt=paths=source_relative \
		--go-grpc_out=pb --go_opt=paths=source_relative \
		--grpc-gateway_out=pb --go_opt=paths=source_relative \
		--openapiv2_out=doc/swagger \
		proto/paykit/v1/paykit.proto

mock:
	mockgen -package mockdb -destination internal/db/mock/store.go github.com/codercollo/paykit/internal/db Store

test:
	CGO_ENABLED=1 go test -v -race ./...

test-fast:
	go test -v ./...

lint:
	golangci-lint run ./...

server:
	go run ./cmd/paykitd serve

worker:
	go run ./cmd/paykitd worker

evans:
	evans --host localhost --port 9090 --reflection repl

docker-build:
	docker build -t paykitd:local .