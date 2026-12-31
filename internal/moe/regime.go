// Package moe implements a causal Mixture-of-Experts (MoE) regime router,
// complementary trading experts, adaptive capital allocation (volatility
// targeting, drawdown throttle, correlation/same-side cluster caps, and
// hard-capped fractional Kelly), and hybrid LLM + mechanical bracket management.
//
// All money, equity, risk, and sizing math uses exact integer / big.Int types.
// No expert, router, or LLM action can loosen hard risk limits or enable live
// exchange writes.
package moe

import (
	"math"
	"math/big"

	"tetik/internal/sim"
)

// Regime classifies the observable market state strictly from closed bars
// available at the decision timestamp (zero look-ahead).
type Regime string

const (
	RegimeBullTrend    Regime = "bull_trend"
	RegimeBearTrend    Regime = "bear_trend"
	RegimeRangeChop    Regime = "range_chop"
	RegimeHighVolShock Regime = "high_vol_shock"
	RegimeUnknown      Regime = "unknown"
)

// RegimeConfig holds pre-registered causal regime thresholds.
type RegimeConfig struct {
	SlowSMABars       int   // default 200 (200h ~ 8.3d)
	SlopeLookbackBars int   // default 72 (3d slope of slow SMA)
	EfficiencyBars    int   // default 72 (Kaufman Efficiency Ratio window)
	MinTrendERPPM     int64 // default 200_000 (0.20 efficiency ratio for trend)
	VolLookbackBars   int   // default 24 (realized vol window)
	VolHistoryBars    int   // default 720 (30d baseline vol history)
	ShockVolMultPPM   int64 // default 2_500_000 (2.5x median realized vol = shock)
	ShockMinAbsVolPPM int64 // default 15_000 (1.5% hourly RMS return floor to avoid calm-market false shocks)
}

// DefaultRegimeConfig returns conservative, pre-registered defaults.
func DefaultRegimeConfig() RegimeConfig {
	return RegimeConfig{
		SlowSMABars:       200,
		SlopeLookbackBars: 72,
		EfficiencyBars:    72,
		MinTrendERPPM:     200_000,
		VolLookbackBars:   24,
		VolHistoryBars:    720,
		ShockVolMultPPM:   2_500_000,
		ShockMinAbsVolPPM: 15_000,
	}
}

// RegimeSnapshot describes the detected regime and causal diagnostics.
type RegimeSnapshot struct {
	Regime           Regime `json:"regime"`
	Close            int64  `json:"close_ticks"`
	SlowSMA          int64  `json:"slow_sma_ticks"`
	SlopeBPS         int64  `json:"slope_bps"`
	EfficiencyPPM    int64  `json:"efficiency_ppm"`
	RealizedVolPPM   int64  `json:"realized_vol_ppm"`
	BaselineVolPPM   int64  `json:"baseline_vol_ppm"`
	VolRatioPPM      int64  `json:"vol_ratio_ppm"`
	AnnualizedVolPPM int64  `json:"annualized_vol_ppm"`
}

// ClassifyRegime evaluates market regime strictly from bars ending at the last
// closed bar in `bars`. Returns RegimeUnknown when history is insufficient or
// contains invalid prices (fail closed).
func ClassifyRegime(bars []sim.Bar, cfg RegimeConfig) RegimeSnapshot {
	if cfg.SlowSMABars <= 0 {
		cfg = DefaultRegimeConfig()
	}
	if cfg.SlopeLookbackBars <= 0 {
		cfg.SlopeLookbackBars = 72
	}
	if cfg.EfficiencyBars <= 0 {
		cfg.EfficiencyBars = 72
	}
	if cfg.VolLookbackBars <= 0 {
		cfg.VolLookbackBars = 24
	}
	if cfg.VolHistoryBars <= cfg.VolLookbackBars {
		cfg.VolHistoryBars = 720
	}
	if cfg.ShockVolMultPPM <= 0 {
		cfg.ShockVolMultPPM = 2_500_000
	}
	minNeed := max(cfg.SlowSMABars+cfg.SlopeLookbackBars, cfg.VolHistoryBars+1)
	if len(bars) < minNeed {
		return RegimeSnapshot{Regime: RegimeUnknown}
	}
	n := len(bars)
	for i := n - minNeed; i < n; i++ {
		if bars[i].Close <= 0 {
			return RegimeSnapshot{Regime: RegimeUnknown}
		}
	}

	curClose := bars[n-1].Close
	smaNow := smaClose(bars[n-cfg.SlowSMABars : n])
	smaPrev := smaClose(bars[n-cfg.SlowSMABars-cfg.SlopeLookbackBars : n-cfg.SlopeLookbackBars])
	if smaNow <= 0 || smaPrev <= 0 {
		return RegimeSnapshot{Regime: RegimeUnknown}
	}
	slopeBPS := bigRatio(smaNow-smaPrev, smaPrev, 10_000)

	// Kaufman Efficiency Ratio = |Close[end] - Close[end-w]| / sum(|Close[i] - Close[i-1]|).
	erStart := n - cfg.EfficiencyBars - 1
	netMove := abs64(bars[n-1].Close - bars[erStart].Close)
	var sumPath int64
	for i := erStart + 1; i < n; i++ {
		diff := abs64(bars[i].Close - bars[i-1].Close)
		if sumPath > math.MaxInt64-diff {
			return RegimeSnapshot{Regime: RegimeUnknown}
		}
		sumPath += diff
	}
	erPPM := int64(0)
	if sumPath > 0 {
		erPPM = bigRatio(netMove, sumPath, 1_000_000)
	}

	// Realized hourly RMS return (in ppm) over last VolLookbackBars vs trailing VolHistoryBars.
	curVolPPM := realizedVolPPM(bars[n-cfg.VolLookbackBars-1 : n])
	var sampleVols []int64
	step := max(1, cfg.VolLookbackBars)
	for end := n - step; end-cfg.VolLookbackBars-1 >= n-cfg.VolHistoryBars-1; end -= step {
		v := realizedVolPPM(bars[end-cfg.VolLookbackBars-1 : end])
		if v > 0 {
			sampleVols = append(sampleVols, v)
		}
	}
	baseVolPPM := medianInt64(sampleVols)
	volRatioPPM := int64(1_000_000)
	if baseVolPPM > 0 {
		volRatioPPM = bigRatio(curVolPPM, baseVolPPM, 1_000_000)
	}
	// Annualized vol from hourly RMS: sqrt(8760) ≈ 93.59487
	annVolPPM := int64(math.Round(float64(curVolPPM) * math.Sqrt(8760.0)))

	snap := RegimeSnapshot{
		Close:            curClose,
		SlowSMA:          smaNow,
		SlopeBPS:         slopeBPS,
		EfficiencyPPM:    erPPM,
		RealizedVolPPM:   curVolPPM,
		BaselineVolPPM:   baseVolPPM,
		VolRatioPPM:      volRatioPPM,
		AnnualizedVolPPM: annVolPPM,
	}

	switch {
	case baseVolPPM > 0 && volRatioPPM >= cfg.ShockVolMultPPM && curVolPPM >= cfg.ShockMinAbsVolPPM:
		snap.Regime = RegimeHighVolShock
	case erPPM >= cfg.MinTrendERPPM && curClose > smaNow && slopeBPS > 0:
		snap.Regime = RegimeBullTrend
	case erPPM >= cfg.MinTrendERPPM && curClose < smaNow && slopeBPS < 0:
		snap.Regime = RegimeBearTrend
	default:
		snap.Regime = RegimeRangeChop
	}
	return snap
}

func smaClose(bars []sim.Bar) int64 {
	if len(bars) == 0 {
		return 0
	}
	sum := new(big.Int)
	for _, b := range bars {
		sum.Add(sum, big.NewInt(b.Close))
	}
	sum.Quo(sum, big.NewInt(int64(len(bars))))
	if !sum.IsInt64() {
		return 0
	}
	return sum.Int64()
}

func realizedVolPPM(bars []sim.Bar) int64 {
	if len(bars) < 2 {
		return 0
	}
	var sumSq float64
	count := 0
	for i := 1; i < len(bars); i++ {
		if bars[i-1].Close <= 0 {
			continue
		}
		r := float64(bars[i].Close-bars[i-1].Close) / float64(bars[i-1].Close)
		sumSq += r * r
		count++
	}
	if count == 0 {
		return 0
	}
	return int64(math.Round(math.Sqrt(sumSq/float64(count)) * 1_000_000.0))
}

func medianInt64(vals []int64) int64 {
	if len(vals) == 0 {
		return 0
	}
	cp := make([]int64, len(vals))
	copy(cp, vals)
	// Insertion sort (sample slice is small, ~30 elements).
	for i := 1; i < len(cp); i++ {
		key := cp[i]
		j := i - 1
		for j >= 0 && cp[j] > key {
			cp[j+1] = cp[j]
			j--
		}
		cp[j+1] = key
	}
	mid := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[mid]
	}
	return cp[mid-1] + (cp[mid]-cp[mid-1])/2
}

func bigRatio(num, den, scale int64) int64 {
	if den <= 0 {
		return 0
	}
	n := new(big.Int).Mul(big.NewInt(num), big.NewInt(scale))
	n.Quo(n, big.NewInt(den))
	if !n.IsInt64() {
		if n.Sign() < 0 {
			return math.MinInt64
		}
		return math.MaxInt64
	}
	return n.Int64()
}

func abs64(v int64) int64 {
	if v == math.MinInt64 {
		return math.MaxInt64
	}
	if v < 0 {
		return -v
	}
	return v
}
