DB_URL ?= postgres://paykit:paykit@localhost:5432/paykit?sslmode=disable
TOKEN_KEY ?= 0123456789abcdef0123456789abcdef
TOKEN_SUBJECT ?= buyer_001
TOKEN_ROLES ?= admin
TOKEN_TTL ?= 15m

.PHONY: postgres postgres-start postgres-stop migrateup migratedown sqlc proto mock test test-fast lint server worker evans docker-build token

postgres:
	docker run --name paykit-postgres \
		-e POSTGRES_USER=paykit \
		-e POSTGRES_PASSWORD=paykit \
		-e POSTGRES_DB=paykit \
		-p 5432:5432 \
		-d postgres:17-alpine

postgres-start:
	docker start paykit-postgres

postgres-stop:
	docker stop paykit-postgres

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
	mkdir -p pb
	MSYS_NO_PATHCONV=1 protoc \
		-I proto \
		--go_out=pb --go_opt=paths=source_relative \
		--go-grpc_out=pb --go-grpc_opt=paths=source_relative \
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

token:
	@mkdir -p ./cmd/_tokengen
	@printf '%s\n' \
		'package main' \
		'import (' \
		'	"fmt"' \
		'	"log"' \
		'	"os"' \
		'	"strings"' \
		'	"time"' \
		'	"github.com/codercollo/paykit/internal/auth"' \
		')' \
		'func main() {' \
		'	key := os.Getenv("TOKEN_SYMMETRIC_KEY")' \
		'	if key == "" {' \
		'		key = "$(TOKEN_KEY)"' \
		'	}' \
		'	ttl, err := time.ParseDuration("$(TOKEN_TTL)")' \
		'	if err != nil {' \
		'		log.Fatal(err)' \
		'	}' \
		'	maker, err := auth.NewTokenMaker([]byte(key))' \
		'	if err != nil {' \
		'		log.Fatal(err)' \
		'	}' \
		'	roles := strings.Split("$(TOKEN_ROLES)", ",")' \
		'	tok, _, err := maker.CreateToken("$(TOKEN_SUBJECT)", roles, ttl)' \
		'	if err != nil {' \
		'		log.Fatal(err)' \
		'	}' \
		'	fmt.Println(tok)' \
		'}' > ./cmd/_tokengen/main.go
	@go run ./cmd/_tokengen; status=$$?; rm -rf ./cmd/_tokengen; exit $$status
