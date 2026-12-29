package runtime

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"math/rand/v2"
	"slices"

	"tetik/internal/sim"
)

// PaperArm identifies one independent paper book in the locked forward
// comparison (Section 7 & 8):
//   - ArmMechanical: immediate mechanical baseline (A)
//   - ArmMechanicalDelayed: mechanical baseline with model-equivalent latency (A-delayed)
//   - ArmDeepSeek: mechanical candidates filtered by DeepSeek V4.1 Flash (B)
//   - ArmMuse: mechanical candidates filtered by Muse Ember 1.1 Max (C)
type PaperArm string

const (
	ArmMechanical        PaperArm = "A_mechanical"
	ArmMechanicalDelayed PaperArm = "A_mechanical_delayed"
	ArmDeepSeek          PaperArm = "B_deepseek"
	ArmMuse              PaperArm = "C_muse"
)

// ArmDecision records one arm's decision on a shared candidate.
type ArmDecision struct {
	Action           string   `json:"action"` // "approve", "reject", or "wait"
	ModelCostMicro   int64    `json:"model_cost_micro"`
	LatencyMS        int64    `json:"latency_ms"`
	ToolError        bool     `json:"tool_error,omitempty"`
	PredictedWinProb *float64 `json:"predicted_win_prob,omitempty"`
}

// ComparisonCandidate is one shared opportunity delivered simultaneously to all
// independent arms, along with the bars and funding needed for identical
// contract settlement.
type ComparisonCandidate struct {
	ID      string             `json:"id"`
	Symbol  string             `json:"symbol,omitempty"` // optional (defaults to BTCUSDT if empty)
	DayUTC  int64              `json:"day_utc"`
	Order   sim.Order          `json:"order"`
	Bars    []sim.Bar          `json:"bars"`
	Funding []sim.FundingEvent `json:"funding,omitempty"`
}

// ArmReport holds the full economic, operational, and risk metrics for one
// independent arm (Section 7 & 8).
type ArmReport struct {
	Arm                       PaperArm        `json:"arm"`
	InitialEquityMicro        int64           `json:"initial_equity_micro"`
	FinalEquityMicro          int64           `json:"final_equity_micro"`
	NetPnLMicro               int64           `json:"net_pnl_micro"`
	TotalFeesMicro            int64           `json:"total_fees_micro"`
	TotalModelCostMicro       int64           `json:"total_model_cost_micro"`
	CandidatesSeen            int             `json:"candidates_seen"`
	Approved                  int             `json:"approved"`
	Rejected                  int             `json:"rejected"`
	Filled                    int             `json:"filled"`
	FillRatePPM               int64           `json:"fill_rate_ppm"`
	FeeSharePPM               int64           `json:"fee_share_ppm"`
	DailyHaltBlocks           int             `json:"daily_halt_blocks"`
	OverlapSkips              int             `json:"overlap_skips"`
	InfeasibleCapitalSkips    int             `json:"infeasible_capital_skips"`
	RuinBreached              bool            `json:"ruin_breached"`
	MeanNetRPPM               int64           `json:"mean_net_r_ppm"`
	ProfitFactor              float64         `json:"profit_factor"`
	ProfitFactorInfinite      bool            `json:"profit_factor_infinite,omitempty"`
	MaxDrawdownPPM            int64           `json:"max_drawdown_ppm"`
	RecoveryDays              int             `json:"recovery_days"`
	ExpectedShortfall95RPPM   int64           `json:"expected_shortfall_95_r_ppm"`
	GeometricGrowthLog        float64         `json:"geometric_growth_log"`
	GeometricGrowthRuined     bool            `json:"geometric_growth_ruined,omitempty"`
	TailCaptureGE4RPPM        int64           `json:"tail_capture_ge_4r_ppm"`
	OpportunityCostMicro      int64           `json:"opportunity_cost_micro"`
	CostPerDecisionMicro      int64           `json:"cost_per_decision_micro"`
	LatencyP95MS              int64           `json:"latency_p95_ms"`
	ToolErrorRatePPM          int64           `json:"tool_error_rate_ppm"`
	BrierScore                float64         `json:"brier_score"`
	HasBrierScore             bool            `json:"has_brier_score"`
	IncrementalNetVsAMicro    int64           `json:"incremental_net_vs_a_micro"`
	IncrementalDailyCILow     float64         `json:"incremental_daily_ci_low"`
	IncrementalDailyCIHigh    float64         `json:"incremental_daily_ci_high"`
	AdjustedAlpha             float64         `json:"adjusted_alpha"`
	IncrementalDailyAdjCILow  float64         `json:"incremental_daily_adj_ci_low"`
	IncrementalDailyAdjCIHigh float64         `json:"incremental_daily_adj_ci_high"`
	BeatsBaselineAdjusted     bool            `json:"beats_baseline_adjusted"`
	DailyNetDeltas            map[int64]int64 `json:"daily_net_deltas"`
}

// MarshalJSON encodes ArmReport safely even when ProfitFactor is +Inf (zero
// losing trades) or GeometricGrowthLog is -Inf (non-positive final equity),
// replacing non-finite IEEE floats with JSON null and setting the explicit
// boolean indicator fields.
func (r ArmReport) MarshalJSON() ([]byte, error) {
	type alias ArmReport
	type wire struct {
		alias
		ProfitFactor       *float64 `json:"profit_factor"`
		GeometricGrowthLog *float64 `json:"geometric_growth_log"`
	}
	w := wire{alias: alias(r)}
	if !math.IsNaN(r.ProfitFactor) && !math.IsInf(r.ProfitFactor, 0) {
		v := r.ProfitFactor
		w.ProfitFactor = &v
	} else if math.IsInf(r.ProfitFactor, 1) {
		w.ProfitFactorInfinite = true
	}
	if !math.IsNaN(r.GeometricGrowthLog) && !math.IsInf(r.GeometricGrowthLog, 0) {
		v := r.GeometricGrowthLog
		w.GeometricGrowthLog = &v
	} else if math.IsInf(r.GeometricGrowthLog, -1) {
		w.GeometricGrowthRuined = true
	}
	return json.Marshal(w)
}

// ABComparisonConfig configures the independent books, capital feasibility
// floor, daily risk locks, and multiple-comparison bootstrap testing.
type ABComparisonConfig struct {
	InitialEquityMicro       int64        `json:"initial_equity_micro"`
	MinExecutableEquityMicro int64        `json:"min_executable_equity_micro,omitempty"` // ruin floor below min-lot feasibility
	DailyLossLimitPPM        int64        `json:"daily_loss_limit_ppm"`                  // e.g. 120_000 = 12% daily lock per arm
	Contract                 sim.Contract `json:"contract"`
	BootstrapBlockDays       int          `json:"bootstrap_block_days"`
	BootstrapSamples         int          `json:"bootstrap_samples"`
	BootstrapSeed            uint64       `json:"bootstrap_seed"`
	TotalComparisons         int          `json:"total_comparisons,omitempty"` // Bonferroni family size (defaults to non-baseline arms)
}

// StressConfig defines Section 7/8 adversarial stress perturbations:
// 2x slippage, taker fees on targets, adverse funding, and correlated BTC-shock
// stress against altcoins.
type StressConfig struct {
	SlippageMultiplier    uint32 `json:"slippage_multiplier"`      // default 2 (2x entry & stop slippage)
	TakerOnTarget         bool   `json:"taker_on_target"`          // if true, forces Contract.TargetMaker = false
	AdverseFundingAddE8   int64  `json:"adverse_funding_add_e8"`   // extra adverse funding rate per event (e.g. 20_000 = +0.02%)
	CorrelatedBTCShockBPS int64  `json:"correlated_btc_shock_bps"` // adverse shock applied to altcoins (e.g. 500 = 5%)
	ApplyShockToAll       bool   `json:"apply_shock_to_all"`       // if true, also applies shock when Symbol is empty or BTCUSDT
}

// DefaultStressConfig returns the Section 7 stress envelope.
func DefaultStressConfig() StressConfig {
	return StressConfig{
		SlippageMultiplier:    2,
		TakerOnTarget:         true,
		AdverseFundingAddE8:   20_000, // 0.02% adverse funding
		CorrelatedBTCShockBPS: 500,    // 5% adverse correlated shock on altcoins
	}
}

// ComparePaperArms runs the locked A / A-delayed / B / C comparison on the
// exact same candidate stream with independent equity, ruin/feasibility stops,
// non-overlapping position locks, daily loss locks, shadow opportunity-cost
// accounting (without double-counting overlapping rejected positions), and
// multi-day block-bootstrap 95% + multiple-comparison adjusted CIs vs Arm A.
func ComparePaperArms(candidates []ComparisonCandidate, decisions map[PaperArm][]ArmDecision, cfg ABComparisonConfig) (map[PaperArm]ArmReport, error) {
	if cfg.InitialEquityMicro <= 0 {
		return nil, errors.New("initial equity must be positive")
	}
	if cfg.DailyLossLimitPPM <= 0 {
		cfg.DailyLossLimitPPM = 120_000
	}
	if cfg.BootstrapBlockDays <= 0 {
		cfg.BootstrapBlockDays = 3
	}
	if cfg.BootstrapSamples <= 0 {
		cfg.BootstrapSamples = 500
	}
	if cfg.BootstrapSeed == 0 {
		cfg.BootstrapSeed = 42
	}

	arms := []PaperArm{ArmMechanical, ArmMechanicalDelayed, ArmDeepSeek, ArmMuse}
	reports := make(map[PaperArm]ArmReport, len(arms))

	var allDays []int64
	daySeen := map[int64]bool{}
	for _, c := range candidates {
		if !daySeen[c.DayUTC] {
			daySeen[c.DayUTC] = true
			allDays = append(allDays, c.DayUTC)
		}
	}
	slices.Sort(allDays)

	nonBaseCount := 0
	for _, arm := range arms {
		decs, ok := decisions[arm]
		if !ok {
			continue
		}
		if len(decs) != len(candidates) {
			return nil, errors.New("decision count must match candidate count for every arm")
		}
		for _, d := range decs {
			if d.PredictedWinProb != nil {
				p := *d.PredictedWinProb
				if math.IsNaN(p) || math.IsInf(p, 0) || p < 0 || p > 1 {
					return nil, errors.New("predicted_win_prob must be finite and in [0, 1]")
				}
			}
		}
		if arm != ArmMechanical {
			nonBaseCount++
		}
		reports[arm] = simulateArmBook(arm, candidates, decs, cfg, allDays)
	}

	comparisons := cfg.TotalComparisons
	if comparisons <= 0 {
		comparisons = max(1, nonBaseCount)
	}
	adjAlpha := 0.05 / float64(comparisons)

	base, hasBase := reports[ArmMechanical]
	if hasBase {
		for arm, rep := range reports {
			rep.IncrementalNetVsAMicro = rep.NetPnLMicro - base.NetPnLMicro
			rep.AdjustedAlpha = adjAlpha
			if arm != ArmMechanical && len(allDays) > 0 {
				diffs := make([]float64, len(allDays))
				for i, d := range allDays {
					diffs[i] = float64(rep.DailyNetDeltas[d] - base.DailyNetDeltas[d])
				}
				lo, hi := blockBootstrapCI(diffs, cfg.BootstrapBlockDays, cfg.BootstrapSamples, cfg.BootstrapSeed, 0.05)
				rep.IncrementalDailyCILow = lo
				rep.IncrementalDailyCIHigh = hi
				adjLo, adjHi := blockBootstrapCI(diffs, cfg.BootstrapBlockDays, cfg.BootstrapSamples, cfg.BootstrapSeed, adjAlpha)
				rep.IncrementalDailyAdjCILow = adjLo
				rep.IncrementalDailyAdjCIHigh = adjHi
				rep.BeatsBaselineAdjusted = rep.NetPnLMicro > 0 && rep.IncrementalNetVsAMicro > 0 && adjLo > 0 && !rep.RuinBreached
			}
			reports[arm] = rep
		}
	}
	return reports, nil
}

// StressComparePaperArms re-evaluates all arms under Section 7 adversarial
// conditions (2x slippage, taker fees on targets, adverse funding, and
// correlated BTC shock on altcoin exposure).
func StressComparePaperArms(candidates []ComparisonCandidate, decisions map[PaperArm][]ArmDecision, cfg ABComparisonConfig, stress StressConfig) (map[PaperArm]ArmReport, error) {
	mult := stress.SlippageMultiplier
	if mult == 0 {
		mult = 2
	}
	stressedCfg := cfg
	stressedCfg.Contract.EntrySlippageBPS = mulCapUint32(stressedCfg.Contract.EntrySlippageBPS, mult, 10_000)
	stressedCfg.Contract.StopSlippageBPS = mulCapUint32(stressedCfg.Contract.StopSlippageBPS, mult, 10_000)
	if stress.TakerOnTarget {
		stressedCfg.Contract.TargetMaker = false
	}

	stressedCands := make([]ComparisonCandidate, len(candidates))
	for i, c := range candidates {
		sc := c
		sc.Bars = slices.Clone(c.Bars)
		sc.Funding = slices.Clone(c.Funding)

		// Probe the unstressed fill/exit window so adverse shocks never fabricate
		// phantom passive fills on unfilled orders and synthetic adverse funding
		// lands inside the actual filled window (FillMS, ExitMS].
		probeOut, probeErr := sim.SimulateTrade(c.Order, c.Bars, c.Funding, stressedCfg.Contract)

		// Apply correlated adverse shock to altcoins (or all symbols when requested)
		// starting at the filled bar, preserving OHLC invariants.
		isAlt := c.Symbol != "" && c.Symbol != "BTCUSDT"
		if stress.CorrelatedBTCShockBPS > 0 && (isAlt || stress.ApplyShockToAll) && probeErr == nil && probeOut.Filled && probeOut.FillBarIndex >= 0 {
			shockBPS := stress.CorrelatedBTCShockBPS
			for j := probeOut.FillBarIndex; j < len(sc.Bars); j++ {
				if c.Order.Side == sim.Long {
					sc.Bars[j].Low = shockPriceDown(sc.Bars[j].Low, shockBPS)
					sc.Bars[j].Close = shockPriceDown(sc.Bars[j].Close, shockBPS)
					if sc.Bars[j].Close < sc.Bars[j].Low {
						sc.Bars[j].Low = sc.Bars[j].Close
					}
					if sc.Bars[j].Open < sc.Bars[j].Low {
						sc.Bars[j].Low = sc.Bars[j].Open
					}
					if sc.Bars[j].Close > sc.Bars[j].High {
						sc.Bars[j].High = sc.Bars[j].Close
					}
				} else {
					sc.Bars[j].High = shockPriceUp(sc.Bars[j].High, shockBPS)
					sc.Bars[j].Close = shockPriceUp(sc.Bars[j].Close, shockBPS)
					if sc.Bars[j].Close > sc.Bars[j].High {
						sc.Bars[j].High = sc.Bars[j].Close
					}
					if sc.Bars[j].Open > sc.Bars[j].High {
						sc.Bars[j].High = sc.Bars[j].Open
					}
					if sc.Bars[j].Close < sc.Bars[j].Low {
						sc.Bars[j].Low = sc.Bars[j].Close
					}
				}
			}
		}

		// Apply adverse funding perturbation (positive hurts Long, negative hurts Short).
		if stress.AdverseFundingAddE8 > 0 {
			delta := stress.AdverseFundingAddE8
			if c.Order.Side == sim.Short {
				delta = -delta
			}
			if len(sc.Funding) > 0 {
				for j := range sc.Funding {
					sc.Funding[j].RateE8 += delta
				}
			} else if len(sc.Bars) > 0 {
				// Re-probe after shock so synthetic adverse funding falls strictly inside
				// (FillMS, ExitMS] even for passive limit orders filling after bar 0.
				atMS := sc.Bars[0].CloseMS
				if postOut, err := sim.SimulateTrade(sc.Order, sc.Bars, nil, stressedCfg.Contract); err == nil && postOut.Filled && postOut.ExitMS > postOut.FillMS {
					atMS = postOut.ExitMS
				} else if atMS <= sc.Bars[0].OpenMS {
					atMS = sc.Bars[0].OpenMS + 1
				}
				sc.Funding = []sim.FundingEvent{{AtMS: atMS, RateE8: delta}}
			}
		}
		stressedCands[i] = sc
	}
	return ComparePaperArms(stressedCands, decisions, stressedCfg)
}

func mulCapUint32(a, b, capVal uint32) uint32 {
	p := uint64(a) * uint64(b)
	if p > uint64(capVal) {
		return capVal
	}
	return uint32(p)
}

func shockPriceDown(price, bps int64) int64 {
	if price <= 1 || bps <= 0 {
		return price
	}
	if bps >= 10_000 {
		return 1
	}
	n := new(big.Int).Mul(big.NewInt(price), big.NewInt(10_000-bps))
	n.Quo(n, big.NewInt(10_000))
	if n.Sign() <= 0 {
		return 1
	}
	return n.Int64()
}

func shockPriceUp(price, bps int64) int64 {
	if price <= 0 || bps <= 0 {
		return price
	}
	n := new(big.Int).Mul(big.NewInt(price), big.NewInt(10_000+bps))
	n.Add(n, big.NewInt(9_999))
	n.Quo(n, big.NewInt(10_000))
	if !n.IsInt64() {
		return math.MaxInt64
	}
	return n.Int64()
}

func simulateArmBook(arm PaperArm, candidates []ComparisonCandidate, decs []ArmDecision, cfg ABComparisonConfig, allDays []int64) ArmReport {
	rep := ArmReport{
		Arm:                arm,
		InitialEquityMicro: cfg.InitialEquityMicro,
		DailyNetDeltas:     make(map[int64]int64),
	}

	equity := cfg.InitialEquityMicro
	peak := equity
	var maxDDPPM int64
	var busyUntilMS int64
	var shadowBusyUntilMS int64
	currentDay := int64(-1)
	dayStartEquity := equity
	dayLocked := false

	grossWin := new(big.Int)
	grossLoss := new(big.Int)
	grossAbsTotal := new(big.Int)
	var tradeRs []int64
	var latencies []int64
	var toolErrors int64
	tailSumPPM := new(big.Int)
	var tailN int64
	var brierSum float64
	var brierN int

	ruinFloor := cfg.MinExecutableEquityMicro
	isRuined := func(eq int64) bool {
		if ruinFloor > 0 {
			return eq < ruinFloor
		}
		return eq <= 0
	}

	for i, cand := range candidates {
		dec := decs[i]
		rep.CandidatesSeen++
		latencies = append(latencies, max(dec.LatencyMS, 0))
		if dec.ToolError {
			toolErrors++
		}

		if cand.DayUTC != currentDay {
			currentDay = cand.DayUTC
			dayStartEquity = equity
			dayLocked = false
		}
		// Charge model/data cost immediately (even if order never fills or is rejected).
		if dec.ModelCostMicro > 0 {
			equity -= dec.ModelCostMicro
			rep.TotalModelCostMicro += dec.ModelCostMicro
			rep.DailyNetDeltas[cand.DayUTC] -= dec.ModelCostMicro
			if !dayLocked && dailyLossReached(dayStartEquity, equity, cfg.DailyLossLimitPPM) {
				dayLocked = true
			}
			if isRuined(equity) {
				rep.RuinBreached = true
			}
		}

		// Shift signal start by decision latency for realistic delayed execution.
		ord := cand.Order
		if dec.LatencyMS > 0 {
			ord.SignalMS += dec.LatencyMS
		}

		if dec.Action != "approve" {
			rep.Rejected++
			// Track realistic shadow opportunity cost without double-counting overlapping
			// trades or charging the model for trades the daily loss lock or ruin floor would have blocked.
			if !dayLocked && !rep.RuinBreached && cand.Order.SignalMS >= max(busyUntilMS, shadowBusyUntilMS) {
				if out, err := sim.SimulateTrade(cand.Order, cand.Bars, cand.Funding, cfg.Contract); err == nil && out.Filled && out.ExitReason != sim.ExitNoData {
					shadowBusyUntilMS = out.ExitMS
					rep.OpportunityCostMicro += out.NetPnLMicroUSDT
				}
			}
			updateDrawdown(&peak, &maxDDPPM, equity)
			continue
		}

		rep.Approved++
		if rep.RuinBreached || isRuined(equity) {
			rep.RuinBreached = true
			rep.InfeasibleCapitalSkips++
			updateDrawdown(&peak, &maxDDPPM, equity)
			continue
		}
		if dayLocked {
			rep.DailyHaltBlocks++
			updateDrawdown(&peak, &maxDDPPM, equity)
			continue
		}
		if ord.SignalMS < busyUntilMS {
			rep.OverlapSkips++
			updateDrawdown(&peak, &maxDDPPM, equity)
			continue
		}

		out, err := sim.SimulateTrade(ord, cand.Bars, cand.Funding, cfg.Contract)
		if err != nil || !out.Filled || out.ExitReason == sim.ExitNoData {
			updateDrawdown(&peak, &maxDDPPM, equity)
			continue
		}

		rep.Filled++
		busyUntilMS = out.ExitMS
		equity += out.NetPnLMicroUSDT
		rep.TotalFeesMicro += out.FeesMicroUSDT
		rep.DailyNetDeltas[cand.DayUTC] += out.NetPnLMicroUSDT
		tradeRs = append(tradeRs, out.NetRPPM)

		if out.GrossPnLMicroUSDT >= 0 {
			grossAbsTotal.Add(grossAbsTotal, big.NewInt(out.GrossPnLMicroUSDT))
		} else {
			grossAbsTotal.Sub(grossAbsTotal, big.NewInt(out.GrossPnLMicroUSDT))
		}
		if out.NetPnLMicroUSDT > 0 {
			grossWin.Add(grossWin, big.NewInt(out.NetPnLMicroUSDT))
		} else {
			grossLoss.Sub(grossLoss, big.NewInt(out.NetPnLMicroUSDT))
		}
		if out.PostExitMFERPPM >= 4_000_000 {
			tailN++
			if out.NetRPPM > 0 {
				num := new(big.Int).Mul(big.NewInt(out.NetRPPM), big.NewInt(1_000_000))
				num.Quo(num, big.NewInt(out.PostExitMFERPPM))
				tailSumPPM.Add(tailSumPPM, num)
			}
		}
		if dec.PredictedWinProb != nil {
			y := 0.0
			if out.NetPnLMicroUSDT > 0 {
				y = 1.0
			}
			d := *dec.PredictedWinProb - y
			brierSum += d * d
			brierN++
		}

		updateDrawdown(&peak, &maxDDPPM, equity)
		if isRuined(equity) {
			rep.RuinBreached = true
		}
		if dailyLossReached(dayStartEquity, equity, cfg.DailyLossLimitPPM) {
			dayLocked = true
		}
	}

	rep.FinalEquityMicro = equity
	rep.NetPnLMicro = equity - cfg.InitialEquityMicro
	rep.MaxDrawdownPPM = maxDDPPM
	rep.RecoveryDays = computeRecoveryDays(cfg.InitialEquityMicro, allDays, rep.DailyNetDeltas)
	if rep.CandidatesSeen > 0 {
		rep.CostPerDecisionMicro = rep.TotalModelCostMicro / int64(rep.CandidatesSeen)
		rep.ToolErrorRatePPM = bigRatioPPM(toolErrors, int64(rep.CandidatesSeen))
	}
	if rep.Approved > 0 {
		rep.FillRatePPM = bigRatioPPM(int64(rep.Filled), int64(rep.Approved))
	}
	if grossAbsTotal.Sign() > 0 {
		v := new(big.Int).Mul(big.NewInt(rep.TotalFeesMicro), big.NewInt(1_000_000))
		v.Quo(v, grossAbsTotal)
		if v.IsInt64() {
			rep.FeeSharePPM = v.Int64()
		} else {
			rep.FeeSharePPM = math.MaxInt64
		}
	}
	if len(latencies) > 0 {
		slices.Sort(latencies)
		idx := int(math.Ceil(0.95*float64(len(latencies)))) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(latencies) {
			idx = len(latencies) - 1
		}
		rep.LatencyP95MS = latencies[idx]
	}
	if equity > 0 && cfg.InitialEquityMicro > 0 {
		rep.GeometricGrowthLog = math.Log(float64(equity) / float64(cfg.InitialEquityMicro))
	} else {
		rep.GeometricGrowthLog = math.Inf(-1)
		rep.GeometricGrowthRuined = true
	}
	if grossLoss.Sign() > 0 {
		wf, _ := new(big.Float).SetInt(grossWin).Float64()
		lf, _ := new(big.Float).SetInt(grossLoss).Float64()
		rep.ProfitFactor = wf / lf
	} else if grossWin.Sign() > 0 {
		rep.ProfitFactor = math.Inf(1)
		rep.ProfitFactorInfinite = true
	}
	if len(tradeRs) > 0 {
		rSum := new(big.Int)
		for _, r := range tradeRs {
			rSum.Add(rSum, big.NewInt(r))
		}
		rep.MeanNetRPPM = bigClampInt64(new(big.Int).Quo(rSum, big.NewInt(int64(len(tradeRs)))))
		sorted := slices.Clone(tradeRs)
		slices.Sort(sorted)
		esN := max(1, len(sorted)/20)
		esSum := new(big.Int)
		for i := 0; i < esN; i++ {
			esSum.Add(esSum, big.NewInt(sorted[i]))
		}
		rep.ExpectedShortfall95RPPM = bigClampInt64(new(big.Int).Quo(esSum, big.NewInt(int64(esN))))
	}
	if tailN > 0 {
		rep.TailCaptureGE4RPPM = bigClampInt64(new(big.Int).Quo(tailSumPPM, big.NewInt(tailN)))
	}
	if brierN > 0 {
		rep.BrierScore = brierSum / float64(brierN)
		rep.HasBrierScore = true
	}
	return rep
}

func bigRatioPPM(num, den int64) int64 {
	if den <= 0 {
		return 0
	}
	v := new(big.Int).Mul(big.NewInt(num), big.NewInt(1_000_000))
	v.Quo(v, big.NewInt(den))
	if !v.IsInt64() {
		return math.MaxInt64
	}
	return v.Int64()
}

func bigClampInt64(v *big.Int) int64 {
	if v.IsInt64() {
		return v.Int64()
	}
	if v.Sign() < 0 {
		return math.MinInt64
	}
	return math.MaxInt64
}

func computeRecoveryDays(startEquity int64, days []int64, deltas map[int64]int64) int {
	if len(days) == 0 {
		return 0
	}
	eq := startEquity
	peak := startEquity
	// Prior to days[0], equity stood at startEquity (day days[0]-1), so an
	// unrecovered drawdown occurring on days[0] properly counts as 1 day.
	peakDay := days[0] - 1
	inDrawdown := false
	maxRecovery := 0
	for _, d := range days {
		eq += deltas[d]
		if eq >= peak {
			if inDrawdown {
				if span := int(d - peakDay); span > maxRecovery {
					maxRecovery = span
				}
				inDrawdown = false
			}
			peak = eq
			peakDay = d
		} else {
			if !inDrawdown {
				inDrawdown = true
			}
			if span := int(d - peakDay); span > maxRecovery {
				maxRecovery = span
			}
		}
	}
	return maxRecovery
}

func dailyLossReached(dayStart, equity, limitPPM int64) bool {
	if dayStart <= 0 || equity >= dayStart {
		return false
	}
	loss := new(big.Int).Sub(big.NewInt(dayStart), big.NewInt(equity))
	loss.Mul(loss, big.NewInt(1_000_000))
	thresh := new(big.Int).Mul(big.NewInt(dayStart), big.NewInt(limitPPM))
	return loss.Cmp(thresh) >= 0
}

func updateDrawdown(peak, maxDDPPM *int64, equity int64) {
	if equity > *peak {
		*peak = equity
		return
	}
	if *peak <= 0 {
		return
	}
	num := new(big.Int).Sub(big.NewInt(*peak), big.NewInt(equity))
	num.Mul(num, big.NewInt(1_000_000))
	num.Quo(num, big.NewInt(*peak))
	dd := int64(math.MaxInt64)
	if num.IsInt64() {
		dd = num.Int64()
	}
	if dd > *maxDDPPM {
		*maxDDPPM = dd
	}
}

// blockBootstrapCI computes a deterministic circular multi-day block-bootstrap
// (1 - alpha) confidence interval for the mean daily incremental PnL.
func blockBootstrapCI(daily []float64, blockLen, samples int, seed uint64, alpha float64) (lo, hi float64) {
	n := len(daily)
	if n == 0 {
		return 0, 0
	}
	if blockLen > n {
		blockLen = n
	}
	if alpha <= 0 || alpha >= 1 {
		alpha = 0.05
	}
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	means := make([]float64, samples)
	for s := 0; s < samples; s++ {
		var sum float64
		taken := 0
		for taken < n {
			start := rng.IntN(n)
			for k := 0; k < blockLen && taken < n; k++ {
				sum += daily[(start+k)%n]
				taken++
			}
		}
		means[s] = sum / float64(n)
	}
	slices.Sort(means)
	loIdx := int(math.Floor((alpha / 2.0) * float64(samples-1)))
	hiIdx := int(math.Ceil((1.0 - alpha/2.0) * float64(samples-1)))
	if loIdx < 0 {
		loIdx = 0
	}
	if hiIdx >= samples {
		hiIdx = samples - 1
	}
	return means[loIdx], means[hiIdx]
}
