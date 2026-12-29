package moe

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"time"
)

// Arm IDs for side-by-side forward paper trading comparison under identical market conditions.
const (
	ArmKyleStandalone   = "kyle_standalone"
	ArmPerpOnlyMoE      = "perp_only_moe"
	ArmUnifiedGrowthMoE = "unified_growth_moe"
)

// ExchangeSymbolFilter holds live exchange order-precision constraints used to
// faithfully model Binance Futures and Spot order quantization in paper mode.
type ExchangeSymbolFilter struct {
	MinNotionalUSD float64 `json:"min_notional_usd"`
	MinQty         float64 `json:"min_qty"`
	StepSize       float64 `json:"step_size"`
}

// MultiSymbolSnapshot is one strictly closed, timestamped multi-symbol market
// state fed identically to all comparator arms on each forward step.
type MultiSymbolSnapshot struct {
	AsOfMS         int64                           `json:"as_of_ms"`
	Assets         []AssetFlowSnapshot             `json:"assets"`
	FuturesFilters map[string]ExchangeSymbolFilter `json:"futures_filters,omitempty"`
	SpotFilters    map[string]ExchangeSymbolFilter `json:"spot_filters,omitempty"`
}

// PaperComparatorConfig configures the shared execution, cost, and risk rules
// applied identically across Perp-Only MoE, Unified Growth MoE, and Standalone Kyle Flow.
type PaperComparatorConfig struct {
	InitialCapitalUSD float64 `json:"initial_capital_usd"` // e.g. 20, 100, 500, 1000
	CostPerSideBPS    float64 `json:"cost_per_side_bps"`   // default 10.0 (20 bps RT taker+slippage)
	SpotCostPerSideBP float64 `json:"spot_cost_per_side_bps"`
	QuantizeOrders    bool    `json:"quantize_orders"` // enforce live MIN_NOTIONAL + LOT_SIZE
	DailyLossHaltPct  float64 `json:"daily_loss_halt_pct"`
	MaxStaleSeconds   int64   `json:"max_stale_seconds"` // fail closed if snapshot is older than this
	BufferPPM         int64   `json:"buffer_ppm"`        // default 20_000 (2% no-trade band)
	IncludeSpotFlow   bool    `json:"include_spot_flow"` // true = Total-Market Spot+Perp Kyle Flow
	MinUniverseActive int     `json:"min_universe_active"`
}

// DefaultPaperComparatorConfig returns conservative, fail-closed comparator defaults.
func DefaultPaperComparatorConfig() PaperComparatorConfig {
	return PaperComparatorConfig{
		InitialCapitalUSD: 1000.0,
		CostPerSideBPS:    10.0,
		SpotCostPerSideBP: 10.0,
		QuantizeOrders:    true,
		DailyLossHaltPct:  0.12,
		MaxStaleSeconds:   7200, // 2 hours for 1h closed candle feeds
		BufferPPM:         20_000,
		IncludeSpotFlow:   true,
		MinUniverseActive: 10,
	}
}

// PaperPosition tracks one open perp or spot leg in a paper arm.
type PaperPosition struct {
	Symbol        string  `json:"symbol"`
	Qty           float64 `json:"qty"`             // signed for perp (+long/-short), >=0 for spot
	LastMarkPrice float64 `json:"last_mark_price"` // last marked close price
	NotionalUSD   float64 `json:"notional_usd"`    // signed Qty * LastMarkPrice
}

// PaperArmState holds the complete restart-safe accounting state of one strategy arm.
type PaperArmState struct {
	ArmID              string                   `json:"arm_id"`
	Description        string                   `json:"description"`
	HardMaxGross       float64                  `json:"hard_max_gross"`
	EquityUSD          float64                  `json:"equity_usd"`
	InitialCapitalUSD  float64                  `json:"initial_capital_usd"`
	PeakEquityUSD      float64                  `json:"peak_equity_usd"`
	MaxDrawdownPct     float64                  `json:"max_drawdown_pct"`
	DayOpenEquityUSD   float64                  `json:"day_open_equity_usd"`
	CurrentDayUTC      string                   `json:"current_day_utc"`
	DailyLossHalted    bool                     `json:"daily_loss_halted"`
	DailyHaltsCount    int                      `json:"daily_halts_count"`
	TotalReturnPct     float64                  `json:"total_return_pct"`
	TotalPricePnLUSD   float64                  `json:"total_price_pnl_usd"`
	TotalFundingUSD    float64                  `json:"total_funding_usd"`
	TotalFeesUSD       float64                  `json:"total_fees_usd"`
	TotalTurnoverUSD   float64                  `json:"total_turnover_usd"`
	ExecutedOrders     int                      `json:"executed_orders"`
	MinNotionalRejects int                      `json:"min_notional_rejects"`
	LotStepRejects     int                      `json:"lot_step_rejects"`
	GrossLeverage      float64                  `json:"gross_leverage"`
	NetDollarExposure  float64                  `json:"net_dollar_exposure"`
	NetBTCBeta         float64                  `json:"net_btc_beta"`
	ActivePerpCount    int                      `json:"active_perp_count"`
	ActiveSpotCount    int                      `json:"active_spot_count"`
	SleeveWeightsPPM   map[string]int64         `json:"sleeve_weights_ppm,omitempty"`
	DDThrottlePPM      int64                    `json:"dd_throttle_ppm"`
	PerpPositions      map[string]PaperPosition `json:"perp_positions"`
	SpotPositions      map[string]PaperPosition `json:"spot_positions"`
	DailyReturns       []float64                `json:"daily_returns,omitempty"`
	RollingSharpe      float64                  `json:"rolling_sharpe"`
}

// PaperComparatorState is the full atomic persistent state across all 3 arms.
type PaperComparatorState struct {
	Version        int                       `json:"version"`
	ExchangeWrites int                       `json:"exchange_writes"` // ALWAYS 0 (read-only paper comparator)
	Config         PaperComparatorConfig     `json:"config"`
	LastSnapshotMS int64                     `json:"last_snapshot_ms"`
	StepsCompleted int                       `json:"steps_completed"`
	Arms           map[string]*PaperArmState `json:"arms"`
	// Track sleeve trailing realized vols (ppm) for causal Risk-Parity MoE allocation.
	SleeveVolsPPM map[string]int64 `json:"sleeve_vols_ppm"`
}

// PaperStepReport summarizes one completed step across all 3 arms side-by-side.
type PaperStepReport struct {
	AsOfMS         int64                 `json:"as_of_ms"`
	AsOfUTC        string                `json:"as_of_utc"`
	StepNumber     int                   `json:"step_number"`
	ExchangeWrites int                   `json:"exchange_writes"` // ALWAYS 0
	EligibleAssets int                   `json:"eligible_assets"`
	Arms           []PaperArmStepSummary `json:"arms"`
	LeaderArmID    string                `json:"leader_arm_id"`
}

// PaperArmStepSummary is one arm's comparable snapshot at the end of a step.
type PaperArmStepSummary struct {
	ArmID              string  `json:"arm_id"`
	EquityUSD          float64 `json:"equity_usd"`
	TotalReturnPct     float64 `json:"total_return_pct"`
	StepReturnPct      float64 `json:"step_return_pct"`
	MaxDrawdownPct     float64 `json:"max_drawdown_pct"`
	RollingSharpe      float64 `json:"rolling_sharpe"`
	GrossLeverage      float64 `json:"gross_leverage"`
	NetBTCBeta         float64 `json:"net_btc_beta"`
	ActivePerpCount    int     `json:"active_perp_count"`
	ActiveSpotCount    int     `json:"active_spot_count"`
	TotalFundingUSD    float64 `json:"total_funding_usd"`
	TotalFeesUSD       float64 `json:"total_fees_usd"`
	MinNotionalRejects int     `json:"min_notional_rejects"`
	DailyLossHalted    bool    `json:"daily_loss_halted"`
	DDThrottlePPM      int64   `json:"dd_throttle_ppm"`
}

// NewPaperComparatorState initializes a fresh 3-arm comparator with identical starting capital.
func NewPaperComparatorState(cfg PaperComparatorConfig) (*PaperComparatorState, error) {
	if cfg.InitialCapitalUSD <= 0 || math.IsNaN(cfg.InitialCapitalUSD) || math.IsInf(cfg.InitialCapitalUSD, 0) {
		return nil, errors.New("initial_capital_usd must be positive")
	}
	if cfg.CostPerSideBPS < 0 || cfg.SpotCostPerSideBP < 0 {
		return nil, errors.New("cost_per_side_bps must be non-negative")
	}
	if cfg.DailyLossHaltPct <= 0 || cfg.DailyLossHaltPct > 0.25 {
		return nil, errors.New("daily_loss_halt_pct must be in (0, 0.25]")
	}
	if cfg.MinUniverseActive < 6 {
		cfg.MinUniverseActive = 6
	}
	mkArm := func(id, desc string, maxGross float64) *PaperArmState {
		return &PaperArmState{
			ArmID:             id,
			Description:       desc,
			HardMaxGross:      maxGross,
			EquityUSD:         cfg.InitialCapitalUSD,
			InitialCapitalUSD: cfg.InitialCapitalUSD,
			PeakEquityUSD:     cfg.InitialCapitalUSD,
			DayOpenEquityUSD:  cfg.InitialCapitalUSD,
			DDThrottlePPM:     1_000_000,
			PerpPositions:     make(map[string]PaperPosition),
			SpotPositions:     make(map[string]PaperPosition),
		}
	}
	return &PaperComparatorState{
		Version:        1,
		ExchangeWrites: 0,
		Config:         cfg,
		Arms: map[string]*PaperArmState{
			ArmKyleStandalone:   mkArm(ArmKyleStandalone, "Standalone Beta-Neutral Total-Market Slow Kyle Flow (Hard Gross <= 2.0x)", 2.0),
			ArmPerpOnlyMoE:      mkArm(ArmPerpOnlyMoE, "100% USD-M Perp-Only Causal Risk-Parity MoE: KyleFlow + BroadTrend (Hard Gross <= 2.5x)", 2.5),
			ArmUnifiedGrowthMoE: mkArm(ArmUnifiedGrowthMoE, "Unified Spot+Perp Growth MoE: 30% Two-Tier Carry + 50% KyleFlow + 20% BroadTrend (Hard Gross <= 3.0x)", 3.0),
		},
		SleeveVolsPPM: map[string]int64{
			"kyle":  200_000,
			"trend": 220_000,
			"carry": 25_000,
		},
	}, nil
}

// ComputeBroadTrendWeights computes the holdout-verified broad multi-horizon
// inverse-volatility trend sleeve (72h / 168h / 336h / 720h) across top-K liquid
// crypto perpetuals. Fails closed on missing/stale bars or thin breadth.
func ComputeBroadTrendWeights(assets []AssetFlowSnapshot, topK int, maxGrossPPM, maxSinglePPM int64, minUniverse int) (map[string]int64, error) {
	if topK <= 0 {
		topK = 60
	}
	if maxGrossPPM <= 0 || maxGrossPPM > 3_000_000 {
		return nil, errors.New("maxGrossPPM must be in (0, 3_000_000]")
	}
	if maxSinglePPM <= 0 || maxSinglePPM > 300_000 {
		return nil, errors.New("maxSinglePPM must be in (0, 300_000]")
	}
	if minUniverse < 6 {
		minUniverse = 6
	}
	type cand struct {
		sym   string
		adv30 float64
		rawW  float64
	}
	cands := make([]cand, 0, len(assets))
	for _, a := range assets {
		if a.Symbol == "" || NonCryptoExcluded[a.Symbol] || len(a.Bars) < 721 {
			continue
		}
		tail := a.Bars[len(a.Bars)-721:]
		var sumQV float64
		valid := true
		for i, b := range tail {
			if i > 0 && b.OpenMS <= tail[i-1].OpenMS {
				valid = false
				break
			}
			if b.Close <= 0 || b.QuoteVol < 0 {
				valid = false
				break
			}
			if i > 0 {
				sumQV += b.QuoteVol
			}
		}
		if !valid || sumQV < 5_000_000.0*30.0 || a.TrailingVol7d <= 0.05 || math.IsNaN(a.TrailingVol7d) {
			continue
		}
		cNow := tail[720].Close
		sigH := func(h int) float64 {
			cPrev := tail[720-h].Close
			if cPrev <= 0 {
				return 0
			}
			r := cNow/cPrev - 1.0
			scale := math.Max(a.TrailingVol7d, 0.35) / math.Sqrt(8760.0/float64(h))
			return math.Tanh(r / math.Max(scale, 0.01))
		}
		score := 0.15*sigH(72) + 0.25*sigH(168) + 0.30*sigH(336) + 0.30*sigH(720)
		if math.Abs(score) < 0.15 {
			score = 0
		}
		rawW := score / math.Max(a.TrailingVol7d, 0.35)
		cands = append(cands, cand{sym: a.Symbol, adv30: sumQV, rawW: rawW})
	}
	if len(cands) < minUniverse {
		return nil, errors.New("insufficient eligible crypto perpetuals for broad trend sleeve")
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].adv30 != cands[j].adv30 {
			return cands[i].adv30 > cands[j].adv30
		}
		return cands[i].sym < cands[j].sym
	})
	if len(cands) > topK {
		cands = cands[:topK]
	}

	var sumAbs float64
	for _, c := range cands {
		sumAbs += math.Abs(c.rawW)
	}
	out := make(map[string]int64, len(cands))
	if sumAbs <= 1e-9 {
		return out, nil
	}
	targetGross := math.Min(float64(maxGrossPPM)/1_000_000.0, 2.0)
	maxSingle := float64(maxSinglePPM) / 1_000_000.0
	var gross float64
	wFloat := make([]float64, len(cands))
	for i, c := range cands {
		w := (c.rawW / sumAbs) * targetGross
		if w > maxSingle {
			w = maxSingle
		} else if w < -maxSingle {
			w = -maxSingle
		}
		wFloat[i] = w
		gross += math.Abs(w)
	}
	if gross > targetGross && gross > 0 {
		sc := targetGross / gross
		for i := range wFloat {
			wFloat[i] *= sc
		}
	}
	for i, c := range cands {
		ppm := int64(math.Round(wFloat[i] * 1_000_000.0))
		if ppm != 0 {
			out[c.sym] = ppm
		}
	}
	return out, nil
}

// classicCarryMajors lists liquid majors eligible for Tier-2 idle carry parking.
var classicCarryMajors = map[string]bool{
	"BTCUSDT": true, "ETHUSDT": true, "SOLUSDT": true, "BNBUSDT": true, "XRPUSDT": true,
	"ADAUSDT": true, "DOGEUSDT": true, "AVAXUSDT": true, "LINKUSDT": true, "DOTUSDT": true,
	"LTCUSDT": true, "BCHUSDT": true, "UNIUSDT": true, "AAVEUSDT": true, "ATOMUSDT": true,
}

// Step advances all 3 comparator arms by one strictly closed, timestamped
// multi-symbol snapshot under identical market prices, funding, fees, and filters.
// Fails closed on stale/non-monotonic timestamps, missing BTCUSDT, or broken data.
func (st *PaperComparatorState) Step(snap MultiSymbolSnapshot, now time.Time) (PaperStepReport, error) {
	var rep PaperStepReport
	if st == nil || len(st.Arms) == 0 {
		return rep, errors.New("paper comparator state not initialized")
	}
	if st.ExchangeWrites != 0 {
		return rep, errors.New("safety violation: paper comparator cannot record exchange writes")
	}
	if snap.AsOfMS <= 0 {
		return rep, errors.New("snapshot as_of_ms must be positive")
	}
	if st.LastSnapshotMS > 0 && snap.AsOfMS <= st.LastSnapshotMS {
		return rep, fmt.Errorf("non-monotonic snapshot timestamp %d <= %d", snap.AsOfMS, st.LastSnapshotMS)
	}
	if st.Config.MaxStaleSeconds > 0 && !now.IsZero() {
		ageSec := (now.UnixMilli() - snap.AsOfMS) / 1000
		if ageSec > st.Config.MaxStaleSeconds {
			return rep, fmt.Errorf("stale multi-symbol snapshot: age=%ds > max=%ds", ageSec, st.Config.MaxStaleSeconds)
		}
		if ageSec < -300 {
			return rep, fmt.Errorf("future-dated multi-symbol snapshot: age=%ds", ageSec)
		}
	}

	// Build price, funding, beta, and carry candidate maps strictly from closed bars.
	prices := make(map[string]float64, len(snap.Assets))
	betas := make(map[string]float64, len(snap.Assets))
	settledFunding := make(map[string]float64, len(snap.Assets))
	hasBTC := false
	eligible := 0

	for _, a := range snap.Assets {
		if a.Symbol == "" || NonCryptoExcluded[a.Symbol] || len(a.Bars) == 0 {
			continue
		}
		last := a.Bars[len(a.Bars)-1]
		if last.Close <= 0 || math.IsNaN(last.Close) {
			return rep, fmt.Errorf("invalid close price for %s", a.Symbol)
		}
		if a.Symbol == "BTCUSDT" {
			hasBTC = true
		}
		prices[a.Symbol] = last.Close
		betas[a.Symbol] = a.TrailingBeta
		eligible++
		// Accumulate any funding events strictly after LastSnapshotMS up to AsOfMS.
		if st.LastSnapshotMS > 0 {
			for i := len(a.Bars) - 1; i >= 0; i-- {
				b := a.Bars[i]
				if b.OpenMS <= st.LastSnapshotMS {
					break
				}
				if b.OpenMS <= snap.AsOfMS && b.FundingRate != 0 {
					settledFunding[a.Symbol] += b.FundingRate
				}
			}
		}
	}
	if !hasBTC {
		return rep, errors.New("missing BTCUSDT reference asset in multi-symbol snapshot")
	}
	if eligible < st.Config.MinUniverseActive {
		return rep, fmt.Errorf("insufficient eligible crypto assets: %d < %d", eligible, st.Config.MinUniverseActive)
	}

	dayUTC := time.UnixMilli(snap.AsOfMS).UTC().Format("2006-01-02")
	prevArmEq := make(map[string]float64, 3)

	// 1. Mark-to-market existing positions and settle funding identically across all 3 arms.
	for _, armID := range []string{ArmKyleStandalone, ArmPerpOnlyMoE, ArmUnifiedGrowthMoE} {
		arm := st.Arms[armID]
		prevArmEq[armID] = arm.EquityUSD
		if arm.CurrentDayUTC != "" && arm.CurrentDayUTC != dayUTC {
			if arm.DayOpenEquityUSD > 0 {
				arm.DailyReturns = append(arm.DailyReturns, arm.EquityUSD/arm.DayOpenEquityUSD-1.0)
				if len(arm.DailyReturns) > 365 {
					arm.DailyReturns = arm.DailyReturns[len(arm.DailyReturns)-365:]
				}
			}
			arm.DayOpenEquityUSD = arm.EquityUSD
			arm.DailyLossHalted = false
		}
		if arm.CurrentDayUTC == "" {
			arm.DayOpenEquityUSD = arm.EquityUSD
		}
		arm.CurrentDayUTC = dayUTC

		var pnlUSD, fundUSD float64
		for sym, pos := range arm.PerpPositions {
			px, ok := prices[sym]
			if !ok || px <= 0 {
				// Delisted / missing symbol -> fail-closed forced mark at last price + conservative 50bp penalty.
				pen := math.Abs(pos.Qty*pos.LastMarkPrice) * 0.0050
				arm.TotalFeesUSD += pen
				pnlUSD -= pen
				delete(arm.PerpPositions, sym)
				continue
			}
			pnlUSD += pos.Qty * (px - pos.LastMarkPrice)
			if fr := settledFunding[sym]; fr != 0 {
				// Perp funding cashflow: longs pay positive funding, shorts collect positive funding.
				fundUSD += -(pos.Qty * px) * fr
			}
			pos.LastMarkPrice = px
			pos.NotionalUSD = pos.Qty * px
			arm.PerpPositions[sym] = pos
		}
		for sym, pos := range arm.SpotPositions {
			px, ok := prices[sym]
			if !ok || px <= 0 {
				pen := math.Abs(pos.Qty*pos.LastMarkPrice) * 0.0050
				arm.TotalFeesUSD += pen
				pnlUSD -= pen
				delete(arm.SpotPositions, sym)
				continue
			}
			pnlUSD += pos.Qty * (px - pos.LastMarkPrice)
			pos.LastMarkPrice = px
			pos.NotionalUSD = pos.Qty * px
			arm.SpotPositions[sym] = pos
		}

		arm.EquityUSD += pnlUSD + fundUSD
		if arm.EquityUSD < 1e-3 {
			arm.EquityUSD = 1e-3
		}
		arm.TotalPricePnLUSD += pnlUSD
		arm.TotalFundingUSD += fundUSD
		if arm.EquityUSD > arm.PeakEquityUSD {
			arm.PeakEquityUSD = arm.EquityUSD
		}
		if arm.PeakEquityUSD > 0 {
			dd := (arm.PeakEquityUSD - arm.EquityUSD) / arm.PeakEquityUSD * 100.0
			if dd > arm.MaxDrawdownPct {
				arm.MaxDrawdownPct = dd
			}
		}
		// Enforce 12% daily policy loss breaker fail-closed!
		if !arm.DailyLossHalted && arm.DayOpenEquityUSD > 0 && (arm.DayOpenEquityUSD-arm.EquityUSD)/arm.DayOpenEquityUSD >= st.Config.DailyLossHaltPct {
			arm.DailyLossHalted = true
			arm.DailyHaltsCount++
		}
	}

	// 2. Compute strictly causal pillar target weights from the identical snapshot.
	kyleCfg := DefaultKyleFlowConfig()
	kyleCfg.IncludeSpotFlow = st.Config.IncludeSpotFlow
	kyleCfg.BufferPPM = 0 // buffer applied at arm rebalance layer
	kyleCfg.MinUniverseActive = st.Config.MinUniverseActive
	kyleRes, err := ComputeKyleFlowWeights(snap.Assets, nil, kyleCfg)
	if err != nil {
		return rep, fmt.Errorf("kyle sleeve failed closed: %w", err)
	}
	trendW, err := ComputeBroadTrendWeights(snap.Assets, 60, 2_000_000, 200_000, st.Config.MinUniverseActive)
	if err != nil {
		return rep, fmt.Errorf("broad trend sleeve failed closed: %w", err)
	}
	carryLegs, err := selectCarryFromSnapshot(snap.Assets, st.Arms[ArmUnifiedGrowthMoE].SpotPositions, 3_000_000)
	if err != nil {
		return rep, fmt.Errorf("cash-carry sleeve failed closed: %w", err)
	}

	// 3. Allocate and rebalance each of the 3 arms independently under identical execution rules!
	// Arm 1: Standalone Kyle Flow (Hard Gross <= 2.0x)
	{
		arm := st.Arms[ArmKyleStandalone]
		alloc, err := AllocateRiskParityMoE(
			[]RiskParitySleeve{{ID: "kyle", RealizedVolPPM: st.SleeveVolsPPM["kyle"], BaseGrossPPM: 2_000_000, FixedBudgetPPM: 1_000_000}},
			armRealizedVolPPM(arm, 200_000),
			usdToMicro(arm.EquityUSD), usdToMicro(arm.PeakEquityUSD),
			RiskParityConfig{
				Mode: "fixed_budget", TargetAnnVolPPM: 200_000, HardMaxTotalGrossPPM: 2_000_000,
				DDThrottleStartPPM: 80_000, DDThrottleMidPPM: 120_000, DDThrottleDeepPPM: 160_000, DDThrottleHardHaltPPM: 200_000,
			},
		)
		if err != nil {
			return rep, err
		}
		arm.DDThrottlePPM = alloc.DDThrottlePPM
		arm.SleeveWeightsPPM = alloc.SleeveWeightsPPM
		tgtPerp := map[string]float64{}
		if alloc.Approved && !arm.DailyLossHalted {
			sc := float64(alloc.EffectiveScalePPM) / 1_000_000.0
			for sym, wPPM := range kyleRes.WeightsPPM {
				tgtPerp[sym] = (float64(wPPM) / 1_000_000.0) * sc
			}
		}
		rebalancePaperArm(arm, tgtPerp, nil, prices, betas, snap.FuturesFilters, snap.SpotFilters, st.Config)
	}

	// Arm 2: Perp-Only Causal Risk-Parity MoE (KyleFlow MN + BroadTrend, Hard Gross <= 2.5x)
	{
		arm := st.Arms[ArmPerpOnlyMoE]
		alloc, err := AllocateRiskParityMoE(
			[]RiskParitySleeve{
				{ID: "kyle", RealizedVolPPM: st.SleeveVolsPPM["kyle"], BaseGrossPPM: 2_000_000},
				{ID: "trend", RealizedVolPPM: st.SleeveVolsPPM["trend"], BaseGrossPPM: 2_000_000},
			},
			armRealizedVolPPM(arm, 200_000),
			usdToMicro(arm.EquityUSD), usdToMicro(arm.PeakEquityUSD),
			DefaultPerpOnlyMoEConfig(),
		)
		if err != nil {
			return rep, err
		}
		arm.DDThrottlePPM = alloc.DDThrottlePPM
		arm.SleeveWeightsPPM = alloc.SleeveWeightsPPM
		tgtPerp := map[string]float64{}
		if alloc.Approved && !arm.DailyLossHalted {
			sc := float64(alloc.EffectiveScalePPM) / 1_000_000.0
			wk := (float64(alloc.SleeveWeightsPPM["kyle"]) / 1_000_000.0) * sc
			wt := (float64(alloc.SleeveWeightsPPM["trend"]) / 1_000_000.0) * sc
			for sym, wPPM := range kyleRes.WeightsPPM {
				tgtPerp[sym] += (float64(wPPM) / 1_000_000.0) * wk
			}
			for sym, wPPM := range trendW {
				tgtPerp[sym] += (float64(wPPM) / 1_000_000.0) * wt
			}
		}
		rebalancePaperArm(arm, tgtPerp, nil, prices, betas, snap.FuturesFilters, snap.SpotFilters, st.Config)
	}

	// Arm 3: Unified Growth MoE (30% Two-Tier Carry + 50% KyleFlow MN + 20% BroadTrend, Hard Gross <= 3.0x)
	{
		arm := st.Arms[ArmUnifiedGrowthMoE]
		alloc, err := AllocateRiskParityMoE(
			[]RiskParitySleeve{
				{ID: "carry", RealizedVolPPM: st.SleeveVolsPPM["carry"], BaseGrossPPM: 3_000_000, FixedBudgetPPM: 300_000},
				{ID: "kyle", RealizedVolPPM: st.SleeveVolsPPM["kyle"], BaseGrossPPM: 2_000_000, FixedBudgetPPM: 500_000},
				{ID: "trend", RealizedVolPPM: st.SleeveVolsPPM["trend"], BaseGrossPPM: 2_000_000, FixedBudgetPPM: 200_000},
			},
			armRealizedVolPPM(arm, 220_000),
			usdToMicro(arm.EquityUSD), usdToMicro(arm.PeakEquityUSD),
			DefaultUnifiedGrowthMoEConfig(),
		)
		if err != nil {
			return rep, err
		}
		arm.DDThrottlePPM = alloc.DDThrottlePPM
		arm.SleeveWeightsPPM = alloc.SleeveWeightsPPM
		tgtPerp := map[string]float64{}
		tgtSpot := map[string]float64{}
		if alloc.Approved && !arm.DailyLossHalted {
			sc := float64(alloc.EffectiveScalePPM) / 1_000_000.0
			wc := (float64(alloc.SleeveWeightsPPM["carry"]) / 1_000_000.0) * sc
			wk := (float64(alloc.SleeveWeightsPPM["kyle"]) / 1_000_000.0) * sc
			wt := (float64(alloc.SleeveWeightsPPM["trend"]) / 1_000_000.0) * sc
			// Pre-trade net perp legs (Kyle + Trend - Carry short perp); Spot holds +Carry long spot!
			for sym, wPPM := range kyleRes.WeightsPPM {
				tgtPerp[sym] += (float64(wPPM) / 1_000_000.0) * wk
			}
			for sym, wPPM := range trendW {
				tgtPerp[sym] += (float64(wPPM) / 1_000_000.0) * wt
			}
			for sym, legPPM := range carryLegs {
				w := (float64(legPPM) / 1_000_000.0) * wc
				if w > 0 {
					tgtSpot[sym] += w
					tgtPerp[sym] -= w
				}
			}
		}
		rebalancePaperArm(arm, tgtPerp, tgtSpot, prices, betas, snap.FuturesFilters, snap.SpotFilters, st.Config)
	}

	st.LastSnapshotMS = snap.AsOfMS
	st.StepsCompleted++

	// Build comparable side-by-side step report.
	rep = PaperStepReport{
		AsOfMS:         snap.AsOfMS,
		AsOfUTC:        time.UnixMilli(snap.AsOfMS).UTC().Format(time.RFC3339),
		StepNumber:     st.StepsCompleted,
		ExchangeWrites: 0,
		EligibleAssets: eligible,
	}
	bestRet := -1e18
	for _, armID := range []string{ArmKyleStandalone, ArmPerpOnlyMoE, ArmUnifiedGrowthMoE} {
		arm := st.Arms[armID]
		arm.TotalReturnPct = round4((arm.EquityUSD/arm.InitialCapitalUSD - 1.0) * 100.0)
		arm.RollingSharpe = computeRollingSharpe(arm.DailyReturns)
		stepRet := 0.0
		if prevArmEq[armID] > 0 {
			stepRet = round4((arm.EquityUSD/prevArmEq[armID] - 1.0) * 100.0)
		}
		if arm.TotalReturnPct > bestRet {
			bestRet = arm.TotalReturnPct
			rep.LeaderArmID = armID
		}
		rep.Arms = append(rep.Arms, PaperArmStepSummary{
			ArmID:              armID,
			EquityUSD:          round4(arm.EquityUSD),
			TotalReturnPct:     arm.TotalReturnPct,
			StepReturnPct:      stepRet,
			MaxDrawdownPct:     round4(arm.MaxDrawdownPct),
			RollingSharpe:      round4(arm.RollingSharpe),
			GrossLeverage:      round4(arm.GrossLeverage),
			NetBTCBeta:         round4(arm.NetBTCBeta),
			ActivePerpCount:    arm.ActivePerpCount,
			ActiveSpotCount:    arm.ActiveSpotCount,
			TotalFundingUSD:    round4(arm.TotalFundingUSD),
			TotalFeesUSD:       round4(arm.TotalFeesUSD),
			MinNotionalRejects: arm.MinNotionalRejects,
			DailyLossHalted:    arm.DailyLossHalted,
			DDThrottlePPM:      arm.DDThrottlePPM,
		})
	}
	return rep, nil
}

func selectCarryFromSnapshot(assets []AssetFlowSnapshot, heldSpot map[string]PaperPosition, maxGrossPPM int64) (map[string]int64, error) {
	cands := make([]CarryCandidate, 0, len(assets))
	for _, a := range assets {
		if a.Symbol == "" || NonCryptoExcluded[a.Symbol] || len(a.Bars) < 168 {
			continue
		}
		tail := a.Bars[len(a.Bars)-168:]
		var f7, f3, prem24, spot24 float64
		var c7, c3, cp int
		hasSpot := true
		for i, b := range tail {
			if b.FundingRate != 0 {
				f7 += b.FundingRate
				c7++
				if i >= 96 {
					f3 += b.FundingRate
					c3++
				}
			}
			if i >= 144 {
				if b.HasPrem {
					prem24 += b.PremClose
					cp++
				}
				if !b.HasSpot {
					hasSpot = false
				} else {
					spot24 += b.SpotQV
				}
			}
		}
		if !hasSpot || c7 < 5 || c3 < 2 || cp == 0 {
			continue
		}
		_, held := heldSpot[a.Symbol]
		cands = append(cands, CarryCandidate{
			Symbol:        a.Symbol,
			AnnFunding7d:  f7 * (8760.0 / 168.0),
			AnnFunding3d:  f3 * (8760.0 / 72.0),
			Prem24h:       prem24 / float64(cp),
			HasSpot:       true,
			SpotDailyQV:   spot24,
			IsMajor:       classicCarryMajors[a.Symbol],
			CurrentlyHeld: held,
		})
	}
	return SelectCashCarryLegs(cands, maxGrossPPM)
}

func rebalancePaperArm(
	arm *PaperArmState,
	tgtPerp map[string]float64,
	tgtSpot map[string]float64,
	prices map[string]float64,
	betas map[string]float64,
	futFilters map[string]ExchangeSymbolFilter,
	spotFilters map[string]ExchangeSymbolFilter,
	cfg PaperComparatorConfig,
) {
	// Strictly enforce HardMaxGross across combined perp + spot targets BEFORE trading!
	var gross float64
	for _, w := range tgtPerp {
		gross += math.Abs(w)
	}
	for _, w := range tgtSpot {
		gross += math.Abs(w)
	}
	if gross > arm.HardMaxGross && gross > 0 {
		sc := arm.HardMaxGross / gross
		for k, w := range tgtPerp {
			tgtPerp[k] = w * sc
		}
		for k, w := range tgtSpot {
			tgtSpot[k] = w * sc
		}
	}

	bufFrac := float64(cfg.BufferPPM) / 1_000_000.0
	perpFeeRate := cfg.CostPerSideBPS / 10000.0
	spotFeeRate := cfg.SpotCostPerSideBP / 10000.0

	rebalanceBook := func(book map[string]PaperPosition, targets map[string]float64, filters map[string]ExchangeSymbolFilter, feeRate float64, longOnly bool) {
		symSet := make(map[string]bool)
		for s := range book {
			symSet[s] = true
		}
		for s := range targets {
			symSet[s] = true
		}
		syms := make([]string, 0, len(symSet))
		for s := range symSet {
			syms = append(syms, s)
		}
		sort.Strings(syms)

		for _, sym := range syms {
			px := prices[sym]
			if px <= 0 {
				continue
			}
			tw := targets[sym]
			if longOnly && tw < 0 {
				tw = 0
			}
			curPos := book[sym]
			curUSD := curPos.Qty * px
			wantUSD := tw * arm.EquityUSD
			diffUSD := wantUSD - curUSD
			if math.Abs(diffUSD) < 1e-6 {
				continue
			}
			if tw != 0 && curPos.Qty != 0 && math.Abs(diffUSD)/math.Max(arm.EquityUSD, 1e-6) < bufFrac {
				continue
			}
			isReduce := (tw == 0) || (curUSD != 0 && math.Abs(wantUSD) < math.Abs(curUSD) && wantUSD*curUSD >= 0)

			// Full close (reduceOnly) is always allowed regardless of MIN_NOTIONAL.
			if tw == 0 && curPos.Qty != 0 {
				turn := math.Abs(curUSD)
				fee := turn * feeRate
				arm.EquityUSD = math.Max(1e-3, arm.EquityUSD-fee)
				arm.TotalFeesUSD += fee
				arm.TotalTurnoverUSD += turn
				arm.ExecutedOrders++
				delete(book, sym)
				continue
			}

			execQty := diffUSD / px
			if cfg.QuantizeOrders {
				f, ok := filters[sym]
				if !ok {
					f = ExchangeSymbolFilter{MinNotionalUSD: 5.0, MinQty: 0.001, StepSize: 0.001}
				}
				if f.StepSize <= 0 {
					f.StepSize = 0.001
				}
				if f.MinNotionalUSD <= 0 {
					f.MinNotionalUSD = 5.0
				}
				absQ := math.Floor(math.Abs(execQty)/f.StepSize) * f.StepSize
				if absQ < f.MinQty || absQ <= 0 {
					arm.LotStepRejects++
					continue
				}
				if !isReduce && absQ*px < f.MinNotionalUSD {
					arm.MinNotionalRejects++
					continue
				}
				execQty = math.Copysign(absQ, execQty)
			}

			turn := math.Abs(execQty * px)
			fee := turn * feeRate
			arm.EquityUSD = math.Max(1e-3, arm.EquityUSD-fee)
			arm.TotalFeesUSD += fee
			arm.TotalTurnoverUSD += turn
			arm.ExecutedOrders++

			newQty := curPos.Qty + execQty
			if math.Abs(newQty*px) < 1e-4 {
				delete(book, sym)
			} else {
				book[sym] = PaperPosition{
					Symbol:        sym,
					Qty:           newQty,
					LastMarkPrice: px,
					NotionalUSD:   newQty * px,
				}
			}
		}
	}

	rebalanceBook(arm.PerpPositions, tgtPerp, futFilters, perpFeeRate, false)
	if tgtSpot != nil || len(arm.SpotPositions) > 0 {
		rebalanceBook(arm.SpotPositions, tgtSpot, spotFilters, spotFeeRate, true)
	}

	// Recompute post-trade exposure telemetry.
	var grossUSD, netUSD, betaUSD float64
	for sym, pos := range arm.PerpPositions {
		grossUSD += math.Abs(pos.NotionalUSD)
		netUSD += pos.NotionalUSD
		betaUSD += pos.NotionalUSD * betas[sym]
	}
	for sym, pos := range arm.SpotPositions {
		grossUSD += math.Abs(pos.NotionalUSD)
		netUSD += pos.NotionalUSD
		betaUSD += pos.NotionalUSD * betas[sym]
	}
	eq := math.Max(arm.EquityUSD, 1e-3)
	arm.GrossLeverage = grossUSD / eq
	arm.NetDollarExposure = netUSD / eq
	arm.NetBTCBeta = betaUSD / eq
	arm.ActivePerpCount = len(arm.PerpPositions)
	arm.ActiveSpotCount = len(arm.SpotPositions)
}

func usdToMicro(v float64) int64 {
	if v <= 0 {
		return 1
	}
	return int64(math.Round(v * 1_000_000.0))
}

func armRealizedVolPPM(arm *PaperArmState, fallbackPPM int64) int64 {
	n := len(arm.DailyReturns)
	if n < 14 {
		return fallbackPPM
	}
	win := n
	if win > 45 {
		win = 45
	}
	sub := arm.DailyReturns[n-win:]
	var mean float64
	for _, r := range sub {
		mean += r
	}
	mean /= float64(len(sub))
	var vsum float64
	for _, r := range sub {
		d := r - mean
		vsum += d * d
	}
	sd := math.Sqrt(vsum/float64(len(sub)-1)) * math.Sqrt(365.0)
	if sd < 0.02 || math.IsNaN(sd) {
		return fallbackPPM
	}
	return int64(math.Round(sd * 1_000_000.0))
}

func computeRollingSharpe(daily []float64) float64 {
	if len(daily) < 5 {
		return 0
	}
	var mean float64
	for _, r := range daily {
		mean += r
	}
	mean /= float64(len(daily))
	var vsum float64
	for _, r := range daily {
		d := r - mean
		vsum += d * d
	}
	sd := math.Sqrt(vsum / float64(len(daily)-1))
	if sd <= 1e-12 {
		return 0
	}
	return (mean / sd) * math.Sqrt(365.0)
}

func round4(v float64) float64 {
	return math.Round(v*10000.0) / 10000.0
}
