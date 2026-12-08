package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/codercollo/paykit/internal/db"
	sqlcdb "github.com/codercollo/paykit/internal/db/sqlc"
	"github.com/codercollo/paykit/money"
	"github.com/jackc/pgx/v5"
)

type Classification string

const (
	ClassificationAuto    Classification = "AUTO"
	ClassificationManual  Classification = "MANUAL"
	ClassificationUnknown Classification = "UNKNOWN"
)

type SettlementRecord struct {
	SettlementID   string
	PaymentOrderID string
	ProviderRef    string
	Amount         string
	Currency       string
	Status         string
}

type ReconcileItemResult struct {
	SettlementID   string
	PaymentOrderID string
	Classification Classification
	ExpectedMinor  int64
	ActualMinor    int64
	DeltaMinor     int64
	Currency       string
	Reason         string
}

type ReconcileSummary struct {
	Total        int
	AutoMatched  int
	ManualReview int
	Unknown      int
	Results      []ReconcileItemResult
}

type ReconcileService struct {
	store              db.Store
	autoAdjustMaxMinor int64
}

func NewReconcileService(store db.Store, autoAdjustMaxMinor int64) *ReconcileService {
	if autoAdjustMaxMinor < 0 {
		autoAdjustMaxMinor = 0
	}
	return &ReconcileService{
		store:              store,
		autoAdjustMaxMinor: autoAdjustMaxMinor,
	}
}

func (s *ReconcileService) ReconcileBatch(ctx context.Context, records []SettlementRecord) (ReconcileSummary, error) {
	summary := ReconcileSummary{
		Total:   len(records),
		Results: make([]ReconcileItemResult, 0, len(records)),
	}

	for _, rec := range records {
		item, err := s.ReconcileOne(ctx, rec)
		if err != nil {
			return ReconcileSummary{}, err
		}
		summary.Results = append(summary.Results, item)

		switch item.Classification {
		case ClassificationAuto:
			summary.AutoMatched++
		case ClassificationManual:
			summary.ManualReview++
		case ClassificationUnknown:
			summary.Unknown++
		}
	}

	return summary, nil
}

func (s *ReconcileService) ReconcileOne(ctx context.Context, rec SettlementRecord) (ReconcileItemResult, error) {
	if rec.PaymentOrderID == "" {
		return ReconcileItemResult{
			SettlementID:   rec.SettlementID,
			Classification: ClassificationUnknown,
			Currency:       rec.Currency,
			Reason:         "missing payment_order_id in settlement record",
		}, nil
	}

	settledAmt, err := money.Parse(rec.Amount, rec.Currency)
	if err != nil {
		return ReconcileItemResult{}, fmt.Errorf("parse settlement amount for order %s: %w", rec.PaymentOrderID, err)
	}

	var order sqlcdb.PaymentOrder
	notFound := false

	err = s.store.ExecTx(ctx, func(q *sqlcdb.Queries) error {
		row, err := q.GetPaymentOrder(ctx, rec.PaymentOrderID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				notFound = true
				return nil
			}
			return fmt.Errorf("lookup payment order %s: %w", rec.PaymentOrderID, err)
		}
		order = row
		return nil
	})
	if err != nil {
		return ReconcileItemResult{}, err
	}

	if notFound {
		return ReconcileItemResult{
			SettlementID:   rec.SettlementID,
			PaymentOrderID: rec.PaymentOrderID,
			Classification: ClassificationUnknown,
			ActualMinor:    settledAmt.Minor,
			Currency:       settledAmt.Currency,
			Reason:         "payment order not found in ledger",
		}, nil
	}

	deltaMinor := settledAmt.Minor - order.AmountMinor
	absDelta := deltaMinor
	if absDelta < 0 {
		absDelta = -absDelta
	}

	if order.Currency != settledAmt.Currency {
		return ReconcileItemResult{
			SettlementID:   rec.SettlementID,
			PaymentOrderID: rec.PaymentOrderID,
			Classification: ClassificationManual,
			ExpectedMinor:  order.AmountMinor,
			ActualMinor:    settledAmt.Minor,
			DeltaMinor:     deltaMinor,
			Currency:       order.Currency,
			Reason:         fmt.Sprintf("currency mismatch: order=%s settlement=%s", order.Currency, settledAmt.Currency),
		}, nil
	}

	if order.Status == "SUCCESS" && absDelta <= s.autoAdjustMaxMinor {
		reason := "exact match"
		if absDelta > 0 {
			reason = fmt.Sprintf("within auto-adjust tolerance (%d minor units)", absDelta)
		}
		return ReconcileItemResult{
			SettlementID:   rec.SettlementID,
			PaymentOrderID: rec.PaymentOrderID,
			Classification: ClassificationAuto,
			ExpectedMinor:  order.AmountMinor,
			ActualMinor:    settledAmt.Minor,
			DeltaMinor:     deltaMinor,
			Currency:       order.Currency,
			Reason:         reason,
		}, nil
	}

	return ReconcileItemResult{
		SettlementID:   rec.SettlementID,
		PaymentOrderID: rec.PaymentOrderID,
		Classification: ClassificationManual,
		ExpectedMinor:  order.AmountMinor,
		ActualMinor:    settledAmt.Minor,
		DeltaMinor:     deltaMinor,
		Currency:       order.Currency,
		Reason:         fmt.Sprintf("order status=%s delta_minor=%d requires review", order.Status, deltaMinor),
	}, nil
}
