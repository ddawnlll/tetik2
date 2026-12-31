package moe

import (
	"errors"
	"math"
	"math/big"
)

// ExpertID identifies one specialized trading expert inside the MoE ensemble.
type ExpertID string

const (
	ExpertTSMOM        ExpertID = "tsmom_trend"   // multi-horizon time-series momentum (wide trailing)
	ExpertSweepFlow    ExpertID = "sweep_flow"    // liquidity sweep + real taker absorption + CVD div
	ExpertFundingCarry ExpertID = "funding_carry" // extreme funding carry & crowded squeeze fade
	ExpertRangeFade    ExpertID = "range_fade"    // band-edge mean reversion strictly in range_chop
	ExpertVolExpansion ExpertID = "vol_expansion" // compression + RS breakout/breakdown (L/S)
)

// AllExperts lists the five complementary experts in deterministic order.
var AllExperts = []ExpertID{
	ExpertTSMOM,
	ExpertSweepFlow,
	ExpertFundingCarry,
	ExpertRangeFade,
	ExpertVolExpansion,
}

// AllocationConfig holds HARD, non-relaxable risk ceilings and adaptive
// scaling parameters for the MoE capital allocator.
type AllocationConfig struct {
	HardMaxRiskPerTradePPM int64 // e.g. 20_000 = 2.0% hard cap (NEVER exceeded by Kelly/LLM/router)
	BaseRiskPerTradePPM    int64 // e.g. 10_000 = 1.0% base risk budget per trade
	HardMaxTotalOpenRiskPM int64 // e.g. 60_000 = 6.0% max simultaneous open risk across book
	HardMaxSameSideRiskPPM int64 // e.g. 40_000 = 4.0% max same-direction BTC-correlated cluster risk
	HardMaxLeverage        int64 // e.g. 5x default conservative research cap (<= guard.MaxLeverage 20x)
	MaxConcurrent          int   // e.g. 4
	MaxSameSide            int   // e.g. 3
	TargetAnnualVolPPM     int64 // e.g. 250_000 = 25% annual vol target
	VolFloorMultPPM        int64 // e.g. 250_000 = 0.25x minimum vol scale
	VolCeilMultPPM         int64 // e.g. 1_500_000 = 1.50x maximum vol scale (still capped by HardMaxRisk!)
	DDThrottleStartPPM     int64 // e.g. 80_000 = start throttling at 8% drawdown
	DDThrottleMidPPM       int64 // e.g. 120_000 = 0.5x scale at 12% drawdown
	DDThrottleHardPPM      int64 // e.g. 200_000 = halt new risk at 20% drawdown
	KellyFractionPPM       int64 // e.g. 250_000 = quarter-Kelly (0.25x)
	MinWeightFloorPPM      int64 // entropy/shrinkage floor so router never puts 100% in 1 expert
}

// DefaultAllocationConfig returns a conservative, risk-bounded allocation policy.
func DefaultAllocationConfig() AllocationConfig {
	return AllocationConfig{
		HardMaxRiskPerTradePPM: 20_000, // 2.0% hard ceiling
		BaseRiskPerTradePPM:    10_000, // 1.0% baseline
		HardMaxTotalOpenRiskPM: 60_000, // 6.0% total open risk ceiling
		HardMaxSameSideRiskPPM: 40_000, // 4.0% same-direction cluster ceiling
		HardMaxLeverage:        5,      // conservative cap (hard <= 20)
		MaxConcurrent:          4,
		MaxSameSide:            3,
		TargetAnnualVolPPM:     250_000,   // 25% target annualized vol
		VolFloorMultPPM:        250_000,   // 0.25x min
		VolCeilMultPPM:         1_500_000, // 1.50x max (always clamped by HardMaxRiskPerTradePPM)
		DDThrottleStartPPM:     80_000,    // 8% DD
		DDThrottleMidPPM:       120_000,   // 12% DD
		DDThrottleHardPPM:      200_000,   // 20% DD hard stop on new entries
		KellyFractionPPM:       250_000,   // quarter-Kelly
		MinWeightFloorPPM:      50_000,    // 5% minimum diversity floor when active
	}
}

// RouterWeights returns regime-conditional prior weights across the five experts
// (summing to 1_000_000 ppm). Weights are intentionally regularized (entropy floor,
// never 100% concentrated) and reflect each expert's structural domain.
func RouterWeights(regime Regime) map[ExpertID]int64 {
	switch regime {
	case RegimeBullTrend:
		return map[ExpertID]int64{
			ExpertTSMOM:        350_000,
			ExpertVolExpansion: 250_000,
			ExpertSweepFlow:    200_000,
			ExpertFundingCarry: 150_000,
			ExpertRangeFade:    50_000,
		}
	case RegimeBearTrend:
		return map[ExpertID]int64{
			ExpertSweepFlow:    350_000,
			ExpertTSMOM:        300_000,
			ExpertVolExpansion: 200_000,
			ExpertFundingCarry: 100_000,
			ExpertRangeFade:    50_000,
		}
	case RegimeRangeChop:
		return map[ExpertID]int64{
			ExpertSweepFlow:    350_000,
			ExpertRangeFade:    300_000,
			ExpertFundingCarry: 200_000,
			ExpertVolExpansion: 100_000,
			ExpertTSMOM:        50_000,
		}
	case RegimeHighVolShock:
		// In volatility shocks, prioritize liquidity-sweep exhaustion and cut breakout/trend risk.
		return map[ExpertID]int64{
			ExpertSweepFlow:    450_000,
			ExpertFundingCarry: 250_000,
			ExpertTSMOM:        150_000,
			ExpertVolExpansion: 100_000,
			ExpertRangeFade:    50_000,
		}
	default:
		// Uniform fallback (never silently favors one unverified expert).
		return map[ExpertID]int64{
			ExpertTSMOM:        200_000,
			ExpertSweepFlow:    200_000,
			ExpertFundingCarry: 200_000,
			ExpertRangeFade:    200_000,
			ExpertVolExpansion: 200_000,
		}
	}
}

// AllocationDecision specifies the exact integer risk budget approved for a
// candidate expert signal after applying regime routing, volatility targeting,
// drawdown throttling, optional fractional Kelly, and hard portfolio caps.
type AllocationDecision struct {
	Approved           bool     `json:"approved"`
	Reason             string   `json:"reason,omitempty"`
	Expert             ExpertID `json:"expert"`
	Regime             Regime   `json:"regime"`
	RouterWeightPPM    int64    `json:"router_weight_ppm"`
	VolScalePPM        int64    `json:"vol_scale_ppm"`
	DDThrottlePPM      int64    `json:"dd_throttle_ppm"`
	KellyRiskPPM       int64    `json:"kelly_risk_ppm,omitempty"`
	AllocatedRiskPPM   int64    `json:"allocated_risk_ppm"`
	AllocatedRiskMicro int64    `json:"allocated_risk_micro_usdt"`
}

// PortfolioState captures current live/simulated exposure at decision time.
type PortfolioState struct {
	EquityMicroUSDT     int64
	PeakEquityMicroUSDT int64
	OpenPositions       int
	SameSidePositions   int
	OpenRiskPPM         int64
	SameSideRiskPPM     int64
	CurrentAnnVolPPM    int64 // annualized realized volatility of the traded instrument/book
}

// TradeEdgeStats holds strictly IN-SAMPLE calibrated statistics for fractional
// Kelly sizing (optional). Zero SampleSize skips Kelly and uses router+vol sizing.
type TradeEdgeStats struct {
	SampleSize  int
	WinRatePPM  int64 // 0..1_000_000
	AvgWinRPPM  int64 // positive, e.g. 2_500_000 = +2.5R
	AvgLossRPPM int64 // positive magnitude, e.g. 1_000_000 = -1.0R
}

// CappedFractionalKellyPPM computes fractional Kelly risk in ppm of equity
// from strictly in-sample edge stats, returning 0 when edge is non-positive
// and always clamping at hardMaxPPM.
func CappedFractionalKellyPPM(stats TradeEdgeStats, fractionPPM, hardMaxPPM int64) int64 {
	if stats.SampleSize < 30 || stats.WinRatePPM <= 0 || stats.WinRatePPM >= 1_000_000 ||
		stats.AvgWinRPPM <= 0 || stats.AvgLossRPPM <= 0 || fractionPPM <= 0 || hardMaxPPM <= 0 {
		return 0
	}
	p := float64(stats.WinRatePPM) / 1_000_000.0
	q := 1.0 - p
	b := float64(stats.AvgWinRPPM) / float64(stats.AvgLossRPPM)
	// Generalized Kelly for payoff ratio b and loss unit 1: f* = p - q/b
	fStar := p - (q / b)
	if fStar <= 0 || math.IsNaN(fStar) || math.IsInf(fStar, 0) {
		return 0
	}
	scaled := fStar * (float64(fractionPPM) / 1_000_000.0) * 1_000_000.0
	ppm := int64(math.Floor(scaled))
	if ppm <= 0 {
		return 0
	}
	if ppm > hardMaxPPM {
		return hardMaxPPM
	}
	return ppm
}

// Allocate evaluates whether a candidate signal from `expert` may receive risk
// budget and computes exact integer micro-USDT allocation. It ALWAYS fails closed
// when hard limits, drawdown halts, concurrency caps, or cluster caps are hit.
func Allocate(expert ExpertID, regime Regime, state PortfolioState, stats TradeEdgeStats, cfg AllocationConfig) (AllocationDecision, error) {
	dec := AllocationDecision{Expert: expert, Regime: regime}
	if state.EquityMicroUSDT <= 0 || state.PeakEquityMicroUSDT < state.EquityMicroUSDT {
		return dec, errors.New("invalid portfolio equity state")
	}
	if cfg.HardMaxRiskPerTradePPM <= 0 || cfg.HardMaxRiskPerTradePPM > 50_000 {
		// Never allow a single-trade hard cap above 5% in the MoE engine.
		return dec, errors.New("invalid hard max risk per trade ceiling")
	}
	if cfg.HardMaxLeverage <= 0 || cfg.HardMaxLeverage > 20 {
		return dec, errors.New("invalid hard max leverage ceiling")
	}

	// 1. Drawdown throttle (hard stop at DDThrottleHardPPM).
	ddPPM := int64(0)
	if state.PeakEquityMicroUSDT > 0 && state.EquityMicroUSDT < state.PeakEquityMicroUSDT {
		ddPPM = bigRatio(state.PeakEquityMicroUSDT-state.EquityMicroUSDT, state.PeakEquityMicroUSDT, 1_000_000)
	}
	throttle := int64(1_000_000)
	switch {
	case cfg.DDThrottleHardPPM > 0 && ddPPM >= cfg.DDThrottleHardPPM:
		dec.Reason = "dd_hard_halt"
		dec.DDThrottlePPM = 0
		return dec, nil
	case cfg.DDThrottleMidPPM > 0 && ddPPM >= cfg.DDThrottleMidPPM:
		throttle = 500_000 // 0.5x during deeper drawdown
	case cfg.DDThrottleStartPPM > 0 && ddPPM >= cfg.DDThrottleStartPPM:
		throttle = 750_000 // 0.75x early caution
	}
	dec.DDThrottlePPM = throttle

	// 2. Hard concurrency & same-side BTC-beta cluster limits.
	if cfg.MaxConcurrent > 0 && state.OpenPositions >= cfg.MaxConcurrent {
		dec.Reason = "max_concurrent_reached"
		return dec, nil
	}
	if cfg.MaxSameSide > 0 && state.SameSidePositions >= cfg.MaxSameSide {
		dec.Reason = "max_same_side_reached"
		return dec, nil
	}

	// 3. Regime router weight (with minimum floor check).
	weights := RouterWeights(regime)
	w, ok := weights[expert]
	if !ok || w <= 0 {
		dec.Reason = "expert_disabled_in_regime"
		return dec, nil
	}
	dec.RouterWeightPPM = w
	// Convert router weight relative to uniform 200_000 (0.20) into a [0.25x..1.75x] multiplier.
	routerMultPPM := bigRatio(w, 200_000, 1_000_000)
	if routerMultPPM < 250_000 {
		routerMultPPM = 250_000
	}
	if routerMultPPM > 1_750_000 {
		routerMultPPM = 1_750_000
	}

	// 4. Volatility targeting scalar: clamp(targetAnnVol / currentAnnVol, floor, ceil).
	volScale := int64(1_000_000)
	if cfg.TargetAnnualVolPPM > 0 && state.CurrentAnnVolPPM > 0 {
		volScale = bigRatio(cfg.TargetAnnualVolPPM, state.CurrentAnnVolPPM, 1_000_000)
		if cfg.VolFloorMultPPM > 0 && volScale < cfg.VolFloorMultPPM {
			volScale = cfg.VolFloorMultPPM
		}
		if cfg.VolCeilMultPPM > 0 && volScale > cfg.VolCeilMultPPM {
			volScale = cfg.VolCeilMultPPM
		}
	}
	dec.VolScalePPM = volScale

	// 5. Base risk * routerMult * volScale * ddThrottle (exact integer big.Int).
	risk := new(big.Int).SetInt64(cfg.BaseRiskPerTradePPM)
	risk.Mul(risk, big.NewInt(routerMultPPM))
	risk.Quo(risk, big.NewInt(1_000_000))
	risk.Mul(risk, big.NewInt(volScale))
	risk.Quo(risk, big.NewInt(1_000_000))
	risk.Mul(risk, big.NewInt(throttle))
	risk.Quo(risk, big.NewInt(1_000_000))
	allocPPM := int64(0)
	if risk.IsInt64() {
		allocPPM = risk.Int64()
	}

	// 6. Optional in-sample fractional Kelly cap (never raises risk above HardMax,
	// and cuts allocation to 0 if proven in-sample edge is non-positive).
	if stats.SampleSize >= 30 {
		kPPM := CappedFractionalKellyPPM(stats, cfg.KellyFractionPPM, cfg.HardMaxRiskPerTradePPM)
		dec.KellyRiskPPM = kPPM
		if kPPM == 0 {
			dec.Reason = "negative_in_sample_kelly"
			return dec, nil
		}
		if kPPM < allocPPM {
			allocPPM = kPPM
		}
	}

	// 7. Enforce hard per-trade, total-open, and same-side cluster risk caps.
	if allocPPM > cfg.HardMaxRiskPerTradePPM {
		allocPPM = cfg.HardMaxRiskPerTradePPM
	}
	if cfg.HardMaxTotalOpenRiskPM > 0 {
		rem := cfg.HardMaxTotalOpenRiskPM - state.OpenRiskPPM
		if rem <= 0 {
			dec.Reason = "total_open_risk_cap"
			return dec, nil
		}
		if allocPPM > rem {
			allocPPM = rem
		}
	}
	if cfg.HardMaxSameSideRiskPPM > 0 {
		rem := cfg.HardMaxSameSideRiskPPM - state.SameSideRiskPPM
		if rem <= 0 {
			dec.Reason = "same_side_risk_cap"
			return dec, nil
		}
		if allocPPM > rem {
			allocPPM = rem
		}
	}
	if allocPPM <= 0 {
		dec.Reason = "risk_budget_zero"
		return dec, nil
	}

	dec.Approved = true
	dec.AllocatedRiskPPM = allocPPM
	dec.AllocatedRiskMicro = bigRatio(state.EquityMicroUSDT, 1_000_000, allocPPM)
	return dec, nil
}
