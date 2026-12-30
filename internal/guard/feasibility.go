package guard

import (
	"math"
	"math/big"
)

// FeasibilityInput describes a candidate trade and account constraints for
// exact integer small-account feasibility analysis (BTCUSDT 0.10-USDT ticks,
// 0.001-BTC lots, micro-USDT balances).
type FeasibilityInput struct {
	BalanceMicroUSDT     int64
	RiskPct              int64 // millionths of a percent (3_000_000 = 3%)
	Leverage             uint32
	EntryTicks           int64
	StopTicks            int64
	ATR15Ticks           int64
	Kind                 string // "post_only", "limit", or "market"
	Fees                 FeeSchedule
	StopSlippageBPS      uint32
	FundingBufferBPS     uint32
	MinLotStep           int64 // defaults to 1 (0.001 BTC) when <= 0
	MinNotionalMicroUSDT int64 // optional exchange minimum notional filter
	MaxFeeToRisk         float64
}

// FeasibilityReport records whether a trade is mathematically executable under
// exchange lot filters, fee-to-risk limits, noise floor, and realizable risk
// budget without rounding lot size upward or inflating leverage.
type FeasibilityReport struct {
	Feasible                 bool   `json:"feasible"`
	Reason                   string `json:"reason,omitempty"`
	BudgetMicroUSDT          int64  `json:"budget_micro_usdt"`
	NotionalPerLotMicroUSDT  int64  `json:"notional_per_lot_micro_usdt"`
	PriceRiskPerLotMicroUSDT int64  `json:"price_risk_per_lot_micro_usdt"`
	FeePerLotMicroUSDT       int64  `json:"fee_per_lot_micro_usdt"`
	SlipPerLotMicroUSDT      int64  `json:"slip_per_lot_micro_usdt"`
	FundingPerLotMicroUSDT   int64  `json:"funding_per_lot_micro_usdt"`
	TotalRiskPerLotMicroUSDT int64  `json:"total_risk_per_lot_micro_usdt"`
	MaxLots                  int64  `json:"max_lots"`
	RealizableRiskMicroUSDT  int64  `json:"realizable_risk_micro_usdt"`
	CanPartialThird          bool   `json:"can_partial_third"`
	MinStopTicksForFeeRule   int64  `json:"min_stop_ticks_for_fee_rule"`
	MinStopTicksForATR       int64  `json:"min_stop_ticks_for_atr"`
	MaxStopTicksForBudget    int64  `json:"max_stop_ticks_for_budget"`
}

// EvaluateFeasibility computes exact integer feasibility and maximum lot size
// for a proposed entry. It never rounds lot size upward to satisfy filters.
func EvaluateFeasibility(in FeasibilityInput) FeasibilityReport {
	var r FeasibilityReport
	step := in.MinLotStep
	if step <= 0 {
		step = 1
	}
	maxFee := in.MaxFeeToRisk
	if maxFee <= 0 {
		maxFee = 0.20
	}
	if in.BalanceMicroUSDT <= 0 || in.RiskPct <= 0 || in.RiskPct > percentScale {
		r.Reason = "policy_risk_budget"
		return r
	}
	if in.Leverage == 0 || in.Leverage > MaxLeverage {
		r.Reason = "leverage_not_allowed"
		return r
	}
	if in.EntryTicks <= 0 || in.StopTicks <= 0 || in.EntryTicks == in.StopTicks {
		r.Reason = "price_or_stop_invalid"
		return r
	}
	var entryBPS, exitBPS uint32
	switch in.Kind {
	case "limit", "post_only":
		entryBPS, exitBPS = in.Fees.MakerBPS, in.Fees.TakerBPS
	case "market":
		entryBPS, exitBPS = in.Fees.TakerBPS, in.Fees.TakerBPS
	default:
		r.Reason = "order_type_invalid"
		return r
	}
	if entryBPS == 0 && exitBPS == 0 {
		r.Reason = "fees_unavailable"
		return r
	}

	budgetU64 := mulDiv(uint64(in.BalanceMicroUSDT), uint64(in.RiskPct), percentScale)
	if budgetU64 == 0 || budgetU64 > math.MaxInt64 {
		r.Reason = "policy_risk_budget"
		return r
	}
	r.BudgetMicroUSDT = int64(budgetU64)

	notionalPerLot := new(big.Int).Mul(big.NewInt(in.EntryTicks), big.NewInt(100))
	if !notionalPerLot.IsInt64() {
		r.Reason = "notional_overflow"
		return r
	}
	r.NotionalPerLotMicroUSDT = notionalPerLot.Int64()

	stopNotionalPerLot := new(big.Int).Mul(big.NewInt(in.StopTicks), big.NewInt(100))
	if !stopNotionalPerLot.IsInt64() {
		r.Reason = "notional_overflow"
		return r
	}

	distance := positiveDifference(in.EntryTicks, in.StopTicks)
	priceRiskPerLot := new(big.Int).Mul(big.NewInt(distance), big.NewInt(100))
	if !priceRiskPerLot.IsInt64() {
		r.Reason = "risk_overflow"
		return r
	}
	r.PriceRiskPerLotMicroUSDT = priceRiskPerLot.Int64()
	r.FeePerLotMicroUSDT = RoundTripFeeMicroUSDT(r.NotionalPerLotMicroUSDT, entryBPS, exitBPS)
	r.SlipPerLotMicroUSDT = RoundTripFeeMicroUSDT(stopNotionalPerLot.Int64(), in.StopSlippageBPS, 0)
	r.FundingPerLotMicroUSDT = RoundTripFeeMicroUSDT(r.NotionalPerLotMicroUSDT, in.FundingBufferBPS, 0)

	totalPerLot := new(big.Int).Add(big.NewInt(r.PriceRiskPerLotMicroUSDT), big.NewInt(r.FeePerLotMicroUSDT))
	totalPerLot.Add(totalPerLot, big.NewInt(r.SlipPerLotMicroUSDT))
	totalPerLot.Add(totalPerLot, big.NewInt(r.FundingPerLotMicroUSDT))
	if !totalPerLot.IsInt64() || totalPerLot.Sign() <= 0 {
		r.Reason = "risk_overflow"
		return r
	}
	r.TotalRiskPerLotMicroUSDT = totalPerLot.Int64()

	// Minimum stop distance required by the fee-to-risk ceiling:
	// fee * 1_000_000 <= ceiling * (stopTicks * 100)
	ceilingPPM := int64(math.Round(maxFee * 1_000_000))
	if ceilingPPM > 0 && ceilingPPM <= 1_000_000 {
		num := new(big.Int).Mul(big.NewInt(r.FeePerLotMicroUSDT), big.NewInt(1_000_000))
		den := new(big.Int).Mul(big.NewInt(ceilingPPM), big.NewInt(100))
		num.Add(num, new(big.Int).Sub(den, big.NewInt(1)))
		num.Div(num, den)
		if num.IsInt64() {
			r.MinStopTicksForFeeRule = num.Int64()
		}
	}

	// Minimum stop distance required by 1.2 * ATR15m: ceil(ATR15 * 6 / 5).
	if in.ATR15Ticks > 0 {
		r.MinStopTicksForATR = (in.ATR15Ticks*6 + 4) / 5
	}

	// Maximum stop distance that still fits one minimum lot inside the budget
	// after non-price costs (fees + slippage + funding) for one step.
	fixedCostStep := new(big.Int).Add(big.NewInt(r.FeePerLotMicroUSDT), big.NewInt(r.SlipPerLotMicroUSDT))
	fixedCostStep.Add(fixedCostStep, big.NewInt(r.FundingPerLotMicroUSDT))
	fixedCostStep.Mul(fixedCostStep, big.NewInt(step))
	rem := new(big.Int).Sub(big.NewInt(r.BudgetMicroUSDT), fixedCostStep)
	if rem.Sign() > 0 {
		denom := new(big.Int).Mul(big.NewInt(step), big.NewInt(100))
		maxDist := new(big.Int).Div(rem, denom)
		if maxDist.IsInt64() {
			r.MaxStopTicksForBudget = maxDist.Int64()
		}
	}

	// Compute max lots by budget and by notional cap, floored to step.
	maxByBudget := r.BudgetMicroUSDT / r.TotalRiskPerLotMicroUSDT
	maxByNotionalU64 := mulDiv(uint64(in.BalanceMicroUSDT), uint64(in.Leverage), 100) / uint64(in.EntryTicks)
	maxLots := maxByBudget
	if maxByNotionalU64 < uint64(maxLots) {
		maxLots = int64(maxByNotionalU64)
	}
	maxLots = (maxLots / step) * step
	r.MaxLots = maxLots
	r.CanPartialThird = maxLots >= 3*step
	if maxLots > 0 {
		r.RealizableRiskMicroUSDT = maxLots * r.TotalRiskPerLotMicroUSDT
	}

	// Evaluate rejection reasons in deterministic priority order.
	if in.ATR15Ticks > 0 && !productGE(uint64(distance), 5, uint64(in.ATR15Ticks), 6) {
		r.Reason = "stop_inside_noise"
		return r
	}
	if v := CheckFeeToRisk(r.FeePerLotMicroUSDT, r.PriceRiskPerLotMicroUSDT, maxFee); !v.Allowed() {
		r.Reason = v.Clause
		return r
	}
	if maxLots < step {
		if maxByNotionalU64 < uint64(step) {
			r.Reason = "infeasible_notional_cap"
		} else {
			r.Reason = "infeasible_budget_below_min_lot"
		}
		return r
	}
	if in.MinNotionalMicroUSDT > 0 {
		maxNotional := new(big.Int).Mul(big.NewInt(maxLots), big.NewInt(r.NotionalPerLotMicroUSDT))
		if maxNotional.Cmp(big.NewInt(in.MinNotionalMicroUSDT)) < 0 {
			r.Reason = "infeasible_below_min_notional"
			return r
		}
	}
	r.Feasible = true
	return r
}
