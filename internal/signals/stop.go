package signals

import "time"

// DefaultNoiseRedAbove is the design default for the stop noise threshold.
const DefaultNoiseRedAbove = 0.40

// DEFAULT_NOISE_RED_ABOVE is the reference spelling of DefaultNoiseRedAbove.
const DEFAULT_NOISE_RED_ABOVE = DefaultNoiseRedAbove

// Side is a trade direction.
type Side string

const (
	// Long is a buy-side position.
	Long Side = "long"
	// Short is a sell-side position.
	Short Side = "short"
)

// Verdict is the result of the stop-noise test.
type Verdict string

const (
	// VerdictGreen means the stop is beyond the noise.
	VerdictGreen Verdict = "green"
	// VerdictRed means the stop is close to the noise; size down.
	VerdictRed Verdict = "red"
	// VerdictUnknown means the sample cannot support a verdict.
	VerdictUnknown Verdict = "unknown"
)

// Aliases matching the reference vocabulary.
const (
	Green   = VerdictGreen
	Red     = VerdictRed
	Unknown = VerdictUnknown
)

// StopResult is the noise test result with the numbers behind it.
type StopResult struct {
	Verdict            Verdict
	HitRatio           float64
	MedianAdverseTicks int64
}

// StopNoiseResult is an alias for StopResult.
type StopNoiseResult = StopResult

// StopCheck measures how often a stop distance would have been hit inside
// horizon, using the design default noise threshold.
func StopCheck(side Side, entry, stop int64, horizon time.Duration, history []Candle, regime Kind) StopResult {
	return StopCheckWith(side, entry, stop, horizon, history, regime, DefaultNoiseRedAbove)
}

// StopCheckWith measures the stop touch ratio with an explicit threshold.
func StopCheckWith(side Side, entry, stop int64, horizon time.Duration, history []Candle, regime Kind, noiseRedAbove float64) StopResult {
	if regime == KindTransition {
		return unknownCheck()
	}
	var distance int64
	switch {
	case side == Long && stop < entry:
		distance = entry - stop
	case side == Short && stop > entry:
		distance = stop - entry
	default:
		return unknownCheck()
	}
	if distance <= 0 {
		return unknownCheck()
	}

	candidates := make([]Candle, 0, len(history))
	for _, candle := range history {
		if candle.Closed {
			candidates = append(candidates, candle)
		}
	}
	if len(candidates) == 0 {
		return unknownCheck()
	}
	referenceBand := hourBand(candidates[len(candidates)-1].OpenMS)
	horizonMS := int64(horizon / time.Millisecond)

	hits := 0
	adverseValues := make([]int64, 0, len(candidates))
	for index, candidate := range candidates {
		if hourBand(candidate.OpenMS) != referenceBand {
			continue
		}
		start := candidate.CloseMS
		entryPrice := candidate.Close
		stopPrice := entryPrice - distance
		if side == Short {
			stopPrice = entryPrice + distance
		}

		sawBar := false
		var worst int64
		hit := false
		for _, next := range candidates[index+1:] {
			elapsed := next.OpenMS - start
			if elapsed > horizonMS {
				break
			}
			if elapsed < 0 {
				continue
			}
			sawBar = true
			var adverse int64
			if side == Long {
				adverse = entryPrice - next.Low
			} else {
				adverse = next.High - entryPrice
			}
			if adverse < 0 {
				adverse = 0
			}
			if adverse > worst {
				worst = adverse
			}
			reached := side == Long && next.Low <= stopPrice ||
				side == Short && next.High >= stopPrice
			if reached {
				hit = true
				break
			}
		}
		if !sawBar {
			continue
		}
		if hit {
			hits++
		}
		adverseValues = append(adverseValues, worst)
	}
	if len(adverseValues) == 0 {
		return unknownCheck()
	}
	sortInt64(adverseValues)
	median := adverseValues[len(adverseValues)/2]
	hitRatio := float64(hits) / float64(len(adverseValues))
	verdict := VerdictUnknown
	if !isFinite(noiseRedAbove) || noiseRedAbove < 0 || noiseRedAbove > 1 {
		verdict = VerdictUnknown
	} else if hitRatio > noiseRedAbove {
		verdict = VerdictRed
	} else {
		verdict = VerdictGreen
	}
	return StopResult{Verdict: verdict, HitRatio: hitRatio, MedianAdverseTicks: median}
}

func unknownCheck() StopResult {
	return StopResult{Verdict: VerdictUnknown}
}

// hourBand returns the UTC four-hour block, 0..=5.
func hourBand(ms int64) int64 {
	const hourMS = int64(time.Hour / time.Millisecond)
	hour := floorDiv(ms, hourMS) % 24
	if hour < 0 {
		hour += 24
	}
	return hour / 4
}

func floorDiv(value, divisor int64) int64 {
	quotient := value / divisor
	if value%divisor != 0 && (value < 0) != (divisor < 0) {
		quotient--
	}
	return quotient
}

func sortInt64(values []int64) {
	for index := 1; index < len(values); index++ {
		for back := index; back > 0 && values[back] < values[back-1]; back-- {
			values[back], values[back-1] = values[back-1], values[back]
		}
	}
}
