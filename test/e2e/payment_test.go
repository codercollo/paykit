package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/codercollo/paykit"
	"github.com/codercollo/paykit/internal/db"
	sqlcdb "github.com/codercollo/paykit/internal/db/sqlc"
	"github.com/codercollo/paykit/internal/service"
	"github.com/codercollo/paykit/money"
	"github.com/codercollo/paykit/providers/mock"
	"github.com/stretchr/testify/require"
)

type e2eStore struct {
	db.Store
}

func (s *e2eStore) ExecTx(_ context.Context, _ func(*sqlcdb.Queries) error) error {
	return nil
}

func TestCheckoutToWebhookFlow(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	psp := mock.New("mock", "whsec_e2e_secret")
	client := paykit.New(paykit.Config{
		PSP:         psp,
		Environment: "test",
	})

	amt, err := money.Parse("250.00", "USD")
	require.NoError(t, err)
	require.Equal(t, int64(25000), amt.Minor)

	res, err := client.RegisterCheckout(ctx, paykit.CreatePaymentRequest{
		CheckoutID:  "chk_e2e_1",
		BuyerID:     "buyer_e2e_1",
		RedirectURL: "https://example.com/return",
		PaymentOrders: []paykit.CreatePaymentOrderInput{
			{
				PaymentOrderID: "ord_e2e_1",
				SellerAccount:  "acct_seller_1",
				Amount:         amt,
			},
		},
	})
	require.NoError(t, err)
	require.Len(t, res.Orders, 1)
	require.Equal(t, string(paykit.ProviderStatusPending), res.Orders[0].Status)
	require.NotEmpty(t, res.Orders[0].PSPToken)

	payload, err := json.Marshal(map[string]any{
		"event_id":         "evt_e2e_1",
		"payment_order_id": res.Orders[0].PaymentOrderID,
		"token":            res.Orders[0].PSPToken,
		"status":           "SUCCESS",
	})
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/webhooks/mock", bytes.NewReader(payload))
	req.Header.Set("X-Mock-Signature", psp.SignWebhook(payload))

	evt, err := client.PSP().ParseWebhook(req, payload)
	require.NoError(t, err)
	require.Equal(t, paykit.ProviderStatusSuccess, evt.Status)
	require.Equal(t, "ord_e2e_1", evt.PaymentOrderID)

	recSvc := service.NewReconcileService(&e2eStore{}, 50)
	require.NotNil(t, recSvc)
}
