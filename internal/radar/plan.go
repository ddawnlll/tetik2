package radar

// Strategy is the playbook that produced a plan.
type Strategy string

const (
	// StrategyEarlyMove is the first leg after a fresh breakout.
	StrategyEarlyMove Strategy = "early_move"
	// StrategyTrendRider is a pullback inside an established trend.
	StrategyTrendRider Strategy = "trend_rider"
	// StrategyPostPumpReversal fades a blow-off top.
	StrategyPostPumpReversal Strategy = "post_pump_reversal"
)

// EntryKind is how a plan enters.
type EntryKind string

const (
	// EntryMarket takes the next open.
	EntryMarket EntryKind = "market"
	// EntryLimit rests at a level for a limited time.
	EntryLimit EntryKind = "limit"
)

// PlanCfg holds sizing and cost parameters for a paper opportunity.
type PlanCfg struct {
	EquityMicroUSDT     int64 `json:"equity_micro_usdt"`
	RiskPPM             int64 `json:"risk_ppm"`
	MaxLeverage         int64 `json:"max_leverage"`
	TakerBPS            int64 `json:"taker_bps"`
	MakerBPS            int64 `json:"maker_bps"`
	SlippageBPS         int64 `json:"slippage_bps"`
	MinNotionalMicroUSD int64 `json:"min_notional_micro_usdt"`
	AllowUnfundedShorts bool  `json:"allow_unfunded_shorts"`
	StepE8              int64 `json:"step_e8"`
}

// DefaultPlanCfg is the conservative research sizing used by the radar.
func DefaultPlanCfg() PlanCfg {
	return PlanCfg{
		EquityMicroUSDT:     1_000_000_000,
		RiskPPM:             5_000,
		MaxLeverage:         5,
		TakerBPS:            5,
		MakerBPS:            2,
		SlippageBPS:         2,
		MinNotionalMicroUSD: 5_000_000,
		StepE8:              100_000,
	}
}

// TradePlan is a sized paper trade. GrossRPPM and NetRPPM reflect the target
// scenario geometry ("target_scenario_uncalibrated"), NOT realized win
// probability or statistical expectancy, until an empirical calibration
// (Empirical) is explicitly attached.
type TradePlan struct {
	Symbol          string             `json:"symbol"`
	Side            Side               `json:"side"`
	Strategy        Strategy           `json:"strategy"`
	AtMS            int64              `json:"at_ms"`
	Entry           int64              `json:"entry_e8"`
	EntryKind       EntryKind          `json:"entry_kind"`
	EntryValidMS    int64              `json:"entry_valid_ms"`
	Stop            int64              `json:"stop_e8"`
	Target          int64              `json:"target_e8"`
	PartialPrice    *int64             `json:"partial_price_e8,omitempty"`
	PartialSharePPM *int64             `json:"partial_share_ppm,omitempty"`
	QtyE8           int64              `json:"qty_e8"`
	NotionalMicro   int64              `json:"notional_micro_usdt"`
	RiskMicro       int64              `json:"risk_micro_usdt"`
	GrossRPPM       int64              `json:"gross_r_ppm"`
	CostPPM         int64              `json:"cost_ppm"`
	FeeRPPM         int64              `json:"fee_r_ppm"`
	NetRPPM         int64              `json:"net_r_ppm"`
	RBasis          string             `json:"r_basis"`
	Calibrated      bool               `json:"calibrated"`
	Empirical       *EmpiricalEstimate `json:"empirical,omitempty"`
	HoldMS          int64              `json:"hold_ms"`
}

// AttachEmpirical attaches historical calibration metrics to the plan without
// altering its target-scenario geometric fields.
func (p *TradePlan) AttachEmpirical(est EmpiricalEstimate) {
	if p == nil {
		return
	}
	copyEst := est
	p.Empirical = &copyEst
	p.Calibrated = est.FilledCount > 0
}

// Partial returns the optional partial exit as price and share.
func (p TradePlan) Partial() (int64, int64, bool) {
	if p.PartialPrice == nil || p.PartialSharePPM == nil {
		return 0, 0, false
	}
	return *p.PartialPrice, *p.PartialSharePPM, true
}

// BuildPlan builds a plan from the newest bars and a ready candidate.
//
// It returns nil when the setup is not tradable: no structure, an over-wide
// stop, a negative net R, or an order below the minimum notional.
func BuildPlan(bars []Bar, candidate *Candidate, cfg PlanCfg) *TradePlan {
	if len(bars) < 20 || cfg.StepE8 <= 0 || candidate == nil {
		return nil
	}
	side := candidate.Side
	closePrice := bars[len(bars)-1].Close
	if closePrice <= 0 || candidate.Snapshot.ATR <= 0 {
		return nil
	}
	strategy, ok := chooseStrategy(candidate, cfg)
	if !ok {
		return nil
	}
	entry := closePrice
	entryKind := EntryMarket
	entryValid := int64(0)
	switch strategy {
	case StrategyEarlyMove:
		level := candidate.Snapshot.BreakoutHigh
		if side == Short {
			level = candidate.Snapshot.BreakoutLow
		}
		if side == Long && level > closePrice {
			level = closePrice
		}
		if side == Short && level < closePrice {
			level = closePrice
		}
		if absDiff(closePrice, level) > satMul(candidate.Snapshot.ATR, 2) {
			return nil
		}
		entry, entryKind, entryValid = level, EntryLimit, H1MS
	case StrategyTrendRider:
		pullback := satSub(closePrice, candidate.Snapshot.ATR/2)
		if side == Short {
			pullback = satAdd(closePrice, candidate.Snapshot.ATR/2)
		}
		entry, entryKind, entryValid = pullback, EntryLimit, 2*H1MS
	case StrategyPostPumpReversal:
		entry, entryKind, entryValid = closePrice, EntryMarket, 0
	}

	lookback := 12
	if strategy == StrategyEarlyMove {
		lookback = 6
	}
	window := bars[len(bars)-lookback:]
	atrValue := candidate.Snapshot.ATR
	buffer := atrValue / 4
	minimumDistance := satMul(atrValue, 6) / 5
	if strategy == StrategyTrendRider {
		minimumDistance = satMul(atrValue, 9) / 5
	} else if strategy == StrategyPostPumpReversal {
		minimumDistance = satMul(atrValue, 3) / 2
	}

	var stop int64
	if side == Long {
		low := entry
		for _, bar := range window {
			if bar.Low < low {
				low = bar.Low
			}
		}
		stop = satSub(low, buffer)
		if floor := satSub(entry, minimumDistance); stop > floor {
			stop = floor
		}
	} else {
		high := entry
		for _, bar := range window {
			if bar.High > high {
				high = bar.High
			}
		}
		stop = satAdd(high, buffer)
		if ceiling := satAdd(entry, minimumDistance); stop < ceiling {
			stop = ceiling
		}
	}
	var distance int64
	if side == Long && stop < entry {
		distance = satSub(entry, stop)
	} else if side == Short && stop > entry {
		distance = satSub(stop, entry)
	} else {
		return nil
	}
	if distance < minimumDistance || distance > satMul(atrValue, 4) {
		return nil
	}

	targetRPPM := int64(2_000_000)
	expectedRPPM := int64(2_000_000)
	holdMS := int64(8 * H1MS)
	var partialPrice, partialShare *int64
	if strategy == StrategyTrendRider {
		targetRPPM = 2_500_000
		expectedRPPM = 2_000_000
		price := rPrice(entry, distance, side, 1_500_000)
		share := int64(500_000)
		partialPrice, partialShare = &price, &share
		holdMS = 24 * H1MS
	} else if strategy == StrategyPostPumpReversal {
		targetRPPM = 1_500_000
		expectedRPPM = 1_500_000
		holdMS = 12 * H1MS
	}
	target := rPrice(entry, distance, side, targetRPPM)

	totalCostPPM := (cfg.TakerBPS + cfg.SlippageBPS) * 2 * 100
	if entryKind == EntryLimit {
		totalCostPPM = (cfg.MakerBPS + cfg.TakerBPS + cfg.SlippageBPS) * 100
	}
	feeRPPM := mulDiv(totalCostPPM, entry, distance)
	netRPPM := satSub(expectedRPPM, feeRPPM)
	minimumNet := int64(1_000_000)
	if strategy == StrategyTrendRider {
		minimumNet = 1_500_000
	}
	if netRPPM < minimumNet {
		return nil
	}

	riskMicro := mulDiv(cfg.EquityMicroUSDT, cfg.RiskPPM, 1_000_000)
	effectiveDistance := satAdd(distance, mulDiv(entry, totalCostPPM, 1_000_000))
	if effectiveDistance <= 0 {
		return nil
	}
	qtyE8 := mulDiv(riskMicro, 10_000_000_000, effectiveDistance)
	maxNotional := satMul(cfg.EquityMicroUSDT, cfg.MaxLeverage)
	maxQtyByNotional := mulDiv(maxNotional, 10_000_000_000, entry)
	if qtyE8 > maxQtyByNotional {
		qtyE8 = maxQtyByNotional
	}
	qtyE8 = qtyE8 / cfg.StepE8 * cfg.StepE8
	if qtyE8 < cfg.StepE8 {
		return nil
	}
	notional := mulDiv(qtyE8, entry, 10_000_000_000)
	if notional < cfg.MinNotionalMicroUSD {
		return nil
	}
	plannedRisk := mulDiv(effectiveDistance, qtyE8, 10_000_000_000)
	if plannedRisk <= 0 {
		return nil
	}

	return &TradePlan{
		Symbol:          candidate.Symbol,
		Side:            side,
		Strategy:        strategy,
		AtMS:            candidate.AtMS,
		Entry:           entry,
		EntryKind:       entryKind,
		EntryValidMS:    entryValid,
		Stop:            stop,
		Target:          target,
		PartialPrice:    partialPrice,
		PartialSharePPM: partialShare,
		QtyE8:           qtyE8,
		NotionalMicro:   notional,
		RiskMicro:       plannedRisk,
		GrossRPPM:       targetRPPM,
		CostPPM:         totalCostPPM,
		FeeRPPM:         feeRPPM,
		NetRPPM:         netRPPM,
		RBasis:          "target_scenario_uncalibrated",
		Calibrated:      false,
		HoldMS:          holdMS,
	}
}

func rPrice(entry, distance int64, side Side, rPPM int64) int64 {
	move := mulDiv(distance, rPPM, 1_000_000)
	if side == Long {
		return satAdd(entry, move)
	}
	return satSub(entry, move)
}

func chooseStrategy(candidate *Candidate, cfg PlanCfg) (Strategy, bool) {
	if candidate.Kind == KindTrap {
		return "", false
	}
	snapshot := &candidate.Snapshot
	if candidate.Side == Short {
		if candidate.Kind == KindSqueeze && candidate.Phase == PhaseExhausted && snapshot.FundingPPB != nil {
			return StrategyPostPumpReversal, true
		}
		if cfg.AllowUnfundedShorts &&
			candidate.Phase == PhaseEarly &&
			snapshot.BelowLow &&
			snapshot.CloseLocPPM < 400_000 &&
			snapshot.DistLowPPM <= satMul(snapshot.ATRPPM, 2) &&
			snapshot.VolRatioPPM >= 1_500_000 &&
			snapshot.Ret4hPPM < 0 {
			return StrategyEarlyMove, true
		}
		return "", false
	}
	switch candidate.Phase {
	case PhasePre, PhaseExhausted:
		return "", false
	case PhaseEarly:
		if !snapshot.AboveHigh ||
			snapshot.CloseLocPPM < 600_000 ||
			snapshot.DistHighPPM > satMul(snapshot.ATRPPM, 2) ||
			snapshot.VolRatioPPM < 1_500_000 {
			return "", false
		}
		return StrategyEarlyMove, true
	case PhaseContinuation:
		if snapshot.CloseLocPPM > 750_000 || abs64(snapshot.Ret4hPPM) > 100_000 {
			return "", false
		}
		return StrategyTrendRider, true
	}
	return "", false
}
