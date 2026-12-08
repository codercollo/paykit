package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"strconv"
	"time"

	"github.com/segmentio/kafka-go"
)

const (
	TopicPSPWebhooks   = "psp.webhooks"
	TopicPayoutRequest = "payout.requests"
	TopicPaymentEvents = "payment.events"
	TopicRetry         = "paykit.retry"
	TopicDLQ           = "paykit.dlq"

	HeaderAttempt   = "attempt"
	HeaderNotBefore = "not-before"
	HeaderOrigTopic = "orig-topic"
	HeaderError     = "error"
)

type HandlerFunc func(ctx context.Context, msg Message) error

type BrokerConfig struct {
	Brokers     []string
	GroupID     string
	MaxRetries  int
	BaseBackoff time.Duration
	MaxBackoff  time.Duration
}

type Broker struct {
	cfg    BrokerConfig
	writer *kafka.Writer
}

func NewBroker(cfg BrokerConfig) *Broker {
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = 5
	}
	if cfg.BaseBackoff <= 0 {
		cfg.BaseBackoff = 500 * time.Millisecond
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = 30 * time.Second
	}

	w := &kafka.Writer{
		Addr:         kafka.TCP(cfg.Brokers...),
		Balancer:     &kafka.LeastBytes{},
		BatchTimeout: 10 * time.Millisecond,
	}

	return &Broker{
		cfg:    cfg,
		writer: w,
	}
}

func (b *Broker) Close() error {
	if b.writer == nil {
		return nil
	}
	return b.writer.Close()
}

func (b *Broker) Publish(ctx context.Context, msg Message) error {
	if msg.Topic == "" {
		return errors.New("kafka publish: topic is required")
	}

	headers := make([]kafka.Header, 0, len(msg.Headers))
	for k, v := range msg.Headers {
		headers = append(headers, kafka.Header{
			Key:   k,
			Value: []byte(v),
		})
	}

	err := b.writer.WriteMessages(ctx, kafka.Message{
		Topic:   msg.Topic,
		Key:     msg.Key,
		Value:   msg.Payload,
		Headers: headers,
		Time:    time.Now().UTC(),
	})
	if err != nil {
		return fmt.Errorf("kafka write to %s: %w", msg.Topic, err)
	}
	return nil
}

func (b *Broker) Consume(ctx context.Context, topic string, handler HandlerFunc) error {
	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers:        b.cfg.Brokers,
		GroupID:        b.cfg.GroupID,
		Topic:          topic,
		MinBytes:       1,
		MaxBytes:       10 << 20, // 10 MiB
		CommitInterval: 0,
	})
	defer func() {
		_ = reader.Close()
	}()

	for {
		m, err := reader.FetchMessage(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
				return nil
			}
			return fmt.Errorf("kafka fetch %s: %w", topic, err)
		}

		msg := fromKafkaMessage(m)
		if err := handler(ctx, msg); err != nil {
			if routeErr := b.routeFailure(ctx, topic, msg, err); routeErr != nil {
				return routeErr
			}
		}

		if err := reader.CommitMessages(ctx, m); err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
				return nil
			}
			return fmt.Errorf("kafka commit %s: %w", topic, err)
		}
	}
}

func (b *Broker) routeFailure(ctx context.Context, currentTopic string, msg Message, cause error) error {
	origTopic := msg.Headers[HeaderOrigTopic]
	if origTopic == "" {
		origTopic = currentTopic
	}

	attempt := 0
	if rawAttempt, ok := msg.Headers[HeaderAttempt]; ok {
		if parsed, err := strconv.Atoi(rawAttempt); err == nil && parsed >= 0 {
			attempt = parsed
		}
	}

	nextAttempt := attempt + 1
	headers := cloneHeaders(msg.Headers)
	headers[HeaderOrigTopic] = origTopic
	headers[HeaderAttempt] = strconv.Itoa(nextAttempt)
	headers[HeaderError] = cause.Error()

	if nextAttempt > b.cfg.MaxRetries {
		dlqEnvelope, _ := json.Marshal(map[string]any{
			"topic":     origTopic,
			"attempt":   nextAttempt,
			"error":     cause.Error(),
			"payload":   json.RawMessage(msg.Payload),
			"failed_at": time.Now().UTC().Format(time.RFC3339Nano),
		})
		return b.Publish(ctx, Message{
			Topic:   TopicDLQ,
			Key:     msg.Key,
			Payload: dlqEnvelope,
			Headers: headers,
		})
	}

	delay := b.backoffDelay(nextAttempt)
	notBefore := time.Now().UTC().Add(delay).Format(time.RFC3339Nano)
	headers[HeaderNotBefore] = notBefore

	return b.Publish(ctx, Message{
		Topic:   TopicRetry,
		Key:     msg.Key,
		Payload: msg.Payload,
		Headers: headers,
	})
}

func (b *Broker) backoffDelay(attempt int) time.Duration {
	shift := attempt - 1
	if shift < 0 {
		shift = 0
	}
	if shift > 10 {
		shift = 10
	}

	backoff := b.cfg.BaseBackoff * time.Duration(1<<shift)
	if backoff > b.cfg.MaxBackoff {
		backoff = b.cfg.MaxBackoff
	}

	// Add up to 25% jitter to reduce thundering herd retries.
	jitterSpan := int64(backoff / 4)
	if jitterSpan > 0 {
		jitter := time.Duration(rand.Int63n(jitterSpan + 1))
		backoff += jitter
	}
	return backoff
}

func fromKafkaMessage(m kafka.Message) Message {
	headers := make(map[string]string, len(m.Headers))
	for _, h := range m.Headers {
		headers[h.Key] = string(h.Value)
	}
	return Message{
		Topic:   m.Topic,
		Key:     append([]byte(nil), m.Key...),
		Payload: append([]byte(nil), m.Value...),
		Headers: headers,
	}
}

func cloneHeaders(src map[string]string) map[string]string {
	dst := make(map[string]string, len(src)+4)
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
