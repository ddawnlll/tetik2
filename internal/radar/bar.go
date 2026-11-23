// Package radar implements Tetik's shadow-only discovery and opportunity layer.
//
// The radar reads public market data and writes candidates, plans and paper
// trades. It never signs an exchange request. The only order-related surface is
// a dry-run bridge that writes intents; live execution is deliberately refused.
package radar

import (
	"math"
	"math/bits"
	"sort"
)

// Five-minute bar constants.
const (
	M5MS        int64 = 300_000
	H1MS        int64 = 3_600_000
	DayMS       int64 = 86_400_000
	BarsPerHour       = 12
	BarsPer4H         = 48
	BarsPerDay        = 288
)

// Side is the proposed direction of a candidate.
type Side string

const (
	// Long is a long position.
	Long Side = "long"
	// Short is a short position.
	Short Side = "short"
)

// Bar is one five-minute candle in exact integer units.
//
// Prices are e8 (1e-8 quote asset), volume and taker buy volume share a native
// scale, and quote volume is micro-USDT. Only ratios are used by the scanner,
// so the historical 1e-4 and live 1e-8 base scales do not need to match.
type Bar struct {
	OpenMS      int64 `json:"open_ms"`
	Open        int64 `json:"open_e8"`
	High        int64 `json:"high_e8"`
	Low         int64 `json:"low_e8"`
	Close       int64 `json:"close_e8"`
	Volume      int64 `json:"volume"`
	QuoteVolume int64 `json:"quote_volume"`
	TakerBuy    int64 `json:"taker_buy"`
	Trades      int64 `json:"trades"`
}

// Range returns the high-low range.
func (b Bar) Range() int64 {
	return satSub(b.High, b.Low)
}

func absU(v int64) uint64 {
	if v < 0 {
		return uint64(-(v + 1)) + 1
	}
	return uint64(v)
}

// mulDiv returns a*b/c with saturation instead of wraparound.
func mulDiv(a, b, c int64) int64 {
	if c == 0 {
		return 0
	}
	neg := (a < 0) != (b < 0)
	if c < 0 {
		neg = !neg
	}
	ua, ub, uc := absU(a), absU(b), absU(c)
	hi, lo := bits.Mul64(ua, ub)
	if hi >= uc {
		if neg {
			return math.MinInt64
		}
		return math.MaxInt64
	}
	q, _ := bits.Div64(hi, lo, uc)
	if q > uint64(math.MaxInt64) {
		if neg {
			return math.MinInt64
		}
		return math.MaxInt64
	}
	if neg {
		return -int64(q)
	}
	return int64(q)
}

func satAdd(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	if b < 0 && a < math.MinInt64-b {
		return math.MinInt64
	}
	return a + b
}

func satSub(a, b int64) int64 {
	if b == math.MinInt64 {
		return math.MaxInt64
	}
	return satAdd(a, -b)
}

func satMul(a, b int64) int64 {
	if a == 0 || b == 0 {
		return 0
	}
	if a == -1 && b == math.MinInt64 || b == -1 && a == math.MinInt64 {
		return math.MaxInt64
	}
	if a > 0 {
		if b > 0 {
			if a > math.MaxInt64/b {
				return math.MaxInt64
			}
		} else if b < math.MinInt64/a {
			return math.MinInt64
		}
	} else {
		if b > 0 {
			if a < math.MinInt64/b {
				return math.MinInt64
			}
		} else if a != 0 && b < math.MaxInt64/a {
			return math.MaxInt64
		}
	}
	return a * b
}

// retPPM returns to relative to from in parts per million.
func retPPM(from, to int64) int64 {
	if from == 0 {
		return 0
	}
	return mulDiv(satSub(to, from), 1_000_000, from)
}

func sum(values []int64) int64 {
	var total int64
	for _, value := range values {
		total = satAdd(total, value)
	}
	return total
}

func mean(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	return mulDiv(sum(values), 1, int64(len(values)))
}

func median(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	copyOf := append([]int64(nil), values...)
	sort.Slice(copyOf, func(i, j int) bool { return copyOf[i] < copyOf[j] })
	middle := len(copyOf) / 2
	if len(copyOf)%2 == 0 {
		return meanPair(copyOf[middle-1], copyOf[middle])
	}
	return copyOf[middle]
}

// meanPair averages two integers without overflowing on their sum.
func meanPair(a, b int64) int64 {
	if (a < 0) != (b < 0) {
		return (a + b) / 2
	}
	return a/2 + b/2 + (a%2+b%2)/2
}

func clamp(value, low, high int64) int64 {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}
