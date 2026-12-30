package edge

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"
)

// maxRedraws bounds the search for a random bar with complete data.
const maxRedraws = 10_000

// ControlTrade is a filled trade that needs matched random entries.
type ControlTrade struct {
	ID                            int64
	Symbol, Timeframe, Side       string
	OpenedMS, Entry, Stop, Target int64
}

// DriftControls returns the mean net R of random entries for every trade. Each
// draw has the symbol, side and UTC month of the trade, enters at the open of a
// random 5m bar, and keeps the stop and target distance as a fraction of the
// entry, the costs and the time exit. Only bars with complete candles and
// funding up to the time exit can be drawn, so a draw never depends on how the
// trade would end. No price of the holdout is read.
func DriftControls(ctx context.Context, marketPath string, trades []ControlTrade, costs Costs, draws int, stream func(id int64, draw int) *rand.Rand) (map[int64]float64, error) {
	if draws < 1 {
		return nil, errors.New("edge: no draws")
	}
	m, err := openMarket(marketPath)
	if err != nil {
		return nil, err
	}
	defer m.db.Close()
	out := make(map[int64]float64, len(trades))
	sorted := slices.SortedStableFunc(slices.Values(trades), func(a, b ControlTrade) int { return cmp.Compare(a.Symbol, b.Symbol) })
	for start := 0; start < len(sorted); {
		end := start
		from, to := monthSpan(sorted[start].OpenedMS)
		for ; end < len(sorted) && sorted[end].Symbol == sorted[start].Symbol; end++ {
			first, last := monthSpan(sorted[end].OpenedMS)
			from, to = min(from, first), max(to, last)
		}
		symbol := sorted[start].Symbol
		to = min(to+timeExitBars*4*hourMS+m5MS, holdoutStartMS)
		bars, err := m.bars(ctx, symbol, "5m", m5MS, from, to)
		if err != nil {
			return nil, err
		}
		if err := checkBars(symbol, bars); err != nil {
			return nil, err
		}
		settled, err := m.settled(ctx, symbol, from-dayMS, to)
		if err != nil {
			return nil, err
		}
		// unbroken[i] is the number of bars from i without a gap.
		unbroken := make([]int, len(bars))
		for i := len(bars) - 1; i >= 0; i-- {
			unbroken[i] = 1
			if i+1 < len(bars) && bars[i+1].OpenMS == bars[i].CloseMS {
				unbroken[i] += unbroken[i+1]
			}
		}
		for _, trade := range sorted[start:end] {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			sum := int64(0)
			for draw := range draws {
				i, err := drawBar(trade, bars, unbroken, settled, stream(trade.ID, draw))
				if err != nil {
					return nil, err
				}
				o, err := randomEntry(trade, bars[i:], settled, costs)
				if err != nil {
					return nil, err
				}
				sum += o.GrossPPM - o.FeePPM - o.SlipPPM - o.FundingPPM
			}
			out[trade.ID] = float64(sum) / float64(draws) / float64(ppm)
		}
		start = end
	}
	return out, nil
}

func monthSpan(at int64) (from, to int64) {
	t := time.UnixMilli(at).UTC()
	first := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	return first.UnixMilli(), first.AddDate(0, 1, 0).UnixMilli()
}

func drawBar(trade ControlTrade, bars []Bar, unbroken []int, settled []Funding, rng *rand.Rand) (int, error) {
	step, err := setupStep(trade.Timeframe)
	if err != nil {
		return 0, err
	}
	from, to := monthSpan(trade.OpenedMS)
	at := func(b Bar, ms int64) int { return cmp.Compare(b.OpenMS, ms) }
	first, _ := slices.BinarySearchFunc(bars, from, at)
	last, _ := slices.BinarySearchFunc(bars, to, at)
	if last > first {
		for range maxRedraws {
			i := first + rng.IntN(last-first)
			if opened := bars[i].OpenMS; unbroken[i] > int(timeExitBars*step/m5MS) && fundingKnown(settled, opened, opened+timeExitBars*step) {
				return i, nil
			}
		}
	}
	return 0, fmt.Errorf("edge: no complete random entry for %s in %s", trade.Symbol, monthOf(from))
}

// randomEntry enters at the open of the first bar. The whole bar comes after
// the entry, so the target can trigger in it too; the stop wins in every bar.
func randomEntry(trade ControlTrade, bars []Bar, settled []Funding, costs Costs) (Outcome, error) {
	step, err := setupStep(trade.Timeframe)
	if err != nil {
		return Outcome{}, err
	}
	side := slices.Index(sideNames[:], trade.Side)
	if side < 0 {
		return Outcome{}, fmt.Errorf("edge: unknown side %q", trade.Side)
	}
	sign, price := signs[side], bars[0].Open
	risk, err1 := ratio(price, sign*(trade.Entry-trade.Stop), trade.Entry, true)
	reward, err2 := ratio(price, sign*(trade.Target-trade.Entry), trade.Entry, true)
	if err := errors.Join(err1, err2); err != nil {
		return Outcome{}, fmt.Errorf("edge: trade %d: %w", trade.ID, err)
	}
	entry := sign * price
	stop, target := entry-risk, entry+reward
	for i, raw := range bars {
		bar := raw.view(side)
		exit, reason := int64(0), ""
		switch {
		case i == int(timeExitBars*step/m5MS):
			exit, reason = bar.Open, "time"
		case bar.Low <= stop:
			exit, reason = min(stop, bar.Open), "stop"
		case bar.High >= target:
			exit, reason = target, "target"
		default:
			continue
		}
		return cost(Signal{Symbol: trade.Symbol, Entry: price}, costs, settled,
			outcomePath{bars[0].OpenMS, raw.OpenMS, entry, exit, entry, entry, risk, sign, reason})
	}
	return Outcome{}, fmt.Errorf("edge: random entry for trade %d has no exit", trade.ID)
}
