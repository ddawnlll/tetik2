package radar

import (
	"math"
	"slices"
	"strings"
)

// RSVariant selects the ablation rung for Experiment 006 (Section 6):
//   - VariantPlainBreakout: 24h high breakout + 1.5x 24h median volume
//   - VariantRSBreakout: plain breakout + top 20% beta-adjusted 24h relative strength
//   - VariantFullRSCompression: RS breakout + 6h range in bottom 30d quartile
type RSVariant string

const (
	VariantPlainBreakout     RSVariant = "plain_breakout"
	VariantRSBreakout        RSVariant = "rs_breakout"
	VariantFullRSCompression RSVariant = "full_rs_compression"
)

// RSConfig holds the pre-registered starting thresholds for Experiment 006.
type RSConfig struct {
	Variant              RSVariant
	MinUniverseSymbols   int     // minimum valid altcoins required to rank (default 10)
	TopRankPct           float64 // top fraction by beta-adjusted RS (default 0.20)
	VolumeMultiple       float64 // minimum breakout volume vs 24h median (default 1.5)
	CompressionQuartile  float64 // max 6h range percentile within 30d history (default 0.25)
	NoiseFloorATRMultPPM int64   // minimum stop distance in ppm of ATR (default 1_200_000 = 1.2x)
	HoldHours            int64   // default 24
}

// DefaultRSConfig returns the starting Experiment 006 thresholds (not fit to data).
func DefaultRSConfig(variant RSVariant) RSConfig {
	return RSConfig{
		Variant:              variant,
		MinUniverseSymbols:   10,
		TopRankPct:           0.20,
		VolumeMultiple:       1.5,
		CompressionQuartile:  0.25,
		NoiseFloorATRMultPPM: 1_200_000,
		HoldHours:            24,
	}
}

// RSCandidate is one hourly Relative Strength + Volatility Breakout candidate.
type RSCandidate struct {
	Symbol              string
	AtMS                int64
	Variant             RSVariant
	EntryRef            int64   // close of breakout bar (signal price; execution simulates next executable ask + slippage)
	Stop                int64   // structural stop below 6h compression base & >= 1.2x ATR
	Target2R            int64   // initial 2R target
	HoldMS              int64   // 24h
	Beta30d             float64 // trailing 30d hourly BTC beta (computed strictly before breakout bar)
	BetaAdjustedRet24h  float64 // prior-bar 24h return minus beta * BTC 24h return
	RSRank              int     // 1-indexed rank (1 = strongest)
	UniverseCount       int
	Range6hPercentile   float64 // percentile of prior 6h range in trailing 30d
	VolumeToMedianRatio float64
}

const (
	rsHoursDay   = 24
	rsHoursComp  = 6
	rsHoursMonth = 30 * 24 // 720 hourly bars
)

// ScanRSBreakout evaluates the liquid altcoin universe on hourly bars (each
// slice ending at the same closed decision bar) and returns eligible long
// candidates in deterministic RS-rank order. Returns nil when fewer than
// cfg.MinUniverseSymbols valid altcoins exist or BTC history is insufficient.
func ScanRSBreakout(altHourly map[string][]Bar, btcHourly []Bar, cfg RSConfig) []RSCandidate {
	minSyms := cfg.MinUniverseSymbols
	if minSyms <= 0 {
		minSyms = 10
	}
	topPct := cfg.TopRankPct
	if topPct <= 0 || topPct > 1 {
		topPct = 0.20
	}
	volMult := cfg.VolumeMultiple
	if volMult <= 0 {
		volMult = 1.5
	}
	compQ := cfg.CompressionQuartile
	if compQ <= 0 || compQ > 1 {
		compQ = 0.25
	}
	noisePPM := cfg.NoiseFloorATRMultPPM
	if noisePPM <= 0 {
		noisePPM = 1_200_000
	}
	holdHours := cfg.HoldHours
	if holdHours <= 0 {
		holdHours = 24
	}

	// Need at least 721 hourly bars: 720 bars BEFORE the breakout bar for 30d beta & compression + 1 breakout bar.
	const minBars = rsHoursMonth + 1
	if len(btcHourly) < minBars {
		return nil
	}
	btcWindow := btcHourly[len(btcHourly)-minBars:]
	if !contiguousHourly(btcWindow) {
		return nil
	}
	btcEnd := btcWindow[len(btcWindow)-1].OpenMS
	btcPrior := btcWindow[:rsHoursMonth] // strictly BEFORE breakout bar
	btcRet24 := floatReturn(btcPrior[len(btcPrior)-1-rsHoursDay].Close, btcPrior[len(btcPrior)-1].Close)
	btcHourlyRets := hourlyReturns(btcPrior)

	type scored struct {
		symbol string
		bars   []Bar
		beta   float64
		rs24   float64
	}
	var valid []scored
	for sym, bars := range altHourly {
		if sym == "BTCUSDT" || len(bars) < minBars {
			continue
		}
		if bars[len(bars)-1].OpenMS != btcEnd {
			continue
		}
		window := bars[len(bars)-minBars:]
		if !contiguousHourly(window) {
			continue
		}
		prior := window[:rsHoursMonth] // strictly BEFORE breakout bar
		symRets := hourlyReturns(prior)
		beta := rollingBeta(symRets, btcHourlyRets)
		symRet24 := floatReturn(prior[len(prior)-1-rsHoursDay].Close, prior[len(prior)-1].Close)
		valid = append(valid, scored{
			symbol: sym,
			bars:   window,
			beta:   beta,
			rs24:   symRet24 - beta*btcRet24,
		})
	}
	if len(valid) < minSyms {
		return nil
	}

	// Deterministic ranking: highest beta-adjusted RS first, symbol tie-breaker.
	slices.SortFunc(valid, func(a, b scored) int {
		if a.rs24 > b.rs24 {
			return -1
		}
		if a.rs24 < b.rs24 {
			return 1
		}
		return strings.Compare(a.symbol, b.symbol)
	})

	topCutoff := max(1, int(math.Floor(float64(len(valid))*topPct)))

	var out []RSCandidate
	for idx, item := range valid {
		rank := idx + 1
		prior := item.bars[:rsHoursMonth]
		brk := item.bars[rsHoursMonth]

		// 1. Plain breakout rule: close > prior 24h high AND volume >= 1.5x prior 24h median.
		prior24 := prior[len(prior)-rsHoursDay:]
		high24 := prior24[0].High
		vols := make([]int64, len(prior24))
		for i, b := range prior24 {
			if b.High > high24 {
				high24 = b.High
			}
			vols[i] = b.Volume
		}
		medVol := median(vols)
		if brk.Close <= high24 || medVol <= 0 {
			continue
		}
		volRatio := float64(brk.Volume) / float64(medVol)
		if volRatio < volMult {
			continue
		}

		// 2. Relative strength filter (prior to breakout bar).
		if cfg.Variant == VariantRSBreakout || cfg.Variant == VariantFullRSCompression {
			if rank > topCutoff {
				continue
			}
		}

		// 3. Volatility compression: prior 6h range in bottom quartile of its own trailing 30d 6h ranges.
		compPct, compLow := compressionStats(prior)
		if cfg.Variant == VariantFullRSCompression && compPct > compQ {
			continue
		}

		// Structural stop below 6h compression base, respecting 1.2x ATR14 floor.
		atr14 := atr(prior[len(prior)-20:], 14)
		minDist := mulDiv(atr14, noisePPM, 1_000_000)
		if minDist <= 0 {
			continue
		}
		stop := satSub(compLow, mulDiv(atr14, 150_000, 1_000_000)) // 0.15x ATR buffer below base
		if floor := satSub(brk.Close, minDist); stop > floor {
			stop = floor
		}
		if stop <= 0 || stop >= brk.Close {
			continue
		}
		dist := satSub(brk.Close, stop)
		target2R := satAdd(brk.Close, satMul(dist, 2))

		out = append(out, RSCandidate{
			Symbol:              item.symbol,
			AtMS:                satAdd(brk.OpenMS, H1MS),
			Variant:             cfg.Variant,
			EntryRef:            brk.Close,
			Stop:                stop,
			Target2R:            target2R,
			HoldMS:              holdHours * H1MS,
			Beta30d:             item.beta,
			BetaAdjustedRet24h:  item.rs24,
			RSRank:              rank,
			UniverseCount:       len(valid),
			Range6hPercentile:   compPct,
			VolumeToMedianRatio: volRatio,
		})
	}
	return out
}

func contiguousHourly(bars []Bar) bool {
	for i := 1; i < len(bars); i++ {
		if bars[i].OpenMS-bars[i-1].OpenMS != H1MS || bars[i].Close <= 0 {
			return false
		}
	}
	return len(bars) > 0 && bars[0].Close > 0
}

func floatReturn(base, current int64) float64 {
	if base <= 0 {
		return 0
	}
	return float64(current-base) / float64(base)
}

func hourlyReturns(bars []Bar) []float64 {
	if len(bars) < 2 {
		return nil
	}
	out := make([]float64, len(bars)-1)
	for i := 1; i < len(bars); i++ {
		out[i-1] = floatReturn(bars[i-1].Close, bars[i].Close)
	}
	return out
}

func rollingBeta(sym, btc []float64) float64 {
	n := min(len(sym), len(btc))
	if n < 24 {
		return 1.0
	}
	var meanS, meanB float64
	for i := 0; i < n; i++ {
		meanS += sym[i]
		meanB += btc[i]
	}
	meanS /= float64(n)
	meanB /= float64(n)
	var cov, varB float64
	for i := 0; i < n; i++ {
		ds := sym[i] - meanS
		db := btc[i] - meanB
		cov += ds * db
		varB += db * db
	}
	if varB < 1e-12 {
		return 1.0
	}
	return cov / varB
}

// compressionStats computes the trailing 6h range percentile within the 30d
// rolling 6h ranges and returns the lowest price of the latest 6h window.
func compressionStats(prior []Bar) (percentile float64, last6hLow int64) {
	if len(prior) < rsHoursComp {
		return 1.0, 0
	}
	ranges := make([]float64, 0, len(prior)-rsHoursComp+1)
	var latestRange float64
	for i := 0; i <= len(prior)-rsHoursComp; i++ {
		hi := prior[i].High
		lo := prior[i].Low
		for j := i + 1; j < i+rsHoursComp; j++ {
			if prior[j].High > hi {
				hi = prior[j].High
			}
			if prior[j].Low < lo {
				lo = prior[j].Low
			}
		}
		ref := prior[i+rsHoursComp-1].Close
		r := 0.0
		if ref > 0 {
			r = float64(hi-lo) / float64(ref)
		}
		ranges = append(ranges, r)
		if i == len(prior)-rsHoursComp {
			latestRange = r
			last6hLow = lo
		}
	}
	le := 0
	for _, r := range ranges {
		if r <= latestRange {
			le++
		}
	}
	return float64(le) / float64(len(ranges)), last6hLow
}
