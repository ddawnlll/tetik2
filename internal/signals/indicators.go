// Package signals contains bounded, pure signal mathematics: the Wilder ATR,
// RSI and EMA indicators, regime classification and the stop-noise test.
//
// Nothing here reads a clock, a database, the network or an exchange. Callers
// pass closed candles in and receive statistics out, so live, gym and replay
// share exactly one implementation. Prices are integer 0.10-USDT ticks; the
// indicator outputs are statistics and remain float64, as in the reference.
package signals

// Candle is one closed or forming candle in exact 0.10-USDT ticks.
type Candle struct {
	OpenMS  int64
	CloseMS int64
	Open    int64
	High    int64
	Low     int64
	Close   int64
	// Volume is base-asset volume in 1e-8 units, used only as a weight.
	Volume int64
	// TakerBuyVolume is aggressive buyer base-asset volume in 1e-8 units
	// (Binance kline field 9). HasTakerBuy distinguishes a zero taker-buy bar
	// from an unavailable field in legacy fixtures.
	TakerBuyVolume int64
	HasTakerBuy    bool
	Closed         bool
}

// TicksPerUSDT is the BTCUSDT price scale used by the reference indicators.
const TicksPerUSDT = 10

func ticksToUSDT(ticks int64) float64 { return float64(ticks) / TicksPerUSDT }

// ATR is Wilder's Average True Range.
//
// A zero period never warms up. The first value is the simple average of the
// first period true ranges; later values use Wilder smoothing.
type ATR struct {
	Period       int
	previous     int64
	havePrevious bool
	sum          float64
	count        int
	value        float64
	warm         bool
}

// NewATR builds an ATR with the given period.
func NewATR(period int) *ATR { return &ATR{Period: period} }

// Update feeds one candle and reports the ATR once warm.
func (a *ATR) Update(candle Candle) (float64, bool) {
	if a.Period <= 0 {
		return 0, false
	}
	high := ticksToUSDT(candle.High)
	low := ticksToUSDT(candle.Low)
	if !a.havePrevious {
		a.previous = candle.Close
		a.havePrevious = true
		return 0, false
	}
	previous := ticksToUSDT(a.previous)
	a.previous = candle.Close
	trueRange := high - low
	if value := absFloat(high - previous); value > trueRange {
		trueRange = value
	}
	if value := absFloat(low - previous); value > trueRange {
		trueRange = value
	}
	if a.warm {
		period := float64(a.Period)
		a.value = (a.value*(period-1) + trueRange) / period
		return a.value, true
	}
	a.sum += trueRange
	a.count++
	if a.count == a.Period {
		a.value = a.sum / float64(a.Period)
		a.warm = true
		return a.value, true
	}
	return 0, false
}

// Warm reports whether a value exists.
func (a *ATR) Warm() bool { return a.warm }

// Reset drops all state.
func (a *ATR) Reset() { *a = ATR{Period: a.Period} }

// EMA is an exponential moving average seeded with the SMA of the first period.
type EMA struct {
	Period int
	sum    float64
	count  int
	value  float64
	warm   bool
}

// NewEMA builds an EMA with the given period.
func NewEMA(period int) *EMA { return &EMA{Period: period} }

// Update feeds one candle and reports the EMA once warm.
func (e *EMA) Update(candle Candle) (float64, bool) {
	if e.Period <= 0 {
		return 0, false
	}
	closePrice := ticksToUSDT(candle.Close)
	if e.warm {
		alpha := 2.0 / (float64(e.Period) + 1.0)
		e.value = closePrice*alpha + e.value*(1-alpha)
		return e.value, true
	}
	e.sum += closePrice
	e.count++
	if e.count == e.Period {
		e.value = e.sum / float64(e.Period)
		e.warm = true
		return e.value, true
	}
	return 0, false
}

// Warm reports whether a value exists.
func (e *EMA) Warm() bool { return e.warm }

// Reset drops all state.
func (e *EMA) Reset() { *e = EMA{Period: e.Period} }

// RSI is Wilder's Relative Strength Index.
type RSI struct {
	Period       int
	previous     int64
	havePrevious bool
	gainSum      float64
	lossSum      float64
	count        int
	averageGain  float64
	averageLoss  float64
	value        float64
	warm         bool
}

// NewRSI builds an RSI with the given period.
func NewRSI(period int) *RSI { return &RSI{Period: period} }

// Update feeds one candle and reports the RSI once warm.
func (r *RSI) Update(candle Candle) (float64, bool) {
	if r.Period <= 0 {
		return 0, false
	}
	closePrice := ticksToUSDT(candle.Close)
	if !r.havePrevious {
		r.previous = candle.Close
		r.havePrevious = true
		return 0, false
	}
	change := closePrice - ticksToUSDT(r.previous)
	r.previous = candle.Close
	gain, loss := change, 0.0
	if change < 0 {
		gain, loss = 0, -change
	}
	if r.warm {
		period := float64(r.Period)
		r.averageGain = (r.averageGain*(period-1) + gain) / period
		r.averageLoss = (r.averageLoss*(period-1) + loss) / period
		r.value = rsiFromAverages(r.averageGain, r.averageLoss)
		return r.value, true
	}
	r.gainSum += gain
	r.lossSum += loss
	r.count++
	if r.count == r.Period {
		period := float64(r.Period)
		r.averageGain = r.gainSum / period
		r.averageLoss = r.lossSum / period
		r.value = rsiFromAverages(r.averageGain, r.averageLoss)
		r.warm = true
		return r.value, true
	}
	return 0, false
}

func rsiFromAverages(averageGain, averageLoss float64) float64 {
	total := averageGain + averageLoss
	if total > 0 {
		return 100 * averageGain / total
	}
	return 0
}

// Warm reports whether a value exists.
func (r *RSI) Warm() bool { return r.warm }

// Reset drops all state.
func (r *RSI) Reset() { *r = RSI{Period: r.Period} }

// ATRValue returns the last ATR over closed candles, when warm.
func ATRValue(candles []Candle, period int) (float64, bool) {
	indicator := NewATR(period)
	var value float64
	var ok bool
	for _, candle := range candles {
		if candle.Closed {
			value, ok = indicator.Update(candle)
		}
	}
	return value, ok
}

// EMAValue returns the last EMA over closed candles, when warm.
func EMAValue(candles []Candle, period int) (float64, bool) {
	indicator := NewEMA(period)
	var value float64
	var ok bool
	for _, candle := range candles {
		if candle.Closed {
			value, ok = indicator.Update(candle)
		}
	}
	return value, ok
}

// RSIValue returns the last RSI over closed candles, when warm.
func RSIValue(candles []Candle, period int) (float64, bool) {
	indicator := NewRSI(period)
	var value float64
	var ok bool
	for _, candle := range candles {
		if candle.Closed {
			value, ok = indicator.Update(candle)
		}
	}
	return value, ok
}

func absFloat(value float64) float64 {
	if value < 0 {
		return -value
	}
	return value
}
