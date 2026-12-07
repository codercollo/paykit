package money

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

var (
	ErrInvalidCurrency  = errors.New("invalid currency code")
	ErrInvalidAmount    = errors.New("invalid decimal amount")
	ErrCurrencyMismatch = errors.New("currency mismatch")
	ErrOverflow         = errors.New("money minor amount overflow")
)

var decimalPattern = regexp.MustCompile(`^[+-]?\d+(\.\d+)?$`)

// currencyExponents defines minor unit decimal places for supported ISO 4217 currencies.
var currencyExponents = map[string]int{
	"USD": 2,
	"EUR": 2,
	"GBP": 2,
	"KES": 2,
	"JPY": 0,
}

type Money struct {
	Minor    int64
	Currency string
}

func Exponent(currency string) (int, bool) {
	code := strings.ToUpper(strings.TrimSpace(currency))
	exp, ok := currencyExponents[code]
	return exp, ok
}

// Parse strictly parses a decimal string (such as "129.00" or "-10.50") into minor units
// for the given ISO 4217 currency without using floating-point arithmetic.
func Parse(amountStr, currency string) (Money, error) {
	code := strings.ToUpper(strings.TrimSpace(currency))
	exp, ok := currencyExponents[code]
	if !ok {
		return Money{}, fmt.Errorf("%w: %q", ErrInvalidCurrency, currency)
	}

	raw := strings.TrimSpace(amountStr)
	if !decimalPattern.MatchString(raw) {
		return Money{}, fmt.Errorf("%w: %q", ErrInvalidAmount, amountStr)
	}

	sign := int64(1)
	if strings.HasPrefix(raw, "-") {
		sign = -1
		raw = raw[1:]
	} else if strings.HasPrefix(raw, "+") {
		raw = raw[1:]
	}

	parts := strings.SplitN(raw, ".", 2)
	intPart := parts[0]
	fracPart := ""
	if len(parts) == 2 {
		fracPart = parts[1]
	}

	if len(fracPart) > exp {
		return Money{}, fmt.Errorf("%w: %q exceeds %d decimal places for %s", ErrInvalidAmount, amountStr, exp, code)
	}

	scale := pow10Int64(exp)
	if scale == 0 {
		return Money{}, fmt.Errorf("%w: scale overflow", ErrOverflow)
	}

	intVal, err := strconv.ParseInt(intPart, 10, 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) {
			return Money{}, fmt.Errorf("%w: %w", ErrOverflow, err)
		}
		return Money{}, fmt.Errorf("%w: %w", ErrInvalidAmount, err)
	}
	if intVal > math.MaxInt64/scale {
		return Money{}, ErrOverflow
	}
	totalMinor := intVal * scale

	if exp > 0 {
		paddedFrac := fracPart + strings.Repeat("0", exp-len(fracPart))
		fracVal, err := strconv.ParseInt(paddedFrac, 10, 64)
		if err != nil {
			return Money{}, fmt.Errorf("%w: %w", ErrInvalidAmount, err)
		}
		if totalMinor > math.MaxInt64-fracVal {
			return Money{}, ErrOverflow
		}
		totalMinor += fracVal
	}

	return Money{
		Minor:    sign * totalMinor,
		Currency: code,
	}, nil
}

// Format renders Money as a fixed-scale decimal string (e.g., "129.00" for USD).
func (m Money) Format() (string, error) {
	exp, ok := currencyExponents[m.Currency]
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrInvalidCurrency, m.Currency)
	}

	neg := m.Minor < 0
	absMinor := m.Minor
	if neg {
		if m.Minor == math.MinInt64 {
			return "", ErrOverflow
		}
		absMinor = -m.Minor
	}

	prefix := ""
	if neg {
		prefix = "-"
	}

	if exp == 0 {
		return fmt.Sprintf("%s%d", prefix, absMinor), nil
	}

	scale := pow10Int64(exp)
	whole := absMinor / scale
	rem := absMinor % scale
	return fmt.Sprintf("%s%d.%0*d", prefix, whole, exp, rem), nil
}

func (m Money) Add(other Money) (Money, error) {
	if m.Currency != other.Currency {
		return Money{}, fmt.Errorf("%w: %s vs %s", ErrCurrencyMismatch, m.Currency, other.Currency)
	}
	if (other.Minor > 0 && m.Minor > math.MaxInt64-other.Minor) ||
		(other.Minor < 0 && m.Minor < math.MinInt64-other.Minor) {
		return Money{}, ErrOverflow
	}
	return Money{
		Minor:    m.Minor + other.Minor,
		Currency: m.Currency,
	}, nil
}

func (m Money) Sub(other Money) (Money, error) {
	if m.Currency != other.Currency {
		return Money{}, fmt.Errorf("%w: %s vs %s", ErrCurrencyMismatch, m.Currency, other.Currency)
	}
	if (other.Minor < 0 && m.Minor > math.MaxInt64+other.Minor) ||
		(other.Minor > 0 && m.Minor < math.MinInt64+other.Minor) {
		return Money{}, ErrOverflow
	}
	return Money{
		Minor:    m.Minor - other.Minor,
		Currency: m.Currency,
	}, nil
}

func pow10Int64(exp int) int64 {
	res := int64(1)
	for i := 0; i < exp; i++ {
		if res > math.MaxInt64/10 {
			return 0
		}
		res *= 10
	}
	return res
}
