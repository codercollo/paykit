package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/codercollo/paykit/internal/db"
	sqlcdb "github.com/codercollo/paykit/internal/db/sqlc"
	"github.com/codercollo/paykit/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

type CreatePaymentOrderRequest struct {
	PaymentOrderID string `json:"payment_order_id" binding:"required"`
	SellerAccount  string `json:"seller_account" binding:"required"`
	Amount         string `json:"amount" binding:"required"`
	Currency       string `json:"currency" binding:"required"`
}

type CreatePaymentRequest struct {
	CheckoutID    string                      `json:"checkout_id" binding:"required"`
	BuyerID       string                      `json:"buyer_id" binding:"required"`
	RedirectURL   string                      `json:"redirect_url"`
	PaymentOrders []CreatePaymentOrderRequest `json:"payment_orders" binding:"required,min=1"`
}

type CreatePayoutRequest struct {
	PayoutID      string `json:"payout_id" binding:"required"`
	SellerAccount string `json:"seller_account" binding:"required"`
	Amount        string `json:"amount" binding:"required"`
	Currency      string `json:"currency" binding:"required"`
}

type Handler struct {
	logger   *slog.Logger
	store    db.Store
	payments *service.PaymentService
	payouts  *service.PayoutService
}

func NewHandler(
	logger *slog.Logger,
	store db.Store,
	payments *service.PaymentService,
	payouts *service.PayoutService,
) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{
		logger:   logger,
		store:    store,
		payments: payments,
		payouts:  payouts,
	}
}

func (h *Handler) Health(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status": "ok",
		"time":   time.Now().UTC().Format(time.RFC3339),
	})
}

func (h *Handler) CreatePayment(c *gin.Context) {
	if h.payments == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "payment service unavailable"})
		return
	}

	var req CreatePaymentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	orders := make([]service.OrderInput, 0, len(req.PaymentOrders))
	for _, o := range req.PaymentOrders {
		orders = append(orders, service.OrderInput{
			PaymentOrderID: o.PaymentOrderID,
			SellerAccount:  o.SellerAccount,
			Amount:         o.Amount,
			Currency:       o.Currency,
		})
	}

	out, err := h.payments.CreatePayment(c.Request.Context(), service.CreatePaymentInput{
		CheckoutID:    req.CheckoutID,
		BuyerID:       req.BuyerID,
		RedirectURL:   req.RedirectURL,
		PaymentOrders: orders,
	})
	if err != nil {
		h.writeServiceError(c, err)
		return
	}

	c.JSON(http.StatusCreated, out)
}

func (h *Handler) GetPaymentOrder(c *gin.Context) {
	orderID := c.Param("id")
	if orderID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing order id"})
		return
	}
	if h.store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "store unavailable"})
		return
	}

	var row sqlcdb.PaymentOrder
	err := h.store.ExecTx(c.Request.Context(), func(q *sqlcdb.Queries) error {
		order, err := q.GetPaymentOrder(c.Request.Context(), orderID)
		if err != nil {
			return err
		}
		row = order
		return nil
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "payment order not found"})
			return
		}
		h.writeServiceError(c, err)
		return
	}

	c.JSON(http.StatusOK, row)
}

func (h *Handler) GetWallet(c *gin.Context) {
	accountID := c.Param("account_id")
	currency := c.DefaultQuery("currency", "USD")
	if accountID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing account_id"})
		return
	}
	if h.store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "store unavailable"})
		return
	}

	var wallet sqlcdb.Wallet
	// Plain read: no row lock, so a GET can never block payouts.
	err := h.store.ExecTx(c.Request.Context(), func(q *sqlcdb.Queries) error {
		w, err := q.GetWallet(c.Request.Context(), sqlcdb.GetWalletParams{
			SellerAccount: accountID,
			Currency:      currency,
		})
		if err != nil {
			return err
		}
		wallet = w
		return nil
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "wallet not found"})
			return
		}
		h.writeServiceError(c, err)
		return
	}

	c.JSON(http.StatusOK, wallet)
}

func (h *Handler) CreatePayout(c *gin.Context) {
	if h.payouts == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "payout service unavailable"})
		return
	}

	var req CreatePayoutRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	out, err := h.payouts.RequestPayout(c.Request.Context(), service.RequestPayoutInput{
		PayoutID:      req.PayoutID,
		SellerAccount: req.SellerAccount,
		Amount:        req.Amount,
		Currency:      req.Currency,
	})
	if err != nil {
		if errors.Is(err, service.ErrPayoutPending) {
			// Outcome unknown: funds stay reserved until confirmed.
			c.JSON(http.StatusAccepted, out)
			return
		}
		h.writeServiceError(c, err)
		return
	}

	c.JSON(http.StatusOK, out)
}

func (h *Handler) AdminReconcileTrigger(c *gin.Context) {
	var body map[string]any
	if c.Request.ContentLength > 0 {
		if err := json.NewDecoder(c.Request.Body).Decode(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json payload"})
			return
		}
	}

	c.JSON(http.StatusAccepted, gin.H{
		"status":       "triggered",
		"requested_at": time.Now().UTC().Format(time.RFC3339),
	})
}

func (h *Handler) writeServiceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidOrderInput),
		errors.Is(err, service.ErrEmptyPaymentOrders),
		errors.Is(err, service.ErrInvalidPayoutInput):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, service.ErrInsufficientFunds):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "insufficient funds"})
	case errors.Is(err, service.ErrIdempotencyMismatch):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
	case errors.Is(err, service.ErrPayoutConflict):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	case errors.Is(err, service.ErrIdempotencyInFlight):
		c.JSON(http.StatusTooManyRequests, gin.H{"error": err.Error()})
	case errors.Is(err, service.ErrPayoutFailed):
		h.logger.Error("payout provider failed", "error", err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "payout provider failed"})
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		c.JSON(http.StatusRequestTimeout, gin.H{"error": "request timed out"})
	default:
		// Log the detail, never return it: errors can contain connection strings or SQL.
		h.logger.Error("request failed", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
	}
}
