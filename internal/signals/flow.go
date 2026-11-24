package signals

import "math"

// Flow is a candle-body cumulative volume delta. It is a documented proxy, not
// per-trade order flow: a candle's whole volume counts as buying when it closes
// above its open, as selling when it closes below, and neutral for a doji.
type Flow struct {
	CVDLots int64 `json:"cvd_lots"`
	Bars    int   `json:"bars"`
}

func addFlow(bars []Candle) *Flow {
	var cvd int64
	weighted := 0
	for _, c := range bars {
		if c.Volume < 0 {
			return nil
		}
		if c.Volume > 0 {
			weighted++
		}
		delta := int64(0)
		switch {
		case c.Close > c.Open:
			delta = c.Volume
		case c.Close < c.Open:
			if c.Volume == math.MinInt64 {
				return nil
			}
			delta = -c.Volume
		}
		if delta > 0 && cvd > math.MaxInt64-delta || delta < 0 && cvd < math.MinInt64-delta {
			return nil
		}
		cvd += delta
	}
	if weighted == 0 {
		return nil
	}
	return &Flow{CVDLots: cvd, Bars: len(bars)}
}
