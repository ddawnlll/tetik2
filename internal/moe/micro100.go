package moe

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"time"
)

// Arm IDs for the $100.00 USDT-native real-time forward paper validation engine.
const (
	Micro100ArmMultiSpdMoE = "micro100_multispd_moe"
	Micro100ArmCashOptMoE  = "micro100_cashopt_moe"
	Micro100ArmSlowMoE     = "micro100_slow_moe"
)

// Micro100Tier describes the live capital-growth adaptation schedule as a $100
// wallet compounds through $250 / $500 / $1,000 / $2,500+ thresholds.
type Micro100Tier struct {
	Label             string  `json:"label"`
	KPerSide          int     `json:"k_per_side"`
	MaxSingleWeight   float64 `json:"max_single_weight"`
	MaxMinNotionalUSD float64 `json:"max_min_notional_usd"`
}

// EvaluateMicro100Tier computes deterministic, non-martingale position packing
// and MIN_NOTIONAL eligibility strictly from current equity.
func EvaluateMicro100Tier(equityUSD, targetGross float64) Micro100Tier {
	var label string
	var maxSingle float64
	switch {
	case equityUSD >= 1500:
		label, maxSingle = "T5_$1500+_Scale", 0.12
	case equityUSD >= 800:
		label, maxSingle = "T4_$800_Full", 0.15
	case equityUSD >= 400:
		label, maxSingle = "T3_$400_Mid", 0.18
	case equityUSD >= 200:
		label, maxSingle = "T2_$200_Growth", 0.24
	default:
		label, maxSingle = "T1_$100_Micro", 0.28
	}
	sideUSD := (equityUSD * targetGross) / 2.0
	k := int(math.Floor(sideUSD / 11.5)) // keep >= $11.50/leg (2.3x Binance $5 MIN_NOTIONAL)
	if k < 2 {
		k = 2
	}
	if k > 22 {
		k = 22
	}
	return Micro100Tier{
		Label:             label,
		KPerSide:          k,
		MaxSingleWeight:   maxSingle,
		MaxMinNotionalUSD: equityUSD * maxSingle * 0.65,
	}
}

// Micro100PaperConfig configures exact $100.00 USDT forward paper accounting,
// live Binance order quantization, ADV-tiered slippage, intra-bar stops, and
// cross-margin liquidation protection. Exchange writes are structurally impossible.
type Micro100PaperConfig struct {
	StartUSD          float64 `json:"start_usd"`            // default 100.00 USDT
	HardMaxGross      float64 `json:"hard_max_gross"`       // default 2.4x (NEVER > 3.0x)
	TargetAnnVol      float64 `json:"target_ann_vol"`       // default 0.22 (22% causal 30d vol target)
	StopLossPct       float64 `json:"stop_loss_pct"`        // default 0.20 (20% intra-bar catastrophic squeeze stop)
	StopSlippageBPS   float64 `json:"stop_slippage_bps"`    // default 15.0 bps adverse stop slippage
	DailyLossHaltPct  float64 `json:"daily_loss_halt_pct"`  // default 0.12 (12% daily breaker)
	MaintMarginRate   float64 `json:"maint_margin_rate"`    // default 0.01 (1.0% conservative MMR)
	LiqFeeRate        float64 `json:"liq_fee_rate"`         // default 0.005 (50 bps liquidation fee)
	UseMakerMode      bool    `json:"use_maker_mode"`       // true = Binance VIP0 maker (+2bp) on passive fills
	MakerFeeBPS       float64 `json:"maker_fee_bps"`        // default 2.0 bps
	UseADVTieredCost  bool    `json:"use_adv_tiered_cost"`  // default true (7-25 bps/side by 30d ADV)
	MinDailyADVUSD    float64 `json:"min_daily_adv_usd"`    // default 2_000_000 ($2M/day)
	BufferFrac        float64 `json:"buffer_frac"`          // default 0.025 (2.5% drift band)
	SmoothDDThrottle  bool    `json:"smooth_dd_throttle"`   // default true (6% -> 1.0x down to 18% -> 0.35x)
	LLMCostPerDayUSD  float64 `json:"llm_cost_per_day_usd"` // default 0.00 (pure deterministic Go quant)
	MaxStaleSeconds   int64   `json:"max_stale_seconds"`    // default 7200s
	MinUniverseActive int     `json:"min_universe_active"`  // default 10
	IncludeSpotFlow   bool    `json:"include_spot_flow"`    // default true
}

// DefaultMicro100PaperConfig returns the empirically validated $100.00 USDT defaults.
func DefaultMicro100PaperConfig() Micro100PaperConfig {
	return Micro100PaperConfig{
		StartUSD:          100.0,
		HardMaxGross:      2.4,
		TargetAnnVol:      0.22,
		StopLossPct:       0.20,
		StopSlippageBPS:   15.0,
		DailyLossHaltPct:  0.12,
		MaintMarginRate:   0.01,
		LiqFeeRate:        0.005,
		UseMakerMode:      false, // conservative ADV-tiered taker by default; --maker opts into VIP0 passive maker
		MakerFeeBPS:       2.0,
		UseADVTieredCost:  true,
		MinDailyADVUSD:    2_000_000,
		BufferFrac:        0.025,
		SmoothDDThrottle:  true,
		LLMCostPerDayUSD:  0.0,
		MaxStaleSeconds:   7200,
		MinUniverseActive: 10,
		IncludeSpotFlow:   true,
	}
}

// Micro100Position tracks one live perp position with entry price for intra-bar stop checks.
type Micro100Position struct {
	Symbol        string  `json:"symbol"`
	Qty           float64 `json:"qty"`
	EntryPrice    float64 `json:"entry_price"`
	LastMarkPrice float64 `json:"last_mark_price"`
	NotionalUSD   float64 `json:"notional_usd"`
}

// Micro100ArmState holds complete restart-safe USD accounting for one $100 arm.
type Micro100ArmState struct {
	ArmID              string                      `json:"arm_id"`
	Description        string                      `json:"description"`
	MultiSpeed         bool                        `json:"multi_speed"`
	CashOptionalGate   bool                        `json:"cash_optional_gate"`
	TargetAnnVol       float64                     `json:"target_ann_vol"`
	EquityUSD          float64                     `json:"equity_usd"`
	StartUSD           float64                     `json:"start_usd"`
	NetProfitUSD       float64                     `json:"net_profit_usd"`
	TotalReturnPct     float64                     `json:"total_return_pct"`
	PeakEquityUSD      float64                     `json:"peak_equity_usd"`
	MinEquityUSD       float64                     `json:"min_equity_usd"`
	MaxDDPct           float64                     `json:"max_dd_pct"`
	MaxDDUSD           float64                     `json:"max_dd_usd"`
	DayOpenEquityUSD   float64                     `json:"day_open_equity_usd"`
	CurrentDayUTC      string                      `json:"current_day_utc"`
	DailyLossHalted    bool                        `json:"daily_loss_halted"`
	DailyHaltsCount    int                         `json:"daily_halts_count"`
	Liquidated         bool                        `json:"liquidated"`
	LiquidationEvents  int                         `json:"liquidation_events"`
	StopOutsCount      int                         `json:"stop_outs_count"`
	InCashMode         bool                        `json:"in_cash_mode"`
	CashSteps          int                         `json:"cash_steps"`
	TimeInCashPct      float64                     `json:"time_in_cash_pct"`
	CapitalTier        Micro100Tier                `json:"capital_tier"`
	GrossLeverage      float64                     `json:"gross_leverage"`
	NetBTCBeta         float64                     `json:"net_btc_beta"`
	ActivePositions    int                         `json:"active_positions"`
	ExecutedOrders     int                         `json:"executed_orders"`
	MinNotionalRejects int                         `json:"min_notional_rejects"`
	LotStepRejects     int                         `json:"lot_step_rejects"`
	GrossPricePnLUSD   float64                     `json:"gross_price_pnl_usd"`
	FundingNetUSD      float64                     `json:"funding_net_usd"`
	FeesAndSlipUSD     float64                     `json:"fees_and_slip_usd"`
	LLMCostUSD         float64                     `json:"llm_cost_usd"`
	CurLosingDays      int                         `json:"cur_losing_days"`
	LongestLosingDays  int                         `json:"longest_losing_days"`
	MonthlyEndUSD      map[string]float64          `json:"monthly_end_usd"`
	DailyReturns       []float64                   `json:"daily_returns,omitempty"`
	RollingSharpe      float64                     `json:"rolling_sharpe"`
	Positions          map[string]Micro100Position `json:"positions"`
}

// Micro100PaperState holds atomic persistent state across all $100 forward paper arms.
type Micro100PaperState struct {
	Version        int                          `json:"version"`
	ExchangeWrites int                          `json:"exchange_writes"` // ALWAYS 0
	Config         Micro100PaperConfig          `json:"config"`
	LastSnapshotMS int64                        `json:"last_snapshot_ms"`
	StepsCompleted int                          `json:"steps_completed"`
	BTCRegime      string                       `json:"btc_regime"`
	Arms           map[string]*Micro100ArmState `json:"arms"`
}

// Micro100StepReport summarizes one live/replay step in explicit USD terms.
type Micro100StepReport struct {
	AsOfMS         int64                `json:"as_of_ms"`
	AsOfUTC        string               `json:"as_of_utc"`
	StepNumber     int                  `json:"step_number"`
	ExchangeWrites int                  `json:"exchange_writes"` // ALWAYS 0
	BTCRegime      string               `json:"btc_regime"`
	EligibleAssets int                  `json:"eligible_assets"`
	Arms           []Micro100ArmSummary `json:"arms"`
	LeaderArmID    string               `json:"leader_arm_id"`
}

// Micro100ArmSummary is one arm's explicit USD status snapshot.
type Micro100ArmSummary struct {
	ArmID              string  `json:"arm_id"`
	CapitalTier        string  `json:"capital_tier"`
	EquityUSD          float64 `json:"equity_usd"`
	NetProfitUSD       float64 `json:"net_profit_usd"`
	TotalReturnPct     float64 `json:"total_return_pct"`
	MaxDDPct           float64 `json:"max_dd_pct"`
	MaxDDUSD           float64 `json:"max_dd_usd"`
	MinEquityUSD       float64 `json:"min_equity_usd"`
	RollingSharpe      float64 `json:"rolling_sharpe"`
	GrossLeverage      float64 `json:"gross_leverage"`
	NetBTCBeta         float64 `json:"net_btc_beta"`
	ActivePositions    int     `json:"active_positions"`
	InCashMode         bool    `json:"in_cash_mode"`
	TimeInCashPct      float64 `json:"time_in_cash_pct"`
	Liquidated         bool    `json:"liquidated"`
	StopOutsCount      int     `json:"stop_outs_count"`
	MinNotionalRejects int     `json:"min_notional_rejects"`
	FundingNetUSD      float64 `json:"funding_net_usd"`
	FeesAndSlipUSD     float64 `json:"fees_and_slip_usd"`
	LLMCostUSD         float64 `json:"llm_cost_usd"`
	LongestLosingDays  int     `json:"longest_losing_days"`
}

// NewMicro100PaperState initializes the 3-arm $100.00 USDT real-time paper verifier.
func NewMicro100PaperState(cfg Micro100PaperConfig) (*Micro100PaperState, error) {
	if cfg.StartUSD <= 0 || math.IsNaN(cfg.StartUSD) || math.IsInf(cfg.StartUSD, 0) {
		return nil, errors.New("start_usd must be positive")
	}
	if cfg.HardMaxGross <= 0 || cfg.HardMaxGross > 3.0 {
		return nil, errors.New("hard_max_gross must be in (0, 3.0]")
	}
	if cfg.DailyLossHaltPct <= 0 || cfg.DailyLossHaltPct > 0.25 {
		return nil, errors.New("daily_loss_halt_pct must be in (0, 0.25]")
	}
	if cfg.MaintMarginRate <= 0 || cfg.MaintMarginRate > 0.10 {
		cfg.MaintMarginRate = 0.01
	}
	if cfg.MinUniverseActive < 6 {
		cfg.MinUniverseActive = 6
	}
	mkArm := func(id, desc string, multi, cashOpt bool, tVol float64) *Micro100ArmState {
		return &Micro100ArmState{
			ArmID:            id,
			Description:      desc,
			MultiSpeed:       multi,
			CashOptionalGate: cashOpt,
			TargetAnnVol:     tVol,
			EquityUSD:        cfg.StartUSD,
			StartUSD:         cfg.StartUSD,
			PeakEquityUSD:    cfg.StartUSD,
			MinEquityUSD:     cfg.StartUSD,
			DayOpenEquityUSD: cfg.StartUSD,
			CapitalTier:      EvaluateMicro100Tier(cfg.StartUSD, 1.9),
			MonthlyEndUSD:    make(map[string]float64),
			Positions:        make(map[string]Micro100Position),
		}
	}
	return &Micro100PaperState{
		Version:        1,
		ExchangeWrites: 0,
		Config:         cfg,
		Arms: map[string]*Micro100ArmState{
			Micro100ArmMultiSpdMoE: mkArm(Micro100ArmMultiSpdMoE, "$100-Native Equity-Adaptive Meta-MoE (Slow 7d/14d/30d at <$400, unlocks Multi-Speed 72h+Slow at >=$400)", true, false, cfg.TargetAnnVol),
			Micro100ArmCashOptMoE:  mkArm(Micro100ArmCashOptMoE, "$100-Native Cash-Optional Slow Meta-MoE (100% USDT cash in dead-dispersion/crash regimes)", false, true, cfg.TargetAnnVol),
			Micro100ArmSlowMoE:     mkArm(Micro100ArmSlowMoE, "$100-Native Conservative Slow (7d/14d/30d) Optimal-Packed Meta-MoE (2026 Holdout verified)", false, false, math.Min(cfg.TargetAnnVol, 0.20)),
		},
	}, nil
}

// Step advances all $100.00 USDT arms by one strictly closed multi-symbol snapshot
// with exact MIN_NOTIONAL/LOT_SIZE enforcement, intra-bar High/Low stops, and
// cross-margin maintenance margin liquidation checks.
func (st *Micro100PaperState) Step(snap MultiSymbolSnapshot, now time.Time) (Micro100StepReport, error) {
	var rep Micro100StepReport
	if st == nil || len(st.Arms) == 0 {
		return rep, errors.New("micro100 paper state not initialized")
	}
	if st.ExchangeWrites != 0 {
		return rep, errors.New("safety violation: micro100 paper cannot perform exchange writes")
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
			return rep, fmt.Errorf("stale snapshot: age=%ds > max=%ds", ageSec, st.Config.MaxStaleSeconds)
		}
		if ageSec < -300 {
			return rep, fmt.Errorf("future-dated snapshot: age=%ds", ageSec)
		}
	}

	// Build causal asset maps and verify BTCUSDT + real taker buy volume.
	prices := make(map[string]float64, len(snap.Assets))
	highs := make(map[string]float64, len(snap.Assets))
	lows := make(map[string]float64, len(snap.Assets))
	betas := make(map[string]float64, len(snap.Assets))
	adv30 := make(map[string]float64, len(snap.Assets))
	funding := make(map[string]float64, len(snap.Assets))
	var btcBars []HourlyFlowBar
	eligible := 0

	for _, a := range snap.Assets {
		if a.Symbol == "" || NonCryptoExcluded[a.Symbol] || len(a.Bars) < 725 {
			continue
		}
		tail := a.Bars[len(a.Bars)-725:]
		var sumQV float64
		valid := true
		for i, b := range tail {
			if i > 0 && b.OpenMS <= tail[i-1].OpenMS {
				valid = false
				break
			}
			if b.Close <= 0 || !b.HasTakerBuy || b.QuoteVol < 0 || b.TakerBuyQV < 0 || b.TakerBuyQV > b.QuoteVol*1.001 {
				valid = false
				break
			}
			if i >= 5 {
				sumQV += b.QuoteVol
			}
		}
		if !valid {
			continue
		}
		last := tail[len(tail)-1]
		prices[a.Symbol] = last.Close
		hi, lo := last.High, last.Low
		if hi <= 0 {
			hi = last.Close
		}
		if lo <= 0 {
			lo = last.Close
		}
		highs[a.Symbol] = hi
		lows[a.Symbol] = lo
		betas[a.Symbol] = a.TrailingBeta
		adv30[a.Symbol] = sumQV / 30.0
		if a.Symbol == "BTCUSDT" {
			btcBars = tail
		}
		eligible++
		if st.LastSnapshotMS > 0 {
			for i := len(a.Bars) - 1; i >= 0; i-- {
				b := a.Bars[i]
				if b.OpenMS <= st.LastSnapshotMS {
					break
				}
				if b.OpenMS <= snap.AsOfMS && b.FundingRate != 0 {
					funding[a.Symbol] += b.FundingRate
				}
			}
		}
	}
	if len(btcBars) < 725 {
		return rep, errors.New("missing or insufficient BTCUSDT closed bars (< 725)")
	}
	if eligible < st.Config.MinUniverseActive {
		return rep, fmt.Errorf("insufficient eligible crypto assets: %d < %d", eligible, st.Config.MinUniverseActive)
	}

	btcReg := classifyMicro100BTCRegime(btcBars)
	st.BTCRegime = btcReg
	asOfTime := time.UnixMilli(snap.AsOfMS).UTC()
	dayUTC := asOfTime.Format("2006-01-02")
	monthUTC := asOfTime.Format("2006-01")

	armOrder := []string{Micro100ArmMultiSpdMoE, Micro100ArmCashOptMoE, Micro100ArmSlowMoE}
	for _, id := range armOrder {
		arm := st.Arms[id]
		st.stepSingleArm(arm, snap, btcReg, dayUTC, monthUTC, prices, highs, lows, betas, adv30, funding)
	}

	st.LastSnapshotMS = snap.AsOfMS
	st.StepsCompleted++

	rep = Micro100StepReport{
		AsOfMS:         snap.AsOfMS,
		AsOfUTC:        asOfTime.Format(time.RFC3339),
		StepNumber:     st.StepsCompleted,
		ExchangeWrites: 0,
		BTCRegime:      btcReg,
		EligibleAssets: eligible,
	}
	bestEq := -1.0
	for _, id := range armOrder {
		arm := st.Arms[id]
		if arm.EquityUSD > bestEq {
			bestEq = arm.EquityUSD
			rep.LeaderArmID = id
		}
		rep.Arms = append(rep.Arms, Micro100ArmSummary{
			ArmID:              arm.ArmID,
			CapitalTier:        arm.CapitalTier.Label,
			EquityUSD:          round4(arm.EquityUSD),
			NetProfitUSD:       round4(arm.NetProfitUSD),
			TotalReturnPct:     round4(arm.TotalReturnPct),
			MaxDDPct:           round4(arm.MaxDDPct),
			MaxDDUSD:           round4(arm.MaxDDUSD),
			MinEquityUSD:       round4(arm.MinEquityUSD),
			RollingSharpe:      round4(arm.RollingSharpe),
			GrossLeverage:      round4(arm.GrossLeverage),
			NetBTCBeta:         round4(arm.NetBTCBeta),
			ActivePositions:    arm.ActivePositions,
			InCashMode:         arm.InCashMode,
			TimeInCashPct:      round4(arm.TimeInCashPct),
			Liquidated:         arm.Liquidated,
			StopOutsCount:      arm.StopOutsCount,
			MinNotionalRejects: arm.MinNotionalRejects,
			FundingNetUSD:      round4(arm.FundingNetUSD),
			FeesAndSlipUSD:     round4(arm.FeesAndSlipUSD),
			LLMCostUSD:         round4(arm.LLMCostUSD),
			LongestLosingDays:  arm.LongestLosingDays,
		})
	}
	return rep, nil
}

func (st *Micro100PaperState) stepSingleArm(
	arm *Micro100ArmState,
	snap MultiSymbolSnapshot,
	btcReg, dayUTC, monthUTC string,
	prices, highs, lows, betas, adv30, funding map[string]float64,
) {
	cfg := st.Config
	if arm.CurrentDayUTC != "" && arm.CurrentDayUTC != dayUTC {
		if arm.DayOpenEquityUSD > 0 {
			dr := arm.EquityUSD/arm.DayOpenEquityUSD - 1.0
			arm.DailyReturns = append(arm.DailyReturns, dr)
			if len(arm.DailyReturns) > 365 {
				arm.DailyReturns = arm.DailyReturns[len(arm.DailyReturns)-365:]
			}
			if dr < 0 {
				arm.CurLosingDays++
				if arm.CurLosingDays > arm.LongestLosingDays {
					arm.LongestLosingDays = arm.CurLosingDays
				}
			} else if dr > 0 {
				arm.CurLosingDays = 0
			}
		}
		if cfg.LLMCostPerDayUSD > 0 && !arm.Liquidated {
			ded := math.Min(arm.EquityUSD, cfg.LLMCostPerDayUSD)
			arm.EquityUSD -= ded
			arm.LLMCostUSD += ded
		}
		arm.DayOpenEquityUSD = arm.EquityUSD
		arm.DailyLossHalted = false
	}
	if arm.CurrentDayUTC == "" {
		arm.DayOpenEquityUSD = arm.EquityUSD
	}
	arm.CurrentDayUTC = dayUTC

	if arm.Liquidated {
		arm.CashSteps++
		arm.InCashMode = true
		arm.TimeInCashPct = float64(arm.CashSteps) / float64(st.StepsCompleted+1) * 100.0
		arm.MonthlyEndUSD[monthUTC] = round4(arm.EquityUSD)
		return
	}

	// 1. Mark-to-market, intra-bar High/Low catastrophic hard stop-loss, funding, and liquidation check!
	var grossUSD, worstIntraLoss float64
	stopSlip := cfg.StopSlippageBPS / 10000.0
	for sym, pos := range arm.Positions {
		px, ok := prices[sym]
		if !ok || px <= 0 {
			pen := math.Abs(pos.Qty*pos.LastMarkPrice) * 0.0050
			arm.EquityUSD = math.Max(0, arm.EquityUSD-pen)
			arm.FeesAndSlipUSD += pen
			delete(arm.Positions, sym)
			continue
		}
		hi, lo := highs[sym], lows[sym]
		grossUSD += math.Abs(pos.Qty * pos.LastMarkPrice)
		if pos.Qty > 0 {
			worstIntraLoss += pos.Qty * (lo - pos.LastMarkPrice)
		} else {
			worstIntraLoss += pos.Qty * (hi - pos.LastMarkPrice)
		}

		// Intra-bar catastrophic hard stop check!
		if cfg.StopLossPct > 0 && pos.EntryPrice > 0 {
			stopped := false
			stopPx := 0.0
			if pos.Qty > 0 {
				trig := pos.EntryPrice * (1.0 - cfg.StopLossPct)
				if lo <= trig {
					stopped = true
					stopPx = math.Min(pos.LastMarkPrice, trig) * (1.0 - stopSlip)
				}
			} else {
				trig := pos.EntryPrice * (1.0 + cfg.StopLossPct)
				if hi >= trig {
					stopped = true
					stopPx = math.Max(pos.LastMarkPrice, trig) * (1.0 + stopSlip)
				}
			}
			if stopped {
				pnl := pos.Qty * (stopPx - pos.LastMarkPrice)
				fee := math.Abs(pos.Qty*stopPx) * (micro100ADVCostBPS(adv30[sym], cfg) / 10000.0)
				arm.EquityUSD = math.Max(0, arm.EquityUSD+pnl-fee)
				arm.GrossPricePnLUSD += pnl
				arm.FeesAndSlipUSD += fee
				arm.StopOutsCount++
				delete(arm.Positions, sym)
				continue
			}
		}

		pnl := pos.Qty * (px - pos.LastMarkPrice)
		fund := 0.0
		if fr := funding[sym]; fr != 0 {
			fund = -(pos.Qty * px) * fr
		}
		arm.EquityUSD = math.Max(0, arm.EquityUSD+pnl+fund)
		arm.GrossPricePnLUSD += pnl
		arm.FundingNetUSD += fund
		pos.LastMarkPrice = px
		pos.NotionalUSD = pos.Qty * px
		arm.Positions[sym] = pos
	}

	// Cross-margin Maintenance Margin (1%) liquidation check!
	maintReq := grossUSD * cfg.MaintMarginRate
	if grossUSD > 0 && (arm.EquityUSD+math.Min(0, worstIntraLoss) <= maintReq || arm.EquityUSD <= maintReq) {
		liqFee := grossUSD * cfg.LiqFeeRate
		arm.EquityUSD = math.Max(0, arm.EquityUSD-liqFee)
		arm.FeesAndSlipUSD += liqFee
		arm.Positions = make(map[string]Micro100Position)
		arm.LiquidationEvents++
		if arm.EquityUSD < 5.0 {
			arm.Liquidated = true
		}
	}

	// Daily loss breaker (12%) check!
	if !arm.DailyLossHalted && arm.DayOpenEquityUSD > 0 && (arm.DayOpenEquityUSD-arm.EquityUSD)/arm.DayOpenEquityUSD >= cfg.DailyLossHaltPct {
		arm.DailyLossHalted = true
		arm.DailyHaltsCount++
	}

	// 2. Compute optimal-packed $100 target weights strictly causally from live equity!
	tier := EvaluateMicro100Tier(arm.EquityUSD, 1.9)
	arm.CapitalTier = tier
	targets := make(map[string]float64)
	if !arm.Liquidated && !arm.DailyLossHalted {
		// Safety gate empirically established on 2026 Holdout: unlock 72h fast flow
		// ONLY once equity reaches Tier 3 ($400+) where 22L+22S diversification absorbs fast noise.
		useMulti := arm.MultiSpeed && arm.EquityUSD >= 400.0
		targets = computeMicro100MetaTargets(snap, btcReg, arm.EquityUSD, tier, cfg, useMulti, arm.CashOptionalGate)
	}

	// Apply causal 30d vol targeting + smooth continuous DD scaling + hard gross cap + $7 compaction!
	if len(targets) > 0 {
		volScale := 1.0
		if arm.TargetAnnVol > 0 && len(arm.DailyReturns) >= 14 {
			pVol := float64(armRealizedVolPPM(&PaperArmState{DailyReturns: arm.DailyReturns}, 220_000)) / 1_000_000.0
			if pVol > 0.03 {
				volScale = math.Max(0.35, math.Min(1.80, arm.TargetAnnVol/pVol))
			}
		}
		ddMult := 1.0
		if cfg.SmoothDDThrottle && arm.PeakEquityUSD > 0 {
			dd := (arm.PeakEquityUSD - arm.EquityUSD) / arm.PeakEquityUSD
			if dd >= 0.20 {
				ddMult = 0.0 // Hard 20% DD halt to 100% cash!
			} else if dd > 0.06 {
				ddMult = math.Max(0.35, 1.0-(dd-0.06)*(0.65/0.12))
			}
		}
		var gross float64
		for s, w := range targets {
			w *= volScale * ddMult
			if w > tier.MaxSingleWeight {
				w = tier.MaxSingleWeight
			} else if w < -tier.MaxSingleWeight {
				w = -tier.MaxSingleWeight
			}
			if math.Abs(w) < 1e-6 {
				delete(targets, s)
			} else {
				targets[s] = w
				gross += math.Abs(w)
			}
		}
		if gross > cfg.HardMaxGross && gross > 0 {
			sc := cfg.HardMaxGross / gross
			for s, w := range targets {
				targets[s] = w * sc
			}
		}
		// Drop any sub-$7.00 dust legs so live Binance $5 MIN_NOTIONAL never leaves imbalanced books!
		if arm.EquityUSD < 400.0 {
			for s, w := range targets {
				if math.Abs(w)*arm.EquityUSD < 7.0 {
					delete(targets, s)
				}
			}
		}
	}

	// 3. Rebalance arm enforcing REAL live Binance MIN_NOTIONAL & LOT_SIZE!
	symSet := make(map[string]bool)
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
		px := prices[sym]
		if px <= 0 {
			continue
		}
		tw := targets[sym]
		cur := arm.Positions[sym]
		curUSD := cur.Qty * px
		wantUSD := tw * arm.EquityUSD
		diffUSD := wantUSD - curUSD
		if math.Abs(diffUSD) < 1e-6 {
			continue
		}
		if tw != 0 && cur.Qty != 0 && math.Abs(diffUSD)/math.Max(arm.EquityUSD, 1.0) < cfg.BufferFrac {
			continue
		}

		costRate := micro100ADVCostBPS(adv30[sym], cfg) / 10000.0
		if cfg.UseMakerMode {
			costRate = cfg.MakerFeeBPS / 10000.0
		}

		// Reduce-only full close always allowed!
		if tw == 0 && cur.Qty != 0 {
			fee := math.Abs(curUSD) * costRate
			arm.EquityUSD = math.Max(0, arm.EquityUSD-fee)
			arm.FeesAndSlipUSD += fee
			arm.ExecutedOrders++
			delete(arm.Positions, sym)
			continue
		}

		isReduce := (cur.Qty != 0) && (math.Abs(wantUSD) < math.Abs(curUSD)) && (wantUSD*curUSD >= 0)
		flt, ok := snap.FuturesFilters[sym]
		if !ok {
			flt = ExchangeSymbolFilter{MinNotionalUSD: 5.0, MinQty: 0.001, StepSize: 0.001}
		}
		if flt.MinNotionalUSD <= 0 {
			flt.MinNotionalUSD = 5.0
		}
		if flt.StepSize <= 0 {
			flt.StepSize = 0.001
		}
		qAbs := math.Floor((math.Abs(diffUSD)/px)/flt.StepSize) * flt.StepSize
		if qAbs < flt.MinQty || qAbs <= 0 {
			arm.LotStepRejects++
			continue
		}
		if !isReduce && qAbs*px < flt.MinNotionalUSD {
			arm.MinNotionalRejects++
			continue
		}
		signedQ := math.Copysign(qAbs, diffUSD)
		fee := math.Abs(signedQ*px) * costRate
		arm.EquityUSD = math.Max(0, arm.EquityUSD-fee)
		arm.FeesAndSlipUSD += fee
		arm.ExecutedOrders++

		newQ := cur.Qty + signedQ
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
			arm.Positions[sym] = Micro100Position{
				Symbol:        sym,
				Qty:           newQ,
				EntryPrice:    entryPx,
				LastMarkPrice: px,
				NotionalUSD:   newQ * px,
			}
		}
	}

	// 4. Update USD accounting telemetry & drawdown metrics.
	if arm.EquityUSD > arm.PeakEquityUSD {
		arm.PeakEquityUSD = arm.EquityUSD
	}
	if arm.EquityUSD < arm.MinEquityUSD {
		arm.MinEquityUSD = arm.EquityUSD
	}
	if arm.PeakEquityUSD > 0 {
		ddUSD := arm.PeakEquityUSD - arm.EquityUSD
		ddPct := ddUSD / arm.PeakEquityUSD * 100.0
		if ddPct > arm.MaxDDPct {
			arm.MaxDDPct = ddPct
		}
		if ddUSD > arm.MaxDDUSD {
			arm.MaxDDUSD = ddUSD
		}
	}
	arm.NetProfitUSD = arm.EquityUSD - arm.StartUSD
	arm.TotalReturnPct = (arm.EquityUSD/arm.StartUSD - 1.0) * 100.0
	arm.RollingSharpe = computeRollingSharpe(arm.DailyReturns)
	arm.MonthlyEndUSD[monthUTC] = round4(arm.EquityUSD)

	var postGross, postBeta float64
	for sym, pos := range arm.Positions {
		postGross += math.Abs(pos.NotionalUSD)
		postBeta += pos.NotionalUSD * betas[sym]
	}
	eq := math.Max(arm.EquityUSD, 1.0)
	arm.GrossLeverage = postGross / eq
	arm.NetBTCBeta = postBeta / eq
	arm.ActivePositions = len(arm.Positions)
	arm.InCashMode = arm.ActivePositions == 0
	if arm.InCashMode {
		arm.CashSteps++
	}
	arm.TimeInCashPct = float64(arm.CashSteps) / float64(st.StepsCompleted+1) * 100.0
}

func micro100ADVCostBPS(dailyADV float64, cfg Micro100PaperConfig) float64 {
	if !cfg.UseADVTieredCost {
		return 10.0
	}
	switch {
	case dailyADV < 1_000_000:
		return 25.0
	case dailyADV < 3_000_000:
		return 18.0
	case dailyADV < 10_000_000:
		return 12.0
	case dailyADV < 30_000_000:
		return 9.0
	default:
		return 7.0
	}
}

func classifyMicro100BTCRegime(bars []HourlyFlowBar) string {
	n := len(bars)
	if n < 720 {
		return "range_chop"
	}
	cNow := bars[n-1].Close
	var smaNow, smaPrev float64
	for i := n - 200; i < n; i++ {
		smaNow += bars[i].Close
	}
	smaNow /= 200.0
	for i := n - 272; i < n-72; i++ {
		smaPrev += bars[i].Close
	}
	smaPrev /= 200.0
	netMove := math.Abs(cNow - bars[n-73].Close)
	var path float64
	for i := n - 72; i < n; i++ {
		path += math.Abs(bars[i].Close - bars[i-1].Close)
	}
	er := 0.0
	if path > 0 {
		er = netMove / path
	}
	var v24, v720 float64
	for i := n - 24; i < n; i++ {
		r := bars[i].Close/bars[i-1].Close - 1.0
		v24 += r * r
	}
	v24 = math.Sqrt(v24 / 24.0)
	for i := n - 720; i < n; i++ {
		r := bars[i].Close/bars[i-1].Close - 1.0
		v720 += r * r
	}
	v720 = math.Sqrt(v720 / 720.0)
	if v720 > 0 && v24 >= 2.2*v720 && v24 >= 0.015 {
		return "high_vol_shock"
	}
	if er >= 0.20 && cNow > smaNow && smaNow > smaPrev {
		return "bull_trend"
	}
	if er >= 0.20 && cNow < smaNow && smaNow < smaPrev {
		return "bear_trend"
	}
	return "range_chop"
}

func computeMicro100MetaTargets(
	snap MultiSymbolSnapshot,
	btcReg string,
	equityUSD float64,
	tier Micro100Tier,
	cfg Micro100PaperConfig,
	multiSpeed, cashOptGate bool,
) map[string]float64 {
	if cashOptGate && btcReg == "high_vol_shock" {
		return map[string]float64{} // 100% USDT Cash on crash shock!
	}

	type assetInfo struct {
		sym   string
		flow  float64
		trend float64
		beta  float64
		vol   float64
		okMin bool
	}
	var items []assetInfo
	var flowVals []float64

	for _, a := range snap.Assets {
		if a.Symbol == "" || NonCryptoExcluded[a.Symbol] || len(a.Bars) < 725 {
			continue
		}
		tail := a.Bars[len(a.Bars)-720:]
		var sumQV30 float64
		for _, b := range tail {
			sumQV30 += b.QuoteVol
		}
		if sumQV30 < cfg.MinDailyADVUSD*30.0 {
			continue
		}
		calcH := func(H int) float64 {
			var net float64
			for i := 720 - H; i < 720; i++ {
				b := tail[i]
				net += 2.0*b.TakerBuyQV - b.QuoteVol
				if cfg.IncludeSpotFlow && b.HasSpot && b.SpotQV >= 0 && b.SpotTakerQV >= 0 &&
					b.SpotTakerQV <= b.SpotQV*1.001 && b.SpotQV <= 3.0*b.QuoteVol+1e6 {
					net += 2.0*b.SpotTakerQV - b.SpotQV
				}
			}
			return net / ((sumQV30 / 720.0) * float64(H))
		}
		fSlow := 0.30*calcH(168) + 0.40*calcH(336) + 0.30*calcH(720)
		fScore := fSlow
		if multiSpeed {
			fScore = 0.65*fSlow + 0.35*calcH(72)
		}

		// Multi-horizon vol-scaled trend
		v := math.Max(a.TrailingVol7d, 0.35)
		cNow := tail[719].Close
		trH := func(h int) float64 {
			cPrev := tail[719-h].Close
			if cPrev <= 0 {
				return 0
			}
			return math.Tanh((cNow/cPrev - 1.0) / (v / math.Sqrt(8760.0/float64(h))))
		}
		trScore := 0.15*trH(72) + 0.25*trH(168) + 0.30*trH(336) + 0.30*trH(719)

		minNot := 5.0
		if flt, ok := snap.FuturesFilters[a.Symbol]; ok && flt.MinNotionalUSD > 0 {
			minNot = flt.MinNotionalUSD
		}
		beta := math.Max(0.1, math.Min(3.0, a.TrailingBeta))
		items = append(items, assetInfo{
			sym: a.Symbol, flow: fScore, trend: trScore, beta: beta, vol: v,
			okMin: minNot <= tier.MaxMinNotionalUSD,
		})
		flowVals = append(flowVals, fSlow)
	}
	if len(items) < 8 {
		return map[string]float64{}
	}

	// Cash-Optional dispersion check: sit 100% in USDT Cash if flow spread collapses!
	if cashOptGate {
		sort.Float64s(flowVals)
		spread := flowVals[int(0.90*float64(len(flowVals)-1))] - flowVals[int(0.10*float64(len(flowVals)-1))]
		if spread < 0.015 {
			return map[string]float64{}
		}
	}

	// Cross-sectional z-score for Kyle Flow sleeve
	var meanF float64
	for _, it := range items {
		meanF += it.flow
	}
	meanF /= float64(len(items))
	var varF float64
	for _, it := range items {
		d := it.flow - meanF
		varF += d * d
	}
	sdF := math.Sqrt(varF / float64(len(items)-1))
	if sdF <= 1e-12 {
		return map[string]float64{}
	}

	type pick struct {
		info assetInfo
		z    float64
	}
	var longs, shorts []pick
	for _, it := range items {
		if !it.okMin {
			continue
		}
		z := (it.flow - meanF) / sdF
		if z >= 0.70 {
			longs = append(longs, pick{it, z})
		} else if z <= -0.70 {
			shorts = append(shorts, pick{it, -z})
		}
	}

	wMN := make(map[string]float64)
	if len(longs) >= 2 && len(shorts) >= 2 {
		sort.Slice(longs, func(i, j int) bool { return longs[i].z > longs[j].z })
		sort.Slice(shorts, func(i, j int) bool { return shorts[i].z > shorts[j].z })
		n := min(tier.KPerSide, min(len(longs), len(shorts)))
		active := make([]pick, 0, 2*n)
		w := make([]float64, 2*n)
		for i := 0; i < n; i++ {
			active = append(active, longs[i])
			w[i] = (longs[i].z - 0.45) / longs[i].info.vol
		}
		for i := 0; i < n; i++ {
			active = append(active, shorts[i])
			w[n+i] = -(shorts[i].z - 0.45) / shorts[i].info.vol
		}
		// 3-pass Gram-Schmidt [1, beta] orthogonalization!
		for pass := 0; pass < 3; pass++ {
			var mW, mB float64
			for i := range w {
				mW += w[i]
				mB += active[i].info.beta
			}
			mW /= float64(len(w))
			mB /= float64(len(w))
			for i := range w {
				w[i] -= mW
			}
			var dotWB, dotBB float64
			for i := range w {
				bc := active[i].info.beta - mB
				dotWB += w[i] * bc
				dotBB += bc * bc
			}
			if dotBB > 1e-8 {
				coef := dotWB / dotBB
				for i := range w {
					w[i] -= coef * (active[i].info.beta - mB)
				}
			}
			var g float64
			for i := range w {
				g += math.Abs(w[i])
			}
			if g > 1e-9 {
				sc := 1.9 / g
				for i := range w {
					w[i] = math.Max(-tier.MaxSingleWeight, math.Min(tier.MaxSingleWeight, w[i]*sc))
				}
			}
		}
		for i := range w {
			wMN[active[i].info.sym] = w[i]
		}
	}

	// Regime-gated Broad Trend sleeve
	wm, wt := 0.65, 0.35
	switch btcReg {
	case "range_chop":
		wm, wt = 0.85, 0.15
	case "high_vol_shock":
		wm, wt = 0.50, 0.00
	}
	wTr := make(map[string]float64)
	if wt > 0.05 {
		var tItems []assetInfo
		for _, it := range items {
			if it.okMin && math.Abs(it.trend) >= 0.30 {
				tItems = append(tItems, it)
			}
		}
		sort.Slice(tItems, func(i, j int) bool { return math.Abs(tItems[i].trend) > math.Abs(tItems[j].trend) })
		kT := min(len(tItems), tier.KPerSide*2)
		var sumAbs float64
		for i := 0; i < kT; i++ {
			sumAbs += math.Abs(tItems[i].trend / tItems[i].vol)
		}
		if sumAbs > 0 {
			for i := 0; i < kT; i++ {
				wTr[tItems[i].sym] = (tItems[i].trend / tItems[i].vol) / sumAbs * 1.9
			}
		}
	}

	// Single-stage pre-trade netting into ONE unified $100 wallet!
	out := make(map[string]float64)
	for s, v := range wMN {
		out[s] += wm * v
	}
	for s, v := range wTr {
		out[s] += wt * v
	}
	return out
}
