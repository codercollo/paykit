package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/codercollo/paykit/money"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Direction string

const (
	Debit  Direction = "D"
	Credit Direction = "C"
)

var (
	ErrUnbalancedPosting  = errors.New("ledger posting is not balanced per currency")
	ErrInsufficientEnts   = errors.New("ledger posting requires at least two entries")
	ErrInvalidEntryAmount = errors.New("ledger entry amount must be positive")
	ErrInsufficientFunds  = errors.New("insufficient wallet balance")
)

type Wallet struct {
	SellerAccount  string
	Currency       string
	AvailableMinor int64
	ReservedMinor  int64
	UpdatedAt      time.Time
}

type PostingEntry struct {
	AccountID string
	Direction Direction
	Money     money.Money
}

type PostRequest struct {
	SourceType string
	SourceID   string
	Entries    []PostingEntry
}

type PostResult struct {
	TxnID      int64
	Idempotent bool
}

type LedgerService struct {
	pool *pgxpool.Pool
}

func NewLedgerService(pool *pgxpool.Pool) *LedgerService {
	return &LedgerService{pool: pool}
}

func ValidateBalanced(entries []PostingEntry) error {
	if len(entries) < 2 {
		return ErrInsufficientEnts
	}

	type totals struct {
		debit  int64
		credit int64
	}
	byCurrency := make(map[string]*totals)

	for _, e := range entries {
		if e.Money.Minor <= 0 {
			return fmt.Errorf("%w: account %s minor=%d", ErrInvalidEntryAmount, e.AccountID, e.Money.Minor)
		}
		if e.Money.Currency == "" {
			return fmt.Errorf("%w: missing currency for account %s", money.ErrInvalidCurrency, e.AccountID)
		}
		t, ok := byCurrency[e.Money.Currency]
		if !ok {
			t = &totals{}
			byCurrency[e.Money.Currency] = t
		}
		switch e.Direction {
		case Debit:
			t.debit += e.Money.Minor
		case Credit:
			t.credit += e.Money.Minor
		default:
			return fmt.Errorf("invalid ledger direction %q for account %s", e.Direction, e.AccountID)
		}
	}

	for curr, t := range byCurrency {
		if t.debit != t.credit {
			return fmt.Errorf("%w: currency %s debits=%d credits=%d", ErrUnbalancedPosting, curr, t.debit, t.credit)
		}
	}

	return nil
}

func (s *LedgerService) Post(ctx context.Context, req PostRequest) (PostResult, error) {
	if req.SourceType == "" || req.SourceID == "" {
		return PostResult{}, errors.New("source_type and source_id are required")
	}
	if err := ValidateBalanced(req.Entries); err != nil {
		return PostResult{}, err
	}

	var out PostResult
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		var txnID int64
		err := tx.QueryRow(ctx, `
			INSERT INTO ledger_txns (source_type, source_id)
			VALUES ($1, $2)
			ON CONFLICT (source_type, source_id) DO NOTHING
			RETURNING id
		`, req.SourceType, req.SourceID).Scan(&txnID)

		if errors.Is(err, pgx.ErrNoRows) {
			if gErr := tx.QueryRow(ctx, `
				SELECT id FROM ledger_txns WHERE source_type = $1 AND source_id = $2
			`, req.SourceType, req.SourceID).Scan(&txnID); gErr != nil {
				return fmt.Errorf("fetch existing ledger txn: %w", gErr)
			}
			out = PostResult{TxnID: txnID, Idempotent: true}
			return nil
		}
		if err != nil {
			return fmt.Errorf("create ledger txn: %w", err)
		}

		for _, e := range req.Entries {
			if _, err := tx.Exec(ctx, `
				INSERT INTO ledger_entries (txn_id, account_id, direction, amount_minor, currency)
				VALUES ($1, $2, $3::ledger_direction, $4, $5)
			`, txnID, e.AccountID, string(e.Direction), e.Money.Minor, e.Money.Currency); err != nil {
				return fmt.Errorf("insert ledger entry (%s): %w", e.AccountID, err)
			}
		}

		out = PostResult{TxnID: txnID, Idempotent: false}
		return nil
	})
	if err != nil {
		return PostResult{}, err
	}

	return out, nil
}

func (s *LedgerService) CreditAvailable(ctx context.Context, sellerAccount string, amt money.Money) (Wallet, error) {
	if amt.Minor <= 0 {
		return Wallet{}, ErrInvalidEntryAmount
	}
	var w Wallet
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO wallets (seller_account, currency, available_minor, reserved_minor)
			VALUES ($1, $2, 0, 0)
			ON CONFLICT (seller_account, currency) DO NOTHING
		`, sellerAccount, amt.Currency); err != nil {
			return fmt.Errorf("ensure wallet: %w", err)
		}

		return tx.QueryRow(ctx, `
			UPDATE wallets
			SET available_minor = available_minor + $3,
			    updated_at = NOW()
			WHERE seller_account = $1 AND currency = $2
			RETURNING seller_account, currency, available_minor, reserved_minor, updated_at
		`, sellerAccount, amt.Currency, amt.Minor).Scan(
			&w.SellerAccount, &w.Currency, &w.AvailableMinor, &w.ReservedMinor, &w.UpdatedAt,
		)
	})
	return w, err
}

func (s *LedgerService) ReserveFunds(ctx context.Context, sellerAccount string, amt money.Money) (Wallet, error) {
	if amt.Minor <= 0 {
		return Wallet{}, ErrInvalidEntryAmount
	}
	var w Wallet
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			UPDATE wallets
			SET available_minor = available_minor - $3,
			    reserved_minor = reserved_minor + $3,
			    updated_at = NOW()
			WHERE seller_account = $1
			  AND currency = $2
			  AND available_minor >= $3
			RETURNING seller_account, currency, available_minor, reserved_minor, updated_at
		`, sellerAccount, amt.Currency, amt.Minor).Scan(
			&w.SellerAccount, &w.Currency, &w.AvailableMinor, &w.ReservedMinor, &w.UpdatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInsufficientFunds
		}
		return err
	})
	return w, err
}

func (s *LedgerService) SettleReserved(ctx context.Context, sellerAccount string, amt money.Money) (Wallet, error) {
	if amt.Minor <= 0 {
		return Wallet{}, ErrInvalidEntryAmount
	}
	var w Wallet
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			UPDATE wallets
			SET reserved_minor = reserved_minor - $3,
			    updated_at = NOW()
			WHERE seller_account = $1
			  AND currency = $2
			  AND reserved_minor >= $3
			RETURNING seller_account, currency, available_minor, reserved_minor, updated_at
		`, sellerAccount, amt.Currency, amt.Minor).Scan(
			&w.SellerAccount, &w.Currency, &w.AvailableMinor, &w.ReservedMinor, &w.UpdatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInsufficientFunds
		}
		return err
	})
	return w, err
}

func (s *LedgerService) ReleaseReserved(ctx context.Context, sellerAccount string, amt money.Money) (Wallet, error) {
	if amt.Minor <= 0 {
		return Wallet{}, ErrInvalidEntryAmount
	}
	var w Wallet
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			UPDATE wallets
			SET available_minor = available_minor + $3,
			    reserved_minor = reserved_minor - $3,
			    updated_at = NOW()
			WHERE seller_account = $1
			  AND currency = $2
			  AND reserved_minor >= $3
			RETURNING seller_account, currency, available_minor, reserved_minor, updated_at
		`, sellerAccount, amt.Currency, amt.Minor).Scan(
			&w.SellerAccount, &w.Currency, &w.AvailableMinor, &w.ReservedMinor, &w.UpdatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInsufficientFunds
		}
		return err
	})
	return w, err
}
