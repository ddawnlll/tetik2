package signals

import "math"

// Flow summarizes cumulative volume delta over the closed 1m window.
// When exchange taker-buy volume is present on every bar, it computes true
// aggressive taker delta (2*taker_buy - total_volume) in exact 1e-8 base units
// and checks for price/CVD divergence. Otherwise it falls back to the
// candle-body direction proxy and marks Proxy=true.
type Flow struct {
	CVDLots     int64  `json:"cvd_lots"`             // exact 1e-8 base-asset units (field name retained for compatibility)
	Unit        string `json:"unit"`                 // always "base_1e8"
	Method      string `json:"method"`               // "taker_volume_delta" or "candle_body_proxy"
	Proxy       bool   `json:"proxy"`                // true when derived from candle bodies instead of taker volume
	LastDeltaE8 int64  `json:"last_delta_1e8"`       // delta of the newest bar in 1e-8 units
	Divergence  string `json:"divergence,omitempty"` // "bullish", "bearish", or "none" (only on real taker flow)
	Bars        int    `json:"bars"`
}

func addFlow(bars []Candle) *Flow {
	if len(bars) == 0 {
		return nil
	}
	allTaker := true
	for _, c := range bars {
		if c.Volume < 0 {
			return nil
		}
		if !c.HasTakerBuy {
			allTaker = false
		} else if c.TakerBuyVolume < 0 || c.TakerBuyVolume > c.Volume {
			return nil
		}
	}

	var cvd int64
	var lastDelta int64
	weighted := 0
	series := make([]int64, len(bars))

	for i, c := range bars {
		if c.Volume > 0 {
			weighted++
		}
		var delta int64
		if allTaker {
			// delta = 2*takerBuy - volume = takerBuy - (volume - takerBuy).
			// Since 0 <= takerBuy <= volume, both terms are in [0, volume] and
			// the subtraction cannot overflow int64.
			takerSell := c.Volume - c.TakerBuyVolume
			delta = c.TakerBuyVolume - takerSell
		} else {
			switch {
			case c.Close > c.Open:
				delta = c.Volume
			case c.Close < c.Open:
				if c.Volume == math.MinInt64 {
					return nil
				}
				delta = -c.Volume
			}
		}
		if delta > 0 && cvd > math.MaxInt64-delta || delta < 0 && cvd < math.MinInt64-delta {
			return nil
		}
		cvd += delta
		lastDelta = delta
		series[i] = cvd
	}
	if weighted == 0 {
		return nil
	}

	flow := &Flow{
		CVDLots:     cvd,
		Unit:        "base_1e8",
		Method:      "candle_body_proxy",
		Proxy:       !allTaker,
		LastDeltaE8: lastDelta,
		Bars:        len(bars),
	}
	if allTaker {
		flow.Method = "taker_volume_delta"
		flow.Divergence = cvdDivergence(bars, series)
	}
	return flow
}

// cvdDivergence compares the first half vs second half of the window for
// non-overlapping price vs taker-CVD divergence:
//   - "bullish": second half makes a strictly lower low while its CVD at the low is strictly higher.
//   - "bearish": second half makes a strictly higher high while its CVD at the high is strictly lower.
func cvdDivergence(bars []Candle, cvd []int64) string {
	n := len(bars)
	if n < 10 || len(cvd) != n {
		return "none"
	}
	mid := n / 2

	firstLowIdx, firstHighIdx := 0, 0
	for i := 1; i < mid; i++ {
		if bars[i].Low < bars[firstLowIdx].Low {
			firstLowIdx = i
		}
		if bars[i].High > bars[firstHighIdx].High {
			firstHighIdx = i
		}
	}
	secondLowIdx, secondHighIdx := mid, mid
	for i := mid + 1; i < n; i++ {
		if bars[i].Low < bars[secondLowIdx].Low {
			secondLowIdx = i
		}
		if bars[i].High > bars[secondHighIdx].High {
			secondHighIdx = i
		}
	}

	bull := bars[secondLowIdx].Low < bars[firstLowIdx].Low && cvd[secondLowIdx] > cvd[firstLowIdx]
	bear := bars[secondHighIdx].High > bars[firstHighIdx].High && cvd[secondHighIdx] < cvd[firstHighIdx]
	switch {
	case bull && !bear:
		return "bullish"
	case bear && !bull:
		return "bearish"
	default:
		return "none"
	}
}
