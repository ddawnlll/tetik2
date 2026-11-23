package marketdata

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"
)

// archiveParseFixed parses a plain decimal into an integer scaled by
// 10^decimals. It accepts surrounding whitespace and a leading sign, rejects
// scientific notation, and refuses precision it cannot keep rather than
// rounding.
func archiveParseFixed(text string, decimals int) (int64, bool) {
	text = strings.TrimSpace(text)
	if text == "" || decimals < 0 || decimals > 18 {
		return 0, false
	}
	sign := ""
	if text[0] == '-' || text[0] == '+' {
		sign, text = text[:1], text[1:]
	}
	if strings.ContainsAny(text, "eE") {
		return 0, false
	}
	whole, fraction, _ := strings.Cut(text, ".")
	if whole == "" && fraction == "" {
		return 0, false
	}
	if !allDigits(whole) || !allDigits(fraction) {
		return 0, false
	}
	if len(fraction) > decimals {
		if strings.Trim(fraction[decimals:], "0") != "" {
			return 0, false
		}
		fraction = fraction[:decimals]
	}
	digits := whole + fraction + strings.Repeat("0", decimals-len(fraction))
	value, err := strconv.ParseInt(sign+digits, 10, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

// scaledParse is the dataset's exact decimal parser. Funding rates arrive in
// scientific notation and base quantities need a smaller scale, so this version
// accepts `1.5E-6` and refuses a value that would need more precision than the
// destination scale.
func scaledParse(text string, digits int) (int64, error) {
	if text == "" || digits < 0 || digits > 18 {
		return 0, fmt.Errorf("not a decimal number: %q", text)
	}
	negative := false
	rest := text
	if rest[0] == '-' {
		negative, rest = true, rest[1:]
	}
	exponent := int64(0)
	if index := strings.IndexAny(rest, "eE"); index >= 0 {
		var err error
		exponent, err = parseExponent(rest[index+1:], text)
		if err != nil {
			return 0, err
		}
		rest = rest[:index]
	}
	whole, fraction, dot := strings.Cut(rest, ".")
	if whole == "" && fraction == "" {
		return 0, fmt.Errorf("empty number: %q", text)
	}
	if !allDigits(whole) || !allDigits(fraction) {
		return 0, fmt.Errorf("not a decimal number: %q", text)
	}
	_ = dot
	if exponent == 0 {
		return plainScaled(whole, fraction, digits, negative, text)
	}
	return exponentScaled(whole, fraction, exponent, digits, negative, text)
}

func plainScaled(whole, fraction string, digits int, negative bool, original string) (int64, error) {
	shift := digits - len(fraction)
	var body string
	switch {
	case shift >= 0:
		body = whole + fraction + strings.Repeat("0", shift)
	default:
		extra := -shift
		if strings.Trim(fraction[len(fraction)-extra:], "0") != "" {
			return 0, fmt.Errorf("too many fractional digits for scale 1e%d: %q", digits, original)
		}
		body = whole + fraction[:len(fraction)-extra]
	}
	if body == "" {
		body = "0"
	}
	sign := ""
	if negative {
		sign = "-"
	}
	value, err := strconv.ParseInt(sign+body, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("number out of range: %q", original)
	}
	return value, nil
}

func exponentScaled(whole, fraction string, exponent int64, digits int, negative bool, original string) (int64, error) {
	mantissa := new(big.Int)
	for _, digit := range whole + fraction {
		mantissa.Mul(mantissa, big.NewInt(10))
		mantissa.Add(mantissa, big.NewInt(int64(digit-'0')))
	}
	shift := exponent - int64(len(fraction)) + int64(digits)
	if shift >= 0 {
		if shift > 10_000 {
			return 0, fmt.Errorf("number out of range: %q", original)
		}
		factor := new(big.Int).Exp(big.NewInt(10), big.NewInt(shift), nil)
		mantissa.Mul(mantissa, factor)
	} else {
		if -shift > 10_000 {
			return 0, fmt.Errorf("number out of range: %q", original)
		}
		divisor := new(big.Int).Exp(big.NewInt(10), big.NewInt(-shift), nil)
		remainder := new(big.Int).Mod(mantissa, divisor)
		if remainder.Sign() != 0 {
			return 0, fmt.Errorf("too many fractional digits for scale 1e%d: %q", digits, original)
		}
		mantissa.Div(mantissa, divisor)
	}
	if negative {
		mantissa.Neg(mantissa)
	}
	if !mantissa.IsInt64() {
		return 0, fmt.Errorf("number out of range: %q", original)
	}
	return mantissa.Int64(), nil
}

func parseExponent(text, whole string) (int64, error) {
	if text == "" {
		return 0, fmt.Errorf("bad exponent in %q", whole)
	}
	negative := false
	if text[0] == '-' || text[0] == '+' {
		negative, text = text[0] == '-', text[1:]
	}
	if text == "" || len(text) > 3 || !allDigits(text) {
		return 0, fmt.Errorf("bad exponent in %q", whole)
	}
	value, err := strconv.ParseInt(text, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("bad exponent in %q", whole)
	}
	if negative {
		value = -value
	}
	return value, nil
}

func allDigits(text string) bool {
	for index := 0; index < len(text); index++ {
		if text[index] < '0' || text[index] > '9' {
			return false
		}
	}
	return true
}
