package radar

// MarketContext is external context that is not in the historical candle table.
type MarketContext struct {
	FundingPPB    *int64 `json:"funding_ppb,omitempty"`
	OIChangePPM   *int64 `json:"oi_change_ppm,omitempty"`
	TakerRatioPPM *int64 `json:"taker_ratio_ppm,omitempty"`
	NewsFlag      bool   `json:"news_flag"`
}

// Snapshot is one symbol's state at a decision time.
type Snapshot struct {
	Symbol         string `json:"symbol"`
	AtMS           int64  `json:"at_ms"`
	Close          int64  `json:"close"`
	Ret5mPPM       int64  `json:"ret_5m_ppm"`
	Ret15mPPM      int64  `json:"ret_15m_ppm"`
	Ret1hPPM       int64  `json:"ret_1h_ppm"`
	Ret4hPPM       int64  `json:"ret_4h_ppm"`
	Ret24hPPM      int64  `json:"ret_24h_ppm"`
	Rel1hPPM       int64  `json:"rel_1h_ppm"`
	Rel4hPPM       int64  `json:"rel_4h_ppm"`
	BTCRet1hPPM    int64  `json:"btc_ret_1h_ppm"`
	BTCRet4hPPM    int64  `json:"btc_ret_4h_ppm"`
	ATR            int64  `json:"atr"`
	ATRPPM         int64  `json:"atr_ppm"`
	RangeCompPPM   int64  `json:"range_comp_ppm"`
	VolRatioPPM    int64  `json:"vol_ratio_ppm"`
	Volume1h       int64  `json:"volume_1h"`
	BreakoutHigh   int64  `json:"breakout_high"`
	BreakoutLow    int64  `json:"breakout_low"`
	AboveHigh      bool   `json:"above_high"`
	BelowLow       bool   `json:"below_low"`
	DistHighPPM    int64  `json:"dist_high_ppm"`
	DistLowPPM     int64  `json:"dist_low_ppm"`
	CloseLocPPM    int64  `json:"close_loc_ppm"`
	UpperWickPPM   int64  `json:"upper_wick_ppm"`
	LowerWickPPM   int64  `json:"lower_wick_ppm"`
	TakerRatioPPM  int64  `json:"taker_ratio_ppm"`
	QuoteVolume24h int64  `json:"quote_volume_24h"`
	Trades1h       int64  `json:"trades_1h"`
	High4h         int64  `json:"high_4h"`
	Low4h          int64  `json:"low_4h"`
	FundingPPB     *int64 `json:"funding_ppb,omitempty"`
	OIChangePPM    *int64 `json:"oi_change_ppm,omitempty"`
	NewsFlag       bool   `json:"news_flag"`
	HistoryBars    int64  `json:"history_bars"`
}

// Compute builds the snapshot for the newest closed bar.
//
// btc is BTC's snapshot at the same decision time, when it exists. Fewer than
// 60 bars returns nil because the ratios would be noise.
func Compute(symbol string, bars []Bar, btc *Snapshot, context MarketContext) *Snapshot {
	n := len(bars)
	if n < 60 {
		return nil
	}
	last := bars[n-1]
	if last.Close <= 0 {
		return nil
	}
	at := satAdd(last.OpenMS, M5MS)
	closePrice := last.Close

	atrValue := atr(bars, 14)
	atrPPM := int64(0)
	if closePrice > 0 {
		atrPPM = mulDiv(atrValue, 1_000_000, closePrice)
	}

	ret5m := int64(0)
	if n >= 2 {
		ret5m = retPPM(bars[n-2].Close, closePrice)
	}
	ret15m := retN(bars, 3)
	ret1h := retN(bars, BarsPerHour)
	ret4h := retN(bars, BarsPer4H)
	ret24h := retN(bars, BarsPerDay)

	var btcRet1h, btcRet4h int64
	if btc != nil {
		btcRet1h = btc.Ret1hPPM
		btcRet4h = btc.Ret4hPPM
	}

	priorStart := n - (BarsPer4H + 1)
	if priorStart < 0 {
		priorStart = 0
	}
	prior := bars[priorStart : n-1]
	breakoutHigh := closePrice
	breakoutLow := closePrice
	if len(prior) > 0 {
		breakoutHigh = prior[0].High
		breakoutLow = prior[0].Low
		for _, bar := range prior[1:] {
			if bar.High > breakoutHigh {
				breakoutHigh = bar.High
			}
			if bar.Low < breakoutLow {
				breakoutLow = bar.Low
			}
		}
	}
	aboveHigh := closePrice > breakoutHigh
	belowLow := closePrice < breakoutLow

	windowStart := n - BarsPer4H
	if windowStart < 0 {
		windowStart = 0
	}
	window := bars[windowStart:]
	high4h := closePrice
	low4h := closePrice
	if len(window) > 0 {
		high4h = window[0].High
		low4h = window[0].Low
		for _, bar := range window[1:] {
			if bar.High > high4h {
				high4h = bar.High
			}
			if bar.Low < low4h {
				low4h = bar.Low
			}
		}
	}
	closeLoc := int64(500_000)
	if high4h > low4h {
		closeLoc = mulDiv(satSub(closePrice, low4h), 1_000_000, satSub(high4h, low4h))
	}

	lastRange := last.Range()
	upperWick, lowerWick := int64(0), int64(0)
	if lastRange > 0 {
		bodyHigh := last.Open
		if last.Close > bodyHigh {
			bodyHigh = last.Close
		}
		bodyLow := last.Open
		if last.Close < bodyLow {
			bodyLow = last.Close
		}
		upperWick = mulDiv(satSub(last.High, bodyHigh), 1_000_000, lastRange)
		lowerWick = mulDiv(satSub(bodyLow, last.Low), 1_000_000, lastRange)
	}

	hourStart := n - BarsPerHour
	if hourStart < 0 {
		hourStart = 0
	}
	hourBars := bars[hourStart:]
	volume1h := sumValues(hourBars, func(b Bar) int64 { return b.Volume })
	takerRatio := int64(0)
	if context.TakerRatioPPM != nil {
		takerRatio = *context.TakerRatioPPM
	} else {
		buy := sumValues(hourBars, func(b Bar) int64 { return b.TakerBuy })
		total := sumValues(hourBars, func(b Bar) int64 { return b.Volume })
		takerRatio = 500_000
		if total > 0 {
			takerRatio = mulDiv(buy, 1_000_000, total)
		}
	}
	dayStart := n - BarsPerDay
	if dayStart < 0 {
		dayStart = 0
	}
	dayBars := bars[dayStart:]
	quoteVolume := sumValues(dayBars, func(b Bar) int64 { return b.QuoteVolume })
	trades1h := sumValues(hourBars, func(b Bar) int64 { return b.Trades })

	return &Snapshot{
		Symbol:         symbol,
		AtMS:           at,
		Close:          closePrice,
		Ret5mPPM:       ret5m,
		Ret15mPPM:      ret15m,
		Ret1hPPM:       ret1h,
		Ret4hPPM:       ret4h,
		Ret24hPPM:      ret24h,
		Rel1hPPM:       satSub(ret1h, btcRet1h),
		Rel4hPPM:       satSub(ret4h, btcRet4h),
		BTCRet1hPPM:    btcRet1h,
		BTCRet4hPPM:    btcRet4h,
		ATR:            atrValue,
		ATRPPM:         atrPPM,
		RangeCompPPM:   rangeCompression(bars),
		VolRatioPPM:    volumeRatio(bars),
		Volume1h:       volume1h,
		BreakoutHigh:   breakoutHigh,
		BreakoutLow:    breakoutLow,
		AboveHigh:      aboveHigh,
		BelowLow:       belowLow,
		DistHighPPM:    retPPM(breakoutHigh, closePrice),
		DistLowPPM:     retPPM(breakoutLow, closePrice),
		CloseLocPPM:    closeLoc,
		UpperWickPPM:   upperWick,
		LowerWickPPM:   lowerWick,
		TakerRatioPPM:  takerRatio,
		QuoteVolume24h: quoteVolume,
		Trades1h:       trades1h,
		High4h:         high4h,
		Low4h:          low4h,
		FundingPPB:     context.FundingPPB,
		OIChangePPM:    context.OIChangePPM,
		NewsFlag:       context.NewsFlag,
		HistoryBars:    int64(n),
	}
}

func sumValues(bars []Bar, value func(Bar) int64) int64 {
	var total int64
	for _, bar := range bars {
		total = satAdd(total, value(bar))
	}
	return total
}

// retN is the return from n bars before the last close to the last close.
func retN(bars []Bar, n int) int64 {
	if n == 0 || len(bars) <= n {
		return 0
	}
	return retPPM(bars[len(bars)-1-n].Close, bars[len(bars)-1].Close)
}

// atr computes the average true range over period bars.
func atr(bars []Bar, period int) int64 {
	if period == 0 || len(bars) <= period {
		return 0
	}
	start := len(bars) - period
	var total int64
	for index := start; index < len(bars); index++ {
		previous := bars[index-1].Close
		high, low := bars[index].High, bars[index].Low
		tr := satSub(high, low)
		if candidate := absDiff(high, previous); candidate > tr {
			tr = candidate
		}
		if candidate := absDiff(low, previous); candidate > tr {
			tr = candidate
		}
		total = satAdd(total, tr)
	}
	return mulDiv(total, 1, int64(period))
}

func absDiff(a, b int64) int64 {
	if a >= b {
		return satSub(a, b)
	}
	return satSub(b, a)
}

// volumeRatio is the last hour's volume over the prior day's median hourly volume.
func volumeRatio(bars []Bar) int64 {
	n := len(bars)
	bucket := BarsPerHour
	if n < bucket*26 {
		return 1_000_000
	}
	recent := sumValues(bars[n-bucket:], func(b Bar) int64 { return b.Volume })
	prior := make([]int64, 0, 24)
	for k := 1; k <= 24; k++ {
		end := n - bucket*k
		start := end - bucket
		prior = append(prior, sumValues(bars[start:end], func(b Bar) int64 { return b.Volume }))
	}
	reference := median(prior)
	if reference <= 0 {
		return 1_000_000
	}
	return mulDiv(recent, 1_000_000, reference)
}

// rangeCompression is ATR over the median ATR of the last seven days, in ppm.
func rangeCompression(bars []Bar) int64 {
	n := len(bars)
	if n < BarsPerDay+15 {
		return 1_000_000
	}
	current := atr(bars, 14)
	values := make([]int64, 0, 24)
	for end := n; end >= n-BarsPerDay+12 && end >= 15; end -= BarsPerHour {
		values = append(values, atr(bars[:end], 14))
	}
	reference := median(values)
	if reference <= 0 {
		return 1_000_000
	}
	return mulDiv(current, 1_000_000, reference)
}
