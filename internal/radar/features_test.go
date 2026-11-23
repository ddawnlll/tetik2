package radar

import (
	"math"
	"testing"
)

func flatBars(count int) []Bar {
	bars := make([]Bar, count)
	for index := range bars {
		bars[index] = Bar{
			OpenMS:      int64(index) * M5MS,
			Open:        10_000_000_000,
			High:        10_005_000_000,
			Low:         9_995_000_000,
			Close:       10_000_000_000,
			Volume:      1_000_000,
			QuoteVolume: 1_000_000_000,
			TakerBuy:    500_000,
			Trades:      10,
		}
	}
	return bars
}

func TestFlatMarketHasNeutralFeatures(t *testing.T) {
	snapshot := Compute("AAAUSDT", flatBars(400), nil, MarketContext{})
	if snapshot == nil {
		t.Fatal("snapshot is nil")
	}
	if snapshot.Ret1hPPM != 0 || snapshot.VolRatioPPM != 1_000_000 {
		t.Fatalf("neutral ratios: %+v", snapshot)
	}
	if snapshot.CloseLocPPM != 500_000 || snapshot.TakerRatioPPM != 500_000 {
		t.Fatalf("neutral location: %+v", snapshot)
	}
	if snapshot.HistoryBars != 400 {
		t.Fatalf("history = %d", snapshot.HistoryBars)
	}
}

func TestLastHourVolumeExpandsRatio(t *testing.T) {
	bars := flatBars(400)
	for index := len(bars) - BarsPerHour; index < len(bars); index++ {
		bars[index].Volume = 5_000_000
	}
	snapshot := Compute("AAAUSDT", bars, nil, MarketContext{})
	if snapshot == nil || snapshot.VolRatioPPM < 4_500_000 {
		t.Fatalf("vol ratio = %d", snapshot.VolRatioPPM)
	}
}

func TestBreakoutAbovePriorFourHours(t *testing.T) {
	bars := flatBars(400)
	bars[399].Close = 10_100_000_000
	bars[399].High = 10_110_000_000
	snapshot := Compute("AAAUSDT", bars, nil, MarketContext{})
	if snapshot == nil || !snapshot.AboveHigh {
		t.Fatalf("breakout missing: %+v", snapshot)
	}
	if snapshot.DistHighPPM <= 0 {
		t.Fatalf("distance = %d", snapshot.DistHighPPM)
	}
	if snapshot.Ret5mPPM != 10_000 {
		t.Fatalf("ret5m = %d", snapshot.Ret5mPPM)
	}
}

func TestHugeVolumeSaturates(t *testing.T) {
	bars := flatBars(400)
	for index := range bars {
		bars[index].Volume = math.MaxInt64
	}
	if got := volumeRatio(bars); got != 1_000_000 {
		t.Fatalf("ratio = %d", got)
	}
}

func TestTooFewBarsAreNotScored(t *testing.T) {
	if Compute("AAAUSDT", flatBars(59), nil, MarketContext{}) != nil {
		t.Fatal("59 bars should not score")
	}
}
