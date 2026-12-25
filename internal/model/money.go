package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// MicroUSD represents an exact decimal USD amount in millionths of a dollar (1 USD = 1_000_000 MicroUSD).
// Using integer micro-USD avoids float64 rounding errors for budget caps and receipts.
type MicroUSD int64

const (
	// MicrosPerUSD is the number of MicroUSD units in one US dollar.
	MicrosPerUSD MicroUSD = 1_000_000
	// MicrosPerCent is the number of MicroUSD units in one US cent ($0.01).
	MicrosPerCent MicroUSD = 10_000
	// ZeroUSD represents $0.00.
	ZeroUSD MicroUSD = 0
)

var (
	// ErrInvalidMoney indicates a malformed decimal USD string or JSON token.
	ErrInvalidMoney = errors.New("invalid USD decimal amount")
	// ErrMoneyPrecision indicates more than 6 fractional digits were provided.
	ErrMoneyPrecision = errors.New("USD amount exceeds 6 decimal places of precision")
	// ErrMoneyOverflow indicates the parsed USD amount overflows int64 MicroUSD.
	ErrMoneyOverflow = errors.New("USD amount overflows MicroUSD range")
)

// ParseMicroUSD parses a decimal USD string (e.g. "0.50", "$0.00", "0.000125", "2")
// into exact MicroUSD without using float64.
func ParseMicroUSD(raw string) (MicroUSD, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("%w: empty string", ErrInvalidMoney)
	}

	neg := false
	switch s[0] {
	case '-':
		neg = true
		s = strings.TrimSpace(s[1:])
	case '+':
		s = strings.TrimSpace(s[1:])
	}

	if strings.HasPrefix(s, "$") {
		s = strings.TrimSpace(s[1:])
	}
	if s == "" {
		return 0, fmt.Errorf("%w: %q", ErrInvalidMoney, raw)
	}

	if strings.ContainsAny(s, "eE") {
		return 0, fmt.Errorf("%w: scientific notation not supported: %q", ErrInvalidMoney, raw)
	}

	parts := strings.Split(s, ".")
	if len(parts) > 2 {
		return 0, fmt.Errorf("%w: %q", ErrInvalidMoney, raw)
	}

	wholeStr := parts[0]
	fracStr := ""
	if len(parts) == 2 {
		fracStr = parts[1]
	}

	if wholeStr == "" && fracStr == "" {
		return 0, fmt.Errorf("%w: %q", ErrInvalidMoney, raw)
	}

	for i := 0; i < len(wholeStr); i++ {
		if wholeStr[i] < '0' || wholeStr[i] > '9' {
			return 0, fmt.Errorf("%w: %q", ErrInvalidMoney, raw)
		}
	}
	for i := 0; i < len(fracStr); i++ {
		if fracStr[i] < '0' || fracStr[i] > '9' {
			return 0, fmt.Errorf("%w: %q", ErrInvalidMoney, raw)
		}
	}
	if len(fracStr) > 6 {
		return 0, fmt.Errorf("%w: %q", ErrMoneyPrecision, raw)
	}

	var whole int64
	if wholeStr != "" {
		v, err := strconv.ParseInt(wholeStr, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%w: %q", ErrMoneyOverflow, raw)
		}
		const maxWhole = (1<<63 - 1) / int64(MicrosPerUSD)
		if v > maxWhole {
			return 0, fmt.Errorf("%w: %q", ErrMoneyOverflow, raw)
		}
		whole = v * int64(MicrosPerUSD)
	}

	var frac int64
	if fracStr != "" {
		padded := fracStr + strings.Repeat("0", 6-len(fracStr))
		v, err := strconv.ParseInt(padded, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%w: %q", ErrInvalidMoney, raw)
		}
		frac = v
	}

	const maxInt64 = 1<<63 - 1
	if whole > maxInt64-frac {
		return 0, fmt.Errorf("%w: %q", ErrMoneyOverflow, raw)
	}
	total := whole + frac
	if neg && total != 0 {
		total = -total
	}
	return MicroUSD(total), nil
}

// DecimalString returns the exact decimal representation without a currency symbol
// (e.g. "0.00", "0.50", "0.000125"). At least two fractional digits are always emitted.
func (m MicroUSD) DecimalString() string {
	neg := m < 0
	abs := int64(m)
	if neg {
		// Handle math.MinInt64 safely using unsigned arithmetic.
		u := uint64(-abs)
		whole := u / uint64(MicrosPerUSD)
		frac := u % uint64(MicrosPerUSD)
		return "-" + formatParts(whole, frac)
	}
	whole := uint64(abs) / uint64(MicrosPerUSD)
	frac := uint64(abs) % uint64(MicrosPerUSD)
	return formatParts(whole, frac)
}

func formatParts(whole, frac uint64) string {
	fracStr := fmt.Sprintf("%06d", frac)
	for len(fracStr) > 2 && fracStr[len(fracStr)-1] == '0' {
		fracStr = fracStr[:len(fracStr)-1]
	}
	return fmt.Sprintf("%d.%s", whole, fracStr)
}

// String formats the amount with a leading dollar sign (e.g. "$0.00", "$0.50", "-$0.10").
func (m MicroUSD) String() string {
	if m < 0 {
		return "-$" + strings.TrimPrefix(m.DecimalString(), "-")
	}
	return "$" + m.DecimalString()
}

// Add returns the sum of m and other.
func (m MicroUSD) Add(other MicroUSD) MicroUSD {
	return m + other
}

// Sub returns m minus other.
func (m MicroUSD) Sub(other MicroUSD) MicroUSD {
	return m - other
}

// IsZero reports whether m is zero.
func (m MicroUSD) IsZero() bool {
	return m == 0
}

// IsNegative reports whether m is less than zero.
func (m MicroUSD) IsNegative() bool {
	return m < 0
}

// MarshalJSON encodes MicroUSD as an exact decimal JSON string (e.g. "0.50").
func (m MicroUSD) MarshalJSON() ([]byte, error) {
	return json.Marshal(m.DecimalString())
}

// UnmarshalJSON decodes either a JSON string ("0.50") or an exact JSON decimal number (0.50)
// without converting through float64.
func (m *MicroUSD) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*m = 0
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		v, err := ParseMicroUSD(s)
		if err != nil {
			return err
		}
		*m = v
		return nil
	}
	v, err := ParseMicroUSD(string(trimmed))
	if err != nil {
		return err
	}
	*m = v
	return nil
}
