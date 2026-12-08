package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/codercollo/paykit/internal/db"
	sqlcdb "github.com/codercollo/paykit/internal/db/sqlc"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

var (
	ErrIdempotencyInFlight = errors.New("idempotent request already in flight")
	ErrIdempotencyMismatch = errors.New("idempotency key reused with different payload")
)

type IdempotencyOutcome struct {
	Replayed     bool
	StatusCode   int32
	ResponseBody []byte
}

type IdempotencyService struct {
	store db.Store
	ttl   time.Duration
}

func NewIdempotencyService(store db.Store, ttl time.Duration) *IdempotencyService {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	return &IdempotencyService{
		store: store,
		ttl:   ttl,
	}
}

func HashPayload(raw []byte) []byte {
	sum := sha256.Sum256(raw)
	out := make([]byte, len(sum))
	copy(out, sum[:])
	return out
}

func (s *IdempotencyService) Execute(
	ctx context.Context,
	scope string,
	key string,
	requestPayload []byte,
	fn func(ctx context.Context) (statusCode int32, resp any, err error),
) (IdempotencyOutcome, error) {
	if key == "" {
		code, resp, err := fn(ctx)
		if err != nil {
			return IdempotencyOutcome{}, err
		}
		encoded, err := json.Marshal(resp)
		if err != nil {
			return IdempotencyOutcome{}, fmt.Errorf("marshal response: %w", err)
		}
		return IdempotencyOutcome{
			Replayed:     false,
			StatusCode:   code,
			ResponseBody: encoded,
		}, nil
	}

	reqHash := HashPayload(requestPayload)
	expiresAt := time.Now().UTC().Add(s.ttl)

	var existing sqlcdb.IdempotencyKey
	acquired := false

	err := s.store.ExecTx(ctx, func(q *sqlcdb.Queries) error {
		inserted, err := q.UpsertIdempotencyKey(ctx, sqlcdb.UpsertIdempotencyKeyParams{
			Scope:       scope,
			Key:         key,
			RequestHash: reqHash,
			ExpiresAt:   expiresAt,
		})
		if err == nil {
			existing = inserted
			acquired = true
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("upsert idempotency key: %w", err)
		}

		row, err := q.GetIdempotencyKey(ctx, sqlcdb.GetIdempotencyKeyParams{
			Scope: scope,
			Key:   key,
		})
		if err != nil {
			return fmt.Errorf("lookup idempotency key: %w", err)
		}
		existing = row
		return nil
	})
	if err != nil {
		return IdempotencyOutcome{}, err
	}

	if !bytes.Equal(existing.RequestHash, reqHash) {
		return IdempotencyOutcome{}, ErrIdempotencyMismatch
	}

	if !acquired {
		if existing.Status == "COMPLETED" {
			code := existing.ResponseCode.Int32
			if code == 0 {
				code = 200
			}
			return IdempotencyOutcome{
				Replayed:     true,
				StatusCode:   code,
				ResponseBody: existing.ResponseBody,
			}, nil
		}
		return IdempotencyOutcome{}, ErrIdempotencyInFlight
	}

	statusCode, resp, fnErr := fn(ctx)
	if fnErr != nil {
		return IdempotencyOutcome{}, fnErr
	}

	encoded, err := json.Marshal(resp)
	if err != nil {
		return IdempotencyOutcome{}, fmt.Errorf("marshal idempotent response: %w", err)
	}

	if err := s.store.ExecTx(ctx, func(q *sqlcdb.Queries) error {
		_, err := q.CompleteIdempotencyKey(ctx, sqlcdb.CompleteIdempotencyKeyParams{
			Scope:        scope,
			Key:          key,
			ResponseCode: pgtype.Int4{Int32: statusCode, Valid: true},
			ResponseBody: encoded,
		})
		return err
	}); err != nil {
		return IdempotencyOutcome{}, fmt.Errorf("complete idempotency key: %w", err)
	}

	return IdempotencyOutcome{
		Replayed:     false,
		StatusCode:   statusCode,
		ResponseBody: encoded,
	}, nil
}
