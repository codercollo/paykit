DB_URL ?= postgres://paykit:paykit@localhost:5432/paykit?sslmode=disable

.PHONY: postgres migrateup migratedown sqlc proto mock test lint server worker evans docker-build

postgres:
	docker run --name paykit-postgres -e POSTGRES_USER=paykit -e POSTGRES_PASSWORD=paykit -e POSTGRES_DB=paykit -p 5432:5432 -d postgres:17-alpine

migrateup:
	migrate -path internal/db/migration -database "$(DB_URL)" -verbose up

migratedown:
	migrate -path internal/db/migration -database "$(DB_URL)" -verbose down 1

sqlc:
	sqlc generate

proto:
	protoc --proto_path=proto --go_out=pb --go_opt=paths=source_relative \
		--go-grpc_out=pb --go_opt=paths=source_relative \
		--grpc-gateway_out=pb --go_opt=paths=source_relative \
		--openapiv2_out=doc/swagger \
		proto/paykit/v1/paykit.proto

mock:
	mockgen -package mockdb -destination internal/db/mock/store.go github.com/yourorg/paykit/internal/db Store

test:
	go test -v -race ./...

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