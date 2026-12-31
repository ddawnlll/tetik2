// Package arena executes strictly causal, event-driven head-to-head $100.00 USDT
// comparisons across algorithmic baselines, the online Dynamic Mathematical MoE,
// DeepSeek V4.1 Flash autonomous trader, Muse Ember 1.1 Max autonomous trader,
// and the Hierarchical DeepSeek+Muse AI Council under identical exchange physics.
package arena

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"time"

	"tetik/internal/aitrader"
	"tetik/internal/experts"
	"tetik/internal/llm"
	"tetik/internal/memory"
	"tetik/internal/moe"
)

// Arm IDs compared side by side on independent $100.00 USDT portfolios.
const (
	ArmAlgoOptSlow   = "algo_optslow_baseline"
	ArmDynamicMath   = "dynamic_math_moe"
	ArmDeepSeekAI    = "ai_deepseek_manager"
	ArmMuseAI        = "ai_muse_manager"
	ArmHybridCouncil = "ai_hybrid_council"
)

// Config configures shared physics, risk invariants, and LLM wake triggers.
type Config struct {
	TopK                      int     `json:"top_k"`
	StartUSD                  float64 `json:"start_usd"`
	HardMaxGross              float64 `json:"hard_max_gross"`
	TargetAnnVol              float64 `json:"target_ann_vol"`
	DefaultStopLossPct        float64 `json:"default_stop_loss_pct"`
	StopSlippageBPS           float64 `json:"stop_slippage_bps"`
	DailyLossHaltPct          float64 `json:"daily_loss_halt_pct"`
	HardMaxDDHaltPct          float64 `json:"hard_max_dd_halt_pct"`
	MaintMarginRate           float64 `json:"maint_margin_rate"`
	LiqFeeRate                float64 `json:"liq_fee_rate"`
	UseMakerMode              bool    `json:"use_maker_mode"`
	MakerFeeBPS               float64 `json:"maker_fee_bps"`
	ScheduledWakeHours        int     `json:"scheduled_wake_hours"` // default 168h (7d) in replay, 24h in live paper
	StepHours                 int     `json:"step_hours"`           // default 24h for daily rebalance
	UseLLM                    bool    `json:"use_llm"`              // explicit toggle: true = REAL API calls!
	EnableDeepSeek            bool    `json:"enable_deepseek"`
	EnableMuse                bool    `json:"enable_muse"`
	EnableCouncil             bool    `json:"enable_council"`
	DeepSeekCouncilEscalation bool    `json:"deepseek_council_escalation,omitempty"` // hybrid Muse escalation on event reviews (ai-paper only)
	MaxLLMWakesPerArm         int     `json:"max_llm_wakes_per_arm"`                 // safety cap on real API wakes
	MaxLLMBudgetUSDPerArm     float64 `json:"max_llm_budget_usd_per_arm,omitempty"`  // explicit USD ceiling (list or cash cost) per AI arm
	CouncilSpineMath          bool    `json:"council_spine_math"`                    // Council uses DynamicMathMoE between wakes
}

// DefaultConfig returns realistic, risk-bounded $100.00 USDT arena settings.
func DefaultConfig() Config {
	return Config{
		StartUSD:           100.0,
		HardMaxGross:       2.4,
		TargetAnnVol:       0.22,
		DefaultStopLossPct: 0.20,
		StopSlippageBPS:    15.0,
		DailyLossHaltPct:   0.12,
		HardMaxDDHaltPct:   0.22,
		MaintMarginRate:    0.01,
		LiqFeeRate:         0.005,
		UseMakerMode:       false,
		MakerFeeBPS:        2.0,
		ScheduledWakeHours: 168, // weekly strategic review
		StepHours:          24,
		UseLLM:             false,
		EnableDeepSeek:     true,
		EnableMuse:         true,
		EnableCouncil:      true,
		MaxLLMWakesPerArm:  20,
		CouncilSpineMath:   true,
	}
}

// ArmState tracks research USD accounting, dual gross/net-of-LLM equity, active
// AI decision state, positions, and wakeup history for one independent $100 arm.
type ArmState struct {
	BudgetExhausted     bool                            `json:"wake_budget_exhausted,omitempty"`
	ArmID               string                          `json:"arm_id"`
	Kind                string                          `json:"kind"` // "deterministic" | "real_llm"
	Description         string                          `json:"description"`
	EquityUSD           float64                         `json:"equity_usd"`              // NET after ALL fees, funding, AND real LLM bills!
	EquityGrossOfLLMUSD float64                         `json:"equity_gross_of_llm_usd"` // PURE trading equity BEFORE LLM token deduction!
	StartUSD            float64                         `json:"start_usd"`
	PeakEquityUSD       float64                         `json:"peak_equity_usd"`
	MinEquityUSD        float64                         `json:"min_equity_usd"`
	MaxDDPct            float64                         `json:"max_dd_pct"`
	MaxDDUSD            float64                         `json:"max_dd_usd"`
	DayOpenEquityUSD    float64                         `json:"day_open_equity_usd"`
	CurrentDayUTC       string                          `json:"current_day_utc"`
	HardHalted          bool                            `json:"hard_halted"`
	Stops               map[string]float64              `json:"stops"`
	BlockedMS           int64                           `json:"blocked_ms"`
	LLMListUSD          float64                         `json:"llm_list_usd"`
	DailyLossHalted     bool                            `json:"daily_loss_halted"`
	Liquidated          bool                            `json:"liquidated"`
	LiquidationEvents   int                             `json:"liquidation_events"`
	StopOutsCount       int                             `json:"stop_outs_count"`
	MinNotionalRejects  int                             `json:"min_notional_rejects"`
	LotStepRejects      int                             `json:"lot_step_rejects"`
	ExecutedOrders      int                             `json:"executed_orders"`
	GrossPricePnLUSD    float64                         `json:"gross_price_pnl_usd"`
	FundingNetUSD       float64                         `json:"funding_net_usd"`
	FeesAndSlipUSD      float64                         `json:"fees_and_slip_usd"`
	LLMCostUSD          float64                         `json:"llm_cost_usd"`
	LLMAllowanceUSD     float64                         `json:"llm_allowance_usd"`
	LLMCalls            int                             `json:"llm_calls"`
	LLMFallbacks        int                             `json:"llm_fallbacks"`
	WakeEvents          int                             `json:"wake_events"`
	CashSteps           int                             `json:"cash_steps"`
	TotalSteps          int                             `json:"total_steps"`
	GrossLeverage       float64                         `json:"gross_leverage"`
	NetBTCBeta          float64                         `json:"net_btc_beta"`
	ActivePositions     int                             `json:"active_positions"`
	LastRegime          string                          `json:"last_regime"`
	LastWakeMS          int64                           `json:"last_wake_ms"`
	NextWakeMS          int64                           `json:"next_wake_ms"`
	OpenEpisodeID       int64                           `json:"open_episode_id"`
	CurrentDecision     aitrader.Decision               `json:"current_decision"`
	Positions           map[string]moe.Micro100Position `json:"positions"`
	DailyReturns        []float64                       `json:"daily_returns,omitempty"`
	EquityCurve         []EquityPoint                   `json:"equity_curve,omitempty"`
	WeightHistory       []WeightPoint                   `json:"weight_history,omitempty"`
	TradeHistory        []TradeEvent                    `json:"trade_history,omitempty"`
	TurnLogs            []aitrader.TurnResult           `json:"turn_logs,omitempty"`
	RollingSharpe       float64                         `json:"rolling_sharpe"`
}

// TradeEvent records one realized paper execution for audit and dashboard display.
type TradeEvent struct {
	AsOfMS  int64   `json:"as_of_ms"`
	DateUTC string  `json:"date_utc"`
	Symbol  string  `json:"symbol"`
	Side    string  `json:"side"`   // "buy" | "sell"
	Reason  string  `json:"reason"` // "rebalance" | "exit" | "stop" | "liquidation" | "risk_unwind"
	Qty     float64 `json:"qty"`
	Price   float64 `json:"price"`
	FeeUSD  float64 `json:"fee_usd"`
	PnLUSD  float64 `json:"pnl_usd"`
}

// WeightPoint records an arm's expert allocation mix over time.
type WeightPoint struct {
	AsOfMS  int64              `json:"as_of_ms"`
	DateUTC string             `json:"date_utc"`
	Regime  string             `json:"regime"`
	CashPct float64            `json:"cash_pct"`
	Weights map[string]float64 `json:"weights"`
}

// EquityPoint records one timestamped equity observation for plotting.
type EquityPoint struct {
	AsOfMS      int64   `json:"as_of_ms"`
	DateUTC     string  `json:"date_utc"`
	NetUSD      float64 `json:"net_usd"`
	GrossLLMUSD float64 `json:"gross_llm_usd"`
	CashPct     float64 `json:"cash_pct"`
	Regime      string  `json:"regime"`
}

// ArmSummary provides a clean side-by-side comparison line.
type ArmSummary struct {
	DecisionState   string  `json:"decision_state,omitempty"`
	DailyLossHalted bool    `json:"daily_loss_halted"`
	HardHalted      bool    `json:"hard_halted"`
	LLMListUSD      float64 `json:"llm_list_usd"`
	NextWakeMS      int64   `json:"next_wake_ms"`

	ArmID               string  `json:"arm_id"`
	Kind                string  `json:"kind"`
	RealLLMUsed         bool    `json:"real_llm_used"`
	StartUSD            float64 `json:"start_usd"`
	EndNetUSD           float64 `json:"end_net_usd"`
	EndGrossOfLLMUSD    float64 `json:"end_gross_of_llm_usd"`
	TotalNetRetPct      float64 `json:"total_net_ret_pct"`
	TotalGrossLLMRetPct float64 `json:"total_gross_llm_ret_pct"`
	DecisionAlphaVsAlgo float64 `json:"decision_alpha_vs_algo_usd"`
	Sharpe              float64 `json:"sharpe"`
	MaxDDPct            float64 `json:"max_dd_pct"`
	MaxDDUSD            float64 `json:"max_dd_usd"`
	MinEquityUSD        float64 `json:"min_equity_usd"`
	TimeInCashPct       float64 `json:"time_in_cash_pct"`
	AvgPositions        int     `json:"active_positions"`
	StopOuts            int     `json:"stop_outs"`
	Liquidations        int     `json:"liquidations"`
	MinNotionalRejects  int     `json:"min_notional_rejects"`
	GrossPricePnLUSD    float64 `json:"gross_price_pnl_usd"`
	FundingNetUSD       float64 `json:"funding_net_usd"`
	FeesAndSlipUSD      float64 `json:"fees_and_slip_usd"`
	LLMCostUSD          float64 `json:"llm_cost_usd"`
	LLMAllowanceUSD     float64 `json:"llm_allowance_usd"`
	LLMCalls            int     `json:"llm_calls"`
	LLMFallbacks        int     `json:"llm_fallbacks"`
	WakeEvents          int     `json:"wake_events"`
}

// Arena holds all independent $100 arms, the shared Expert Registry, optional
// real LLM client, and persistent AI Memory store.
type Arena struct {
	Audit          map[string]BookAudit     `json:"book_audit"`
	Config         Config                   `json:"config"`
	ExchangeWrites int                      `json:"exchange_writes"` // ALWAYS 0
	StepsCompleted int                      `json:"steps_completed"`
	LastAsOfMS     int64                    `json:"last_as_of_ms"`
	LastRegime     string                   `json:"last_regime"`
	Arms           map[string]*ArmState     `json:"arms"`
	RegistrySnap   experts.RegistrySnapshot `json:"registry_snapshot"`

	registry   *experts.Registry
	mem        *memory.Store
	client     *llm.Client
	dsSpec     aitrader.ModelSpec
	museSpec   aitrader.ModelSpec
	LastPrices map[string]float64 `json:"last_prices"`
}

// New creates a fresh multi-architecture $100.00 USDT arena.
func New(cfg Config, mem *memory.Store, client *llm.Client) *Arena {
	if cfg.StartUSD <= 0 {
		cfg.StartUSD = 100.0
	}
	if cfg.HardMaxGross <= 0 || cfg.HardMaxGross > 3.0 {
		cfg.HardMaxGross = 2.4
	}
	if cfg.ScheduledWakeHours <= 0 {
		cfg.ScheduledWakeHours = 168
	}
	if cfg.StepHours <= 0 {
		cfg.StepHours = 24
	}
	a := &Arena{
		Config:     cfg,
		Arms:       make(map[string]*ArmState),
		registry:   experts.NewDefaultRegistry(),
		mem:        mem,
		client:     client,
		dsSpec:     aitrader.DefaultDeepSeekSpec(),
		museSpec:   aitrader.DefaultMuseSpec(),
		LastPrices: make(map[string]float64),
	}
	mk := func(id, kind, desc string) *ArmState {
		return &ArmState{
			ArmID:               id,
			Kind:                kind,
			Description:         desc,
			EquityUSD:           cfg.StartUSD,
			EquityGrossOfLLMUSD: cfg.StartUSD,
			StartUSD:            cfg.StartUSD,
			PeakEquityUSD:       cfg.StartUSD,
			MinEquityUSD:        cfg.StartUSD,
			DayOpenEquityUSD:    cfg.StartUSD,
			Positions:           make(map[string]moe.Micro100Position),
			CurrentDecision: aitrader.Decision{
				ExpertWeights: map[string]float64{experts.IDKyleSlowMN: 0.65, experts.IDBroadTrend60: 0.35},
				DirectTilts:   map[string]float64{},
				TargetGross:   1.9,
				StopLossPct:   cfg.DefaultStopLossPct,
				NextWakeHours: cfg.ScheduledWakeHours,
			},
		}
	}
	a.Arms[ArmAlgoOptSlow] = mk(ArmAlgoOptSlow, "deterministic", "Phase 3 static algorithmic champion: 65% Kyle Slow MN + 35% Broad Trend 60")
	a.Arms[ArmDynamicMath] = mk(ArmDynamicMath, "deterministic", "Online Dynamic Mathematical MoE (Hedge + regime affinity + cash reserve across 9 experts, $0/mo)")
	if cfg.EnableDeepSeek {
		a.Arms[ArmDeepSeekAI] = mk(ArmDeepSeekAI, boolKind(cfg.UseLLM), "Autonomous DeepSeek V4.1 Flash (high) tool-using trader with persistent memory & hypothesis queue")
	}
	if cfg.EnableMuse {
		a.Arms[ArmMuseAI] = mk(ArmMuseAI, boolKind(cfg.UseLLM), "Autonomous Muse Ember 1.1 Max tool-using trader with persistent memory & hypothesis queue")
	}
	if cfg.EnableCouncil {
		a.Arms[ArmHybridCouncil] = mk(ArmHybridCouncil, boolKind(cfg.UseLLM), "Hierarchical AI Council: DynamicMathMoE spine + DeepSeek Strategist & Muse Risk Skeptic on high-value events")
	}
	return a
}

// Registry exposes the underlying Expert Registry for reporting and persistence.
func (a *Arena) Registry() *experts.Registry {
	return a.registry
}

// RestoreRuntime reconnects non-serialized runtime dependencies after loading JSON state.
func (a *Arena) RestoreRuntime(mem *memory.Store, client *llm.Client) {
	a.mem = mem
	a.client = client
	a.dsSpec = aitrader.DefaultDeepSeekSpec()
	a.museSpec = aitrader.DefaultMuseSpec()
	a.registry = experts.NewDefaultRegistry()
	a.registry.Restore(a.RegistrySnap, a.LastPrices)
}

// ArmOrder returns deterministic display order for all active arena arms.
func (a *Arena) ArmOrder() []string {
	var out []string
	for _, id := range []string{ArmAlgoOptSlow, ArmDynamicMath, ArmDeepSeekAI, ArmMuseAI, ArmHybridCouncil} {
		if _, ok := a.Arms[id]; ok {
			out = append(out, id)
		}
	}
	return out
}

// Step advances every independent $100.00 USDT arm by one strictly closed snapshot.
func (a *Arena) Step(ctx context.Context, view experts.MarketView, highs, lows, fundingDelta map[string]float64, onWake func(armID, trigger string, res aitrader.TurnResult)) error {
	return a.step(ctx, view, highs, lows, fundingDelta, onWake, false, nil)
}

// Advance skips discretionary trading on missed closes while retaining protection.
func (a *Arena) Advance(ctx context.Context, view experts.MarketView, highs, lows, fundingDelta map[string]float64, backfill bool, beforeReview func() error) error {
	if a.Config.UseLLM && beforeReview == nil {
		return fmt.Errorf("paper review recorder required")
	}
	return a.step(ctx, view, highs, lows, fundingDelta, nil, backfill, beforeReview)
}

func (a *Arena) ValidateCheckpoint(cfg Config, ms int64) error {
	want := New(cfg, nil, nil)
	if a.Config != cfg || a.ExchangeWrites != 0 || a.StepsCompleted < 1 || a.LastAsOfMS != ms || a.RegistrySnap.LastAsOfMS != ms || len(a.LastPrices) == 0 || len(a.Arms) != len(want.Arms) {
		return fmt.Errorf("incompatible paper checkpoint")
	}
	if a.RegistrySnap.Version != 1 {
		return fmt.Errorf("invalid registry version")
	}
	for _, meta := range want.Registry().Catalog() {
		if a.RegistrySnap.Stats[meta.ID] == nil {
			return fmt.Errorf("missing expert %s", meta.ID)
		}
	}
	for id := range want.Arms {
		arm := a.Arms[id]
		if arm == nil || arm.Kind != want.Arms[id].Kind || arm.ArmID != id || arm.TotalSteps != a.StepsCompleted || arm.Positions == nil || arm.ActivePositions != len(arm.Positions) || arm.DayOpenEquityUSD <= 0 || arm.StartUSD != cfg.StartUSD {
			return fmt.Errorf("invalid arm %s", id)
		}
		if err := arm.reconcile(); err != nil {
			return err
		}
		balance, err := a.Audit[id].Cash.balance()
		equity, ok := observed(arm.EquityUSD)
		if err != nil || !ok || !balance.matches(equity) {
			return fmt.Errorf("missing or inconsistent cash audit for %s", id)
		}
		wakeCapHit := arm.WakeEvents == cfg.MaxLLMWakesPerArm
		usdCapHit := cfg.MaxLLMBudgetUSDPerArm > 0 && (arm.LLMListUSD >= cfg.MaxLLMBudgetUSDPerArm || arm.LLMCostUSD >= cfg.MaxLLMBudgetUSDPerArm)
		if arm.BudgetExhausted && (arm.Kind != "real_llm" || !(wakeCapHit || usdCapHit) || arm.NextWakeMS != 0) {
			return fmt.Errorf("invalid wake budget latch for %s", id)
		}
		halted := arm.HardHalted || arm.DailyLossHalted || arm.BudgetExhausted
		if arm.CurrentDayUTC != time.UnixMilli(ms).UTC().Format("2006-01-02") ||
			arm.PeakEquityUSD < max(arm.StartUSD, arm.EquityUSD) ||
			(arm.MaxDDPct >= 22 || arm.Liquidated) && !arm.HardHalted ||
			halted && len(arm.Positions) > 0 || len(arm.Stops) != len(arm.Positions) {
			return fmt.Errorf("inconsistent risk checkpoint for %s", id)
		}
		checked := *arm
		a.checkRisk(&checked)
		if checked.HardHalted != arm.HardHalted || checked.DailyLossHalted != arm.DailyLossHalted {
			return fmt.Errorf("missing risk latch for %s", id)
		}
		for sym, p := range arm.Positions {
			if p.Symbol != sym || p.Qty == 0 || p.EntryPrice <= 0 || p.LastMarkPrice <= 0 || p.NotionalUSD != p.Qty*p.LastMarkPrice || p.LastMarkPrice != a.LastPrices[sym] || arm.Stops[sym] <= 0 || (p.LastMarkPrice-arm.Stops[sym])*p.Qty <= 0 {
				return fmt.Errorf("unprotected paper position %s", sym)
			}
		}
	}
	return nil
}

// ReviewRegimes verifies the memory links for every active model arm before
// dispatch. The last observed bar can differ from the last reviewed regime.
func (a *Arena) ReviewRegimes(ctx context.Context, mem *memory.Store) (map[string]string, error) {
	out := map[string]string{}
	if !a.Config.UseLLM {
		return out, nil
	}
	if mem == nil {
		return nil, fmt.Errorf("missing model memory")
	}
	for _, id := range a.ArmOrder() {
		arm := a.Arms[id]
		if arm.Kind != "real_llm" {
			continue
		}
		if (arm.WakeEvents == 0) != (arm.LastWakeMS == 0) || arm.LastWakeMS > a.LastAsOfMS {
			return nil, fmt.Errorf("invalid wake history for %s", id)
		}
		if (arm.BudgetExhausted || arm.HardHalted) && arm.OpenEpisodeID == 0 {
			if err := mem.VerifyTerminalEpisode(ctx, id, arm.LastWakeMS, a.LastAsOfMS); err != nil {
				return nil, err
			}
			continue
		}
		regime, err := mem.OpenRegime(ctx, id, arm.OpenEpisodeID, arm.LastWakeMS)
		if err != nil {
			return nil, err
		}
		out[id] = regime
	}
	return out, nil
}

func (a *Arena) step(ctx context.Context, view experts.MarketView, highs, lows, fundingDelta map[string]float64, onWake func(armID, trigger string, res aitrader.TurnResult), backfill bool, beforeReview func() error) error {
	if a.ExchangeWrites != 0 {
		return fmt.Errorf("safety violation: exchange_writes=%d", a.ExchangeWrites)
	}
	if view.AsOfMS <= a.LastAsOfMS || a.LastAsOfMS > 0 && view.AsOfMS-a.LastAsOfMS != int64(a.Config.StepHours)*3600000 {
		return fmt.Errorf("invalid snapshot timestamp")
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	if a.Config.UseLLM && (a.client == nil || a.mem == nil) {
		return fmt.Errorf("missing AI dependencies")
	}
	reviewed, err := a.ReviewRegimes(ctx, a.mem)
	if err != nil {
		return err
	}
	windows := make(map[string][]moe.HourlyFlowBar)
	for _, asset := range view.Assets {
		if n := len(asset.Bars); a.Config.StepHours > 0 && n >= a.Config.StepHours {
			windows[asset.Symbol] = asset.Bars[n-a.Config.StepHours:]
		}
	}
	for _, arm := range a.Arms {
		for sym := range arm.Positions {
			bars := windows[sym]
			if len(bars) == 0 {
				return fmt.Errorf("missing protection bars for %s", sym)
			}
			hi, lo := bars[0].High, bars[0].Low
			for i, b := range bars {
				if b.OpenMS != view.AsOfMS-int64(len(bars)-i)*3600000 || !(b.Low > 0 && b.Low <= min(b.Open, b.Close) && b.High >= max(b.Open, b.Close)) {
					return fmt.Errorf("invalid protection bar for %s", sym)
				}
				hi, lo = max(hi, b.High), min(lo, b.Low)
			}
			if highs[sym] != hi || lows[sym] != lo || view.Prices[sym] != bars[len(bars)-1].Close {
				return fmt.Errorf("inconsistent protection window for %s", sym)
			}
			px := view.Prices[sym]
			_, known := fundingDelta[sym]
			if !(px > 0 && highs[sym] >= px && lows[sym] > 0 && lows[sym] <= px && known && arm.Stops[sym] > 0) {
				return fmt.Errorf("missing protection inputs for %s", sym)
			}
		}
	}
	// 1. Update rolling causal shadow performance for ALL 9 registered experts + compute fresh signals!
	costRate := 0.0010
	if a.Config.UseMakerMode {
		costRate = a.Config.MakerFeeBPS / 10000.0
	}
	stepsPerYear := 8760.0 / float64(max(1, a.Config.StepHours))
	var sigs map[string]experts.Signal
	if !backfill {
		sigs = a.registry.UpdateShadowAndSignals(view, fundingDelta, costRate, stepsPerYear)
	} else {
		// A gap has no tradable signal. Invalidate previous weights to avoid scoring a partial return.
		for _, st := range a.RegistrySnap.Stats {
			st.LastWeights = nil
		}
		a.RegistrySnap.LastAsOfMS = view.AsOfMS
		a.registry.Restore(a.RegistrySnap, view.Prices)
	}

	dateUTC := time.UnixMilli(view.AsOfMS).UTC().Format("2006-01-02")

	before := map[string]ArmState{}
	for id, arm := range a.Arms {
		cp := *arm
		cp.Positions = maps.Clone(arm.Positions)
		cp.Stops = maps.Clone(arm.Stops)
		before[id] = cp
	}
	// 2. Step each independent $100.00 arm identically!
	for _, armID := range a.ArmOrder() {
		arm := a.Arms[armID]
		// Mark-to-market, intra-bar High/Low stops, funding, liquidation check!
		a.markAndProtect(arm, view, highs, lows, fundingDelta, dateUTC, windows)
		a.refresh(arm, view)
		if arm.Liquidated {
			arm.TotalSteps++
			arm.CashSteps++
			arm.EquityCurve = append(arm.EquityCurve, EquityPoint{
				AsOfMS: view.AsOfMS, DateUTC: dateUTC, NetUSD: round4(arm.EquityUSD), GrossLLMUSD: round4(arm.EquityGrossOfLLMUSD), CashPct: 100, Regime: view.BTCRegime,
			})
			continue
		}

		// Determine target decision according to arm architecture.
		if !backfill {
			switch armID {
			case ArmAlgoOptSlow:
				arm.CurrentDecision = aitrader.Decision{
					ExpertWeights: map[string]float64{experts.IDKyleSlowMN: 0.65, experts.IDBroadTrend60: 0.35},
					DirectTilts:   map[string]float64{},
					CashPct:       0,
					TargetGross:   1.9,
					StopLossPct:   a.Config.DefaultStopLossPct,
					NextWakeHours: a.Config.StepHours,
					Thesis:        "Fixed Phase 3 baseline: 65% Kyle Slow MN + 35% Broad Trend 60",
				}

			case ArmDynamicMath:
				mw := a.registry.DynamicMathMoEWeights(arm.EquityUSD, view.BTCRegime, sigs)
				arm.CurrentDecision = aitrader.Decision{
					ExpertWeights: mw,
					DirectTilts:   map[string]float64{},
					CashPct:       mw[experts.IDCashReserve] * 100.0,
					TargetGross:   1.9,
					StopLossPct:   a.Config.DefaultStopLossPct,
					NextWakeHours: a.Config.StepHours,
					Thesis:        "Dynamic online Hedge + regime-affinity MoE across registered experts",
				}

			case ArmDeepSeekAI, ArmMuseAI, ArmHybridCouncil:
				armMathW := a.registry.DynamicMathMoEWeights(arm.EquityUSD, view.BTCRegime, sigs)
				regimeChanged := reviewed[armID] != "" && reviewed[armID] != view.BTCRegime
				trigger := a.evaluateWakeTrigger(arm, view.AsOfMS, regimeChanged)
				if arm.HardHalted || arm.DailyLossHalted || arm.BudgetExhausted || arm.BlockedMS == view.AsOfMS {
					break
				}
				if a.Config.UseLLM && arm.BlockedMS > arm.LastWakeMS && arm.LastWakeMS > 0 && trigger == "" {
					arm.CurrentDecision = aitrader.Decision{CashPct: 100, UsedFallback: true, Thesis: "awaiting stop review"}
					break
				}
				usdBudgetHit := a.Config.MaxLLMBudgetUSDPerArm > 0 && (arm.LLMListUSD >= a.Config.MaxLLMBudgetUSDPerArm || arm.LLMCostUSD >= a.Config.MaxLLMBudgetUSDPerArm)
				if trigger != "" && a.Config.UseLLM && (arm.WakeEvents >= a.Config.MaxLLMWakesPerArm || usdBudgetHit) {
					arm.BudgetExhausted = true
					arm.NextWakeMS = 0
					reason := "wake budget exhausted"
					if usdBudgetHit {
						reason = "LLM USD budget exhausted"
					}
					arm.CurrentDecision = aitrader.Decision{CashPct: 100, UsedFallback: true, Thesis: reason}
					break
				}
				if trigger != "" && a.Config.UseLLM {
					// Close prior episode causally so the model sees its REALized outcome when waking!
					if a.mem != nil && arm.OpenEpisodeID > 0 {
						lesson := fmt.Sprintf("Prior regime %s, net equity at review $%.4f", reviewed[armID], arm.EquityUSD)
						if err := a.mem.ResolveEpisode(ctx, arm.OpenEpisodeID, view.AsOfMS, arm.EquityUSD, lesson); err != nil {
							return err
						}
						arm.OpenEpisodeID = 0
					}

					armView := view
					armView.EquityUSD = arm.EquityUSD
					in := aitrader.TurnInput{
						TraderID:    armID,
						Trigger:     trigger,
						View:        armView,
						Registry:    a.registry,
						Signals:     sigs,
						MathWeights: armMathW,
						Portfolio:   a.buildPortfolioSummary(arm, view),
						Memory:      a.mem,
						LastEventNote: fmt.Sprintf("Prior decision: %s (cash %.0f%%). Regime changed=%v. Equity gross-of-LLM=$%.2f, net-of-LLM=$%.2f (real LLM paid so far=$%.4f).",
							arm.CurrentDecision.Thesis, arm.CurrentDecision.CashPct, regimeChanged, arm.EquityGrossOfLLMUSD, arm.EquityUSD, arm.LLMCostUSD),
						Preview:  func(d aitrader.Decision) any { return a.preview(arm, view, sigs, d) },
						MaxTurns: 9,
					}
					if beforeReview != nil {
						if err := beforeReview(); err != nil {
							return err
						}
					}
					var turnRes aitrader.TurnResult
					switch armID {
					case ArmDeepSeekAI:
						if a.Config.DeepSeekCouncilEscalation && (trigger == "drawdown_alert" || trigger == "regime_shift" || trigger == "stop_review") {
							turnRes = aitrader.RunCouncilTurn(ctx, a.client, a.dsSpec, a.museSpec, in)
						} else {
							turnRes = aitrader.RunTurn(ctx, a.client, a.dsSpec, in)
						}
					case ArmMuseAI:
						turnRes = aitrader.RunTurn(ctx, a.client, a.museSpec, in)
					case ArmHybridCouncil:
						turnRes = aitrader.RunCouncilTurn(ctx, a.client, a.dsSpec, a.museSpec, in)
					}
					if err := ctx.Err(); err != nil {
						return err
					}
					if turnRes.Error == "memory operation failed" {
						return fmt.Errorf("AI memory failed")
					}
					arm.WakeEvents++
					arm.LastWakeMS = view.AsOfMS
					arm.NextWakeMS = view.AsOfMS + int64(max(a.Config.ScheduledWakeHours, turnRes.Decision.NextWakeHours))*3600_000
					if turnRes.Decision.UsedFallback {
						arm.NextWakeMS = view.AsOfMS + 12*3600000
					}
					arm.LLMCalls += len(turnRes.Calls)
					arm.LLMListUSD += turnRes.TotalCostUSD
					arm.LLMCostUSD += turnRes.CashCostUSD
					arm.LLMAllowanceUSD += turnRes.TotalAllowUSD
					if turnRes.Decision.UsedFallback {
						arm.LLMFallbacks++
					}
					// Deduct REAL API token dollar bill directly from NET equity (leaving EquityGrossOfLLM untouched!).
					arm.EquityUSD = math.Max(0, arm.EquityUSD-turnRes.CashCostUSD)
					arm.CurrentDecision = turnRes.Decision
					arm.TurnLogs = append(arm.TurnLogs, turnRes)

					// Record durable episode in persistent SQLite memory!
					if a.mem != nil {
						epID, err := a.mem.RecordEpisode(ctx, memory.Episode{
							TraderID: armID, DecisionMS: view.AsOfMS, Regime: view.BTCRegime,
							EquityBefore: armView.EquityUSD, Experts: turnRes.Decision.ExpertWeights,
							CashPct: turnRes.Decision.CashPct, DirectTilts: turnRes.Decision.DirectTilts,
							Thesis: turnRes.Decision.Thesis, RiskPlan: turnRes.Decision.RiskPlan,
						})
						if err != nil {
							return err
						}
						arm.OpenEpisodeID = epID
					}
					if onWake != nil {
						onWake(armID, trigger, turnRes)
					}
				} else if !a.Config.UseLLM {
					// Deterministic mode (clearly labeled) or Council initial spine before first wake.
					arm.CurrentDecision = aitrader.Decision{
						ExpertWeights: armMathW,
						DirectTilts:   map[string]float64{},
						CashPct:       armMathW[experts.IDCashReserve] * 100.0,
						TargetGross:   1.9,
						StopLossPct:   a.Config.DefaultStopLossPct,
						NextWakeHours: a.Config.ScheduledWakeHours,
						Thesis:        "Deterministic spine (use_llm=false)",
					}
				}
			}

			// 3. Rebalance arm using blended expert signals + direct AI tilts under HARD Go risk invariants!
			a.rebalanceArm(arm, view, sigs)
		} else if arm.HardHalted || arm.DailyLossHalted {
			a.rebalanceArm(arm, view, nil)
		}
		arm.LastRegime = view.BTCRegime
		arm.TotalSteps++
		if arm.ActivePositions == 0 {
			arm.CashSteps++
		}
		cashPct := 100.0
		if arm.GrossLeverage > 0.01 {
			cashPct = math.Max(0, math.Min(100, (1.0-math.Min(1.0, arm.GrossLeverage/a.Config.HardMaxGross))*100.0))
		}
		arm.EquityCurve = append(arm.EquityCurve, EquityPoint{
			AsOfMS: view.AsOfMS, DateUTC: dateUTC, NetUSD: round4(arm.EquityUSD), GrossLLMUSD: round4(arm.EquityGrossOfLLMUSD), CashPct: round4(cashPct), Regime: view.BTCRegime,
		})
		if n := len(arm.WeightHistory); n == 0 || !maps.Equal(arm.WeightHistory[n-1].Weights, arm.CurrentDecision.ExpertWeights) || arm.WeightHistory[n-1].Regime != view.BTCRegime {
			arm.WeightHistory = append(arm.WeightHistory, WeightPoint{
				AsOfMS: view.AsOfMS, DateUTC: dateUTC, Regime: view.BTCRegime, CashPct: round4(arm.CurrentDecision.CashPct), Weights: maps.Clone(arm.CurrentDecision.ExpertWeights),
			})
		}
	}

	nextAudit := map[string]BookAudit{}
	for _, id := range a.ArmOrder() {
		audit, err := a.Arms[id].audit(before[id], view.AsOfMS)
		if err != nil {
			return err
		}
		prior := before[id]
		audit.Cash, err = a.settle(&prior, a.Arms[id], view, windows, fundingDelta)
		if err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
		arm := a.Arms[id]
		if arm.Kind == "real_llm" && (arm.BudgetExhausted || arm.HardHalted) {
			arm.NextWakeMS = 0
			// A decision made on this same close has no elapsed interval yet.
			if arm.OpenEpisodeID > 0 && view.AsOfMS > arm.LastWakeMS {
				if err := a.mem.ResolveEpisode(ctx, arm.OpenEpisodeID, view.AsOfMS, arm.EquityUSD, arm.decisionState()); err != nil {
					return err
				}
				arm.OpenEpisodeID = 0
			}
		}
		nextAudit[id] = audit
	}
	a.Audit = nextAudit
	if a.Config.TopK > 0 {
		for _, arm := range a.Arms {
			if len(arm.EquityCurve) > 8760 {
				arm.EquityCurve = arm.EquityCurve[len(arm.EquityCurve)-8760:]
			}
			if len(arm.TurnLogs) > 32 {
				arm.TurnLogs = arm.TurnLogs[len(arm.TurnLogs)-32:]
			}
			if len(arm.TradeHistory) > 500 {
				arm.TradeHistory = arm.TradeHistory[len(arm.TradeHistory)-500:]
			}
			if len(arm.WeightHistory) > 500 {
				arm.WeightHistory = arm.WeightHistory[len(arm.WeightHistory)-500:]
			}
		}
	}
	a.LastRegime = view.BTCRegime
	a.LastAsOfMS = view.AsOfMS
	a.StepsCompleted++
	a.RegistrySnap = a.registry.Snapshot()
	a.LastPrices = make(map[string]float64, len(view.Prices))
	for k, v := range view.Prices {
		a.LastPrices[k] = v
	}
	return nil
}

func (a *Arena) evaluateWakeTrigger(arm *ArmState, asOfMS int64, regimeChanged bool) string {
	if arm.LastWakeMS == 0 {
		return "initial_bootstrap"
	}
	if asOfMS-arm.LastWakeMS < 12*3600000 {
		return ""
	}
	if arm.BlockedMS > arm.LastWakeMS {
		return "stop_review"
	}
	if regimeChanged {
		return "regime_shift"
	}
	if arm.PeakEquityUSD > 0 {
		dd := (arm.PeakEquityUSD - arm.EquityUSD) / arm.PeakEquityUSD * 100.0
		if dd >= 10.0 && asOfMS-arm.LastWakeMS >= 48*3600_000 {
			return "drawdown_alert"
		}
	}
	if arm.NextWakeMS > 0 && asOfMS >= arm.NextWakeMS {
		return "scheduled_review"
	}
	if arm.NextWakeMS == 0 && asOfMS-arm.LastWakeMS >= int64(a.Config.ScheduledWakeHours)*3600_000 {
		return "scheduled_review"
	}
	return ""
}

// stopExecution uses the first crossed hour. A gap through the trigger
// executes at the adverse open before applying the configured slippage.
func stopExecution(bars []moe.HourlyFlowBar, qty, stop, slip float64) (float64, bool) {
	for _, b := range bars {
		if qty > 0 && b.Low <= stop {
			return min(b.Open, stop) * (1 - slip), true
		}
		if qty < 0 && b.High >= stop {
			return max(b.Open, stop) * (1 + slip), true
		}
	}
	return 0, false
}

func (a *Arena) markAndProtect(arm *ArmState, view experts.MarketView, highs, lows, fundingDelta map[string]float64, dayUTC string, windows map[string][]moe.HourlyFlowBar) {
	wasHalted := arm.DailyLossHalted
	stopSlip := a.Config.StopSlippageBPS / 10000.0
	opening := arm.EquityUSD
	var grossUSD, worstIntra float64
	for _, sym := range slices.Sorted(maps.Keys(arm.Positions)) {
		pos := arm.Positions[sym]
		px := view.Prices[sym]
		hi, lo := highs[sym], lows[sym]
		stop := arm.Stops[sym]
		fund := -pos.Qty * px * fundingDelta[sym]
		arm.EquityUSD += fund
		arm.EquityGrossOfLLMUSD += fund
		arm.FundingNetUSD += fund
		opening += fund
		grossUSD += math.Abs(pos.Qty * pos.LastMarkPrice)
		if pos.Qty > 0 {
			worstIntra += pos.Qty * (lo - pos.LastMarkPrice)
		} else {
			worstIntra += pos.Qty * (hi - pos.LastMarkPrice)
		}

		// Intra-bar catastrophic hard stop check (tighter allowed by AI, never wider than 20%).
		stopPx, stopped := stopExecution(windows[sym], pos.Qty, stop, stopSlip)
		if stopped {
			pnl := pos.Qty * (stopPx - pos.LastMarkPrice)
			fee := math.Abs(pos.Qty*stopPx) * advCostRate(view.ADV30[sym], a.Config)
			arm.EquityUSD += pnl - fee
			arm.EquityGrossOfLLMUSD += pnl - fee
			arm.GrossPricePnLUSD += pnl
			arm.FeesAndSlipUSD += fee
			arm.StopOutsCount++
			arm.BlockedMS = view.AsOfMS
			side := "sell"
			if pos.Qty < 0 {
				side = "buy"
			}
			arm.TradeHistory = append(arm.TradeHistory, TradeEvent{
				AsOfMS: view.AsOfMS, DateUTC: dayUTC, Symbol: sym, Side: side, Reason: "stop",
				Qty: math.Abs(pos.Qty), Price: stopPx, FeeUSD: fee, PnLUSD: pnl - fee,
			})
			delete(arm.Stops, sym)
			delete(arm.Positions, sym)
			continue
		}

		pnl := pos.Qty * (px - pos.LastMarkPrice)
		arm.EquityUSD += pnl
		arm.EquityGrossOfLLMUSD += pnl
		arm.GrossPricePnLUSD += pnl
		pos.LastMarkPrice = px
		pos.NotionalUSD = pos.Qty * px
		arm.Positions[sym] = pos
	}

	maintReq := grossUSD * a.Config.MaintMarginRate
	if grossUSD > 0 && (opening+math.Min(0, worstIntra) <= maintReq || arm.EquityUSD <= maintReq) {
		liqFee := grossUSD * a.Config.LiqFeeRate
		for _, sym := range slices.Sorted(maps.Keys(arm.Positions)) {
			p := arm.Positions[sym]
			side := "sell"
			if p.Qty < 0 {
				side = "buy"
			}
			arm.TradeHistory = append(arm.TradeHistory, TradeEvent{
				AsOfMS: view.AsOfMS, DateUTC: dayUTC, Symbol: sym, Side: side, Reason: "liquidation",
				Qty: math.Abs(p.Qty), Price: p.LastMarkPrice, FeeUSD: math.Abs(p.NotionalUSD) * a.Config.LiqFeeRate,
			})
		}
		arm.EquityUSD = math.Max(0, arm.EquityUSD-liqFee)
		arm.EquityGrossOfLLMUSD = math.Max(0, arm.EquityGrossOfLLMUSD-liqFee)
		arm.FeesAndSlipUSD += liqFee
		arm.Positions = make(map[string]moe.Micro100Position)
		arm.LiquidationEvents++
		arm.Liquidated = true
		arm.HardHalted = true
		arm.Stops = nil
		arm.ActivePositions = 0
		arm.GrossLeverage = 0
		arm.NetBTCBeta = 0
	}

	a.checkRisk(arm)
	// The first marked equity at the UTC boundary includes the final
	// movement and funding of the preceding hour, before new allocations.
	if arm.CurrentDayUTC != "" && arm.CurrentDayUTC != dayUTC && arm.DayOpenEquityUSD > 0 && arm.EquityUSD > 0 {
		dr := arm.EquityUSD/arm.DayOpenEquityUSD - 1.0
		arm.DailyReturns = append(arm.DailyReturns, dr)
		if len(arm.DailyReturns) > 365 {
			arm.DailyReturns = arm.DailyReturns[len(arm.DailyReturns)-365:]
		}
		arm.DayOpenEquityUSD = arm.EquityUSD
		// Retain a new loss detected on the boundary bar. An existing
		// daily latch may expire only after a valid new opening snapshot.
		arm.DailyLossHalted = !wasHalted && arm.DailyLossHalted
	}
	if arm.CurrentDayUTC == "" {
		arm.DayOpenEquityUSD = arm.EquityUSD
	}
	arm.CurrentDayUTC = dayUTC

	a.checkRisk(arm)
}

func (a *Arena) checkRisk(arm *ArmState) {
	if lossReached(arm.DayOpenEquityUSD, arm.EquityUSD, a.Config.DailyLossHaltPct, 12) {
		arm.DailyLossHalted = true
	}
	if lossReached(arm.PeakEquityUSD, arm.EquityUSD, a.Config.HardMaxDDHaltPct, 22) {
		arm.HardHalted = true
	}
	if arm.EquityUSD > arm.PeakEquityUSD {
		arm.PeakEquityUSD = arm.EquityUSD
	}
	if arm.EquityUSD < arm.MinEquityUSD {
		arm.MinEquityUSD = arm.EquityUSD
	}
	if arm.PeakEquityUSD > 0 {
		ddUSD := arm.PeakEquityUSD - arm.EquityUSD
		ddPct := ddUSD / arm.PeakEquityUSD * 100.0
		if ddPct >= 100*a.Config.HardMaxDDHaltPct {
			arm.HardHalted = true
		}
		if ddPct > arm.MaxDDPct {
			arm.MaxDDPct = ddPct
		}
		if ddUSD > arm.MaxDDUSD {
			arm.MaxDDUSD = ddUSD
		}
	}
}

func (a *Arena) rebalanceArm(arm *ArmState, view experts.MarketView, sigs map[string]experts.Signal) {
	tier := moe.EvaluateMicro100Tier(arm.EquityUSD, 1.9)
	targets := map[string]float64{}
	a.checkRisk(arm)
	original := *arm
	prior := maps.Clone(arm.Positions)
	origStops := maps.Clone(arm.Stops)
	var pendingTrades []TradeEvent
	tradeDate := time.UnixMilli(view.AsOfMS).UTC().Format("2006-01-02")
	// On a stop bar (without a halt/fallback), block new exposure and preserve healthy non-stopped positions.
	stopCooldownOnly := arm.BlockedMS == view.AsOfMS && !arm.Liquidated && !arm.HardHalted && !arm.DailyLossHalted && !arm.BudgetExhausted && !arm.CurrentDecision.UsedFallback
	// Budget the maximum one-way cost on both the old and new books.
	sizingEquity := arm.EquityUSD * (1 - 2*a.Config.HardMaxGross*.0025)
	if !arm.Liquidated && !arm.HardHalted && !arm.DailyLossHalted && !arm.BudgetExhausted && !arm.CurrentDecision.UsedFallback && !stopCooldownOnly {
		blended, cashPct := experts.BlendSignals(sigs, arm.CurrentDecision.ExpertWeights, arm.CurrentDecision.DirectTilts)
		if len(blended) > 0 && cashPct < 99.9 {
			// Re-normalize orthogonal blended signals back to intended active gross
			// = targetGross * (1 - cashPct/100) so combining orthogonal experts never
			// starves a $100 account into unintended sub-$7 dust / 80% cash!
			rawGross := 0.0
			for _, sym := range slices.Sorted(maps.Keys(blended)) {
				w := blended[sym]
				rawGross += math.Abs(w)
			}
			wantBaseGross := math.Min(a.Config.HardMaxGross, math.Max(0, arm.CurrentDecision.TargetGross)) * (1.0 - cashPct/100.0)
			if rawGross > 1e-6 && wantBaseGross > 0 {
				rn := wantBaseGross / rawGross
				for s, w := range blended {
					blended[s] = w * rn
				}
			}
			// Causal smooth DD throttle + hard DD halt (22%)!
			ddMult := 1.0
			if arm.PeakEquityUSD > 0 {
				dd := (arm.PeakEquityUSD - arm.EquityUSD) / arm.PeakEquityUSD
				if dd >= a.Config.HardMaxDDHaltPct {
					ddMult = 0.0
				} else if dd > 0.06 {
					ddMult = math.Max(0.35, 1.0-(dd-0.06)*(0.65/0.12))
				}
			}
			// Causal vol-targeting scale.
			volScale := 1.0
			if a.Config.TargetAnnVol > 0 && len(arm.DailyReturns) >= 12 {
				var sumSq float64
				for _, r := range arm.DailyReturns[max(0, len(arm.DailyReturns)-30):] {
					sumSq += r * r
				}
				cnt := min(30, len(arm.DailyReturns))
				pVol := math.Sqrt(sumSq/float64(cnt)) * math.Sqrt(365.0)
				if pVol > 0.03 {
					volScale = math.Max(0.35, math.Min(1.75, a.Config.TargetAnnVol/pVol))
				}
			}
			var gross float64
			for _, s := range slices.Sorted(maps.Keys(blended)) {
				w := blended[s]
				w *= volScale * ddMult
				if w > tier.MaxSingleWeight {
					w = tier.MaxSingleWeight
				} else if w < -tier.MaxSingleWeight {
					w = -tier.MaxSingleWeight
				}
				if math.Abs(w) >= 1e-5 {
					targets[s] = w
					gross += math.Abs(w)
				}
			}
			capGross := wantBaseGross
			if gross > capGross && gross > 0 {
				sc := capGross / gross
				for s, w := range targets {
					targets[s] = w * sc
				}
			}
			if arm.EquityUSD < 400.0 {
				for s, w := range targets {
					if math.Abs(w)*arm.EquityUSD < 7.0 {
						delete(targets, s)
					}
				}
			}
		}
	}

	symSet := map[string]bool{}
	for s := range arm.Positions {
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
		if stopCooldownOnly {
			break
		}
		px := view.Prices[sym]
		if px <= 0 {
			continue
		}
		tw := targets[sym]
		cur := arm.Positions[sym]
		curUSD := cur.Qty * px
		wantUSD := tw * sizingEquity
		diffUSD := wantUSD - curUSD
		if tw != 0 && math.Abs(diffUSD) < 1e-6 {
			continue
		}
		if tw != 0 && cur.Qty != 0 && math.Abs(curUSD) < tier.MaxSingleWeight*sizingEquity && math.Abs(diffUSD)/math.Max(arm.EquityUSD, 1.0) < 0.025 {
			continue
		}
		feeRate := advCostRate(view.ADV30[sym], a.Config)
		if tw == 0 && cur.Qty != 0 {
			fee := math.Abs(curUSD) * feeRate
			arm.EquityUSD = math.Max(0, arm.EquityUSD-fee)
			arm.EquityGrossOfLLMUSD = math.Max(0, arm.EquityGrossOfLLMUSD-fee)
			arm.FeesAndSlipUSD += fee
			arm.ExecutedOrders++
			side := "sell"
			if cur.Qty < 0 {
				side = "buy"
			}
			pendingTrades = append(pendingTrades, TradeEvent{
				AsOfMS: view.AsOfMS, DateUTC: tradeDate, Symbol: sym, Side: side, Reason: "exit",
				Qty: math.Abs(cur.Qty), Price: px, FeeUSD: fee,
			})
			delete(arm.Positions, sym)
			continue
		}
		isReduce := (cur.Qty != 0) && (math.Abs(wantUSD) < math.Abs(curUSD)) && (wantUSD*curUSD >= 0)
		flt, ok := view.FuturesFilters[sym]
		if !ok || !(flt.MinNotionalUSD > 0 && flt.StepSize > 0 && flt.MinQty > 0) {
			arm.LotStepRejects++
			continue
		}
		targetQ := math.Copysign(math.Floor((math.Abs(wantUSD)/px)/flt.StepSize)*flt.StepSize, wantUSD)
		if targetQ*cur.Qty < 0 && math.Abs(targetQ*px) < flt.MinNotionalUSD {
			targetQ = 0
			arm.MinNotionalRejects++
			isReduce = true
		}
		qAbs := math.Abs(targetQ - cur.Qty)
		if qAbs < flt.MinQty || qAbs <= 0 {
			arm.LotStepRejects++
			continue
		}
		if !isReduce && qAbs*px < flt.MinNotionalUSD {
			arm.MinNotionalRejects++
			continue
		}
		signedQ := math.Copysign(qAbs, diffUSD)
		fee := math.Abs(signedQ*px) * feeRate
		arm.EquityUSD = math.Max(0, arm.EquityUSD-fee)
		arm.EquityGrossOfLLMUSD = math.Max(0, arm.EquityGrossOfLLMUSD-fee)
		arm.FeesAndSlipUSD += fee
		arm.ExecutedOrders++
		side := "buy"
		if signedQ < 0 {
			side = "sell"
		}
		pendingTrades = append(pendingTrades, TradeEvent{
			AsOfMS: view.AsOfMS, DateUTC: tradeDate, Symbol: sym, Side: side, Reason: "rebalance",
			Qty: math.Abs(signedQ), Price: px, FeeUSD: fee,
		})
		newQ := targetQ
		if math.Abs(newQ*px) < 1e-4 {
			delete(arm.Positions, sym)
		} else {
			entryPx := px
			if cur.Qty != 0 && cur.Qty*newQ > 0 {
				if math.Abs(newQ) > math.Abs(cur.Qty) {
					entryPx = (math.Abs(cur.Qty)*cur.EntryPrice + math.Abs(signedQ)*px) / math.Abs(newQ)
				} else {
					entryPx = cur.EntryPrice
				}
			}
			arm.Positions[sym] = moe.Micro100Position{
				Symbol: sym, Qty: newQ, EntryPrice: entryPx, LastMarkPrice: px, NotionalUSD: newQ * px,
			}
		}
	}

	a.checkRisk(arm)
	stops := map[string]float64{}
	pct := arm.CurrentDecision.StopLossPct
	if pct <= 0 || pct > a.Config.DefaultStopLossPct {
		pct = a.Config.DefaultStopLossPct
	}
	for sym, p := range arm.Positions {
		stop := p.EntryPrice * (1 - math.Copysign(pct, p.Qty))
		if prior[sym].Qty*p.Qty > 0 && arm.Stops[sym] > 0 {
			if p.Qty > 0 {
				stop = max(stop, arm.Stops[sym])
			} else {
				stop = min(stop, arm.Stops[sym])
			}
		}
		stops[sym] = stop
	}
	arm.Stops = stops
	a.refresh(arm, view)
	unsafe := arm.HardHalted || arm.DailyLossHalted || arm.GrossLeverage > a.Config.HardMaxGross
	for sym, p := range arm.Positions {
		unsafe = unsafe || math.Abs(p.NotionalUSD) > tier.MaxSingleWeight*arm.EquityUSD || (p.LastMarkPrice-stops[sym])*p.Qty <= 0
	}
	if unsafe && len(arm.Positions) > 0 {
		// Never book a rejected candidate or its fees. Only reduce the prior book.
		*arm = original
		arm.Positions = prior
		arm.Stops = origStops
		arm.BlockedMS = view.AsOfMS
		pendingTrades = nil
		for _, sym := range slices.Sorted(maps.Keys(arm.Positions)) {
			p := arm.Positions[sym]
			fee := math.Abs(p.NotionalUSD) * advCostRate(view.ADV30[sym], a.Config)
			arm.FeesAndSlipUSD += fee
			arm.ExecutedOrders++
			arm.EquityUSD -= fee
			arm.EquityGrossOfLLMUSD -= fee
			side := "sell"
			if p.Qty < 0 {
				side = "buy"
			}
			pendingTrades = append(pendingTrades, TradeEvent{
				AsOfMS: view.AsOfMS, DateUTC: tradeDate, Symbol: sym, Side: side, Reason: "risk_unwind",
				Qty: math.Abs(p.Qty), Price: p.LastMarkPrice, FeeUSD: fee,
			})
		}
		clear(arm.Positions)
		clear(arm.Stops)
		a.checkRisk(arm)
		a.refresh(arm, view)
	}
	if len(pendingTrades) > 0 {
		arm.TradeHistory = append(arm.TradeHistory, pendingTrades...)
	}
}

func (a *Arena) preview(arm *ArmState, view experts.MarketView, sigs map[string]experts.Signal, d aitrader.Decision) any {
	cp := *arm
	cp.Positions = maps.Clone(arm.Positions)
	cp.Stops = maps.Clone(arm.Stops)
	cp.TradeHistory = nil
	cp.CurrentDecision = d
	a.rebalanceArm(&cp, view, sigs)
	return map[string]any{"positions": cp.Positions, "stops": cp.Stops, "gross_leverage": cp.GrossLeverage, "net_btc_beta": cp.NetBTCBeta, "fees": cp.FeesAndSlipUSD - arm.FeesAndSlipUSD, "min_notional_rejects": cp.MinNotionalRejects - arm.MinNotionalRejects, "lot_rejects": cp.LotStepRejects - arm.LotStepRejects}
}

func (a *Arena) refresh(arm *ArmState, view experts.MarketView) {
	var gross, beta float64
	for _, sym := range slices.Sorted(maps.Keys(arm.Positions)) {
		pos := arm.Positions[sym]
		gross += math.Abs(pos.NotionalUSD)
		beta += pos.NotionalUSD * view.Betas[sym]
	}
	eq := math.Max(arm.EquityUSD, 1.0)
	arm.GrossLeverage = gross / eq
	arm.NetBTCBeta = beta / eq
	arm.ActivePositions = len(arm.Positions)
	arm.RollingSharpe = calcSharpe(arm.DailyReturns)
}

func (a *Arena) buildPortfolioSummary(arm *ArmState, view experts.MarketView) aitrader.PortfolioSummary {
	tier := moe.EvaluateMicro100Tier(arm.EquityUSD, 1.9)
	dd := 0.0
	if arm.PeakEquityUSD > 0 {
		dd = (arm.PeakEquityUSD - arm.EquityUSD) / arm.PeakEquityUSD * 100.0
	}
	posList := make([]moe.Micro100Position, 0, len(arm.Positions))
	for _, p := range arm.Positions {
		posList = append(posList, p)
	}
	sort.Slice(posList, func(i, j int) bool {
		if math.Abs(posList[i].NotionalUSD) == math.Abs(posList[j].NotionalUSD) {
			return posList[i].Symbol < posList[j].Symbol
		}
		return math.Abs(posList[i].NotionalUSD) > math.Abs(posList[j].NotionalUSD)
	})

	return aitrader.PortfolioSummary{
		EquityUSD:        round4(arm.EquityUSD),
		StartUSD:         arm.StartUSD,
		NetProfitUSD:     round4(arm.EquityUSD - arm.StartUSD),
		PeakEquityUSD:    round4(arm.PeakEquityUSD),
		DrawdownPct:      round4(dd),
		CashPct:          round4(arm.CurrentDecision.CashPct),
		GrossLeverage:    round4(arm.GrossLeverage),
		NetBTCBeta:       round4(arm.NetBTCBeta),
		CapitalTier:      tier.Label,
		MaxMinNotional:   round4(tier.MaxMinNotionalUSD),
		LLMCostPaidUSD:   round4(arm.LLMCostUSD),
		FeesAndSlipUSD:   round4(arm.FeesAndSlipUSD),
		FundingNetUSD:    round4(arm.FundingNetUSD),
		StopOutsCount:    arm.StopOutsCount,
		RejectsCount:     arm.MinNotionalRejects,
		OpenPositions:    posList,
		CurrentExpertMix: arm.CurrentDecision.ExpertWeights,
		CurrentTilts:     arm.CurrentDecision.DirectTilts,
		HardRiskLimits: aitrader.HardRiskLimits{
			MaxGrossLeverage: a.Config.HardMaxGross,
			MaxSingleWeight:  tier.MaxSingleWeight,
			CatastrophicStop: a.Config.DefaultStopLossPct,
			DailyLossBreaker: a.Config.DailyLossHaltPct,
			HardMaxDDHalt:    a.Config.HardMaxDDHaltPct,
			MaintMarginRate:  a.Config.MaintMarginRate,
		},
	}
}

func (arm *ArmState) decisionState() string {
	if arm.Kind != "real_llm" {
		return ""
	}
	switch {
	case arm.Liquidated:
		return "liquidated"
	case arm.HardHalted:
		return "hard_halt"
	case arm.BudgetExhausted:
		return "wake_budget_exhausted"
	case arm.DailyLossHalted:
		return "daily_halt"
	case arm.BlockedMS > arm.LastWakeMS:
		return "awaiting_protection_review"
	case arm.CurrentDecision.UsedFallback:
		return "model_fallback"
	case arm.LastWakeMS == 0:
		return "awaiting_first_review"
	case arm.CurrentDecision.CashPct == 100:
		return "model_cash"
	default:
		return "model_allocation"
	}
}

// Summaries builds comparable side-by-side summary rows for every arena arm.
func (a *Arena) Summaries() []ArmSummary {
	algoGross := a.Arms[ArmAlgoOptSlow].EquityGrossOfLLMUSD
	var out []ArmSummary
	for _, id := range a.ArmOrder() {
		arm := a.Arms[id]
		cashPct := 0.0
		if arm.TotalSteps > 0 {
			cashPct = 100.0 * float64(arm.CashSteps) / float64(arm.TotalSteps)
		}
		out = append(out, ArmSummary{DecisionState: arm.decisionState(), DailyLossHalted: arm.DailyLossHalted, HardHalted: arm.HardHalted, LLMListUSD: arm.LLMListUSD, NextWakeMS: arm.NextWakeMS,
			ArmID:               arm.ArmID,
			Kind:                arm.Kind,
			RealLLMUsed:         arm.LLMCalls > 0,
			StartUSD:            arm.StartUSD,
			EndNetUSD:           round4(arm.EquityUSD),
			EndGrossOfLLMUSD:    round4(arm.EquityGrossOfLLMUSD),
			TotalNetRetPct:      round4((arm.EquityUSD/arm.StartUSD - 1.0) * 100.0),
			TotalGrossLLMRetPct: round4((arm.EquityGrossOfLLMUSD/arm.StartUSD - 1.0) * 100.0),
			DecisionAlphaVsAlgo: round4(arm.EquityGrossOfLLMUSD - algoGross),
			Sharpe:              round4(arm.RollingSharpe),
			MaxDDPct:            round4(arm.MaxDDPct),
			MaxDDUSD:            round4(arm.MaxDDUSD),
			MinEquityUSD:        round4(arm.MinEquityUSD),
			TimeInCashPct:       round4(cashPct),
			AvgPositions:        arm.ActivePositions,
			StopOuts:            arm.StopOutsCount,
			Liquidations:        arm.LiquidationEvents,
			MinNotionalRejects:  arm.MinNotionalRejects,
			GrossPricePnLUSD:    round4(arm.GrossPricePnLUSD),
			FundingNetUSD:       round4(arm.FundingNetUSD),
			FeesAndSlipUSD:      round4(arm.FeesAndSlipUSD),
			LLMCostUSD:          round4(arm.LLMCostUSD),
			LLMAllowanceUSD:     round4(arm.LLMAllowanceUSD),
			LLMCalls:            arm.LLMCalls,
			LLMFallbacks:        arm.LLMFallbacks,
			WakeEvents:          arm.WakeEvents,
		})
	}
	return out
}

func advCostRate(dailyADV float64, cfg Config) float64 {
	if cfg.UseMakerMode {
		return cfg.MakerFeeBPS / 10000.0
	}
	switch {
	case dailyADV < 1_000_000:
		return 0.0025
	case dailyADV < 3_000_000:
		return 0.0018
	case dailyADV < 10_000_000:
		return 0.0012
	case dailyADV < 30_000_000:
		return 0.0009
	default:
		return 0.0007
	}
}

func boolKind(useLLM bool) string {
	if useLLM {
		return "real_llm"
	}
	return "deterministic_stub"
}

func calcSharpe(rets []float64) float64 {
	if len(rets) < 5 {
		return 0
	}
	var m float64
	for _, r := range rets {
		m += r
	}
	m /= float64(len(rets))
	var v float64
	for _, r := range rets {
		d := r - m
		v += d * d
	}
	sd := math.Sqrt(v / float64(len(rets)-1))
	if sd <= 1e-12 {
		return 0
	}
	return (m / sd) * math.Sqrt(365.0)
}

func round4(v float64) float64 {
	return math.Round(v*10000.0) / 10000.0
}
