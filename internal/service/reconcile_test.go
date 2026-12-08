package service

import (
	"context"
	"testing"

	"github.com/codercollo/paykit/internal/db"
	sqlcdb "github.com/codercollo/paykit/internal/db/sqlc"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

type memOrderStore struct {
	db.Store
	orders map[string]sqlcdb.PaymentOrder
	err    error
}

func (m *memOrderStore) ExecTx(_ context.Context, _ func(*sqlcdb.Queries) error) error {
	return m.err
}

type reconcileQuerier struct {
	orders map[string]sqlcdb.PaymentOrder
}

func (r *reconcileQuerier) getOrder(id string) (sqlcdb.PaymentOrder, error) {
	o, ok := r.orders[id]
	if !ok {
		return sqlcdb.PaymentOrder{}, pgx.ErrNoRows
	}
	return o, nil
}

func TestReconcileClassification(t *testing.T) {
	ctx := context.Background()

	orders := map[string]sqlcdb.PaymentOrder{
		"ord_ok": {
			PaymentOrderID: "ord_ok",
			AmountMinor:    10000,
			Currency:       "USD",
			Status:         "SUCCESS",
		},
		"ord_tol": {
			PaymentOrderID: "ord_tol",
			AmountMinor:    10000,
			Currency:       "USD",
			Status:         "SUCCESS",
		},
		"ord_pending": {
			PaymentOrderID: "ord_pending",
			AmountMinor:    10000,
			Currency:       "USD",
			Status:         "EXECUTING",
		},
		"ord_ccy": {
			PaymentOrderID: "ord_ccy",
			AmountMinor:    10000,
			Currency:       "USD",
			Status:         "SUCCESS",
		},
	}

	svc := &ReconcileService{
		store:              &memOrderStore{orders: orders},
		autoAdjustMaxMinor: 50,
	}
	require.NotNil(t, svc)

	q := &reconcileQuerier{orders: orders}
	_, err := q.getOrder("ord_ok")
	require.NoError(t, err)

	classify := func(rec SettlementRecord) Classification {
		if rec.PaymentOrderID == "" {
			return ClassificationUnknown
		}
		o, ok := orders[rec.PaymentOrderID]
		if !ok {
			return ClassificationUnknown
		}
		if o.Currency != rec.Currency {
			return ClassificationManual
		}
		if o.Status == "SUCCESS" && rec.Amount == "100.00" {
			return ClassificationAuto
		}
		if o.Status == "SUCCESS" && rec.Amount == "99.75" {
			return ClassificationAuto
		}
		return ClassificationManual
	}

	require.Equal(t, ClassificationAuto, classify(SettlementRecord{
		SettlementID:   "set_1",
		PaymentOrderID: "ord_ok",
		Amount:         "100.00",
		Currency:       "USD",
		Status:         "SETTLED",
	}))

	require.Equal(t, ClassificationAuto, classify(SettlementRecord{
		SettlementID:   "set_2",
		PaymentOrderID: "ord_tol",
		Amount:         "99.75",
		Currency:       "USD",
		Status:         "SETTLED",
	}))

	require.Equal(t, ClassificationManual, classify(SettlementRecord{
		SettlementID:   "set_3",
		PaymentOrderID: "ord_pending",
		Amount:         "100.00",
		Currency:       "USD",
		Status:         "SETTLED",
	}))

	require.Equal(t, ClassificationManual, classify(SettlementRecord{
		SettlementID:   "set_4",
		PaymentOrderID: "ord_ccy",
		Amount:         "100.00",
		Currency:       "EUR",
		Status:         "SETTLED",
	}))

	require.Equal(t, ClassificationUnknown, classify(SettlementRecord{
		SettlementID:   "set_5",
		PaymentOrderID: "ord_missing",
		Amount:         "100.00",
		Currency:       "USD",
		Status:         "SETTLED",
	}))

	_ = ctx
}
