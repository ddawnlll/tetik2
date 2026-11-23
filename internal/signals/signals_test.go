package signals

import (
	"math"
	"testing"
	"time"
)

const (
	testMidnight = int64(1_735_689_600_000)
	testM15      = int64(15 * 60 * 1_000)
)

func candle(openMS, open, high, low, closePrice int64, closed bool) Candle {
	return Candle{
		OpenMS:  openMS,
		CloseMS: openMS + testM15 - 1,
		Open:    open,
		High:    high,
		Low:     low,
		Close:   closePrice,
		Closed:  closed,
	}
}

func flatCandle(index int, closePrice int64) Candle {
	return candle(testMidnight+int64(index)*testM15, closePrice, closePrice, closePrice, closePrice, true)
}

func nearly(t *testing.T, actual, expected float64) {
	t.Helper()
	scale := math.Max(math.Max(math.Abs(actual), math.Abs(expected)), 1)
	if math.Abs(actual-expected)/scale > 1e-12 {
		t.Fatalf("actual %.17g, expected %.17g", actual, expected)
	}
}

func TestATRHandComputedWarmupAndSmoothing(t *testing.T) {
	values := []Candle{
		candle(testMidnight, 90, 100, 80, 90, true),
		candle(testMidnight+testM15, 90, 110, 90, 100, true),
		candle(testMidnight+2*testM15, 100, 120, 100, 110, true),
		candle(testMidnight+3*testM15, 110, 130, 110, 120, true),
		candle(testMidnight+4*testM15, 120, 140, 100, 110, true),
	}
	expected := []struct {
		value float64
		ok    bool
	}{{0, false}, {0, false}, {0, false}, {2, true}, {8.0 / 3.0, true}}
	atr := NewATR(3)
	for index, tc := range expected {
		value, ok := atr.Update(values[index])
		if ok != tc.ok {
			t.Fatalf("candle %d warm = %v, want %v", index, ok, tc.ok)
		}
		if ok {
			nearly(t, value, tc.value)
		}
	}
	atr.Reset()
	if atr.Warm() {
		t.Fatal("reset ATR stayed warm")
	}
	if _, ok := atr.Update(values[0]); ok {
		t.Fatal("reset ATR reported a value")
	}
}

func TestEMAHandComputedSeedsWithSMA(t *testing.T) {
	expected := []struct {
		value float64
		ok    bool
	}{{0, false}, {0, false}, {2, true}, {3, true}, {4, true}}
	ema := NewEMA(3)
	for index, tc := range expected {
		value, ok := ema.Update(flatCandle(index, int64(index+1)*10))
		if ok != tc.ok {
			t.Fatalf("candle %d warm = %v, want %v", index, ok, tc.ok)
		}
		if ok {
			nearly(t, value, tc.value)
		}
	}
}

func TestRSIHandComputedWilderSmoothing(t *testing.T) {
	closes := []int64{10, 20, 30, 40, 30, 20}
	expected := []struct {
		value float64
		ok    bool
	}{{0, false}, {0, false}, {0, false}, {100, true}, {200.0 / 3.0, true}, {400.0 / 9.0, true}}
	rsi := NewRSI(3)
	for index, tc := range expected {
		value, ok := rsi.Update(flatCandle(index, closes[index]))
		if ok != tc.ok {
			t.Fatalf("candle %d warm = %v, want %v", index, ok, tc.ok)
		}
		if ok {
			nearly(t, value, tc.value)
		}
	}
}

func TestIndicatorHelpersAndZeroPeriod(t *testing.T) {
	candles := []Candle{flatCandle(0, 10), flatCandle(1, 20), flatCandle(2, 30)}
	for _, period := range []int{0, -1} {
		if _, ok := ATRValue(candles, period); ok {
			t.Fatalf("ATR period %d warmed", period)
		}
		if _, ok := EMAValue(candles, period); ok {
			t.Fatalf("EMA period %d warmed", period)
		}
		if _, ok := RSIValue(candles, period); ok {
			t.Fatalf("RSI period %d warmed", period)
		}
	}
	if value, ok := EMAValue(candles, 3); !ok {
		t.Fatal("EMA helper was cold")
	} else {
		nearly(t, value, 2)
	}
	// A forming candle must not reach an indicator.
	withForming := append(append([]Candle(nil), candles...), Candle{Close: 1_000_000, Closed: false})
	if value, _ := EMAValue(withForming, 3); value != 2 {
		t.Fatalf("forming candle moved EMA: %v", value)
	}
}

func TestClassifyRegimeFieldBand(t *testing.T) {
	cfg := DefaultRegimeConfig()
	regime := ClassifyRegime(fieldBand(683_000), 248.0, cfg)
	if regime.Kind != KindRange {
		t.Fatalf("kind = %s", regime.Kind)
	}
	if regime.BandHi != 689_310 || regime.BandLo != 680_740 {
		t.Fatalf("band = %d..%d", regime.BandLo, regime.BandHi)
	}
	if regime.MinutesInBand != 180 {
		t.Fatalf("minutes = %d", regime.MinutesInBand)
	}
	if regime.EfficiencyRatio >= 0.3 {
		t.Fatalf("efficiency = %v", regime.EfficiencyRatio)
	}
	middle := ClassifyRegime(fieldBand(686_210), 248.0, cfg)
	if middle.Kind != KindRange || middle.PositionPct != 64 {
		t.Fatalf("middle = %#v", middle)
	}
}

func TestClassifyRegimeTrendTransitionAndEmpty(t *testing.T) {
	cfg := DefaultRegimeConfig()
	trend := ClassifyRegime(ascendingSeries(40), 10.0, cfg)
	if trend.Kind != KindTrend || trend.EfficiencyRatio <= 0.9 {
		t.Fatalf("trend = %#v", trend)
	}
	var alternating []int64
	for index := 0; index < 40; index++ {
		if index%2 == 0 {
			alternating = append(alternating, 680_000)
		} else {
			alternating = append(alternating, 685_000)
		}
	}
	transition := ClassifyRegime(closeSeries(alternating), 10.0, cfg)
	if transition.Kind != KindTransition || transition.EfficiencyRatio >= 0.3 {
		t.Fatalf("transition = %#v", transition)
	}
	empty := ClassifyRegime(nil, 248.0, cfg)
	if empty.Kind != KindTransition || empty.BandHi != 0 || empty.BandLo != 0 || empty.MinutesInBand != 0 {
		t.Fatalf("empty = %#v", empty)
	}
}

func TestClassifyRegimeIgnoresFormingCandle(t *testing.T) {
	cfg := DefaultRegimeConfig()
	bars := fieldBand(683_000)
	before := ClassifyRegime(bars, 248.0, cfg)
	withForming := append(append([]Candle(nil), bars...),
		candle(testMidnight+12*testM15, 683_000, 1_500_000, 1, 1_400_000, false))
	after := ClassifyRegime(withForming, 248.0, cfg)
	if before != after {
		t.Fatalf("forming candle changed regime: %#v vs %#v", before, after)
	}
}

func TestStopCheckTrueAndFalseInvalidation(t *testing.T) {
	red := StopCheck(Long, 682_050, 680_190, 3*time.Hour, stopHistory(3_000), KindRange)
	if red.Verdict != VerdictRed || red.HitRatio != 1 || red.MedianAdverseTicks != 3_000 {
		t.Fatalf("red = %#v", red)
	}
	green := StopCheck(Long, 682_050, 680_190, 3*time.Hour, stopHistory(500), KindRange)
	if green.Verdict != VerdictGreen || green.HitRatio != 0 || green.MedianAdverseTicks != 500 {
		t.Fatalf("green = %#v", green)
	}
}

func TestStopCheckUsesSameFourHourBand(t *testing.T) {
	var bars []Candle
	for slot := 0; slot < 12; slot++ {
		open := testMidnight + int64(slot)*testM15
		bars = append(bars, candle(open, 682_050, 683_000, 679_050, 682_050, true))
	}
	for slot := 0; slot < 12; slot++ {
		open := testMidnight + (12*60+int64(slot)*15)*60_000
		bars = append(bars, candle(open, 682_050, 683_000, 681_550, 682_050, true))
	}
	check := StopCheck(Long, 682_050, 680_190, 3*time.Hour, bars, KindRange)
	if check.Verdict != VerdictGreen || check.HitRatio != 0 || check.MedianAdverseTicks != 500 {
		t.Fatalf("check = %#v", check)
	}
}

func TestStopCheckUnknownAndThreshold(t *testing.T) {
	history := stopHistory(3_000)
	if check := StopCheck(Long, 682_050, 680_190, 3*time.Hour, history, KindTransition); check.Verdict != VerdictUnknown {
		t.Fatalf("transition = %#v", check)
	}
	if check := StopCheck(Long, 682_050, 684_000, 3*time.Hour, history, KindRange); check.Verdict != VerdictUnknown {
		t.Fatalf("wrong side = %#v", check)
	}
	if check := StopCheck(Long, 682_050, 680_190, 3*time.Hour, nil, KindRange); check.Verdict != VerdictUnknown {
		t.Fatalf("empty = %#v", check)
	}
	if check := StopCheckWith(Long, 682_050, 680_190, 3*time.Hour, history, KindRange, 1.0); check.Verdict != VerdictGreen {
		t.Fatalf("strict = %#v", check)
	}
	if check := StopCheckWith(Long, 682_050, 680_190, 3*time.Hour, history, KindRange, 0.0); check.Verdict != VerdictRed {
		t.Fatalf("loose = %#v", check)
	}
	if check := StopCheckWith(Long, 682_050, 680_190, 3*time.Hour, history, KindRange, math.NaN()); check.Verdict != VerdictUnknown {
		t.Fatalf("nan = %#v", check)
	}
}

func TestStopCheckIgnoresFormingAndIsDeterministic(t *testing.T) {
	history := stopHistory(3_000)
	before := StopCheck(Long, 682_050, 680_190, 3*time.Hour, history, KindRange)
	withForming := append(append([]Candle(nil), history...), Candle{
		OpenMS:  testMidnight + 4*86_400_000 + 12*3_600_000,
		CloseMS: testMidnight + 4*86_400_000 + 12*3_600_000 + testM15 - 1,
		Open:    682_050, High: 683_000, Low: 1, Close: 682_050, Closed: false,
	})
	after := StopCheck(Long, 682_050, 680_190, 3*time.Hour, withForming, KindRange)
	if before != after {
		t.Fatalf("forming candle changed check: %#v vs %#v", before, after)
	}
}

func fieldBand(lastClose int64) []Candle {
	highs := []int64{687_500, 687_800, 689_310, 687_200, 687_000, 686_800, 687_600, 689_310, 687_900, 687_300, 687_600, 687_000}
	lows := []int64{682_500, 682_300, 682_600, 681_000, 680_740, 682_200, 682_000, 681_500, 680_740, 681_800, 682_300, 682_000}
	closes := []int64{684_000, 685_000, 684_500, 685_500, 684_000, 685_000, 684_500, 685_200, 684_800, 685_400, 684_900, lastClose}
	bars := make([]Candle, 0, len(closes))
	for index := range closes {
		open := closes[index]
		if index > 0 {
			open = closes[index-1]
		}
		high := highs[index]
		if open > high {
			high = open
		}
		if closes[index] > high {
			high = closes[index]
		}
		low := lows[index]
		if open < low {
			low = open
		}
		if closes[index] < low {
			low = closes[index]
		}
		bars = append(bars, candle(testMidnight+int64(index)*testM15, open, high, low, closes[index], true))
	}
	return bars
}

func closeSeries(closes []int64) []Candle {
	bars := make([]Candle, 0, len(closes))
	for index, closePrice := range closes {
		open := closePrice
		if index > 0 {
			open = closes[index-1]
		}
		high := open
		if closePrice > high {
			high = closePrice
		}
		low := open
		if closePrice < low {
			low = closePrice
		}
		bars = append(bars, candle(testMidnight+int64(index)*testM15, open, high+50, low-50, closePrice, true))
	}
	return bars
}

func ascendingSeries(count int) []Candle {
	closes := make([]int64, 0, count)
	for index := 0; index < count; index++ {
		closes = append(closes, 680_000+int64(index)*100)
	}
	return closeSeries(closes)
}

func stopHistory(lowOffset int64) []Candle {
	var bars []Candle
	for day := int64(0); day < 4; day++ {
		for slot := int64(0); slot < 12; slot++ {
			open := testMidnight + day*86_400_000 + (12*60+slot*15)*60_000
			bars = append(bars, Candle{
				OpenMS:  open,
				CloseMS: open + testM15 - 1,
				Open:    682_050,
				High:    683_000,
				Low:     682_050 - lowOffset,
				Close:   682_050,
				Closed:  true,
			})
		}
	}
	return bars
}
