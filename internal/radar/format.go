package radar

import (
	"fmt"
	"strings"
	"time"
)

func timeFromMS(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05Z")
}

// pct formats ppm as a percentage with two decimals.
func pct(ppm int64) string { return fixed(ppm, 10_000, 2) }

// rMultiple formats ppm as an R multiple with two decimals.
func rMultiple(ppm int64) string { return fixed(ppm, 1_000_000, 2) }

// ratio formats ppm as a ratio with two decimals.
func ratio(ppm int64) string { return fixed(ppm, 1_000_000, 2) }

// usdt formats micro-USDT as USDT with two decimals.
func usdt(micro int64) string { return fixed(micro, 1_000_000, 2) }

// e8 formats an e8 price.
func e8(value int64) string { return fixed(value, 100_000_000, 8) }

func fixed(value, scale int64, digits int) string {
	if scale == 0 {
		return fmt.Sprintf("%d", value)
	}
	sign := ""
	if value < 0 {
		sign = "-"
		value = -value
	}
	whole := value / scale
	remainder := value % scale
	pow := int64(1)
	for i := 0; i < digits; i++ {
		pow *= 10
	}
	fraction := remainder * pow / scale
	var builder strings.Builder
	builder.WriteString(sign)
	builder.WriteString(fmt.Sprintf("%d", whole))
	builder.WriteString(".")
	builder.WriteString(fmt.Sprintf("%0*d", digits, fraction))
	return builder.String()
}
