package paykit

import (
	"context"

	"github.com/codercollo/paykit/money"
)

type CreatePaymentRequest struct {
	CheckoutID    string
	BuyerID       string
	RedirectURL   string
	PaymentOrders []CreatePaymentOrderInput
}

type CreatePaymentOrderInput struct {
	PaymentOrderID string
	SellerAccount  string
	Amount         money.Money
}

type OrderSummary struct {
	PaymentOrderID string
	SellerAccount  string
	Amount         money.Money
	Status         string
	PSPToken       string
}

type CreatePaymentResponse struct {
	CheckoutID string
	Orders     []OrderSummary
}

type Config struct {
	PSP         PSP
	Payout      PayoutProvider
	Risk        RiskChecker
	Environment string
}

type Client struct {
	cfg Config
}

func New(cfg Config) *Client {
	if cfg.Risk == nil {
		cfg.Risk = AllowAll{}
	}
	return &Client{cfg: cfg}
}

func (c *Client) PSP() PSP {
	return c.cfg.PSP
}

func (c *Client) RegisterCheckout(ctx context.Context, req CreatePaymentRequest) (CreatePaymentResponse, error) {
	orders := make([]OrderSummary, 0, len(req.PaymentOrders))
	for _, o := range req.PaymentOrders {
		tok, err := c.cfg.PSP.Register(ctx, RegisterRequest{
			PaymentOrderID: o.PaymentOrderID,
			CheckoutID:     req.CheckoutID,
			BuyerID:        req.BuyerID,
			SellerAccount:  o.SellerAccount,
			Amount:         o.Amount,
			RedirectURL:    req.RedirectURL,
			Nonce:          o.PaymentOrderID,
		})
		if err != nil {
			return CreatePaymentResponse{}, err
		}
		orders = append(orders, OrderSummary{
			PaymentOrderID: o.PaymentOrderID,
			SellerAccount:  o.SellerAccount,
			Amount:         o.Amount,
			Status:         string(ProviderStatusPending),
			PSPToken:       tok,
		})
	}
	return CreatePaymentResponse{
		CheckoutID: req.CheckoutID,
		Orders:     orders,
	}, nil
}
