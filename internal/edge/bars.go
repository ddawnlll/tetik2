// Package edge finds the two pre-registered setups of docs/lab/004-plan.md and
// labels each with its nine conditions. It is research code: it reads no clock,
// database or network, knows no outcome and grants no trading permission.
//
// Prices are e8 integers. Everything attached to a signal was known at its
// DecisionMS, the close of the signal bar.
package edge

import (
	"fmt"
	"math"
)

const (
	minuteMS = int64(60_000)
	hourMS   = 60 * minuteMS
	dayMS    = 24 * hourMS
	m5MS     = 5 * minuteMS
	m15MS    = 15 * minuteMS

	// atrPeriod is ATR(14) in 004-plan.md, "Setups".
	atrPeriod = 14

	// maxPrice (2.8 million USDT) and maxFeeBPS keep every product in plan
	// inside int64, also for a short stop well above the entry.
	maxPrice  = int64(1) << 48
	maxFeeBPS = int64(1_000)
	bpsUnit   = int64(10_000)
)

// Bar is one closed bar in e8 units. CloseMS is exclusive.
type Bar struct{ OpenMS, CloseMS, Open, High, Low, Close, QuoteVolume int64 }

// The detectors are written once, for longs. A short sees the same bars with
// negated prices, so its highs are lows. Go division truncates toward zero,
// which rounds the real price down in both views.
const (
	long = iota
	short
)

var (
	sideNames = [2]string{"long", "short"}
	signs     = [2]int64{1, -1}
)

func (b Bar) view(side int) Bar {
	if side == short {
		b.Open, b.High, b.Low, b.Close = -b.Open, -b.Low, -b.High, -b.Close
	}
	return b
}

func checkBars(name string, bars []Bar) error {
	for i, b := range bars {
		switch {
		case b.OpenMS < 0 || b.OpenMS%m5MS != 0 || b.CloseMS != b.OpenMS+m5MS:
			return fmt.Errorf("edge: %s bar %d: not an aligned 5m bar", name, i)
		case i > 0 && b.OpenMS <= bars[i-1].OpenMS:
			return fmt.Errorf("edge: %s bar %d: open time is not increasing", name, i)
		case b.Low <= 0 || b.High > maxPrice ||
			b.Low > min(b.Open, b.Close) || b.High < max(b.Open, b.Close):
			return fmt.Errorf("edge: %s bar %d: invalid prices", name, i)
		case b.QuoteVolume < 0:
			return fmt.Errorf("edge: %s bar %d: negative volume", name, i)
		}
	}
	return nil
}

// bucket aggregates contiguous 5m bars into one timeframe aligned to the UTC
// epoch. The caller must start a new bucket after a gap; a bucket whose first
// 5m bar was not seen is never returned.
type bucket struct {
	step int64
	open bool
	bar  Bar
}

func (k *bucket) add(m Bar) (Bar, bool) {
	if m.OpenMS%k.step == 0 {
		k.open, k.bar = true, m
	} else if k.open {
		k.bar.CloseMS = m.CloseMS
		k.bar.High = max(k.bar.High, m.High)
		k.bar.Low = min(k.bar.Low, m.Low)
		k.bar.Close = m.Close
		// Saturates: a busy BTCUSDT day comes near the int64 limit and no
		// detector reads volume.
		if k.bar.QuoteVolume > math.MaxInt64-m.QuoteVolume {
			k.bar.QuoteVolume = math.MaxInt64
		} else {
			k.bar.QuoteVolume += m.QuoteVolume
		}
	}
	if !k.open || m.CloseMS%k.step != 0 {
		return Bar{}, false
	}
	k.open = false
	return k.bar, true
}

// wilder is the integer ATR. As in internal/signals, the first bar only
// supplies a previous close, so the first value needs 15 bars.
type wilder struct {
	previous int64 // 0 before the first bar
	count    int
	value    int64 // the running sum until count reaches atrPeriod
}

func (w *wilder) ready() bool { return w.count >= atrPeriod }

func (w *wilder) add(b Bar) {
	previous := w.previous
	w.previous = b.Close
	if previous == 0 {
		return
	}
	trueRange := max(b.High, previous) - min(b.Low, previous)
	if w.ready() {
		w.value = (w.value*(atrPeriod-1) + trueRange) / atrPeriod
		return
	}
	w.value += trueRange
	if w.count++; w.ready() {
		w.value /= atrPeriod
	}
}
