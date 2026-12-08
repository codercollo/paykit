package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/codercollo/paykit"
	"github.com/codercollo/paykit/internal/db"
	sqlcdb "github.com/codercollo/paykit/internal/db/sqlc"
	"github.com/codercollo/paykit/internal/queue"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

type WebhookPublisher interface {
	Publish(ctx context.Context, msg queue.Message) error
}

type WebhookHandler struct {
	logger    *slog.Logger
	store     db.Store
	providers map[string]paykit.PSP
	publisher WebhookPublisher
}

func NewWebhookHandler(
	logger *slog.Logger,
	store db.Store,
	providers map[string]paykit.PSP,
	publisher WebhookPublisher,
) *WebhookHandler {
	if logger == nil {
		logger = slog.Default()
	}
	if providers == nil {
		providers = make(map[string]paykit.PSP)
	}
	return &WebhookHandler{
		logger:    logger,
		store:     store,
		providers: providers,
		publisher: publisher,
	}
}

func (h *WebhookHandler) Handle(c *gin.Context) {
	pspName := c.Param("psp")
	if pspName == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing psp name"})
		return
	}

	psp, ok := h.providers[pspName]
	if !ok || psp == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "unknown psp provider"})
		return
	}

	rawBody, err := io.ReadAll(c.Request.Body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "failed to read webhook payload"})
		return
	}

	event, err := psp.ParseWebhook(c.Request, rawBody)
	if err != nil {
		h.logger.Warn("webhook signature or payload verification failed",
			"psp", pspName,
			"error", err,
		)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid webhook"})
		return
	}

	eventID := event.EventID
	if eventID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing webhook event_id"})
		return
	}

	ctx := c.Request.Context()
	created := false

	if h.store != nil {
		err := h.store.ExecTx(ctx, func(q *sqlcdb.Queries) error {
			_, err := q.CreateWebhookEvent(ctx, sqlcdb.CreateWebhookEventParams{
				Psp:        pspName,
				PspEventID: eventID,
				Payload:    rawBody,
			})
			if err == nil {
				created = true
				return nil
			}
			if errors.Is(err, pgx.ErrNoRows) {
				created = false
				return nil
			}
			return fmt.Errorf("create webhook event: %w", err)
		})
		if err != nil {
			h.logger.Error("failed to persist webhook event",
				"psp", pspName,
				"event_id", eventID,
				"error", err,
			)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to record webhook event"})
			return
		}
	} else {
		created = true
	}

	if !created {
		c.JSON(http.StatusOK, gin.H{
			"status":       "duplicate",
			"psp":          pspName,
			"event_id":     eventID,
			"deduplicated": true,
		})
		return
	}

	if h.publisher != nil {
		envelope, err := json.Marshal(map[string]any{
			"psp":              pspName,
			"event_id":         eventID,
			"payment_order_id": event.PaymentOrderID,
			"token":            event.Token,
			"status":           string(event.Status),
			"received_at":      time.Now().UTC().Format(time.RFC3339Nano),
		})

		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to encode webhook event"})
			return
		}

		msgKey := []byte(event.PaymentOrderID)
		if len(msgKey) == 0 {
			msgKey = []byte(eventID)
		}

		if err := h.publisher.Publish(ctx, queue.Message{
			Topic:   queue.TopicPSPWebhooks,
			Key:     msgKey,
			Payload: envelope,
			Headers: map[string]string{
				"psp":      pspName,
				"event_id": eventID,
			},
		}); err != nil {
			h.logger.Error("failed to publish webhook event to kafka",
				"psp", pspName,
				"event_id", eventID,
				"error", err,
			)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to enqueue webhook event"})
			return
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"status":   "accepted",
		"psp":      pspName,
		"event_id": eventID,
	})
}
