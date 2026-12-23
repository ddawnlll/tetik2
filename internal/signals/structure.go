package signals

import "strconv"

// Structure contains level IDs from one contiguous closed window. IDs carry the
// timeframe, except the 5m pools, which keep their short names L1, L2, ...
// Empty fields mean no matching structure was observed in the window.
type Structure struct {
	Lookback  int    `json:"swing_lookback_bars"`
	Window    int    `json:"window_bars"`
	High      string `json:"swing_high,omitempty"`
	Low       string `json:"swing_low,omitempty"`
	BullGap   *Gap   `json:"bullish_gap,omitempty"`
	BearGap   *Gap   `json:"bearish_gap,omitempty"`
	Liquidity []Pool `json:"liquidity"`
}

type Gap struct {
	Top    string `json:"top_level"`
	Bottom string `json:"bottom_level"`
}

// Pool is a resting stop cluster. A confirmed swing high is a pool above price
// (shorts' stops); a confirmed swing low is a pool below (longs' stops). Pools
// within the equal-price tolerance merge into the newest pool on their side.
type Pool struct {
	Level string `json:"level"`
	Side  string `json:"side"`
	Swept bool   `json:"swept"`
}

const (
	swingLookback = 2
	// equalTolerance matches near-equal swings within half a USDT.
	equalTolerance = 5
)

type swing struct {
	high      bool
	price, at int64
}

// addStructure publishes the structure of one timeframe. suffix ends each level
// id, poolSuffix each pool id, and tolerance merges near-equal pools in ticks.
func addStructure(bars []Candle, levels map[string]DossierLevel, suffix, poolSuffix string, tolerance int64) *Structure {
	if len(bars) < 2*swingLookback+1 {
		return nil
	}
	s := &Structure{Lookback: swingLookback, Window: len(bars), Liquidity: []Pool{}}
	liquidity := make([]Pool, 0, 8)
	prices := make([]int64, 0, 8)
	merge := func(high bool, price, at int64) {
		side := "long"
		if high {
			side = "short"
		}
		for i := len(liquidity) - 1; i >= 0; i-- {
			if liquidity[i].Side != side || abs64(prices[i]-price) > tolerance {
				continue
			}
			extends := !high && price < prices[i] || high && price > prices[i]
			if extends {
				prices[i] = price
				liquidity[i].Swept = false
				levels[liquidity[i].Level] = DossierLevel{price, at}
			}
			return
		}
		id := "L" + strconv.Itoa(len(liquidity)+1) + poolSuffix
		levels[id] = DossierLevel{price, at}
		liquidity = append(liquidity, Pool{Level: id, Side: side})
		prices = append(prices, price)
	}
	sweep := func(c Candle) {
		for i := range liquidity {
			if liquidity[i].Swept {
				continue
			}
			if liquidity[i].Side == "short" && c.High > prices[i] && c.Close < prices[i] ||
				liquidity[i].Side == "long" && c.Low < prices[i] && c.Close > prices[i] {
				liquidity[i].Swept = true
			}
		}
	}
	for j := 2 * swingLookback; j < len(bars); j++ {
		center := bars[j-swingLookback]
		isHigh, isLow := true, true
		for k := j - 2*swingLookback; k <= j; k++ {
			if k == j-swingLookback {
				continue
			}
			isHigh = isHigh && center.High > bars[k].High
			isLow = isLow && center.Low < bars[k].Low
		}
		at := bars[j].CloseMS
		if isHigh {
			s.High = "SH" + suffix
			levels[s.High] = DossierLevel{center.High, at}
			merge(true, center.High, at)
		}
		if isLow {
			s.Low = "SL" + suffix
			levels[s.Low] = DossierLevel{center.Low, at}
			merge(false, center.Low, at)
		}
		sweep(bars[j])
	}
	s.Liquidity = liquidity
	var minClose, maxClose int64
	for i := len(bars) - 1; i >= 2; i-- {
		first, third := bars[i-2], bars[i]
		// A later close exactly at the midpoint fills the gap.
		if third.Low > first.High && s.BullGap == nil && (minClose == 0 || minClose > first.High+(third.Low-first.High)/2) {
			s.BullGap = &Gap{"GFUT" + suffix, "GFUB" + suffix}
			levels[s.BullGap.Top], levels[s.BullGap.Bottom] = DossierLevel{third.Low, third.CloseMS}, DossierLevel{first.High, third.CloseMS}
		}
		if third.High < first.Low && s.BearGap == nil && (maxClose == 0 || maxClose < first.Low-(first.Low-third.High)/2) {
			s.BearGap = &Gap{"GFDT" + suffix, "GFDB" + suffix}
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

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}
