package edge

import (
	"cmp"
	"slices"
	"time"

	"tetik/internal/radar"
)

// Universe rules fixed by docs/lab/004-plan.md, "Data" and "Amendments".
const (
	universeDays   = 180
	universeSize   = 20 // BTCUSDT and nineteen altcoins
	maxMissingDays = 5  // of the 180, for a symbol listed during all of them
)

// notCrypto holds the commodity, stock and index contracts that the owner
// excluded in every quarter. docs/adr/0016-holes-in-the-daily-archive.md names
// each one. It covers every contract with 180 days of history before the last
// quarter of the experiment; a later one cannot enter.
var notCrypto = []string{
	// commodities, and tokens that follow the price of gold
	"BZUSDT", "CLUSDT", "COPPERUSDT", "NATGASUSDT", "PAXGUSDT", "XAGUSDT", "XAUTUSDT", "XAUUSDT", "XPDUSDT", "XPTUSDT",
	// stocks and stock funds
	"AMZNUSDT", "COINUSDT", "CRCLUSDT", "EWJUSDT", "EWYUSDT", "GOOGLUSDT", "HOODUSDT", "INTCUSDT", "METAUSDT", "MSTRUSDT", "NVDAUSDT", "PAYPUSDT", "PLTRUSDT", "TSLAUSDT",
	// indexes
	"ALLUSDT", "BLUEBIRDUSDT", "BTCDOMUSDT", "DEFIUSDT", "FOOTBALLUSDT",
}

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

// Excluded is a symbol that lost its place only because too many days are
// missing inside its history.
type Excluded struct {
	Symbol string `json:"symbol"`
	FromMS int64  `json:"from_ms"`
	Rank   int    `json:"rank"`         // among all symbols, judged by the days present
	Days   int    `json:"missing_days"` // of the 180 before the quarter
}

// Universe picks the symbols of every quarter for which BTCUSDT has history,
// using only days before the quarter start. daily holds each symbol's candles in
// time order. The result is ordered by quarter, then rank. The second result
// lists the symbols that would rank in the universe without holes in their data.
func Universe(daily map[string][]Daily) ([]Member, []Excluded) {
	btc := daily[btcSymbol]
	if len(btc) == 0 {
		return nil, nil
	}
	symbols := make([]string, 0, len(daily))
	for symbol := range daily {
		if symbol != btcSymbol && !radar.IsStableBase(symbol) && !slices.Contains(notCrypto, symbol) {
			symbols = append(symbols, symbol)
		}
	}
	var out []Member
	var excluded []Excluded
	for from := quarterStart(btc[0].OpenMS, 0); from <= btc[len(btc)-1].OpenMS && from < holdoutEndMS; from = quarterStart(from, 1) {
		history := trailing(btc, from)
		if from < discoveryStartMS || len(history) == 0 {
			continue
		}
		next := quarterStart(from, 1)
		type entry struct {
			Member
			days int
		}
		var ranked []entry
		for _, symbol := range symbols {
			days := trailing(daily[symbol], from)
			// Listed for the whole window and still trading on its last day. A
			// later candle must not count: it is not known at the quarter start.
			listed := len(days) > 0 && daily[symbol][0].OpenMS <= from-universeDays*dayMS && days[len(days)-1].OpenMS == from-dayMS
			if listed {
				ranked = append(ranked, entry{Member{Symbol: symbol, FromMS: from, ToMS: next, QuoteVolume: medianVolume(days)}, len(days)})
			}
		}
		slices.SortFunc(ranked, func(a, b entry) int {
			return cmp.Or(cmp.Compare(b.QuoteVolume, a.QuoteVolume), cmp.Compare(a.Symbol, b.Symbol))
		})
		out = append(out, Member{Symbol: btcSymbol, FromMS: from, ToMS: next, Rank: 1, QuoteVolume: medianVolume(history)})
		rank := 1
		for i, e := range ranked {
			switch {
			case e.days < universeDays-maxMissingDays:
				if i < universeSize-1 {
					excluded = append(excluded, Excluded{e.Symbol, from, i + 2, universeDays - e.days})
				}
			case rank < universeSize:
				rank++
				e.Rank = rank
				out = append(out, e.Member)
			}
		}
	}
	return out, excluded
}
