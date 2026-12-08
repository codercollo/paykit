package stripe

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/codercollo/paykit"
	"github.com/codercollo/paykit/money"
)

const (
	defaultBaseURL          = "https://api.stripe.com"
	defaultWebhookTolerance = 5 * time.Minute
)

var (
	ErrMissingAPIKey       = errors.New("stripe: api key is required")
	ErrMissingSignature    = errors.New("stripe: missing Stripe-Signature header")
	ErrInvalidSignatureFmt = errors.New("stripe: invalid Stripe-Signature format")
	ErrInvalidTimestamp    = errors.New("stripe: invalid webhook timestamp")
	ErrTimestampExpired    = errors.New("stripe: webhook timestamp outside tolerance")
	ErrSignatureMismatch   = errors.New("stripe: webhook signature mismatch")
)

type Config struct {
	Name             string
	APIKey           string
	WebhookSecret    string
	BaseURL          string
	WebhookTolerance time.Duration
	HTTPClient       *http.Client
}

type Adapter struct {
	name             string
	apiKey           string
	webhookSecret    string
	baseURL          string
	webhookTolerance time.Duration
	httpClient       *http.Client
}

func New(cfg Config) (*Adapter, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, ErrMissingAPIKey
	}

	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		name = "stripe"
	}

	baseURL := strings.TrimRight(cfg.BaseURL, "/")
	if baseURL == "" {
		baseURL = defaultBaseURL
	}

	tolerance := cfg.WebhookTolerance
	if tolerance <= 0 {
		tolerance = defaultWebhookTolerance
	}

	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}

	return &Adapter{
		name:             name,
		apiKey:           cfg.APIKey,
		webhookSecret:    cfg.WebhookSecret,
		baseURL:          baseURL,
		webhookTolerance: tolerance,
		httpClient:       client,
	}, nil
}

func (a *Adapter) Name() string {
	return a.name
}

func (a *Adapter) Register(ctx context.Context, req paykit.RegisterRequest) (string, error) {
	if req.PaymentOrderID == "" {
		return "", errors.New("stripe: payment order id is required")
	}
	if req.Amount.Minor <= 0 {
		return "", errors.New("stripe: amount must be positive")
	}

	form := fmt.Sprintf(
		"amount=%d&currency=%s&metadata[payment_order_id]=%s&metadata[checkout_id]=%s&metadata[buyer_id]=%s&metadata[seller_account]=%s",
		req.Amount.Minor,
		strings.ToLower(req.Amount.Currency),
		req.PaymentOrderID,
		req.CheckoutID,
		req.BuyerID,
		req.SellerAccount,
	)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/v1/payment_intents", bytes.NewBufferString(form))
	if err != nil {
		return "", fmt.Errorf("stripe: build payment intent request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+a.apiKey)
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if req.Nonce != "" {
		httpReq.Header.Set("Idempotency-Key", req.Nonce)
	}

	resp, err := a.httpClient.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("stripe: create payment intent: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	var body struct {
		ID    string `json:"id"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error,omitempty"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", fmt.Errorf("stripe: decode payment intent response: %w", err)
	}
	if resp.StatusCode >= http.StatusBadRequest {
		if body.Error != nil && body.Error.Message != "" {
			return "", fmt.Errorf("stripe: api error (%d): %s", resp.StatusCode, body.Error.Message)
		}
		return "", fmt.Errorf("stripe: api status %d", resp.StatusCode)
	}
	if body.ID == "" {
		return "", errors.New("stripe: missing payment intent id in response")
	}

	return body.ID, nil
}

func (a *Adapter) Status(ctx context.Context, token string) (paykit.ProviderStatus, error) {
	if token == "" {
		return "", errors.New("stripe: token is required")
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL+"/v1/payment_intents/"+token, nil)
	if err != nil {
		return "", fmt.Errorf("stripe: build get intent request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+a.apiKey)

	resp, err := a.httpClient.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("stripe: fetch payment intent: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	var body struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", fmt.Errorf("stripe: decode payment intent status: %w", err)
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return "", fmt.Errorf("stripe: status check failed with %d", resp.StatusCode)
	}

	switch body.Status {
	case "succeeded":
		return paykit.ProviderStatusSuccess, nil
	case "canceled", "requires_payment_method":
		return paykit.ProviderStatusFailed, nil
	default:
		return paykit.ProviderStatusPending, nil
	}
}

func (a *Adapter) ParseWebhook(r *http.Request, payload []byte) (paykit.WebhookEvent, error) {
	sigHeader := r.Header.Get("Stripe-Signature")
	if sigHeader == "" {
		return paykit.WebhookEvent{}, ErrMissingSignature
	}

	if a.webhookSecret != "" {
		if err := verifyStripeSignature(payload, sigHeader, a.webhookSecret, time.Now().UTC(), a.webhookTolerance); err != nil {
			return paykit.WebhookEvent{}, err
		}
	}

	var envelope struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Created int64  `json:"created"`
		Data    struct {
			Object struct {
				ID               string            `json:"id"`
				Status           string            `json:"status"`
				Metadata         map[string]string `json:"metadata"`
				LastPaymentError *struct {
					Code string `json:"code"`
				} `json:"last_payment_error,omitempty"`
			} `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return paykit.WebhookEvent{}, fmt.Errorf("stripe: decode webhook payload: %w", err)
	}

	status := mapStripeEventStatus(envelope.Type, envelope.Data.Object.Status)
	var failureCode string
	if envelope.Data.Object.LastPaymentError != nil {
		failureCode = envelope.Data.Object.LastPaymentError.Code
	}

	occurredAt := time.Now().UTC()
	if envelope.Created > 0 {
		occurredAt = time.Unix(envelope.Created, 0).UTC()
	}

	return paykit.WebhookEvent{
		EventID:        envelope.ID,
		PSP:            a.name,
		PaymentOrderID: envelope.Data.Object.Metadata["payment_order_id"],
		Token:          envelope.Data.Object.ID,
		Status:         status,
		FailureCode:    failureCode,
		OccurredAt:     occurredAt,
	}, nil
}

// ParseSettlement parses CSV rows with columns:
// payment_order_id,token,amount,currency,status,settled_at(RFC3339).
func (a *Adapter) ParseSettlement(ctx context.Context, rd io.Reader) ([]paykit.SettlementRecord, error) {
	reader := csv.NewReader(rd)
	var records []paykit.SettlementRecord
	rowIdx := 0

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		cols, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("stripe: read settlement csv: %w", err)
		}
		rowIdx++

		if len(cols) < 5 {
			return nil, fmt.Errorf("stripe: settlement row %d has %d columns, want at least 5", rowIdx, len(cols))
		}
		if rowIdx == 1 && strings.EqualFold(strings.TrimSpace(cols[0]), "payment_order_id") {
			continue
		}

		amt, err := money.Parse(strings.TrimSpace(cols[2]), strings.TrimSpace(cols[3]))
		if err != nil {
			return nil, fmt.Errorf("stripe: row %d money parse: %w", rowIdx, err)
		}

		var settledAt time.Time
		if len(cols) >= 6 && strings.TrimSpace(cols[5]) != "" {
			parsedTime, err := time.Parse(time.RFC3339, strings.TrimSpace(cols[5]))
			if err != nil {
				return nil, fmt.Errorf("stripe: row %d settled_at parse: %w", rowIdx, err)
			}
			settledAt = parsedTime.UTC()
		}

		records = append(records, paykit.SettlementRecord{
			PaymentOrderID: strings.TrimSpace(cols[0]),
			Token:          strings.TrimSpace(cols[1]),
			Amount:         amt,
			Status:         mapStripeEventStatus("", strings.TrimSpace(cols[4])),
			SettledAt:      settledAt,
		})
	}

	return records, nil
}

func verifyStripeSignature(payload []byte, header string, secret string, now time.Time, tolerance time.Duration) error {
	var timestampSec int64
	var signatures []string

	for _, part := range strings.Split(header, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "t":
			ts, err := strconv.ParseInt(kv[1], 10, 64)
			if err != nil {
				return ErrInvalidTimestamp
			}
			timestampSec = ts
		case "v1":
			if kv[1] != "" {
				signatures = append(signatures, kv[1])
			}
		}
	}

	if timestampSec == 0 || len(signatures) == 0 {
		return ErrInvalidSignatureFmt
	}

	eventTime := time.Unix(timestampSec, 0).UTC()
	delta := now.Sub(eventTime)
	if delta < 0 {
		delta = -delta
	}
	if delta > tolerance {
		return ErrTimestampExpired
	}

	signedPayload := strconv.FormatInt(timestampSec, 10) + "." + string(payload)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(signedPayload))
	expectedHex := hex.EncodeToString(mac.Sum(nil))

	for _, sig := range signatures {
		if hmac.Equal([]byte(strings.ToLower(sig)), []byte(expectedHex)) {
			return nil
		}
	}

	return ErrSignatureMismatch
}

func mapStripeEventStatus(eventType string, objectStatus string) paykit.ProviderStatus {
	switch {
	case eventType == "payment_intent.succeeded", strings.EqualFold(objectStatus, "succeeded"), strings.EqualFold(objectStatus, "SUCCESS"):
		return paykit.ProviderStatusSuccess
	case eventType == "payment_intent.payment_failed", eventType == "payment_intent.canceled", strings.EqualFold(objectStatus, "canceled"), strings.EqualFold(objectStatus, "requires_payment_method"), strings.EqualFold(objectStatus, "FAILED"):
		return paykit.ProviderStatusFailed
	default:
		return paykit.ProviderStatusPending
	}
}
