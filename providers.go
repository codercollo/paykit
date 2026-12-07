package paykit

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/codercollo/paykit/money"
)

type ProviderStatus string

const (
	ProviderStatusPending ProviderStatus = "PENDING"
	ProviderStatusSuccess ProviderStatus = "SUCCESS"
	ProviderStatusFailed  ProviderStatus = "FAILED"
)

type RegisterRequest struct {
	PaymentOrderID string
	CheckoutID     string
	BuyerID        string
	SellerAccount  string
	Amount         money.Money
	RedirectURL    string
	Nonce          string
}

type WebhookEvent struct {
	EventID        string
	PSP            string
	PaymentOrderID string
	Token          string
	Status         ProviderStatus
	FailureCode    string
	OccurredAt     time.Time
}

type SettlementRecord struct {
	PaymentOrderID string
	Token          string
	Amount         money.Money
	Status         ProviderStatus
	SettledAt      time.Time
}

type PSP interface {
	Name() string
	// Nonce is the PSP idempotency key: same nonce => same token.
	Register(ctx context.Context, r RegisterRequest) (token string, err error)
	Status(ctx context.Context, token string) (ProviderStatus, error)
	ParseWebhook(r *http.Request, body []byte) (WebhookEvent, error)
	ParseSettlement(ctx context.Context, rd io.Reader) ([]SettlementRecord, error)
}

type PayoutRequest struct {
	PayoutID      string
	SellerAccount string
	Amount        money.Money
}

type PayoutProvider interface {
	Execute(ctx context.Context, r PayoutRequest) (ref string, err error)
	Status(ctx context.Context, ref string) (ProviderStatus, error)
}

type RiskDecision string

const (
	RiskAllow  RiskDecision = "ALLOW"
	RiskDeny   RiskDecision = "DENY"
	RiskReview RiskDecision = "REVIEW"
)

type RiskInput struct {
	CheckoutID    string
	BuyerID       string
	SellerAccount string
	Amount        money.Money
}

type RiskChecker interface {
	Check(ctx context.Context, in RiskInput) (RiskDecision, error)
}

type AllowAll struct{}

func (AllowAll) Check(_ context.Context, _ RiskInput) (RiskDecision, error) {
	return RiskAllow, nil
}
