package moe

import (
	"errors"
	"math"
	"sort"
)

// RiskParitySleeve describes one orthogonal strategy sleeve inside the
// holdout-verified causal Risk-Parity MoE allocator.
type RiskParitySleeve struct {
	ID             string `json:"id"`
	RealizedVolPPM int64  `json:"realized_vol_ppm"` // trailing 90d annualized vol in ppm (e.g. 200_000 = 20%)
	BaseGrossPPM   int64  `json:"base_gross_ppm"`   // sleeve's own max gross leverage in ppm (e.g. 2_000_000 = 2.0x)
	FixedBudgetPPM int64  `json:"fixed_budget_ppm"` // optional pre-registered risk budget when Mode="fixed_budget"
}

// RiskParityConfig defines hard, non-relaxable risk ceilings for portfolio-level
// MoE capital allocation.
type RiskParityConfig struct {
	Mode                  string `json:"mode"`                      // "inverse_vol" (causal ERC) or "fixed_budget"
	TargetAnnVolPPM       int64  `json:"target_ann_vol_ppm"`        // e.g. 200_000 (20%)
	HardMaxTotalGrossPPM  int64  `json:"hard_max_total_gross_ppm"`  // NEVER > 3_000_000 (3.0x)
	MinSleeveWeightPPM    int64  `json:"min_sleeve_weight_ppm"`     // default 100_000 (10%)
	MaxSleeveWeightPPM    int64  `json:"max_sleeve_weight_ppm"`     // default 600_000 (60%)
	VolFloorPPM           int64  `json:"vol_floor_ppm"`             // default 15_000 (1.5% floor for carry sleeves)
	DDThrottleStartPPM    int64  `json:"dd_throttle_start_ppm"`     // 80_000 (8% -> 0.75x)
	DDThrottleMidPPM      int64  `json:"dd_throttle_mid_ppm"`       // 120_000 (12% -> 0.55x)
	DDThrottleDeepPPM     int64  `json:"dd_throttle_deep_ppm"`      // 160_000 (16% -> 0.35x)
	DDThrottleHardHaltPPM int64  `json:"dd_throttle_hard_halt_ppm"` // 200_000 (20% -> 0.00x halt)
}

// DefaultPerpOnlyMoEConfig returns the holdout-verified 100% Perp-Only MoE config
// (FINAL_2_PERP_ONLY_MoE_2.5x: Hard Gross <= 2.5x, Target Vol 20%, DD Throttle ON).
func DefaultPerpOnlyMoEConfig() RiskParityConfig {
	return RiskParityConfig{
		Mode:                  "inverse_vol",
		TargetAnnVolPPM:       200_000,
		HardMaxTotalGrossPPM:  2_500_000,
		MinSleeveWeightPPM:    100_000,
		MaxSleeveWeightPPM:    600_000,
		VolFloorPPM:           15_000,
		DDThrottleStartPPM:    80_000,
		DDThrottleMidPPM:      120_000,
		DDThrottleDeepPPM:     160_000,
		DDThrottleHardHaltPPM: 200_000,
	}
}

// DefaultUnifiedGrowthMoEConfig returns the holdout-verified Unified Spot+Perp MoE
// config (FINAL_4_UNIFIED_GROWTH_MoE_3.0x: Hard Gross <= 3.0x, Target Vol 22%).
func DefaultUnifiedGrowthMoEConfig() RiskParityConfig {
	cfg := DefaultPerpOnlyMoEConfig()
	cfg.Mode = "fixed_budget"
	cfg.TargetAnnVolPPM = 220_000
	cfg.HardMaxTotalGrossPPM = 3_000_000
	return cfg
}

// RiskParityAllocation is the exact integer-ppm portfolio allocation decision.
type RiskParityAllocation struct {
	Approved          bool             `json:"approved"`
	Reason            string           `json:"reason,omitempty"`
	SleeveWeightsPPM  map[string]int64 `json:"sleeve_weights_ppm"`  // normalized capital shares summing to <= 1_000_000
	EffectiveScalePPM int64            `json:"effective_scale_ppm"` // portfolio vol-target * gross-cap * DD throttle
	ExpectedGrossPPM  int64            `json:"expected_gross_ppm"`  // strictly <= HardMaxTotalGrossPPM
	DDThrottlePPM     int64            `json:"dd_throttle_ppm"`
}

// AllocateRiskParityMoE computes causal, hard-capped multi-sleeve allocations
// strictly honoring HardMaxTotalGrossPPM <= 3.0x and monotonic drawdown throttling.
func AllocateRiskParityMoE(sleeves []RiskParitySleeve, portfolioRealizedVolPPM, equityMicro, peakEquityMicro int64, cfg RiskParityConfig) (RiskParityAllocation, error) {
	var out RiskParityAllocation
	if len(sleeves) == 0 {
		return out, errors.New("at least one sleeve required")
	}
	if equityMicro <= 0 || peakEquityMicro < equityMicro {
		return out, errors.New("invalid portfolio equity state")
	}
	if cfg.HardMaxTotalGrossPPM <= 0 || cfg.HardMaxTotalGrossPPM > 3_000_000 {
		return out, errors.New("hard_max_total_gross_ppm must be in (0, 3_000_000]")
	}
	if cfg.VolFloorPPM <= 0 {
		cfg.VolFloorPPM = 15_000
	}

	// 1. Causal drawdown throttle (fail closed to halt at >= DDThrottleHardHaltPPM).
	ddPPM := int64(0)
	if peakEquityMicro > equityMicro {
		ddPPM = bigRatio(peakEquityMicro-equityMicro, peakEquityMicro, 1_000_000)
	}
	ddMult := int64(1_000_000)
	switch {
	case cfg.DDThrottleHardHaltPPM > 0 && ddPPM >= cfg.DDThrottleHardHaltPPM:
		out.Reason = "dd_hard_halt"
		out.DDThrottlePPM = 0
		return out, nil
	case cfg.DDThrottleDeepPPM > 0 && ddPPM >= cfg.DDThrottleDeepPPM:
		ddMult = 350_000
	case cfg.DDThrottleMidPPM > 0 && ddPPM >= cfg.DDThrottleMidPPM:
		ddMult = 550_000
	case cfg.DDThrottleStartPPM > 0 && ddPPM >= cfg.DDThrottleStartPPM:
		ddMult = 750_000
	}
	out.DDThrottlePPM = ddMult

	// 2. Compute base sleeve weights (either causal inverse-vol ERC or fixed budget).
	raw := make([]float64, len(sleeves))
	var sumRaw float64
	for i, s := range sleeves {
		if s.ID == "" || s.BaseGrossPPM <= 0 {
			return out, errors.New("invalid sleeve definition")
		}
		if cfg.Mode == "fixed_budget" {
			if s.FixedBudgetPPM < 0 {
				return out, errors.New("negative fixed budget")
			}
			raw[i] = float64(s.FixedBudgetPPM)
		} else {
			v := s.RealizedVolPPM
			if v < cfg.VolFloorPPM {
				v = cfg.VolFloorPPM
			}
			raw[i] = 1_000_000.0 / float64(v)
		}
		sumRaw += raw[i]
	}
	if sumRaw <= 0 {
		return out, errors.New("zero total sleeve weight")
	}

	// Normalize and clamp sleeve diversity bounds for inverse_vol mode.
	minW := float64(cfg.MinSleeveWeightPPM) / 1_000_000.0
	maxW := float64(cfg.MaxSleeveWeightPPM) / 1_000_000.0
	if cfg.Mode == "inverse_vol" && float64(len(sleeves))*minW <= 1.0 && float64(len(sleeves))*maxW >= 1.0 {
		for i := range raw {
			raw[i] /= sumRaw
			if raw[i] < minW {
				raw[i] = minW
			}
			if raw[i] > maxW {
				raw[i] = maxW
			}
		}
		sumRaw = 0
		for _, v := range raw {
			sumRaw += v
		}
	}
	weights := make(map[string]int64, len(sleeves))
	var baseGross float64
	for i, s := range sleeves {
		w := raw[i] / sumRaw
		wPPM := int64(math.Round(w * 1_000_000.0))
		weights[s.ID] = wPPM
		baseGross += (float64(wPPM) / 1_000_000.0) * float64(s.BaseGrossPPM)
	}

	// 3. Causal portfolio vol targeting clamped by hard total gross leverage cap and DD throttle.
	scale := 1.0
	if cfg.TargetAnnVolPPM > 0 && portfolioRealizedVolPPM > 20_000 {
		scale = float64(cfg.TargetAnnVolPPM) / float64(portfolioRealizedVolPPM)
		if scale < 0.40 {
			scale = 0.40
		}
		if scale > 2.20 {
			scale = 2.20
		}
	}
	if baseGross*scale > float64(cfg.HardMaxTotalGrossPPM) && baseGross > 0 {
		scale = float64(cfg.HardMaxTotalGrossPPM) / baseGross
	}
	scale *= float64(ddMult) / 1_000_000.0

	scalePPM := int64(math.Floor(scale * 1_000_000.0))
	expectedGrossPPM := int64(math.Ceil(baseGross * (float64(scalePPM) / 1_000_000.0)))
	if expectedGrossPPM > cfg.HardMaxTotalGrossPPM {
		expectedGrossPPM = cfg.HardMaxTotalGrossPPM
	}

	out.Approved = true
	out.SleeveWeightsPPM = weights
	out.EffectiveScalePPM = scalePPM
	out.ExpectedGrossPPM = expectedGrossPPM
	return out, nil
}

// CarryCandidate describes one spot+perp contract for the Two-Tier Cash-and-Carry
// yield engine (validated at Net20 Sharpe 6.42 in bull/chop and DD <= 2.1%).
type CarryCandidate struct {
	Symbol        string  `json:"symbol"`
	AnnFunding7d  float64 `json:"ann_funding_7d"` // annualized 7d realized funding
	AnnFunding3d  float64 `json:"ann_funding_3d"` // annualized 3d realized funding
	Prem24h       float64 `json:"prem_24h"`       // trailing 24h mean spot-perp premium
	HasSpot       bool    `json:"has_spot"`       // mandatory liquid Binance spot leg
	SpotDailyQV   float64 `json:"spot_daily_qv"`  // trailing 24h spot USD volume
	IsMajor       bool    `json:"is_major"`       // eligible for Tier-2 idle budget parking
	CurrentlyHeld bool    `json:"currently_held"` // enables hysteresis to crush turnover
}

// SelectCashCarryLegs selects delta-neutral Long-Spot / Short-Perp leg weights
// (per-leg notional in ppm of equity; total gross = 2 * sum(leg_ppm) <= maxGrossPPM).
func SelectCashCarryLegs(cands []CarryCandidate, maxGrossPPM int64) (map[string]int64, error) {
	if maxGrossPPM <= 0 || maxGrossPPM > 3_000_000 {
		return nil, errors.New("maxGrossPPM must be in (0, 3_000_000]")
	}
	type pick struct {
		sym   string
		score float64
		effF  float64
		capW  float64
	}
	var tier1, tier2 []pick
	for _, c := range cands {
		if c.Symbol == "" || NonCryptoExcluded[c.Symbol] || !c.HasSpot || c.SpotDailyQV < 3_600_000 {
			continue
		}
		effF := 0.65*c.AnnFunding7d + 0.35*c.AnnFunding3d
		if (c.CurrentlyHeld && effF >= 0.01 && c.AnnFunding3d >= -0.05) ||
			(!c.CurrentlyHeld && effF >= 0.20 && c.AnnFunding3d >= 0.16 && c.Prem24h > 0.0001) {
			sc := effF
			if c.CurrentlyHeld {
				sc += 0.22 // strong hysteresis
			}
			capW := 0.15
			if c.IsMajor {
				capW = 0.25
			}
			tier1 = append(tier1, pick{c.Symbol, sc, effF, capW})
		} else if c.IsMajor && ((c.CurrentlyHeld && effF >= 0.00) || (!c.CurrentlyHeld && effF >= 0.08 && c.Prem24h > 0.0)) {
			sc := effF
			if c.CurrentlyHeld {
				sc += 0.12
			}
			tier2 = append(tier2, pick{c.Symbol, sc, effF, 0.25})
		}
	}
	sort.Slice(tier1, func(i, j int) bool {
		if tier1[i].score != tier1[j].score {
			return tier1[i].score > tier1[j].score
		}
		return tier1[i].sym < tier1[j].sym
	})
	sort.Slice(tier2, func(i, j int) bool {
		if tier2[i].score != tier2[j].score {
			return tier2[i].score > tier2[j].score
		}
		return tier2[i].sym < tier2[j].sym
	})

	out := make(map[string]int64)
	legBudget := float64(maxGrossPPM) / 2_000_000.0
	rem := legBudget
	n1 := min(len(tier1), 15)
	if n1 > 0 {
		var sumW float64
		for i := 0; i < n1; i++ {
			sumW += math.Max(0.05, math.Min(0.80, tier1[i].effF))
		}
		for i := 0; i < n1 && rem > 0.01; i++ {
			want := legBudget * (math.Max(0.05, math.Min(0.80, tier1[i].effF)) / sumW)
			alloc := math.Min(tier1[i].capW, math.Min(want, rem))
			if ppm := int64(math.Floor(alloc * 1_000_000.0)); ppm > 0 {
				out[tier1[i].sym] = ppm
				rem -= float64(ppm) / 1_000_000.0
			}
		}
	}
	if rem > 0.05 && len(tier2) > 0 {
		per2 := rem / float64(len(tier2))
		for _, c := range tier2 {
			if out[c.sym] > 0 {
				continue
			}
			alloc := math.Min(c.capW, math.Min(per2, rem))
			if ppm := int64(math.Floor(alloc * 1_000_000.0)); ppm > 0 {
				out[c.sym] = ppm
				rem -= float64(ppm) / 1_000_000.0
			}
		}
	}
	return out, nil
}
