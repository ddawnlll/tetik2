// Package fixed parses and formats exchange quantities without floating point.
package fixed

import (
	"errors"
	"strconv"
	"strings"
)

// Parse converts a signed decimal to integer units with the given decimal scale.
// Extra zero digits are accepted, but nonzero sub-unit precision is rejected.
func Parse(s string, scale int) (int64, error) {
	invalid := errors.New("invalid fixed-point value")
	if scale < 0 || scale > 18 || s == "" {
		return 0, invalid
	}
	sign := ""
	if s[0] == '-' || s[0] == '+' {
		sign, s = s[:1], s[1:]
	}
	whole, frac, dot := strings.Cut(s, ".")
	if whole == "" || (dot && frac == "") {
		return 0, invalid
	}
	for _, part := range []string{whole, frac} {
		for _, c := range part {
			if c < '0' || c > '9' {
				return 0, invalid
			}
		}
	}
	if len(frac) > scale {
		if strings.Trim(frac[scale:], "0") != "" {
			return 0, invalid
		}
		frac = frac[:scale]
	}
	n, err := strconv.ParseInt(sign+whole+frac+strings.Repeat("0", scale-len(frac)), 10, 64)
	if err != nil {
		return 0, invalid
	}
	return n, nil
}

// Format returns a decimal representation without exponent or rounding.
func Format(n int64, scale int) string {
	if scale < 0 || scale > 18 {
		return ""
	}
	s := strconv.FormatInt(n, 10)
	if scale == 0 {
		return s
	}
	sign := ""
	if s[0] == '-' {
		sign, s = "-", s[1:]
	}
	if len(s) <= scale {
		s = strings.Repeat("0", scale+1-len(s)) + s
	}
	i := len(s) - scale
	return sign + s[:i] + "." + s[i:]
}
