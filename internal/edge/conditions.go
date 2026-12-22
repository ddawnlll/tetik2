package edge

import (
	"math"
	"math/bits"
	"slices"
	"time"
	_ "time/tzdata" // New York hours must not depend on the host
)

// Condition constants fixed by docs/lab/004-plan.md, "Candidates", and card
// V3-04. The regime values equal signals.DefaultRegimeConfig.
const (
	bandBars            = 40
	rangeMaxATR         = 3
	efficiencyLimit     = 0.3
	edgeDivisor         = 5 // outer 20%
	edgeMinTouches      = 2
	lookbackMS          = 90 * dayMS
	fundingMinRates     = 200
	fundingMaxAgeMS     = 8 * hourMS // the longest settlement interval
	newYorkFromHour     = 3
	newYorkUntilHour    = 16
	btcSymbol           = "BTCUSDT"
	partsPerBillion     = 1_000_000_000
	rewardRiskThreshold = 2
)

// Condition is one label known at the signal's DecisionMS.
type Condition struct {
	ID      string
	Value   *bool // nil = missing input
	InputMS int64 // newest datum used, 0 when Value is nil
}

func condition(id string, value *bool, inputMS int64) Condition {
	if value == nil {
		inputMS = 0
	}
	return Condition{ID: id, Value: value, InputMS: inputMS}
}

// aligned compares the last structure break with the trade side.
func aligned(s *structure, side int) *bool {
	if s.trend == 0 {
		return nil
	}
	return new(s.trend == signs[side])
}

// regime applies the ClassifyRegime math to the last bandBars bars.
func regime(bars []Bar, atr int64) (isRange, isTrend *bool) {
	if len(bars) < bandBars || atr <= 0 {
		return nil, nil
	}
	window := bars[len(bars)-bandBars:]
	high, low := band(window)
	first, last := window[0].Close, window[len(window)-1].Close
	minClose, maxClose, previous, path := first, first, first, int64(0)
	upper, lower := 0, 0
	for _, b := range window {
		minClose, maxClose = min(minClose, b.Close), max(maxClose, b.Close)
		path += max(b.Close-previous, previous-b.Close)
		previous = b.Close
		if edgeDivisor*(high-b.High) <= high-low {
			upper++
		}
		if edgeDivisor*(b.Low-low) <= high-low {
			lower++
		}
	}
	efficiency := 0.0
	if path > 0 {
		efficiency = math.Abs(float64(last-first)) / float64(path)
	}
	return new(efficiency < efficiencyLimit && maxClose-minClose <= rangeMaxATR*atr &&
		upper >= edgeMinTouches && lower >= edgeMinTouches), new(efficiency >= efficiencyLimit)
}

func band(bars []Bar) (high, low int64) {
	high, low = bars[0].High, bars[0].Low
	for _, b := range bars {
		high, low = max(high, b.High), min(low, b.Low)
	}
	return high, low
}

// bandEdge takes bars and entry in the side's view.
func bandEdge(bars []Bar, entry int64) *bool {
	if len(bars) < bandBars {
		return nil
	}
	high, low := band(bars[len(bars)-bandBars:])
	return new(edgeDivisor*(entry-low) <= high-low)
}

func newYorkHours(decisionMS int64, newYork *time.Location) *bool {
	if decisionMS <= 0 || newYork == nil {
		return nil
	}
	hour := time.UnixMilli(decisionMS).In(newYork).Hour()
	return new(hour >= newYorkFromHour && hour < newYorkUntilHour)
}

// rollingMedian holds the ATR/Close ratios of the bars before the current one.
type rollingMedian struct {
	size    int
	history []int64
	sorted  []int64
}

// aboveThenAdd compares ratio with the median of the previous size values, nil
// while there are fewer, and only then adds it.
func (m *rollingMedian) aboveThenAdd(ratio int64) *bool {
	var above *bool
	if n := len(m.history); n >= m.size {
		middle := m.sorted[(m.size-1)/2] + m.sorted[m.size/2]
		above = new(2*ratio > middle)
		oldest, _ := slices.BinarySearch(m.sorted, m.history[n-m.size])
		m.sorted = slices.Delete(m.sorted, oldest, oldest+1)
	}
	m.history = append(m.history, ratio)
	at, _ := slices.BinarySearch(m.sorted, ratio)
	m.sorted = slices.Insert(m.sorted, at, ratio)
	return above
}

// ratioPPB is value/base in parts per billion, capped so that twice the result
// still fits int64. Both arguments must be positive or zero, base positive.
func ratioPPB(value, base int64) int64 {
	hi, lo := bits.Mul64(uint64(value), partsPerBillion)
	if hi >= uint64(base) {
		return math.MaxInt64 / 2
	}
	ratio, _ := bits.Div64(hi, lo, uint64(base))
	return int64(min(ratio, math.MaxInt64/2))
}

// fundingExtreme takes the rates settled up to decisionMS. Ties count against
// the condition, because the default rate repeats for long stretches.
func fundingExtreme(settled []Funding, decisionMS int64, side int) *bool {
	if len(settled) == 0 || decisionMS-settled[len(settled)-1].AtMS > fundingMaxAgeMS {
		return nil
	}
	last := settled[len(settled)-1].RatePPB
	count, atOrBeyond := int64(0), int64(0)
	for i := len(settled) - 1; i >= 0 && settled[i].AtMS > decisionMS-lookbackMS; i-- {
		count++
		rate := settled[i].RatePPB
		if side == long && rate <= last || side == short && rate >= last {
			atOrBeyond++
		}
	}
	if count < fundingMinRates {
		return nil
	}
	return new(edgeDivisor*atOrBeyond <= count)
}

func rewardAtLeastTwice(risk, reward int64) *bool {
	if risk <= 0 || reward <= 0 {
		return nil
	}
	return new(reward >= rewardRiskThreshold*risk)
}
