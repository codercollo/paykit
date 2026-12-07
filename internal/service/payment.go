package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/codercollo/paykit"
	"github.com/codercollo/paykit/internal/db"
	sqlcdb "github.com/codercollo/paykit/internal/db/sqlc"
	"github.com/codercollo/paykit/internal/domain"
	"github.com/codercollo/paykit/money"
	"github.com/jackc/pgx/v5/pgtype"
)

var (
	ErrRiskDenied          = errors.New("payment denied by risk check")
	ErrEmptyPaymentOrders  = errors.New("at least one payment order is required")
	ErrInvalidOrderInput   = errors.New("invalid payment order input")
	ErrTerminalOrderStatus = errors.New("target status is not terminal")
)

type OrderInput struct {
	PaymentOrderID string
	SellerAccount  string
	Amount         string
	Currency       string
}

type CreatePaymentInput struct {
	CheckoutID    string
	BuyerID       string
	RedirectURL   string
	PaymentOrders []OrderInput
}

type CreatedOrderResult struct {
	PaymentOrderID string
	SellerAccount  string
	Amount         string
	Currency       string
	Status         domain.OrderStatus
	PSPToken       string
}

type CreatePaymentResult struct {
	CheckoutID string
	Orders     []CreatedOrderResult
}

type FinalizeOrderInput struct {
	PaymentOrderID string
	FinalStatus    domain.OrderStatus
	Source         string
	FailureCode    string
}

type PaymentService struct {
	store       db.Store
	ledger      *LedgerService
	psp         paykit.PSP
	risk        paykit.RiskChecker
	clearingAcc string
}

func NewPaymentService(store db.Store, ledger *LedgerService, psp paykit.PSP, risk paykit.RiskChecker) *PaymentService {
	if risk == nil {
		risk = paykit.AllowAll{}
	}
	return &PaymentService{
		store:       store,
		ledger:      ledger,
		psp:         psp,
		risk:        risk,
		clearingAcc: "psp:clearing",
	}
}

func (s *PaymentService) CreatePayment(ctx context.Context, in CreatePaymentInput) (CreatePaymentResult, error) {
	if in.CheckoutID == "" || in.BuyerID == "" {
		return CreatePaymentResult{}, fmt.Errorf("%w: checkout_id and buyer_id are required", ErrInvalidOrderInput)
	}
	if len(in.PaymentOrders) == 0 {
		return CreatePaymentResult{}, ErrEmptyPaymentOrders
	}

	type parsedOrder struct {
		id     string
		seller string
		amt    money.Money
		rawAmt string
	}

	parsed := make([]parsedOrder, 0, len(in.PaymentOrders))
	for _, o := range in.PaymentOrders {
		if o.PaymentOrderID == "" || o.SellerAccount == "" {
			return CreatePaymentResult{}, fmt.Errorf("%w: payment_order_id and seller_account are required", ErrInvalidOrderInput)
		}
		m, err := money.Parse(o.Amount, o.Currency)
		if err != nil {
			return CreatePaymentResult{}, fmt.Errorf("%w: %w", ErrInvalidOrderInput, err)
		}
		if m.Minor <= 0 {
			return CreatePaymentResult{}, fmt.Errorf("%w: amount must be positive", ErrInvalidOrderInput)
		}

		decision, err := s.risk.Check(ctx, paykit.RiskInput{
			CheckoutID:    in.CheckoutID,
			BuyerID:       in.BuyerID,
			SellerAccount: o.SellerAccount,
			Amount:        m,
		})
		if err != nil {
			return CreatePaymentResult{}, fmt.Errorf("risk check: %w", err)
		}
		if decision == paykit.RiskDeny {
			return CreatePaymentResult{}, ErrRiskDenied
		}

		parsed = append(parsed, parsedOrder{
			id:     o.PaymentOrderID,
			seller: o.SellerAccount,
			amt:    m,
			rawAmt: o.Amount,
		})
	}

	err := s.store.ExecTx(ctx, func(q *sqlcdb.Queries) error {
		if _, err := q.CreatePaymentEvent(ctx, sqlcdb.CreatePaymentEventParams{
			CheckoutID:  in.CheckoutID,
			BuyerID:     in.BuyerID,
			RedirectUrl: in.RedirectURL,
		}); err != nil {
			return fmt.Errorf("insert payment event: %w", err)
		}

		for _, po := range parsed {
			if _, err := q.CreatePaymentOrder(ctx, sqlcdb.CreatePaymentOrderParams{
				PaymentOrderID: po.id,
				CheckoutID:     in.CheckoutID,
				SellerAccount:  po.seller,
				AmountMinor:    po.amt.Minor,
				Currency:       po.amt.Currency,
				Status:         sqlcdb.PaymentOrderStatusNOTSTARTED,
				Psp:            pgtype.Text{String: s.psp.Name(), Valid: true},
			}); err != nil {
				return fmt.Errorf("insert payment order %s: %w", po.id, err)
			}

			detailJSON, _ := json.Marshal(map[string]any{"checkout_id": in.CheckoutID})
			if _, err := q.AppendOrderEvent(ctx, sqlcdb.AppendOrderEventParams{
				PaymentOrderID: po.id,
				FromStatus:     sqlcdb.NullPaymentOrderStatus{},
				ToStatus:       sqlcdb.PaymentOrderStatusNOTSTARTED,
				Source:         "api",
				Detail:         detailJSON,
			}); err != nil {
				return fmt.Errorf("append initial order event %s: %w", po.id, err)
			}
		}
		return nil
	})
	if err != nil {
		return CreatePaymentResult{}, err
	}

	results := make([]CreatedOrderResult, 0, len(parsed))
	for _, po := range parsed {
		token, err := s.psp.Register(ctx, paykit.RegisterRequest{
			PaymentOrderID: po.id,
			CheckoutID:     in.CheckoutID,
			BuyerID:        in.BuyerID,
			SellerAccount:  po.seller,
			Amount:         po.amt,
			RedirectURL:    in.RedirectURL,
			Nonce:          po.id,
		})
		if err != nil {
			_ = s.transitionOrder(ctx, po.id, domain.StatusNotStarted, domain.StatusFailed, "api", err.Error(), "")
			return CreatePaymentResult{}, fmt.Errorf("psp register %s: %w", po.id, err)
		}

		if err := s.transitionOrder(ctx, po.id, domain.StatusNotStarted, domain.StatusExecuting, "api", "registered with psp", token); err != nil {
			return CreatePaymentResult{}, err
		}

		results = append(results, CreatedOrderResult{
			PaymentOrderID: po.id,
			SellerAccount:  po.seller,
			Amount:         po.rawAmt,
			Currency:       po.amt.Currency,
			Status:         domain.StatusExecuting,
			PSPToken:       token,
		})
	}

	return CreatePaymentResult{
		CheckoutID: in.CheckoutID,
		Orders:     results,
	}, nil
}

func (s *PaymentService) transitionOrder(
	ctx context.Context,
	orderID string,
	from domain.OrderStatus,
	to domain.OrderStatus,
	source string,
	reason string,
	pspToken string,
) error {
	if err := domain.ValidateTransition(from, to); err != nil {
		return err
	}

	return s.store.ExecTx(ctx, func(q *sqlcdb.Queries) error {
		updated, err := q.TransitionPaymentOrderCAS(ctx, sqlcdb.TransitionPaymentOrderCASParams{
			PaymentOrderID: orderID,
			Status:         sqlcdb.PaymentOrderStatus(to),
			Column3:        pspToken,
			Column4:        "",
			Status_2:       sqlcdb.PaymentOrderStatus(from),
		})
		if err != nil {
			return fmt.Errorf("cas transition %s (%s -> %s): %w", orderID, from, to, err)
		}

		detailJSON, _ := json.Marshal(map[string]any{"reason": reason})
		if _, err := q.AppendOrderEvent(ctx, sqlcdb.AppendOrderEventParams{
			PaymentOrderID: updated.PaymentOrderID,
			FromStatus:     sqlcdb.NullPaymentOrderStatus{PaymentOrderStatus: sqlcdb.PaymentOrderStatus(from), Valid: true},
			ToStatus:       sqlcdb.PaymentOrderStatus(to),
			Source:         source,
			Detail:         detailJSON,
		}); err != nil {
			return fmt.Errorf("append order event: %w", err)
		}
		return nil
	})
}

// FinalizeOrder atomically transitions an order to SUCCESS or FAILED, posts balanced ledger
// entries, credits the seller wallet on SUCCESS, and marks the checkout complete when all
// child orders succeed.
func (s *PaymentService) FinalizeOrder(ctx context.Context, in FinalizeOrderInput) error {
	if !in.FinalStatus.Terminal() {
		return fmt.Errorf("%w: got %s", ErrTerminalOrderStatus, in.FinalStatus)
	}
	source := in.Source
	if source == "" {
		source = "worker"
	}

	var order sqlcdb.PaymentOrder
	err := s.store.ExecTx(ctx, func(q *sqlcdb.Queries) error {
		current, err := q.GetPaymentOrder(ctx, in.PaymentOrderID)
		if err != nil {
			return fmt.Errorf("load payment order: %w", err)
		}

		fromStatus := domain.OrderStatus(current.Status)
		if fromStatus.Terminal() {
			order = current
			return nil
		}

		if err := domain.ValidateTransition(fromStatus, in.FinalStatus); err != nil {
			return err
		}

		updated, err := q.TransitionPaymentOrderCAS(ctx, sqlcdb.TransitionPaymentOrderCASParams{
			PaymentOrderID: in.PaymentOrderID,
			Status:         sqlcdb.PaymentOrderStatus(in.FinalStatus),
			Column3:        "",
			Column4:        in.FailureCode,
			Status_2:       current.Status,
		})
		if err != nil {
			return fmt.Errorf("finalize cas transition: %w", err)
		}

		detailJSON, _ := json.Marshal(map[string]any{"failure_code": in.FailureCode})
		if _, err := q.AppendOrderEvent(ctx, sqlcdb.AppendOrderEventParams{
			PaymentOrderID: updated.PaymentOrderID,
			FromStatus:     sqlcdb.NullPaymentOrderStatus{PaymentOrderStatus: current.Status, Valid: true},
			ToStatus:       sqlcdb.PaymentOrderStatus(in.FinalStatus),
			Source:         source,
			Detail:         detailJSON,
		}); err != nil {
			return fmt.Errorf("append finalize order event: %w", err)
		}

		order = updated
		return nil
	})
	if err != nil {
		return err
	}

	if domain.OrderStatus(order.Status) != domain.StatusSuccess {
		return nil
	}

	amt := money.Money{Minor: order.AmountMinor, Currency: order.Currency}
	if _, err := s.ledger.Post(ctx, PostRequest{
		SourceType: "payment_order",
		SourceID:   order.PaymentOrderID,
		Entries: []PostingEntry{
			{AccountID: s.clearingAcc, Direction: Debit, Money: amt},
			{AccountID: "seller:" + order.SellerAccount, Direction: Credit, Money: amt},
		},
	}); err != nil {
		return fmt.Errorf("post payment ledger: %w", err)
	}

	if _, err := s.ledger.CreditAvailable(ctx, order.SellerAccount, amt); err != nil {
		return fmt.Errorf("credit seller wallet: %w", err)
	}

	return s.store.ExecTx(ctx, func(q *sqlcdb.Queries) error {
		if _, err := q.MarkPaymentOrderFinalized(ctx, sqlcdb.MarkPaymentOrderFinalizedParams{
			PaymentOrderID: order.PaymentOrderID,
			WalletUpdated:  true,
			LedgerUpdated:  true,
		}); err != nil {
			return fmt.Errorf("mark order finalized flags: %w", err)
		}

		if err := q.MarkPaymentEventDoneIfComplete(ctx, order.CheckoutID); err != nil {
			return fmt.Errorf("mark checkout payment done: %w", err)
		}
		return nil
	})
}
