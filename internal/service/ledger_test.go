package service

import (
	"math/rand"
	"testing"

	"github.com/codercollo/paykit/money"
	"github.com/stretchr/testify/require"
)

func TestValidateBalanced(t *testing.T) {
	usd10, err := money.Parse("10.00", "USD")
	require.NoError(t, err)
	usd6, err := money.Parse("6.00", "USD")
	require.NoError(t, err)
	usd4, err := money.Parse("4.00", "USD")
	require.NoError(t, err)

	// Single balanced pair
	err = ValidateBalanced([]PostingEntry{
		{AccountID: "buyer:B1", Direction: Debit, Money: usd10},
		{AccountID: "seller:S1", Direction: Credit, Money: usd10},
	})
	require.NoError(t, err)

	// Split credit equal to debit
	err = ValidateBalanced([]PostingEntry{
		{AccountID: "buyer:B1", Direction: Debit, Money: usd10},
		{AccountID: "seller:S1", Direction: Credit, Money: usd6},
		{AccountID: "platform:fee", Direction: Credit, Money: usd4},
	})
	require.NoError(t, err)

	// Unbalanced posting rejected
	err = ValidateBalanced([]PostingEntry{
		{AccountID: "buyer:B1", Direction: Debit, Money: usd10},
		{AccountID: "seller:S1", Direction: Credit, Money: usd6},
	})
	require.ErrorIs(t, err, ErrUnbalancedPosting)
}

func TestPropertyLedgerSequencesAlwaysBalanced(t *testing.T) {
	rng := rand.New(rand.NewSource(20261207))

	for iter := 0; iter < 500; iter++ {
		n := 1 + rng.Intn(5)
		var entries []PostingEntry
		var totalMinor int64

		for i := 0; i < n; i++ {
			amt := int64(1 + rng.Intn(50_000))
			totalMinor += amt
			entries = append(entries, PostingEntry{
				AccountID: "buyer:B1",
				Direction: Debit,
				Money:     money.Money{Minor: amt, Currency: "USD"},
			})
		}

		// Partition totalMinor into n balanced credit legs.
		remaining := totalMinor
		for i := 0; i < n; i++ {
			var leg int64
			if i == n-1 {
				leg = remaining
			} else {
				leg = 1 + rng.Int63n(remaining-(int64(n-i-1)))
				remaining -= leg
			}
			entries = append(entries, PostingEntry{
				AccountID: "seller:S1",
				Direction: Credit,
				Money:     money.Money{Minor: leg, Currency: "USD"},
			})
		}

		require.NoError(t, ValidateBalanced(entries))

		var debitSum, creditSum int64
		for _, e := range entries {
			if e.Direction == Debit {
				debitSum += e.Money.Minor
			} else {
				creditSum += e.Money.Minor
			}
		}
		require.Equal(t, debitSum, creditSum)
	}
}
