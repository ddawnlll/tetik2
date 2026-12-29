// Package sim implements the shared, pessimistic, pure-integer execution and
// settlement contract used to align historical research, replay, and paper
// trading. No money value is converted to float64.
package sim

import (
	"errors"
	"math"
	"math/big"
)

// Side is +1 for long, -1 for short.
type Side int64

const (
	Long  Side = 1
	Short Side = -1
)

// OrderKind distinguishes passive post-only limits from aggressive market fills.
type OrderKind string

const (
	KindPostOnly OrderKind = "post_only"
	KindMarket   OrderKind = "market"
)

// ExitReason labels how a simulated position terminated.
type ExitReason string

const (
	ExitNone     ExitReason = ""
	ExitExpired  ExitReason = "expired"
	ExitStop     ExitReason = "stop"
	ExitTarget   ExitReason = "target"
	ExitTime     ExitReason = "time"
	ExitNoData   ExitReason = "no_data"
	ExitCanceled ExitReason = "canceled"
)

// Contract defines the single execution & cost contract shared by backtest,
// replay, and paper evaluation.
type Contract struct {
	MakerBPS            uint32 // per-side maker commission in bps (e.g. 2)
	TakerBPS            uint32 // per-side taker commission in bps (e.g. 5)
	TargetMaker         bool   // whether target fills pay maker fee (default false = taker, or true to match 004)
	StopSlippageBPS     uint32 // adverse slippage on stop/time/market exits in bps (e.g. 2 BTC, 5 alt)
	EntrySlippageBPS    uint32 // adverse slippage on market entries in bps
	MinTradeThroughBPS  uint32 // required trade-through past passive limit (0 = strict < or >, 1 = >= 1bp)
	AllowTargetOnFill   bool   // must stay false for conservative contract
	OrderTTLMS          int64  // single resting exchange order lifetime (0 = use SignalValidMS)
	PostExitHorizonBars int    // bars to keep tracking MFE/MAE after trade closes (Experiment 007)
}

// DefaultContract returns the conservative shared reference contract aligned
// with Experiment 004 (2/5 bps fees, 2 bps BTC stop slippage, 1 bp trade-through,
// no target on fill bar, stop before partial and target).
func DefaultContract() Contract {
	return Contract{
		MakerBPS:            2,
		TakerBPS:            5,
		TargetMaker:         true,
		StopSlippageBPS:     2,
		EntrySlippageBPS:    2,
		MinTradeThroughBPS:  1,
		AllowTargetOnFill:   false,
		PostExitHorizonBars: 48,
	}
}

// Bar is one closed OHLCV bar in exact 0.10-USDT ticks and 1e-8 base volume.
type Bar struct {
	OpenMS         int64
	CloseMS        int64
	Open           int64
	High           int64
	Low            int64
	Close          int64
	VolumeE8       int64
	TakerBuyVolE8  int64
	HasTakerBuyVol bool
}

// FundingEvent is one settled exchange funding rate in 1e-8 units (e.g., 10_000 = 0.01%).
type FundingEvent struct {
	AtMS   int64
	RateE8 int64
}

// Order is a candidate trade specification in exact ticks and lots (0.001 BTC).
type Order struct {
	Side            Side
	Kind            OrderKind
	Lots            int64
	Entry           int64 // ticks (0.10 USDT)
	Stop            int64 // ticks
	Target          int64 // ticks (0 = no fixed target)
	PartialPrice    int64 // optional partial target ticks (0 = disabled)
	PartialLots     int64 // optional partial lots to close (must be < Lots)
	SignalMS        int64 // timestamp when signal became known
	SignalValidMS   int64 // strategy signal validity deadline
	HoldMS          int64 // maximum position holding time from fill (0 = unlimited)
	MoveBEOnPartial bool  // move stop to entry on bar AFTER partial fills
}

// Outcome is the complete, deterministic settlement of one order under Contract.
type Outcome struct {
	Filled            bool
	FillMS            int64
	FillPrice         int64
	FillBarIndex      int
	ExitMS            int64
	ExitPrice         int64
	ExitReason        ExitReason
	GrossPnLMicroUSDT int64
	FeesMicroUSDT     int64
	FundingMicroUSDT  int64 // positive = received, negative = paid
	NetPnLMicroUSDT   int64
	InitialRiskMicro  int64
	NetRPPM           int64 // net R in parts per million (1_000_000 = +1.0R)
	TradeMFERPPM      int64 // max favorable excursion during open trade (ppm of 1R)
	TradeMAERPPM      int64 // max adverse excursion during open trade (negative ppm of 1R)
	PostExitMFERPPM   int64 // max favorable excursion including post-exit horizon
	PostExitMAERPPM   int64 // max adverse excursion including post-exit horizon
	PartialExecuted   bool
	PartialExitPrice  int64
	PartialLotsClosed int64
	BarsHeld          int
	FillLatencyMS     int64
}

// NotionalMicroUSDT returns priceTicks * lots * 100 for BTCUSDT (0.10 tick, 0.001 lot).
func NotionalMicroUSDT(priceTicks, lots int64) (int64, error) {
	if priceTicks < 0 || lots < 0 {
		return 0, errors.New("negative notional inputs")
	}
	n := new(big.Int).Mul(big.NewInt(priceTicks), big.NewInt(lots))
	n.Mul(n, big.NewInt(100))
	if !n.IsInt64() {
		return 0, errors.New("notional overflow")
	}
	return n.Int64(), nil
}

// FeeMicroUSDT computes single-side commission rounded UP so costs are never understated.
func FeeMicroUSDT(notionalMicro int64, bps uint32) int64 {
	if notionalMicro <= 0 || bps == 0 {
		return 0
	}
	n := new(big.Int).Mul(big.NewInt(notionalMicro), big.NewInt(int64(bps)))
	n.Add(n, big.NewInt(9_999))
	n.Div(n, big.NewInt(10_000))
	if !n.IsInt64() {
		return math.MaxInt64
	}
	return n.Int64()
}

// ApplyAdverseSlippage worsens an execution price by bps ticks (ceiling-rounded).
// For an exit: long sells lower, short buys higher.
// For an entry: long buys higher, short sells lower.
func ApplyAdverseSlippage(priceTicks int64, side Side, bps uint32, isExit bool) int64 {
	if priceTicks <= 0 || bps == 0 {
		return priceTicks
	}
	n := new(big.Int).Mul(big.NewInt(priceTicks), big.NewInt(int64(bps)))
	n.Add(n, big.NewInt(9_999))
	n.Div(n, big.NewInt(10_000))
	slip := int64(math.MaxInt64)
	if n.IsInt64() {
		slip = n.Int64()
	}
	adverseDown := (side == Long && isExit) || (side == Short && !isExit)
	if adverseDown {
		if priceTicks <= slip {
			return 1
		}
		return priceTicks - slip
	}
	if priceTicks > math.MaxInt64-slip {
		return math.MaxInt64
	}
	return priceTicks + slip
}

// FundingMicroUSDT computes signed funding cashflow in micro-USDT for a position.
// Positive rateE8 means longs pay shorts; negative rateE8 means shorts pay longs.
// Costs paid are rounded up in magnitude (conservative against the account).
func FundingMicroUSDT(notionalMicro, rateE8 int64, side Side) int64 {
	if notionalMicro <= 0 || rateE8 == 0 || (side != Long && side != Short) {
		return 0
	}
	// Cashflow sign = -side * rateE8.
	signed := new(big.Int).Mul(big.NewInt(notionalMicro), big.NewInt(rateE8))
	if side == Long {
		signed.Neg(signed)
	}
	scale := big.NewInt(100_000_000)
	if signed.Sign() < 0 {
		// Round paid funding away from zero (more negative).
		absVal := new(big.Int).Neg(signed)
		absVal.Add(absVal, new(big.Int).Sub(scale, big.NewInt(1)))
		absVal.Div(absVal, scale)
		absVal.Neg(absVal)
		if !absVal.IsInt64() {
			return math.MinInt64
		}
		return absVal.Int64()
	}
	// Round received funding toward zero (less positive).
	signed.Div(signed, scale)
	if !signed.IsInt64() {
		return math.MaxInt64
	}
	return signed.Int64()
}

// PnLMicroUSDT computes signed gross PnL in micro-USDT for BTCUSDT units.
func PnLMicroUSDT(entryTicks, exitTicks, lots int64, side Side) (int64, error) {
	diff := exitTicks - entryTicks
	if side == Short {
		diff = -diff
	}
	n := new(big.Int).Mul(big.NewInt(diff), big.NewInt(lots))
	n.Mul(n, big.NewInt(100))
	if !n.IsInt64() {
		return 0, errors.New("pnl overflow")
	}
	return n.Int64(), nil
}

// RPPM converts a signed micro-USDT amount to parts-per-million of riskMicro.
func RPPM(amountMicro, riskMicro int64) int64 {
	if riskMicro <= 0 {
		return 0
	}
	n := new(big.Int).Mul(big.NewInt(amountMicro), big.NewInt(1_000_000))
	n.Quo(n, big.NewInt(riskMicro))
	if !n.IsInt64() {
		if n.Sign() < 0 {
			return math.MinInt64
		}
		return math.MaxInt64
	}
	return n.Int64()
}

// PassiveFilled reports whether a bar traded strictly through entry by at least
// minTradeThroughBPS (0 means strict < / > without requiring 1bp).
func PassiveFilled(bar Bar, side Side, entry int64, minTradeThroughBPS uint32) bool {
	if minTradeThroughBPS == 0 {
		if side == Long {
			return bar.Low < entry
		}
		return bar.High > entry
	}
	n := new(big.Int).Mul(big.NewInt(entry), big.NewInt(int64(minTradeThroughBPS)))
	n.Add(n, big.NewInt(9_999))
	n.Div(n, big.NewInt(10_000))
	delta := int64(1)
	if n.IsInt64() && n.Int64() > 1 {
		delta = n.Int64()
	} else if !n.IsInt64() {
		return false
	}
	if side == Long {
		return bar.Low <= entry-delta
	}
	return bar.High >= entry+delta
}

func passiveFilled(bar Bar, side Side, entry int64, minTradeThroughBPS uint32) bool {
	return PassiveFilled(bar, side, entry, minTradeThroughBPS)
}

func excursionRPPM(ticks, lots, initRisk int64, negative bool) int64 {
	if ticks <= 0 || lots <= 0 || initRisk <= 0 {
		return 0
	}
	notional, err := NotionalMicroUSDT(ticks, lots)
	if err != nil {
		if negative {
			return math.MinInt64
		}
		return math.MaxInt64
	}
	if negative {
		return RPPM(-notional, initRisk)
	}
	return RPPM(notional, initRisk)
}

// SimulateTrade runs one order deterministically over closed bars under Contract.
// Bars must be ordered chronologically and represent bars closing strictly after
// order.SignalMS (open >= order.SignalMS).
func SimulateTrade(order Order, bars []Bar, funding []FundingEvent, c Contract) (Outcome, error) {
	var out Outcome
	if order.Side != Long && order.Side != Short {
		return out, errors.New("invalid order side")
	}
	if order.Lots <= 0 || order.Entry <= 0 || order.Stop <= 0 {
		return out, errors.New("invalid order price, stop, or lots")
	}
	if order.Side == Long && order.Stop >= order.Entry || order.Side == Short && order.Stop <= order.Entry {
		return out, errors.New("stop not on losing side of entry")
	}
	if order.Target > 0 && (order.Side == Long && order.Target <= order.Entry || order.Side == Short && order.Target >= order.Entry) {
		return out, errors.New("target not on winning side of entry")
	}
	if order.PartialLots < 0 || order.PartialLots >= order.Lots {
		return out, errors.New("invalid partial lots")
	}
	if len(bars) == 0 {
		out.ExitReason = ExitNoData
		return out, nil
	}

	effectiveExpire := order.SignalValidMS
	if c.OrderTTLMS > 0 && order.SignalMS > 0 {
		ttlDeadline := order.SignalMS + c.OrderTTLMS
		if effectiveExpire == 0 || ttlDeadline < effectiveExpire {
			effectiveExpire = ttlDeadline
		}
	}

	// 1. Find fill bar.
	fillIdx := -1
	var fillPrice int64
	var entryBPS uint32
	for i, bar := range bars {
		if bar.OpenMS < order.SignalMS {
			continue
		}
		if effectiveExpire > 0 && bar.OpenMS >= effectiveExpire {
			out.ExitReason = ExitExpired
			return out, nil
		}
		if order.Kind == KindMarket {
			fillIdx = i
			fillPrice = ApplyAdverseSlippage(bar.Open, order.Side, c.EntrySlippageBPS, false)
			entryBPS = c.TakerBPS
			break
		}
		if passiveFilled(bar, order.Side, order.Entry, c.MinTradeThroughBPS) {
			fillIdx = i
			// Pessimistic passive limit fill: fill at the resting limit price
			// without granting unverified gap-open price improvement (matches paper.go).
			fillPrice = order.Entry
			entryBPS = c.MakerBPS
			break
		}
	}
	if fillIdx < 0 {
		out.ExitReason = ExitExpired
		return out, nil
	}

	// Reject gap-through-stop on market fill conservatively as immediate stop.
	stopDist := order.Entry - order.Stop
	if order.Side == Short {
		stopDist = order.Stop - order.Entry
	}
	initRisk, err := NotionalMicroUSDT(stopDist, order.Lots)
	if err != nil || initRisk <= 0 {
		return out, errors.New("invalid initial risk")
	}

	out.Filled = true
	out.FillBarIndex = fillIdx
	out.FillMS = bars[fillIdx].OpenMS
	out.FillPrice = fillPrice
	out.FillLatencyMS = out.FillMS - order.SignalMS
	out.InitialRiskMicro = initRisk

	entryNotional, err := NotionalMicroUSDT(fillPrice, order.Lots)
	if err != nil {
		return out, err
	}
	totalFees := FeeMicroUSDT(entryNotional, entryBPS)

	stop := order.Stop
	remaining := order.Lots
	var realizedGross int64
	var tradeBest, tradeWorst int64
	armBE := false
	exitIdx := -1
	partialExitMS := int64(0)
	deadlineMS := int64(0)
	if order.HoldMS > 0 {
		deadlineMS = out.FillMS + order.HoldMS
	}

	for i := fillIdx; i < len(bars); i++ {
		bar := bars[i]
		if armBE {
			if order.Side == Long && stop < fillPrice {
				stop = fillPrice
			} else if order.Side == Short && stop > fillPrice {
				stop = fillPrice
			}
			armBE = false
		}
		if deadlineMS > 0 && i > fillIdx && bar.OpenMS >= deadlineMS {
			exitPrice := ApplyAdverseSlippage(bar.Open, order.Side, c.StopSlippageBPS, true)
			pnl, err := PnLMicroUSDT(fillPrice, exitPrice, remaining, order.Side)
			if err != nil {
				return out, err
			}
			notional, err := NotionalMicroUSDT(exitPrice, remaining)
			if err != nil {
				return out, err
			}
			realizedGross += pnl
			totalFees += FeeMicroUSDT(notional, c.TakerBPS)
			out.ExitMS = bar.OpenMS
			out.ExitPrice = exitPrice
			out.ExitReason = ExitTime
			out.BarsHeld = i - fillIdx
			exitIdx = i
			remaining = 0
			break
		}

		// Update trade MFE / MAE in R units. On a passive fill bar with
		// AllowTargetOnFill=false, pre-fill favorable spikes cannot be credited.
		favTicks, advTicks := excursionTicks(bar, fillPrice, order.Side)
		if !(i == fillIdx && order.Kind == KindPostOnly && !c.AllowTargetOnFill) {
			if r := excursionRPPM(favTicks, order.Lots, initRisk, false); r > tradeBest {
				tradeBest = r
			}
		}
		if r := excursionRPPM(advTicks, order.Lots, initRisk, true); r < tradeWorst {
			tradeWorst = r
		}

		// Pessimistic Rule 1: STOP ALWAYS CHECKED FIRST (before partial and target).
		stopHit := order.Side == Long && bar.Low <= stop || order.Side == Short && bar.High >= stop
		if stopHit {
			rawStop := stop
			if order.Side == Long && bar.Open < rawStop {
				rawStop = bar.Open
			} else if order.Side == Short && bar.Open > rawStop {
				rawStop = bar.Open
			}
			exitPrice := ApplyAdverseSlippage(rawStop, order.Side, c.StopSlippageBPS, true)
			pnl, err := PnLMicroUSDT(fillPrice, exitPrice, remaining, order.Side)
			if err != nil {
				return out, err
			}
			notional, err := NotionalMicroUSDT(exitPrice, remaining)
			if err != nil {
				return out, err
			}
			realizedGross += pnl
			totalFees += FeeMicroUSDT(notional, c.TakerBPS)
			out.ExitMS = bar.CloseMS
			out.ExitPrice = exitPrice
			out.ExitReason = ExitStop
			out.BarsHeld = i - fillIdx + 1
			exitIdx = i
			remaining = 0
			break
		}

		// Pessimistic Rule 2: On the fill bar of a passive order, target/partial
		// cannot trigger unless explicitly enabled (default false).
		if i == fillIdx && order.Kind == KindPostOnly && !c.AllowTargetOnFill {
			continue
		}

		// Partial profit (only if not stopped on this bar). Breakeven arms for NEXT bar.
		if !out.PartialExecuted && order.PartialPrice > 0 && order.PartialLots > 0 && remaining > order.PartialLots {
			partialHit := order.Side == Long && bar.High >= order.PartialPrice || order.Side == Short && bar.Low <= order.PartialPrice
			if partialHit {
				pnl, err := PnLMicroUSDT(fillPrice, order.PartialPrice, order.PartialLots, order.Side)
				if err != nil {
					return out, err
				}
				notional, err := NotionalMicroUSDT(order.PartialPrice, order.PartialLots)
				if err != nil {
					return out, err
				}
				exitBPS := c.TakerBPS
				if c.TargetMaker {
					exitBPS = c.MakerBPS
				}
				realizedGross += pnl
				totalFees += FeeMicroUSDT(notional, exitBPS)
				remaining -= order.PartialLots
				out.PartialExecuted = true
				out.PartialExitPrice = order.PartialPrice
				out.PartialLotsClosed = order.PartialLots
				partialExitMS = bar.CloseMS
				if order.MoveBEOnPartial {
					armBE = true
				}
			}
		}

		// Full target.
		if order.Target > 0 {
			targetHit := order.Side == Long && bar.High >= order.Target || order.Side == Short && bar.Low <= order.Target
			if targetHit {
				pnl, err := PnLMicroUSDT(fillPrice, order.Target, remaining, order.Side)
				if err != nil {
					return out, err
				}
				notional, err := NotionalMicroUSDT(order.Target, remaining)
				if err != nil {
					return out, err
				}
				exitBPS := c.TakerBPS
				if c.TargetMaker {
					exitBPS = c.MakerBPS
				}
				realizedGross += pnl
				totalFees += FeeMicroUSDT(notional, exitBPS)
				out.ExitMS = bar.CloseMS
				out.ExitPrice = order.Target
				out.ExitReason = ExitTarget
				out.BarsHeld = i - fillIdx + 1
				exitIdx = i
				remaining = 0
				break
			}
		}
	}

	if remaining > 0 {
		out.ExitReason = ExitNoData
		out.TradeMFERPPM = tradeBest
		out.TradeMAERPPM = tradeWorst
		return out, nil
	}

	// Accumulate settled funding events strictly inside (FillMS, ExitMS],
	// scaling notional to open lots after any partial reduction.
	var fundingMicro int64
	for _, f := range funding {
		if f.AtMS > out.FillMS && f.AtMS <= out.ExitMS {
			openLots := order.Lots
			if out.PartialExecuted && partialExitMS > 0 && f.AtMS >= partialExitMS {
				openLots -= out.PartialLotsClosed
			}
			if openLots > 0 {
				openNotional, err := NotionalMicroUSDT(fillPrice, openLots)
				if err != nil {
					return out, err
				}
				fundingMicro += FundingMicroUSDT(openNotional, f.RateE8, order.Side)
			}
		}
	}

	out.GrossPnLMicroUSDT = realizedGross
	out.FeesMicroUSDT = totalFees
	out.FundingMicroUSDT = fundingMicro
	out.NetPnLMicroUSDT = realizedGross - totalFees + fundingMicro
	out.NetRPPM = RPPM(out.NetPnLMicroUSDT, initRisk)
	out.TradeMFERPPM = tradeBest
	out.TradeMAERPPM = tradeWorst

	// Post-exit path tracking (Experiment 007): keep observing price path up to
	// PostExitHorizonBars after exit to see if 2R winners became 8R+ runners.
	postBest, postWorst := tradeBest, tradeWorst
	if c.PostExitHorizonBars > 0 && exitIdx >= 0 {
		limit := min(len(bars), exitIdx+1+c.PostExitHorizonBars)
		for i := exitIdx + 1; i < limit; i++ {
			favTicks, advTicks := excursionTicks(bars[i], fillPrice, order.Side)
			if r := excursionRPPM(favTicks, order.Lots, initRisk, false); r > postBest {
				postBest = r
			}
			if r := excursionRPPM(advTicks, order.Lots, initRisk, true); r < postWorst {
				postWorst = r
			}
		}
	}
	out.PostExitMFERPPM = postBest
	out.PostExitMAERPPM = postWorst
	return out, nil
}

func excursionTicks(bar Bar, entry int64, side Side) (favorable, adverse int64) {
	if side == Long {
		if bar.High > entry {
			favorable = bar.High - entry
		}
		if bar.Low < entry {
			adverse = entry - bar.Low
		}
		return favorable, adverse
	}
	if bar.Low < entry {
		favorable = entry - bar.Low
	}
	if bar.High > entry {
		adverse = bar.High - entry
	}
	return favorable, adverse
}
