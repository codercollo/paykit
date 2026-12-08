FROM golang:1.24-alpine AS builder

RUN apk add --no-cache git ca-certificates tzdata

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
  -ldflags="-s -w" \
  -o /out/paykitd \
  ./cmd/paykitd

FROM alpine:3.21 AS runtime

RUN apk add --no-cache ca-certificates tzdata \
  && addgroup -S paykit \
  && adduser -S -G paykit paykit

WORKDIR /app

COPY --from=builder /out/paykitd /app/paykitd
COPY --from=builder /app/internal/db/migration /app/internal/db/migration
COPY --from=builder /app/app.env /app/app.env

USER paykit

EXPOSE 8080 9090

ENTRYPOINT ["/app/paykitd"]
CMD ["serve"]