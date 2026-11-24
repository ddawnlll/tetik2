package signals

// Structure contains level IDs from a contiguous closed five-minute window.
// Empty fields mean no matching structure was observed in the window.
type Structure struct {
	Lookback int    `json:"swing_lookback_bars"`
	Window   int    `json:"window_bars"`
	High     string `json:"swing_high,omitempty"`
	Low      string `json:"swing_low,omitempty"`
	BullGap  *Gap   `json:"bullish_gap,omitempty"`
	BearGap  *Gap   `json:"bearish_gap,omitempty"`
}

type Gap struct {
	Top    string `json:"top_level"`
	Bottom string `json:"bottom_level"`
}

const swingLookback = 2

func addStructure(bars []Candle, levels map[string]DossierLevel) *Structure {
	if len(bars) < 2*swingLookback+1 {
		return nil
	}
	s := &Structure{Lookback: swingLookback, Window: len(bars)}
	for i := len(bars) - 1 - swingLookback; i >= swingLookback; i-- {
		c := bars[i]
		high, low := true, true
		for j := i - swingLookback; j <= i+swingLookback; j++ {
			if j != i {
				high = high && c.High > bars[j].High
				low = low && c.Low < bars[j].Low
			}
		}
		at := bars[i+swingLookback].CloseMS
		if high && s.High == "" {
			s.High = "SH5M"
			levels[s.High] = DossierLevel{c.High, at}
		}
		if low && s.Low == "" {
			s.Low = "SL5M"
			levels[s.Low] = DossierLevel{c.Low, at}
		}
		if s.High != "" && s.Low != "" {
			break
		}
	}
	var minClose, maxClose int64
	for i := len(bars) - 1; i >= 2; i-- {
		first, third := bars[i-2], bars[i]
		// Compare doubled closes to the exact midpoint without overflow or
		// rounding bias. A later close exactly at midpoint fills the gap.
		if third.Low > first.High && s.BullGap == nil && (minClose == 0 || minClose > first.High+(third.Low-first.High)/2) {
			s.BullGap = &Gap{"GFUT5M", "GFUB5M"}
			levels[s.BullGap.Top], levels[s.BullGap.Bottom] = DossierLevel{third.Low, third.CloseMS}, DossierLevel{first.High, third.CloseMS}
		}
		if third.High < first.Low && s.BearGap == nil && (maxClose == 0 || maxClose < first.Low-(first.Low-third.High)/2) {
			s.BearGap = &Gap{"GFDT5M", "GFDB5M"}
			levels[s.BearGap.Top], levels[s.BearGap.Bottom] = DossierLevel{first.Low, third.CloseMS}, DossierLevel{third.High, third.CloseMS}
		}
		if minClose == 0 || third.Close < minClose {
			minClose = third.Close
		}
		if third.Close > maxClose {
			maxClose = third.Close
		}
	}
	return s
}
