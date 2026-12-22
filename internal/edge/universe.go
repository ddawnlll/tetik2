package edge

import (
	"cmp"
	"slices"
	"time"

	"tetik/internal/radar"
)

// Universe rules fixed by docs/lab/004-plan.md, "Data".
const (
	universeDays = 180
	universeSize = 10 // BTCUSDT and nine altcoins
)

// Daily is one daily candle as the ranking sees it.
type Daily struct{ OpenMS, QuoteVolume int64 }

// Member is one symbol in one quarter, [FromMS, ToMS).
type Member struct {
	Symbol       string
	FromMS, ToMS int64
	Rank         int
	QuoteVolume  int64 // median daily, trailing 180 days
}

// quarterStart returns the start of the UTC quarter n quarters after the one
// that contains at.
func quarterStart(at int64, n int) int64 {
	t := time.UnixMilli(at).UTC()
	first := (t.Month()-1)/3*3 + 1
	return time.Date(t.Year(), first+time.Month(3*n), 1, 0, 0, 0, 0, time.UTC).UnixMilli()
}

// trailing returns the days in the ranking window before from.
func trailing(days []Daily, from int64) []Daily {
	at := func(ms int64) int {
		i, _ := slices.BinarySearchFunc(days, ms, func(d Daily, ms int64) int { return cmp.Compare(d.OpenMS, ms) })
		return i
	}
	return days[at(from-universeDays*dayMS):at(from)]
}

func medianVolume(days []Daily) int64 {
	volumes := make([]int64, len(days))
	for i, d := range days {
		volumes[i] = d.QuoteVolume
	}
	slices.Sort(volumes)
	low, high := volumes[(len(volumes)-1)/2], volumes[len(volumes)/2]
	return low + (high-low)/2
}

// Universe picks the symbols of every quarter for which BTCUSDT has history,
// using only days before the quarter start. daily holds each symbol's candles in
// time order. The result is ordered by quarter, then rank.
func Universe(daily map[string][]Daily) []Member {
	btc := daily[btcSymbol]
	if len(btc) == 0 {
		return nil
	}
	symbols := make([]string, 0, len(daily))
	for symbol := range daily {
		if symbol != btcSymbol && !radar.IsStableBase(symbol) {
			symbols = append(symbols, symbol)
		}
	}
	var out []Member
	for from := quarterStart(btc[0].OpenMS, 0); from <= btc[len(btc)-1].OpenMS && from < holdoutEndMS; {
		next := quarterStart(from, 1)
		history := trailing(btc, from)
		if from >= discoveryStartMS && len(history) > 0 {
			var ranked []Member
			for _, symbol := range symbols {
				if days := trailing(daily[symbol], from); len(days) == universeDays {
					ranked = append(ranked, Member{Symbol: symbol, FromMS: from, ToMS: next, QuoteVolume: medianVolume(days)})
				}
			}
			slices.SortFunc(ranked, func(a, b Member) int {
				return cmp.Or(cmp.Compare(b.QuoteVolume, a.QuoteVolume), cmp.Compare(a.Symbol, b.Symbol))
			})
			quarter := append([]Member{{Symbol: btcSymbol, FromMS: from, ToMS: next, QuoteVolume: medianVolume(history)}}, ranked[:min(len(ranked), universeSize-1)]...)
			for i := range quarter {
				quarter[i].Rank = i + 1
			}
			out = append(out, quarter...)
		}
		from = next
	}
	return out
}
