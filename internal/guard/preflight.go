package guard

import (
	"math"
	"math/big"
	"sync"
	"time"
)

// Order is resolved from a single version of the market dossier before preflight.
type Order struct {
	Direction, Lots, Entry, Stop, Target int64
	Leverage                             uint32
	Kind                                 string
}

// FeeSchedule holds per-side commission rates in basis points, loaded from config/tetik.toml.
type FeeSchedule struct {
	MakerBPS uint32
	TakerBPS uint32
}

// PreflightView is authoritative context for a proposed entry.
// When BalanceMicroUSDT and RiskPct are nonzero, Grant also enforces that
// realizable risk (price stop distance + round-trip fees + stop slippage +
// funding buffer) fits within the integer risk budget.
type PreflightView struct {
	Version          uint64
	ATR15Ticks       int64
	Range            bool
	RangePositionPct int
	NoTrade          bool
	MaxLots          int64
	Fees             FeeSchedule
	BalanceMicroUSDT int64
	RiskPct          int64
	StopSlippageBPS  uint32
	FundingBufferBPS uint32
}

// Preflight grants are exact, single-use, and invalidated by a state version change.
type Preflight struct {
	mu        sync.Mutex
	order     Order
	version   uint64
	at        time.Time
	available bool
}

// RoundTripFeeMicroUSDT returns round-trip commission in micro-USDT, rounded up
// so fee drag is never understated, matching Rust preflight::round_trip_fee_micro_usdt.
func RoundTripFeeMicroUSDT(notionalMicroUSDT int64, entryBPS, exitBPS uint32) int64 {
	if notionalMicroUSDT <= 0 {
		return 0
	}
	bps := big.NewInt(int64(entryBPS) + int64(exitBPS))
	num := new(big.Int).Mul(big.NewInt(notionalMicroUSDT), bps)
	num.Add(num, big.NewInt(9_999))
	num.Div(num, big.NewInt(10_000))
	if !num.IsInt64() {
		return math.MaxInt64
	}
	return num.Int64()
}

// CheckFeeToRisk rejects an order whose round-trip fee exceeds maxFeeToRisk of
// its stop risk using exact integer parts-per-million cross-multiplication,
// matching Rust preflight::check_fee_to_risk.
func CheckFeeToRisk(feeMicroUSDT, riskMicroUSDT int64, maxFeeToRisk float64) Verdict {
	if math.IsNaN(maxFeeToRisk) || math.IsInf(maxFeeToRisk, 0) || maxFeeToRisk <= 0 || maxFeeToRisk > 1 {
		return deny("fee_ceiling_invalid")
	}
	ceiling := int64(math.Round(maxFeeToRisk * 1_000_000))
	if ceiling <= 0 || ceiling > 1_000_000 {
		return deny("fee_ceiling_invalid")
	}
	if feeMicroUSDT < 0 || riskMicroUSDT <= 0 {
		return deny("fee_to_risk_unmeasurable")
	}
	scaledFee := new(big.Int).Mul(big.NewInt(feeMicroUSDT), big.NewInt(1_000_000))
	ceilingRisk := new(big.Int).Mul(big.NewInt(ceiling), big.NewInt(riskMicroUSDT))
	if scaledFee.Cmp(ceilingRisk) > 0 {
		return deny("fee_to_risk_high")
	}
	return Verdict{}
}

// Grant evaluates conservative default fee, noise, regime, and directive rules.
func (p *Preflight) Grant(order Order, v PreflightView, now time.Time) Verdict {
	p.mu.Lock()
	defer p.mu.Unlock()
	if order.Entry <= 0 || order.Lots <= 0 || order.Direction != 1 && order.Direction != -1 || order.Leverage < 1 || order.Leverage > MaxLeverage {
		return deny("order_invalid")
	}
	if v.Fees.MakerBPS == 0 && v.Fees.TakerBPS == 0 {
		return deny("fees_unavailable")
	}
	var entryBPS, exitBPS uint32
	switch order.Kind {
	case "limit", "post_only":
		entryBPS, exitBPS = v.Fees.MakerBPS, v.Fees.TakerBPS
	case "market":
		entryBPS, exitBPS = v.Fees.TakerBPS, v.Fees.TakerBPS
	default:
		return deny("order_type_invalid")
	}
	if order.Stop != 0 {
		if order.Stop < 0 || order.Stop == order.Entry {
			return deny("stop_invalid")
		}
		if !protective(order.Direction, order.Entry, order.Stop) {
			return deny("stop_not_protective")
		}
		if v.ATR15Ticks <= 0 {
			return deny("atr_unavailable")
		}
		distance := uint64(positiveDifference(order.Entry, order.Stop))
		if !productGE(distance, 5, uint64(v.ATR15Ticks), 6) {
			return deny("stop_inside_noise")
		}
		notional := new(big.Int).Mul(big.NewInt(order.Entry), big.NewInt(order.Lots))
		notional.Mul(notional, big.NewInt(100))
		notionalI64 := int64(math.MaxInt64)
		if notional.IsInt64() {
			notionalI64 = notional.Int64()
		}
		risk := new(big.Int).Mul(big.NewInt(int64(distance)), big.NewInt(order.Lots))
		risk.Mul(risk, big.NewInt(100))
		riskI64 := int64(math.MaxInt64)
		if risk.IsInt64() {
			riskI64 = risk.Int64()
		}
		fee := RoundTripFeeMicroUSDT(notionalI64, entryBPS, exitBPS)
		if verdict := CheckFeeToRisk(fee, riskI64, 0.20); !verdict.Allowed() {
			return verdict
		}
		if v.BalanceMicroUSDT > 0 && v.RiskPct > 0 {
			if v.RiskPct > percentScale {
				return deny("policy_risk_budget")
			}
			budget := mulDiv(uint64(v.BalanceMicroUSDT), uint64(v.RiskPct), percentScale)
			if budget == 0 {
				return deny("policy_risk_budget")
			}
			stopNotional := new(big.Int).Mul(big.NewInt(order.Stop), big.NewInt(order.Lots))
			stopNotional.Mul(stopNotional, big.NewInt(100))
			stopNotionalI64 := int64(math.MaxInt64)
			if stopNotional.IsInt64() {
				stopNotionalI64 = stopNotional.Int64()
			}
			slip := RoundTripFeeMicroUSDT(stopNotionalI64, v.StopSlippageBPS, 0)
			funding := RoundTripFeeMicroUSDT(notionalI64, v.FundingBufferBPS, 0)
			total := new(big.Int).Add(big.NewInt(riskI64), big.NewInt(fee))
			total.Add(total, big.NewInt(slip))
			total.Add(total, big.NewInt(funding))
			if total.Cmp(new(big.Int).SetUint64(budget)) > 0 {
				return deny("realizable_risk_too_high")
			}
		}
	}
	if order.Target != 0 && (order.Target < 0 || !protective(-order.Direction, order.Entry, order.Target)) {
		return deny("target_invalid")
	}
	if v.Range && v.RangePositionPct >= 21 && v.RangePositionPct <= 79 {
		return deny("mid_range_entry")
	}
	if v.NoTrade {
		return deny("no_trade_window")
	}
	if v.MaxLots > 0 && order.Lots > v.MaxLots {
		return deny("directive_max_size")
	}
	p.order, p.version, p.at, p.available = order, v.Version, now, true
	return Verdict{}
}

// Take consumes an exact, fresh grant before dispatch.
func (p *Preflight) Take(order Order, version uint64, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.available || p.version != version || p.order != order || now.Before(p.at) || now.Sub(p.at) > 120*time.Second {
		return false
	}
	p.available = false
	return true
}
