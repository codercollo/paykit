package queue

import (
	"context"
	"fmt"

	"github.com/codercollo/paykit/internal/db"
	sqlcdb "github.com/codercollo/paykit/internal/db/sqlc"
)

type Message struct {
	Topic   string
	Key     []byte
	Payload []byte
	Headers map[string]string
}

type Publisher interface {
	Publish(ctx context.Context, msg Message) error
}

type OutboxRelay struct {
	store     db.Store
	publisher Publisher
}

func NewOutboxRelay(store db.Store, publisher Publisher) *OutboxRelay {
	return &OutboxRelay{
		store:     store,
		publisher: publisher,
	}
}

func (r *OutboxRelay) Enqueue(ctx context.Context, msg Message) (sqlcdb.Outbox, error) {
	var row sqlcdb.Outbox
	err := r.store.ExecTx(ctx, func(q *sqlcdb.Queries) error {
		created, err := q.EnqueueOutbox(ctx, sqlcdb.EnqueueOutboxParams{
			Topic:   msg.Topic,
			Key:     string(msg.Key),
			Payload: msg.Payload,
		})
		if err != nil {
			return fmt.Errorf("enqueue outbox: %w", err)
		}
		row = created
		return nil
	})
	return row, err
}

func (r *OutboxRelay) PublishMessage(ctx context.Context, msg Message) error {
	if r.publisher == nil {
		return nil
	}
	return r.publisher.Publish(ctx, msg)
}
