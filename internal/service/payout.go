package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/codercollo/paykit"
	"github.com/codercollo/paykit/internal/db"
	sqlcdb "github.com/codercollo/paykit/internal/db/sqlc"
	"github.com/codercollo/paykit/money"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

var (
	ErrInvalidPayoutInput = errors.New("invalid payout input")
	ErrPayoutFailed       = errors.New("payout execution failed")
	ErrPayoutPending      = errors.New("payout outcome unknown, awaiting confirmation")
	ErrPayoutConflict     = errors.New("payout_id already used with different parameters")
)

// Payout statuses (must match the payouts_status_check constraint).
const (
	payoutReserved  = "RESERVED"
	payoutExecuting = "EXECUTING"
	payoutSuccess   = "SUCCESS"
	payoutFailed    = "FAILED"

	payoutClearingAccount = "psp:clearing"
)

type RequestPayoutInput struct {
	PayoutID      string
	SellerAccount string
	Amount        string
	Currency      string
}

type PayoutResult struct {
	PayoutID      string `json:"payout_id"`
	SellerAccount string `json:"seller_account"`
	AmountMinor   int64  `json:"amount_minor"`
	Currency      string `json:"currency"`
	Status        string `json:"status"`
	ProviderRef   string `json:"provider_ref,omitempty"`
}

type PayoutService struct {
	store    db.Store
	provider paykit.PayoutProvider
}

func NewPayoutService(store db.Store, provider paykit.PayoutProvider) *PayoutService {
	return &PayoutService{store: store, provider: provider}
}

func payoutResultFrom(p sqlcdb.Payout) PayoutResult {
	return PayoutResult{
		PayoutID:      p.PayoutID,
		SellerAccount: p.SellerAccount,
		AmountMinor:   p.AmountMinor,
		Currency:      p.Currency,
		Status:        p.Status,
		ProviderRef:   p.ProviderRef.String,
	}
}

// RequestPayout runs in three durable phases:
//  1. one tx: insert payouts row (RESERVED) + reserve wallet funds
//  2. mark EXECUTING, then call the provider (outside any transaction)
//  3. one tx: payouts row -> SUCCESS (or FAILED), wallet settle (or release), ledger posting
//
// A repeated payout_id never re-executes: it returns the existing payout's current state.
func (s *PayoutService) RequestPayout(ctx context.Context, in RequestPayoutInput) (PayoutResult, error) {
	if in.PayoutID == "" || in.SellerAccount == "" || in.Amount == "" || in.Currency == "" {
		return PayoutResult{}, fmt.Errorf("%w: payout_id, seller_account, amount and currency are required", ErrInvalidPayoutInput)
	}
	amt, err := money.Parse(in.Amount, in.Currency)
	if err != nil {
		return PayoutResult{}, fmt.Errorf("%w: %v", ErrInvalidPayoutInput, err)
	}
	if amt.Minor <= 0 {
		return PayoutResult{}, fmt.Errorf("%w: amount must be positive", ErrInvalidPayoutInput)
	}

	// Phase 1: durable row + reservation, atomically. Insufficient funds rolls back the row too.
	var row sqlcdb.Payout
	created := false
	err = s.store.ExecTx(ctx, func(q *sqlcdb.Queries) error {
		p, err := q.CreatePayout(ctx, sqlcdb.CreatePayoutParams{
			PayoutID:      in.PayoutID,
			SellerAccount: in.SellerAccount,
			AmountMinor:   amt.Minor,
			Currency:      amt.Currency,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			existing, gerr := q.GetPayout(ctx, in.PayoutID)
			if gerr != nil {
				return fmt.Errorf("load existing payout: %w", gerr)
			}
			row = existing
			return nil
		}
		if err != nil {
			return fmt.Errorf("create payout: %w", err)
		}

		if _, err := q.ReserveWalletFunds(ctx, sqlcdb.ReserveWalletFundsParams{
			SellerAccount:  in.SellerAccount,
			Currency:       amt.Currency,
			AvailableMinor: amt.Minor,
		}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrInsufficientFunds // wallet missing or balance too low
			}
			return fmt.Errorf("reserve wallet funds: %w", err)
		}

		row = p
		created = true
		return nil
	})
	if err != nil {
		return PayoutResult{}, err
	}

	if !created {
		if row.SellerAccount != in.SellerAccount || row.AmountMinor != amt.Minor || row.Currency != amt.Currency {
			return PayoutResult{}, ErrPayoutConflict
		}
		return payoutResultFrom(row), nil
	}

	// Phase 2: mark EXECUTING first so a crash is distinguishable from "never started".
	if _, err := s.setStatus(ctx, in.PayoutID, payoutReserved, payoutExecuting, ""); err != nil {
		return payoutResultFrom(row), err
	}

	ref, execErr := s.provider.Execute(ctx, paykit.PayoutRequest{
		PayoutID:      in.PayoutID,
		SellerAccount: in.SellerAccount,
		Amount:        amt,
	})
	if execErr != nil {
		res := payoutResultFrom(row)
		// Timeout/cancel is ambiguous: the provider may have paid. Do NOT release funds.
		if errors.Is(execErr, context.DeadlineExceeded) || errors.Is(execErr, context.Canceled) {
			res.Status = payoutExecuting
			return res, ErrPayoutPending
		}
		if err := s.fail(ctx, in.PayoutID, in.SellerAccount, amt); err != nil {
			return res, err
		}
		res.Status = payoutFailed
		return res, fmt.Errorf("%w: %v", ErrPayoutFailed, execErr)
	}

	// Phase 3: settle atomically.
	if err := s.settle(ctx, in.PayoutID, in.SellerAccount, ref, amt); err != nil {
		res := payoutResultFrom(row)
		res.Status = payoutExecuting
		res.ProviderRef = ref
		return res, err
	}

	res := payoutResultFrom(row)
	res.Status = payoutSuccess
	res.ProviderRef = ref
	return res, nil
}

func (s *PayoutService) setStatus(ctx context.Context, payoutID, from, to, ref string) (sqlcdb.Payout, error) {
	var out sqlcdb.Payout
	err := s.store.ExecTx(ctx, func(q *sqlcdb.Queries) error {
		p, err := q.SetPayoutStatus(ctx, sqlcdb.SetPayoutStatusParams{
			PayoutID:    payoutID,
			FromStatus:  from,
			ToStatus:    to,
			ProviderRef: pgtype.Text{String: ref, Valid: ref != ""},
		})
		if err != nil {
			return fmt.Errorf("payout %s %s -> %s: %w", payoutID, from, to, err)
		}
		out = p
		return nil
	})
	return out, err
}

func (s *PayoutService) settle(ctx context.Context, payoutID, seller, ref string, amt money.Money) error {
	return s.store.ExecTx(ctx, func(q *sqlcdb.Queries) error {
		_, err := q.SetPayoutStatus(ctx, sqlcdb.SetPayoutStatusParams{
			PayoutID:    payoutID,
			FromStatus:  payoutExecuting,
			ToStatus:    payoutSuccess,
			ProviderRef: pgtype.Text{String: ref, Valid: ref != ""},
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // already settled: idempotent
		}
		if err != nil {
			return fmt.Errorf("mark payout success: %w", err)
		}

		if _, err := q.SettleWalletReserved(ctx, sqlcdb.SettleWalletReservedParams{
			SellerAccount: seller,
			Currency:      amt.Currency,
			ReservedMinor: amt.Minor,
		}); err != nil {
			return fmt.Errorf("settle reserved funds: %w", err)
		}

		// Payout reduces what we owe the seller (debit liability) and the cash we hold (credit clearing).
		sellerAcct := "seller:" + seller
		if _, err := q.UpsertLedgerAccount(ctx, sqlcdb.UpsertLedgerAccountParams{
			AccountID: payoutClearingAccount, Type: accountTypeAsset, Currency: amt.Currency,
		}); err != nil {
			return fmt.Errorf("ensure clearing account: %w", err)
		}
		if _, err := q.UpsertLedgerAccount(ctx, sqlcdb.UpsertLedgerAccountParams{
			AccountID: sellerAcct, Type: accountTypeLiability, Currency: amt.Currency,
		}); err != nil {
			return fmt.Errorf("ensure seller account: %w", err)
		}

		txn, err := q.CreateLedgerTxn(ctx, sqlcdb.CreateLedgerTxnParams{
			SourceType: "payout", SourceID: payoutID,
		})
		if err != nil {
			return fmt.Errorf("create ledger txn: %w", err)
		}
		if _, err := q.CreateLedgerEntry(ctx, sqlcdb.CreateLedgerEntryParams{
			TxnID: txn.ID, AccountID: sellerAcct, Direction: "D",
			AmountMinor: amt.Minor, Currency: amt.Currency,
		}); err != nil {
			return fmt.Errorf("ledger debit: %w", err)
		}
		if _, err := q.CreateLedgerEntry(ctx, sqlcdb.CreateLedgerEntryParams{
			TxnID: txn.ID, AccountID: payoutClearingAccount, Direction: "C",
			AmountMinor: amt.Minor, Currency: amt.Currency,
		}); err != nil {
			return fmt.Errorf("ledger credit: %w", err)
		}
		return nil
	})
}

func (s *PayoutService) fail(ctx context.Context, payoutID, seller string, amt money.Money) error {
	return s.store.ExecTx(ctx, func(q *sqlcdb.Queries) error {
		_, err := q.SetPayoutStatus(ctx, sqlcdb.SetPayoutStatusParams{
			PayoutID:   payoutID,
			FromStatus: payoutExecuting,
			ToStatus:   payoutFailed,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // already resolved
		}
		if err != nil {
			return fmt.Errorf("mark payout failed: %w", err)
		}
		if _, err := q.ReleaseWalletReserved(ctx, sqlcdb.ReleaseWalletReservedParams{
			SellerAccount:  seller,
			Currency:       amt.Currency,
			AvailableMinor: amt.Minor,
		}); err != nil {
			return fmt.Errorf("release reserved funds: %w", err)
		}
		return nil
	})
}
