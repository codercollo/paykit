package money

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseAndFormat(t *testing.T) {
	m, err := Parse("129.00", "USD")
	require.NoError(t, err)
	require.Equal(t, int64(12900), m.Minor)
	require.Equal(t, "USD", m.Currency)

	formatted, err := m.Format()
	require.NoError(t, err)
	require.Equal(t, "129.00", formatted)

	jpy, err := Parse("2500", "jpy")
	require.NoError(t, err)
	require.Equal(t, int64(2500), jpy.Minor)
	require.Equal(t, "JPY", jpy.Currency)

	jpyFmt, err := jpy.Format()
	require.NoError(t, err)
	require.Equal(t, "2500", jpyFmt)
}

func TestParseRejectsInvalidInputs(t *testing.T) {
	_, err := Parse("129.001", "USD")
	require.ErrorIs(t, err, ErrInvalidAmount)

	_, err = Parse("129.50", "JPY")
	require.ErrorIs(t, err, ErrInvalidAmount)

	_, err = Parse("not-a-number", "USD")
	require.ErrorIs(t, err, ErrInvalidAmount)

	_, err = Parse("10.00", "XXX")
	require.ErrorIs(t, err, ErrInvalidCurrency)

	_, err = Parse("999999999999999999999999", "USD")
	require.ErrorIs(t, err, ErrOverflow)
}

func TestAddSubAndOverflow(t *testing.T) {
	a, err := Parse("10.25", "USD")
	require.NoError(t, err)
	b, err := Parse("5.75", "USD")
	require.NoError(t, err)

	sum, err := a.Add(b)
	require.NoError(t, err)
	require.Equal(t, int64(1600), sum.Minor)

	diff, err := sum.Sub(a)
	require.NoError(t, err)
	require.Equal(t, b, diff)

	eur, err := Parse("10.00", "EUR")
	require.NoError(t, err)
	_, err = a.Add(eur)
	require.ErrorIs(t, err, ErrCurrencyMismatch)

	maxUSD := Money{Minor: math.MaxInt64, Currency: "USD"}
	oneUSD := Money{Minor: 1, Currency: "USD"}
	_, err = maxUSD.Add(oneUSD)
	require.ErrorIs(t, err, ErrOverflow)
}
