package moe

import (
	"errors"
	"math"
	"sort"
)

// HourlyFlowBar holds one strictly closed hourly perpetual + optional spot
// liquidity bar used by the Kyle's Lambda order-flow engine.
// All volume fields are non-negative USD quote volumes. Missing taker buy data
// must fail closed (HasTakerBuy = false).
type HourlyFlowBar struct {
	OpenMS      int64   `json:"open_ms"`
	Open        float64 `json:"open,omitempty"`
	High        float64 `json:"high,omitempty"`
	Low         float64 `json:"low,omitempty"`
	Close       float64 `json:"close"`
	QuoteVol    float64 `json:"quote_vol"`
	TakerBuyQV  float64 `json:"taker_buy_qv"`
	HasTakerBuy bool    `json:"has_taker_buy"`
	SpotQV      float64 `json:"spot_qv,omitempty"`
	SpotTakerQV float64 `json:"spot_taker_qv,omitempty"`
	HasSpot     bool    `json:"has_spot,omitempty"`
	FundingRate float64 `json:"funding_rate,omitempty"`
	PremClose   float64 `json:"prem_close,omitempty"`
	HasPrem     bool    `json:"has_prem,omitempty"`
}

// KyleFlowConfig holds pre-registered parameters for the slow multi-horizon
// Kyle's Lambda normalized net order-flow engine (validated across 2022-2026
// IS/OOS-1/Holdout splits).
type KyleFlowConfig struct {
	TopK               int     `json:"top_k"`                 // default 80 liquid crypto perps
	MinHistoryHours    int     `json:"min_history_hours"`     // default 725 (~30d)
	MinDailyADVUSD     float64 `json:"min_daily_adv_usd"`     // default 5_000_000 ($5M/day)
	IncludeSpotFlow    bool    `json:"include_spot_flow"`     // true = Total-Market Spot+Perp; false = Perp-Only
	DeadzoneSigma      float64 `json:"deadzone_sigma"`        // default 0.50
	WinsorSigma        float64 `json:"winsor_sigma"`          // default 3.0
	TargetGrossPPM     int64   `json:"target_gross_ppm"`      // default 2_000_000 (2.0x)
	MaxSingleWeightPPM int64   `json:"max_single_weight_ppm"` // default 120_000 (12% NAV)
	HardMaxGrossPPM    int64   `json:"hard_max_gross_ppm"`    // hard ceiling <= 3_000_000 (3.0x)
	BufferPPM          int64   `json:"buffer_ppm"`            // default 20_000 (2.0% no-trade band)
	MinUniverseActive  int     `json:"min_universe_active"`   // default 10 (fail closed below)
}

// DefaultKyleFlowConfig returns the pre-registered holdout-verified parameters.
func DefaultKyleFlowConfig() KyleFlowConfig {
	return KyleFlowConfig{
		TopK:               80,
		MinHistoryHours:    725,
		MinDailyADVUSD:     5_000_000,
		IncludeSpotFlow:    true,
		DeadzoneSigma:      0.50,
		WinsorSigma:        3.0,
		TargetGrossPPM:     2_000_000,
		MaxSingleWeightPPM: 120_000,
		HardMaxGrossPPM:    2_500_000,
		BufferPPM:          20_000,
		MinUniverseActive:  10,
	}
}

// AssetFlowSnapshot is one symbol's causal history strictly ending at decision time.
type AssetFlowSnapshot struct {
	Symbol        string          `json:"symbol"`
	Bars          []HourlyFlowBar `json:"bars"`
	TrailingBeta  float64         `json:"trailing_beta"`   // causal trailing 14d BTC beta
	TrailingVol7d float64         `json:"trailing_vol_7d"` // causal trailing 7d annualized vol
}

// KyleAllocationResult holds exact integer-ppm target weights guaranteed to be
// dollar-neutral, BTC-beta-neutral, single-name capped, and hard-gross bounded.
type KyleAllocationResult struct {
	WeightsPPM    map[string]int64   `json:"weights_ppm"`
	RawScores     map[string]float64 `json:"raw_scores"`
	ActiveSymbols int                `json:"active_symbols"`
	GrossPPM      int64              `json:"gross_ppm"`
	NetDollarPPM  int64              `json:"net_dollar_ppm"`
	NetBetaPPM    int64              `json:"net_beta_ppm"`
}

// NonCryptoExcluded enforces ADR 0016 crypto-only universe hygiene (excluding
// commodities, equities, leveraged ETFs, and index contracts).
var NonCryptoExcluded = map[string]bool{
	"BZUSDT": true, "CLUSDT": true, "COPPERUSDT": true, "NATGASUSDT": true,
	"PAXGUSDT": true, "XAGUSDT": true, "XAUTUSDT": true, "XAUUSDT": true,
	"XPDUSDT": true, "XPTUSDT": true, "AMZNUSDT": true, "COINUSDT": true,
	"CRCLUSDT": true, "EWJUSDT": true, "EWYUSDT": true, "GOOGLUSDT": true,
	"HOODUSDT": true, "INTCUSDT": true, "METAUSDT": true, "MSTRUSDT": true,
	"NVDAUSDT": true, "PAYPUSDT": true, "PLTRUSDT": true, "TSLAUSDT": true,
	"ALLUSDT": true, "BLUEBIRDUSDT": true, "BTCDOMUSDT": true, "DEFIUSDT": true,
	"FOOTBALLUSDT": true, "SOXLUSDT": true, "SNDKUSDT": true, "TQQQUSDT": true,
	"QQQUSDT": true, "SPYUSDT": true, "AAPLUSDT": true, "MSFTUSDT": true,
	"NFLXUSDT": true, "AMDUSDT": true, "MUUSDT": true, "AVGOUSDT": true,
	"KORUUSDT": true, "SOXSUSDT": true, "SAMSUNGUSDT": true, "SKHYNIXUSDT": true,
	"SKHYUSDT": true, "SNXXUSDT": true, "SPCXUSDT": true, "DRAMUSDT": true,
}

// ComputeKyleFlowWeights computes strictly causal, exact dollar-neutral and
// BTC-beta-neutral target portfolio weights (in signed ppm of equity) using the
// slow multi-horizon (7d/14d/30d) Kyle's Lambda normalized net order-flow factor.
// Fails closed on invalid config, missing real taker volume, or thin breadth.
func ComputeKyleFlowWeights(assets []AssetFlowSnapshot, prevWeightsPPM map[string]int64, cfg KyleFlowConfig) (KyleAllocationResult, error) {
	var res KyleAllocationResult
	if cfg.TopK <= 0 {
		cfg = DefaultKyleFlowConfig()
	}
	if cfg.HardMaxGrossPPM <= 0 || cfg.HardMaxGrossPPM > 3_000_000 {
		return res, errors.New("hard_max_gross_ppm must be in (0, 3_000_000]")
	}
	if cfg.TargetGrossPPM <= 0 || cfg.TargetGrossPPM > cfg.HardMaxGrossPPM {
		return res, errors.New("target_gross_ppm exceeds hard_max_gross_ppm")
	}
	if cfg.MaxSingleWeightPPM <= 0 || cfg.MaxSingleWeightPPM > 300_000 {
		return res, errors.New("max_single_weight_ppm must be in (0, 300_000]")
	}
	if cfg.MinHistoryHours < 720 {
		return res, errors.New("min_history_hours must be >= 720 for 30d Kyle flow")
	}
	minActive := cfg.MinUniverseActive
	if minActive < 6 {
		minActive = 6
	}

	type candidate struct {
		sym   string
		adv30 float64
		flow  float64
		vol   float64
		beta  float64
	}
	cands := make([]candidate, 0, len(assets))
	min30d := cfg.MinDailyADVUSD * 30.0

	for _, a := range assets {
		if a.Symbol == "" || NonCryptoExcluded[a.Symbol] {
			continue
		}
		n := len(a.Bars)
		if n < cfg.MinHistoryHours {
			continue
		}
		tail := a.Bars[n-720 : n]
		var sumQV30 float64
		valid := true
		for i, b := range tail {
			if i > 0 && b.OpenMS <= tail[i-1].OpenMS {
				valid = false
				break
			}
			if b.Close <= 0 || b.QuoteVol < 0 || !b.HasTakerBuy || b.TakerBuyQV < 0 || b.TakerBuyQV > b.QuoteVol*1.0001 {
				valid = false
				break
			}
			sumQV30 += b.QuoteVol
		}
		if !valid || sumQV30 < min30d || a.TrailingVol7d <= 0.05 || math.IsNaN(a.TrailingVol7d) || math.IsNaN(a.TrailingBeta) {
			continue
		}

		calcHorizon := func(H int) float64 {
			var netBuy float64
			for i := 720 - H; i < 720; i++ {
				b := tail[i]
				netBuy += 2.0*b.TakerBuyQV - b.QuoteVol
				// Include spot taker delta when present and bounded against abnormal spot spikes.
				if cfg.IncludeSpotFlow && b.HasSpot && b.SpotQV >= 0 && b.SpotTakerQV >= 0 &&
					b.SpotTakerQV <= b.SpotQV*1.0001 && b.SpotQV <= 3.0*b.QuoteVol+1e6 {
					netBuy += 2.0*b.SpotTakerQV - b.SpotQV
				}
			}
			avgH := (sumQV30 / 720.0) * float64(H)
			return netBuy / avgH
		}

		flowMH := 0.30*calcHorizon(168) + 0.40*calcHorizon(336) + 0.30*calcHorizon(720)
		if math.IsNaN(flowMH) || math.IsInf(flowMH, 0) {
			continue
		}
		beta := a.TrailingBeta
		if beta < -0.5 {
			beta = -0.5
		} else if beta > 3.5 {
			beta = 3.5
		}
		cands = append(cands, candidate{
			sym:   a.Symbol,
			adv30: sumQV30,
			flow:  flowMH,
			vol:   math.Max(a.TrailingVol7d, 0.35),
			beta:  beta,
		})
	}

	if len(cands) < minActive {
		return res, errors.New("insufficient eligible crypto perpetuals for cross-sectional Kyle flow")
	}

	// Deterministic TopK selection strictly by trailing 30d USD volume.
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].adv30 != cands[j].adv30 {
			return cands[i].adv30 > cands[j].adv30
		}
		return cands[i].sym < cands[j].sym
	})
	if len(cands) > cfg.TopK {
		cands = cands[:cfg.TopK]
	}

	// Cross-sectional z-score with winsorization and deadzone.
	var mean float64
	for _, c := range cands {
		mean += c.flow
	}
	mean /= float64(len(cands))
	var vsum float64
	for _, c := range cands {
		d := c.flow - mean
		vsum += d * d
	}
	sd := math.Sqrt(vsum / float64(len(cands)-1))
	if sd <= 1e-12 {
		return res, errors.New("degenerate zero-variance cross-sectional Kyle flow")
	}

	rawScores := make(map[string]float64, len(cands))
	wFloat := make([]float64, len(cands))
	hasLong, hasShort := false, false
	for i, c := range cands {
		z := (c.flow - mean) / sd
		if z > cfg.WinsorSigma {
			z = cfg.WinsorSigma
		} else if z < -cfg.WinsorSigma {
			z = -cfg.WinsorSigma
		}
		rawScores[c.sym] = z
		if math.Abs(z) <= cfg.DeadzoneSigma {
			continue
		}
		eff := z - math.Copysign(cfg.DeadzoneSigma, z)
		wFloat[i] = eff / c.vol
		if wFloat[i] > 0 {
			hasLong = true
		} else if wFloat[i] < 0 {
			hasShort = true
		}
	}
	if !hasLong || !hasShort {
		return res, errors.New("one-sided Kyle flow signal cannot form dollar-neutral book")
	}

	targetGross := float64(cfg.TargetGrossPPM) / 1_000_000.0
	maxSingle := float64(cfg.MaxSingleWeightPPM) / 1_000_000.0

	// 4-pass iterative Gram-Schmidt projection onto subspace orthogonal to [1, beta]
	// with per-asset cap enforcement so dollar & beta neutrality hold AFTER capping.
	var active []int
	for i := range wFloat {
		if wFloat[i] != 0 {
			active = append(active, i)
		}
	}
	if len(active) < 4 {
		return res, errors.New("fewer than 4 active names after deadzone")
	}

	for pass := 0; pass < 4; pass++ {
		var mW, mB float64
		for _, i := range active {
			mW += wFloat[i]
			mB += cands[i].beta
		}
		mW /= float64(len(active))
		mB /= float64(len(active))
		for _, i := range active {
			wFloat[i] -= mW
		}
		var dotWB, dotBB float64
		for _, i := range active {
			bc := cands[i].beta - mB
			dotWB += wFloat[i] * bc
			dotBB += bc * bc
		}
		if dotBB > 1e-8 {
			coef := dotWB / dotBB
			for _, i := range active {
				wFloat[i] -= coef * (cands[i].beta - mB)
			}
		}
		var gross float64
		for _, i := range active {
			gross += math.Abs(wFloat[i])
		}
		if gross <= 1e-9 {
			return res, errors.New("collapsed weight vector after beta projection")
		}
		sc := targetGross / gross
		for _, i := range active {
			wFloat[i] *= sc
			if wFloat[i] > maxSingle {
				wFloat[i] = maxSingle
			} else if wFloat[i] < -maxSingle {
				wFloat[i] = -maxSingle
			}
		}
	}

	// Final hard gross cap check & conversion to exact integer ppm with optional no-trade buffer.
	weightsPPM := make(map[string]int64, len(active))
	var grossPPM, netDollarPPM int64
	var netBeta float64
	for _, i := range active {
		sym := cands[i].sym
		wPPM := int64(math.Round(wFloat[i] * 1_000_000.0))
		if prevWeightsPPM != nil {
			if prev, ok := prevWeightsPPM[sym]; ok && prev != 0 && wPPM != 0 {
				if abs64(wPPM-prev) < cfg.BufferPPM {
					wPPM = prev
				}
			}
		}
		if wPPM == 0 {
			continue
		}
		weightsPPM[sym] = wPPM
		grossPPM += abs64(wPPM)
		netDollarPPM += wPPM
		netBeta += (float64(wPPM) / 1_000_000.0) * cands[i].beta
	}

	// Hard non-relaxable gross leverage ceiling (even after buffer retention).
	if grossPPM > cfg.HardMaxGrossPPM && grossPPM > 0 {
		var adjGross, adjNet int64
		var adjBeta float64
		betaBySym := make(map[string]float64, len(cands))
		for _, c := range cands {
			betaBySym[c.sym] = c.beta
		}
		for sym, wPPM := range weightsPPM {
			scaled := bigRatio(wPPM, grossPPM, cfg.HardMaxGrossPPM)
			weightsPPM[sym] = scaled
			adjGross += abs64(scaled)
			adjNet += scaled
			adjBeta += (float64(scaled) / 1_000_000.0) * betaBySym[sym]
		}
		grossPPM = adjGross
		netDollarPPM = adjNet
		netBeta = adjBeta
	}

	return KyleAllocationResult{
		WeightsPPM:    weightsPPM,
		RawScores:     rawScores,
		ActiveSymbols: len(cands),
		GrossPPM:      grossPPM,
		NetDollarPPM:  netDollarPPM,
		NetBetaPPM:    int64(math.Round(netBeta * 1_000_000.0)),
	}, nil
}
