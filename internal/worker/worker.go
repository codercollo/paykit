package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/codercollo/paykit"
	"github.com/codercollo/paykit/internal/db"
	"github.com/codercollo/paykit/internal/queue"
)

type WebhookPayload struct {
	PSP            string `json:"psp"`
	EventID        string `json:"event_id"`
	PaymentOrderID string `json:"payment_order_id"`
	Token          string `json:"token"`
	Status         string `json:"status"`
	FailureReason  string `json:"failure_reason,omitempty"`
}

type PayoutJobPayload struct {
	PayoutID string `json:"payout_id"`
}

// PaymentFinalizer decouples worker webhook finalization from the concrete payment service method.
type PaymentFinalizer interface {
	HandleWebhookOutcome(ctx context.Context, orderID string, providerRef string, success bool, reason string) error
}

type Config struct {
	PollInterval      time.Duration
	StuckOrderTimeout time.Duration
	ReconcileInterval time.Duration
	KeyPurgeInterval  time.Duration
	RetryPollInterval time.Duration
}

func DefaultConfig() Config {
	return Config{
		PollInterval:      15 * time.Second,
		StuckOrderTimeout: 10 * time.Minute,
		ReconcileInterval: 5 * time.Minute,
		KeyPurgeInterval:  1 * time.Hour,
		RetryPollInterval: 250 * time.Millisecond,
	}
}

type Runner struct {
	cfg       Config
	logger    *slog.Logger
	store     db.Store
	broker    *queue.Broker
	psp       paykit.PSP
	finalizer PaymentFinalizer
}

func NewRunner(
	cfg Config,
	logger *slog.Logger,
	store db.Store,
	broker *queue.Broker,
	psp paykit.PSP,
	finalizer PaymentFinalizer,
) *Runner {
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = DefaultConfig().PollInterval
	}
	if cfg.StuckOrderTimeout <= 0 {
		cfg.StuckOrderTimeout = DefaultConfig().StuckOrderTimeout
	}
	if cfg.ReconcileInterval <= 0 {
		cfg.ReconcileInterval = DefaultConfig().ReconcileInterval
	}
	if cfg.KeyPurgeInterval <= 0 {
		cfg.KeyPurgeInterval = DefaultConfig().KeyPurgeInterval
	}
	if cfg.RetryPollInterval <= 0 {
		cfg.RetryPollInterval = DefaultConfig().RetryPollInterval
	}
	if logger == nil {
		logger = slog.Default()
	}

	return &Runner{
		cfg:       cfg,
		logger:    logger,
		store:     store,
		broker:    broker,
		psp:       psp,
		finalizer: finalizer,
	}
}

func (r *Runner) Run(ctx context.Context) error {
	if r.broker == nil {
		return errors.New("worker runner: broker is required")
	}
	if r.finalizer == nil {
		return errors.New("worker runner: payment finalizer is required")
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 8)

	start := func(name string, fn func(context.Context) error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.logger.Info("worker loop started", "loop", name)
			if err := fn(ctx); err != nil && !errors.Is(err, context.Canceled) {
				errCh <- fmt.Errorf("%s: %w", name, err)
			}
			r.logger.Info("worker loop stopped", "loop", name)
		}()
	}

	start("consume.psp.webhooks", func(c context.Context) error {
		return r.broker.Consume(c, queue.TopicPSPWebhooks, r.handleWebhook)
	})
	start("consume.payout.requests", func(c context.Context) error {
		return r.broker.Consume(c, queue.TopicPayoutRequest, r.handlePayoutRequest)
	})
	start("consume.paykit.retry", func(c context.Context) error {
		return r.broker.Consume(c, queue.TopicRetry, r.handleRetry)
	})
	start("consume.paykit.dlq", func(c context.Context) error {
		return r.broker.Consume(c, queue.TopicDLQ, r.handleDLQ)
	})

	start("ticker.poller", r.runPoller)
	start("ticker.stuck_orders", r.runStuckOrderMonitor)
	start("ticker.reconcile", r.runReconcileTick)
	start("ticker.key_purge", r.runKeyPurgeTick)

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-ctx.Done():
		<-done
		return ctx.Err()
	case err := <-errCh:
		return err
	case <-done:
		return nil
	}
}

func (r *Runner) handleWebhook(ctx context.Context, msg queue.Message) error {
	var evt WebhookPayload
	if err := json.Unmarshal(msg.Payload, &evt); err != nil {
		return fmt.Errorf("decode webhook payload: %w", err)
	}
	if evt.PaymentOrderID == "" {
		return errors.New("webhook payload missing payment_order_id")
	}

	r.logger.Info("processing webhook event",
		"psp", evt.PSP,
		"event_id", evt.EventID,
		"order_id", evt.PaymentOrderID,
		"status", evt.Status,
	)

	if r.finalizer == nil {
		return errors.New("worker: no payment finalizer configured")
	}

	switch evt.Status {
	case string(paykit.ProviderStatusSuccess):
		return r.finalizer.HandleWebhookOutcome(ctx, evt.PaymentOrderID, evt.Token, true, "")
	case string(paykit.ProviderStatusFailed):
		return r.finalizer.HandleWebhookOutcome(ctx, evt.PaymentOrderID, evt.Token, false, evt.FailureReason)
	case string(paykit.ProviderStatusPending):
		// Nothing to apply yet; the order stays EXECUTING until a terminal event arrives.
		r.logger.Info("webhook status pending, no action", "event_id", evt.EventID)
		return nil
	default:
		return fmt.Errorf("unhandled webhook status %q", evt.Status)
	}
}

func (r *Runner) handlePayoutRequest(ctx context.Context, msg queue.Message) error {
	var job PayoutJobPayload
	if err := json.Unmarshal(msg.Payload, &job); err != nil {
		return fmt.Errorf("decode payout job payload: %w", err)
	}
	if job.PayoutID == "" {
		return errors.New("payout payload missing payout_id")
	}

	r.logger.Info("processing payout request", "payout_id", job.PayoutID)
	return nil
}

func (r *Runner) handleRetry(ctx context.Context, msg queue.Message) error {
	if rawNotBefore, ok := msg.Headers[queue.HeaderNotBefore]; ok && rawNotBefore != "" {
		notBefore, err := time.Parse(time.RFC3339Nano, rawNotBefore)
		if err == nil {
			wait := time.Until(notBefore)
			if wait > 0 {
				timer := time.NewTimer(wait)
				defer timer.Stop()
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-timer.C:
				}
			}
		}
	}

	targetTopic := msg.Headers[queue.HeaderOrigTopic]
	if targetTopic == "" {
		targetTopic = queue.TopicPSPWebhooks
	}

	headers := make(map[string]string, len(msg.Headers))
	for k, v := range msg.Headers {
		if k != queue.HeaderNotBefore {
			headers[k] = v
		}
	}

	return r.broker.Publish(ctx, queue.Message{
		Topic:   targetTopic,
		Key:     msg.Key,
		Payload: msg.Payload,
		Headers: headers,
	})
}

func (r *Runner) handleDLQ(ctx context.Context, msg queue.Message) error {
	r.logger.Error("dead-letter message recorded",
		"key", string(msg.Key),
		"orig_topic", msg.Headers[queue.HeaderOrigTopic],
		"attempt", msg.Headers[queue.HeaderAttempt],
		"error", msg.Headers[queue.HeaderError],
		"payload_bytes", len(msg.Payload),
	)
	return nil
}

func (r *Runner) runPoller(ctx context.Context) error {
	ticker := time.NewTicker(r.cfg.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			r.logger.Debug("poller tick: checking pending payment orders")
		}
	}
}

func (r *Runner) runStuckOrderMonitor(ctx context.Context) error {
	ticker := time.NewTicker(r.cfg.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			r.logger.Debug("stuck-order monitor tick", "threshold", r.cfg.StuckOrderTimeout)
		}
	}
}

func (r *Runner) runReconcileTick(ctx context.Context) error {
	ticker := time.NewTicker(r.cfg.ReconcileInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			r.logger.Debug("reconciliation tick")
		}
	}
}

func (r *Runner) runKeyPurgeTick(ctx context.Context) error {
	ticker := time.NewTicker(r.cfg.KeyPurgeInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			r.logger.Debug("expired idempotency key purge tick")
		}
	}
}
