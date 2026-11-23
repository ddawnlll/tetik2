package signals

import "math"

// Kind is a classified market regime.
type Kind string

const (
	// KindRange is a bounded, mean-reverting window.
	KindRange Kind = "range"
	// KindTrend is a directional window.
	KindTrend Kind = "trend"
	// KindTransition is everything else, including invalid ATR.
	KindTransition Kind = "transition"
)

// Short aliases for callers that prefer the reference spelling.
const (
	Range      = KindRange
	Trend      = KindTrend
	Transition = KindTransition
)

// RegimeConfig holds the thresholds that decide the regime.
type RegimeConfig struct {
	RangeMaxATR        float64
	EfficiencyRatioMax float64
	EdgeZone           float64
	StopFloorATR15     float64
	NoiseRedAbove      float64
}

// DefaultRegimeConfig matches the shipped reference configuration.
func DefaultRegimeConfig() RegimeConfig {
	return RegimeConfig{
		RangeMaxATR:        3.0,
		EfficiencyRatioMax: 0.3,
		EdgeZone:           0.20,
		StopFloorATR15:     1.2,
		NoiseRedAbove:      DefaultNoiseRedAbove,
	}
}

// Regime is the classification and the measurements behind it.
type Regime struct {
	Kind            Kind
	BandHi          int64
	BandLo          int64
	PositionPct     uint8
	MinutesInBand   uint32
	EfficiencyRatio float64
}

// ClassifyRegime classifies closed candles. atr15 is in USDT. An empty window
// returns a transition with a zero band, as the reference contract does.
func ClassifyRegime(candles []Candle, atr15 float64, config RegimeConfig) Regime {
	var first, last *Candle
	var bandHi, bandLo int64
	haveBand := false
	minClose, maxClose := int64(0), int64(0)
	haveClose := false
	var previousClose int64
	havePrevious := false
	var path int64
	count := 0

	for index := range candles {
		candle := &candles[index]
		if !candle.Closed {
			continue
		}
		if first == nil {
			first = candle
		}
		last = candle
		if !haveBand {
			bandHi, bandLo, haveBand = candle.High, candle.Low, true
		} else {
			if candle.High > bandHi {
				bandHi = candle.High
			}
			if candle.Low < bandLo {
				bandLo = candle.Low
			}
		}
		if !haveClose {
			minClose, maxClose, haveClose = candle.Close, candle.Close, true
		} else {
			if candle.Close < minClose {
				minClose = candle.Close
			}
			if candle.Close > maxClose {
				maxClose = candle.Close
			}
		}
		if havePrevious {
			path = satAdd(path, absInt(candle.Close-previousClose))
		}
		previousClose = candle.Close
		havePrevious = true
		count++
	}
	if first == nil || last == nil || !haveBand {
		return emptyRegime()
	}

	width := bandHi - bandLo
	closeSpan := maxClose - minClose
	efficiency := efficiencyRatio(last.Close-first.Close, path)

	edgeZone := 0.0
	if isFinite(config.EdgeZone) {
		edgeZone = clamp(config.EdgeZone, 0, 0.5)
	}
	edge := float64(width) * edgeZone
	upperThreshold := float64(bandHi) - edge
	lowerThreshold := float64(bandLo) + edge
	upperTouches, lowerTouches := 0, 0
	for index := range candles {
		candle := &candles[index]
		if !candle.Closed {
			continue
		}
		if float64(candle.High) >= upperThreshold {
			upperTouches++
		}
		if float64(candle.Low) <= lowerThreshold {
			lowerTouches++
		}
	}

	atrOK := isFinite(atr15) && atr15 > 0
	rangeMaxOK := isFinite(config.RangeMaxATR) && config.RangeMaxATR > 0
	spanOK := atrOK && rangeMaxOK &&
		float64(closeSpan) <= config.RangeMaxATR*atr15*float64(TicksPerUSDT)
	efficiencyOK := isFinite(config.EfficiencyRatioMax) && efficiency < config.EfficiencyRatioMax
	touchesOK := upperTouches >= 2 && lowerTouches >= 2
	isRange := atrOK && spanOK && efficiencyOK && touchesOK && count >= 2
	isTrend := atrOK && !isRange && isFinite(config.EfficiencyRatioMax) &&
		efficiency >= config.EfficiencyRatioMax && count >= 2
	kind := KindTransition
	if isRange {
		kind = KindRange
	} else if isTrend {
		kind = KindTrend
	}
	return Regime{
		Kind:            kind,
		BandHi:          bandHi,
		BandLo:          bandLo,
		PositionPct:     positionPct(last.Close, bandLo, bandHi),
		MinutesInBand:   windowMinutes(first.OpenMS, last.CloseMS),
		EfficiencyRatio: efficiency,
	}
}

func emptyRegime() Regime {
	return Regime{Kind: KindTransition}
}

func efficiencyRatio(net, path int64) float64 {
	if path <= 0 {
		return 0
	}
	return float64(absInt(net)) / float64(path)
}

func positionPct(closePrice, bandLo, bandHi int64) uint8 {
	width := bandHi - bandLo
	if width <= 0 {
		return 50
	}
	offset := closePrice - bandLo
	percent := (offset*100 + width/2) / width
	if percent < 0 {
		return 0
	}
	if percent > 100 {
		return 100
	}
	return uint8(percent)
}

func windowMinutes(startMS, endMS int64) uint32 {
	elapsed := endMS - startMS
	if elapsed <= 0 {
		return 0
	}
	minutes := (elapsed + 59_999) / 60_000
	if minutes > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(minutes)
}

func isFinite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func clamp(value, low, high float64) float64 {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

func absInt(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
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
