package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/codercollo/paykit"
	"github.com/codercollo/paykit/internal/domain"
	"github.com/codercollo/paykit/money"
	"github.com/codercollo/paykit/providers/mock"
	"github.com/stretchr/testify/require"
)

func TestOrderStatusTerminalAndTransitionRules(t *testing.T) {
	require.False(t, domain.StatusNotStarted.Terminal())
	require.False(t, domain.StatusExecuting.Terminal())
	require.True(t, domain.StatusSuccess.Terminal())
	require.True(t, domain.StatusFailed.Terminal())

	require.NoError(t, domain.ValidateTransition(domain.StatusNotStarted, domain.StatusExecuting))
	require.NoError(t, domain.ValidateTransition(domain.StatusExecuting, domain.StatusSuccess))
	require.NoError(t, domain.ValidateTransition(domain.StatusExecuting, domain.StatusFailed))
	require.Error(t, domain.ValidateTransition(domain.StatusSuccess, domain.StatusFailed))
	require.Error(t, domain.ValidateTransition(domain.StatusFailed, domain.StatusExecuting))
}

func TestCreatePaymentValidation(t *testing.T) {
	ctx := context.Background()
	psp := mock.New("mock_psp", "whsec_test")
	svc := NewPaymentService(nil, nil, psp, nil)

	_, err := svc.CreatePayment(ctx, CreatePaymentInput{})
	require.ErrorIs(t, err, ErrInvalidOrderInput)

	_, err = svc.CreatePayment(ctx, CreatePaymentInput{
		CheckoutID: "chk_1",
		BuyerID:    "buyer_1",
	})
	require.ErrorIs(t, err, ErrEmptyPaymentOrders)

	_, err = svc.CreatePayment(ctx, CreatePaymentInput{
		CheckoutID: "chk_1",
		BuyerID:    "buyer_1",
		PaymentOrders: []OrderInput{
			{PaymentOrderID: "ord_1", SellerAccount: "acc_1", Amount: "0.00", Currency: "USD"},
		},
	})
	require.ErrorIs(t, err, ErrInvalidOrderInput)
}

func TestMockPSPIdempotentRegistrationAndWebhookSignature(t *testing.T) {
	ctx := context.Background()
	psp := mock.New("stripe_mock", "secret_123")

	amt, err := money.Parse("129.00", "USD")
	require.NoError(t, err)

	req := paykit.RegisterRequest{
		PaymentOrderID: "ord_100",
		CheckoutID:     "chk_100",
		BuyerID:        "buyer_42",
		SellerAccount:  "seller_9",
		Amount:         amt,
		Nonce:          "ord_100",
	}

	tok1, err := psp.Register(ctx, req)
	require.NoError(t, err)
	require.NotEmpty(t, tok1)

	// Same nonce must return the exact same PSP token.
	tok2, err := psp.Register(ctx, req)
	require.NoError(t, err)
	require.Equal(t, tok1, tok2)

	// Simulated transient failure on next registration followed by recovery.
	psp.SetRegistrationError("ord_200", errors.New("upstream timeout"))
	_, err = psp.Register(ctx, paykit.RegisterRequest{
		PaymentOrderID: "ord_200",
		Nonce:          "ord_200",
	})
	require.Error(t, err)

	tok200, err := psp.Register(ctx, paykit.RegisterRequest{
		PaymentOrderID: "ord_200",
		Nonce:          "ord_200",
	})
	require.NoError(t, err)
	require.NotEmpty(t, tok200)

	// Signed webhook verification.
	payload := []byte(`{"event_id":"evt_1","payment_order_id":"ord_100","token":"` + tok1 + `","status":"SUCCESS"}`)
	httpReq := httptest.NewRequest(http.MethodPost, "/webhooks/stripe_mock", nil)
	httpReq.Header.Set("X-Mock-Signature", psp.SignWebhook(payload))

	ev, err := psp.ParseWebhook(httpReq, payload)
	require.NoError(t, err)
	require.Equal(t, "evt_1", ev.EventID)
	require.Equal(t, "ord_100", ev.PaymentOrderID)
	require.Equal(t, paykit.ProviderStatusSuccess, ev.Status)

	badReq := httptest.NewRequest(http.MethodPost, "/webhooks/stripe_mock", nil)
	badReq.Header.Set("X-Mock-Signature", "deadbeef")
	_, err = psp.ParseWebhook(badReq, payload)
	require.ErrorIs(t, err, mock.ErrInvalidSignature)
}
