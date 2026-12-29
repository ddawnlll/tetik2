package sim

import (
	"errors"
	"math"
	"math/big"
	"slices"
)

func bigClampInt64(n *big.Int) int64 {
	if n.IsInt64() {
		return n.Int64()
	}
	if n.Sign() < 0 {
		return math.MinInt64
	}
	return math.MaxInt64
}

func bigMulDiv(a, b, c int64) int64 {
	if c == 0 {
		return 0
	}
	n := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	n.Quo(n, big.NewInt(c))
	return bigClampInt64(n)
}

// ExitPolicy names one candidate exit rule for Experiment 007 runner studies.
type ExitPolicy string

const (
	ExitFixed2R              ExitPolicy = "fixed_2r"
	ExitFixed3R              ExitPolicy = "fixed_3r"
	ExitATRTrailing          ExitPolicy = "atr_trailing"
	ExitEMATrailing          ExitPolicy = "ema_trailing"
	ExitPartial3RThirdAndEMA ExitPolicy = "partial_3r_third_ema"
)

// TrailingConfig parametrizes adaptive exit rules evaluated from closed bars
// (new stops always take effect on the NEXT bar, never retroactively).
type TrailingConfig struct {
	Policy      ExitPolicy
	ATRPeriod   int   // e.g. 14
	ATRMultPPM  int64 // e.g. 2_000_000 = 2.0 x ATR
	EMAPeriod   int   // e.g. 21
	PartialRPPM int64 // e.g. 3_000_000 = 3R
}

// SimulateExitPolicy evaluates an adaptive or fixed exit policy on identical
// entry fills, ensuring every stop update takes effect strictly on the next
// bar and never widens the stop. Partial 1/3 exits are only executed when
// order.Lots >= 3.
func SimulateExitPolicy(order Order, bars []Bar, funding []FundingEvent, c Contract, cfg TrailingConfig) (Outcome, error) {
	if order.Side != Long && order.Side != Short {
		return Outcome{}, errors.New("invalid order side")
	}
	if order.Lots <= 0 || order.Entry <= 0 || order.Stop <= 0 {
		return Outcome{}, errors.New("invalid order parameters")
	}
	stopDist := order.Entry - order.Stop
	if order.Side == Short {
		stopDist = order.Stop - order.Entry
	}
	if stopDist <= 0 {
		return Outcome{}, errors.New("stop not on losing side of entry")
	}

	switch cfg.Policy {
	case ExitFixed2R:
		o := order
		o.Target = targetForR(order.Entry, stopDist, order.Side, 2_000_000)
		o.PartialPrice, o.PartialLots = 0, 0
		return SimulateTrade(o, bars, funding, c)
	case ExitFixed3R:
		o := order
		o.Target = targetForR(order.Entry, stopDist, order.Side, 3_000_000)
		o.PartialPrice, o.PartialLots = 0, 0
		return SimulateTrade(o, bars, funding, c)
	case ExitATRTrailing, ExitEMATrailing, ExitPartial3RThirdAndEMA:
		return simulateAdaptive(order, bars, funding, c, cfg)
	default:
		return Outcome{}, errors.New("unknown exit policy")
	}
}

func targetForR(entry, stopDist int64, side Side, rPPM int64) int64 {
	move := bigMulDiv(stopDist, rPPM, 1_000_000)
	if side == Long {
		if entry > math.MaxInt64-move {
			return math.MaxInt64
		}
		return entry + move
	}
	if move >= entry {
		return 1
	}
	return entry - move
}

func simulateAdaptive(order Order, bars []Bar, funding []FundingEvent, c Contract, cfg TrailingConfig) (Outcome, error) {
	// First settle entry using a baseline probe (no target) just to locate fill cleanly,
	// or walk bars directly using the exact same fill rules as SimulateTrade.
	baseOrder := order
	baseOrder.Target = 0
	baseOrder.PartialPrice = 0
	baseOrder.PartialLots = 0

	var out Outcome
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
			fillPrice = order.Entry
			entryBPS = c.MakerBPS
			break
		}
	}
	if fillIdx < 0 {
		out.ExitReason = ExitExpired
		return out, nil
	}

	stopDist := order.Entry - order.Stop
	if order.Side == Short {
		stopDist = order.Stop - order.Entry
	}
	initRisk, err := NotionalMicroUSDT(stopDist, order.Lots)
	if err != nil || initRisk <= 0 {
		return out, errors.New("invalid initial risk")
	}
	entryNotional, err := NotionalMicroUSDT(fillPrice, order.Lots)
	if err != nil {
		return out, err
	}

	// Precompute integer ATR and EMA series from closed bars up to each bar index.
	atrPeriod := cfg.ATRPeriod
	if atrPeriod <= 0 {
		atrPeriod = 14
	}
	atrMult := cfg.ATRMultPPM
	if atrMult <= 0 {
		atrMult = 2_000_000
	}
	emaPeriod := cfg.EMAPeriod
	if emaPeriod <= 0 {
		emaPeriod = 21
	}
	partialRPPM := cfg.PartialRPPM
	if partialRPPM <= 0 {
		partialRPPM = 3_000_000
	}

	atrSeries := computeIntegerATR(bars, atrPeriod)
	emaSeries := computeIntegerEMA(bars, emaPeriod)

	out.Filled = true
	out.FillBarIndex = fillIdx
	out.FillMS = bars[fillIdx].OpenMS
	out.FillPrice = fillPrice
	out.FillLatencyMS = out.FillMS - order.SignalMS
	out.InitialRiskMicro = initRisk

	totalFees := FeeMicroUSDT(entryNotional, entryBPS)
	remaining := order.Lots
	stop := order.Stop
	pendingStop := stop
	var realizedGross int64
	var tradeBest, tradeWorst int64
	exitIdx := -1
	partialExitMS := int64(0)
	deadlineMS := int64(0)
	if order.HoldMS > 0 {
		deadlineMS = out.FillMS + order.HoldMS
	}
	partialPrice := int64(0)
	partialLots := int64(0)
	if cfg.Policy == ExitPartial3RThirdAndEMA && order.Lots >= 3 {
		partialPrice = targetForR(fillPrice, stopDist, order.Side, partialRPPM)
		partialLots = order.Lots / 3
	}

	for i := fillIdx; i < len(bars); i++ {
		bar := bars[i]
		// Apply stop update computed from the PRIOR closed bar (never retroactive).
		if order.Side == Long && pendingStop > stop {
			stop = pendingStop
		} else if order.Side == Short && pendingStop < stop {
			stop = pendingStop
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

		favTicks, advTicks := excursionTicks(bar, fillPrice, order.Side)
		if !(i == fillIdx && order.Kind == KindPostOnly && !c.AllowTargetOnFill) {
			if r := excursionRPPM(favTicks, order.Lots, initRisk, false); r > tradeBest {
				tradeBest = r
			}
		}
		if r := excursionRPPM(advTicks, order.Lots, initRisk, true); r < tradeWorst {
			tradeWorst = r
		}

		// Pessimistic stop check FIRST.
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

		// Partial 1/3 at 3R (only when lots >= 3 and not on passive fill bar).
		if !(i == fillIdx && order.Kind == KindPostOnly && !c.AllowTargetOnFill) &&
			!out.PartialExecuted && partialPrice > 0 && partialLots > 0 && remaining > partialLots {
			hit := order.Side == Long && bar.High >= partialPrice || order.Side == Short && bar.Low <= partialPrice
			if hit {
				pnl, err := PnLMicroUSDT(fillPrice, partialPrice, partialLots, order.Side)
				if err != nil {
					return out, err
				}
				notional, err := NotionalMicroUSDT(partialPrice, partialLots)
				if err != nil {
					return out, err
				}
				exitBPS := c.TakerBPS
				if c.TargetMaker {
					exitBPS = c.MakerBPS
				}
				realizedGross += pnl
				totalFees += FeeMicroUSDT(notional, exitBPS)
				remaining -= partialLots
				out.PartialExecuted = true
				out.PartialExitPrice = partialPrice
				out.PartialLotsClosed = partialLots
				partialExitMS = bar.CloseMS
				// Arm breakeven for next bar.
				if order.Side == Long && fillPrice > pendingStop {
					pendingStop = fillPrice
				} else if order.Side == Short && fillPrice < pendingStop {
					pendingStop = fillPrice
				}
			}
		}

		// Compute next-bar trailing stop from this CLOSED bar (strictly non-widening).
		switch cfg.Policy {
		case ExitATRTrailing:
			if atr := atrSeries[i]; atr > 0 {
				trail := bigMulDiv(atr, atrMult, 1_000_000)
				if order.Side == Long {
					cand := bar.Close - trail
					if cand > pendingStop && cand < bar.Close {
						pendingStop = cand
					}
				} else {
					cand := bar.Close + trail
					if cand < pendingStop && cand > bar.Close {
						pendingStop = cand
					}
				}
			}
		case ExitEMATrailing, ExitPartial3RThirdAndEMA:
			if ema := emaSeries[i]; ema > 0 {
				if order.Side == Long {
					if ema > pendingStop && ema < bar.Close {
						pendingStop = ema
					}
				} else {
					if ema < pendingStop && ema > bar.Close {
						pendingStop = ema
					}
				}
			}
		}
	}

	if remaining > 0 {
		out.ExitReason = ExitNoData
		out.TradeMFERPPM = tradeBest
		out.TradeMAERPPM = tradeWorst
		return out, nil
	}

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

// computeIntegerATR computes integer Wilder ATR in ticks (0 until warm).
func computeIntegerATR(bars []Bar, period int) []int64 {
	out := make([]int64, len(bars))
	if period <= 0 || len(bars) <= period {
		return out
	}
	sum := new(big.Int)
	var atr int64
	pBig := big.NewInt(int64(period))
	pMinus1 := big.NewInt(int64(period - 1))
	for i := 1; i < len(bars); i++ {
		tr := bars[i].High - bars[i].Low
		if v := abs64(bars[i].High - bars[i-1].Close); v > tr {
			tr = v
		}
		if v := abs64(bars[i].Low - bars[i-1].Close); v > tr {
			tr = v
		}
		if i < period {
			sum.Add(sum, big.NewInt(tr))
		} else if i == period {
			sum.Add(sum, big.NewInt(tr))
			atr = bigClampInt64(new(big.Int).Quo(sum, pBig))
			out[i] = atr
		} else {
			num := new(big.Int).Mul(big.NewInt(atr), pMinus1)
			num.Add(num, big.NewInt(tr))
			num.Quo(num, pBig)
			atr = bigClampInt64(num)
			out[i] = atr
		}
	}
	return out
}

// computeIntegerEMA computes integer EMA in ticks seeded with SMA (0 until warm).
func computeIntegerEMA(bars []Bar, period int) []int64 {
	out := make([]int64, len(bars))
	if period <= 0 || len(bars) < period {
		return out
	}
	sum := new(big.Int)
	var ema int64
	pBig := big.NewInt(int64(period))
	pMinus1 := big.NewInt(int64(period - 1))
	pPlus1 := big.NewInt(int64(period + 1))
	for i := 0; i < len(bars); i++ {
		if i < period-1 {
			sum.Add(sum, big.NewInt(bars[i].Close))
		} else if i == period-1 {
			sum.Add(sum, big.NewInt(bars[i].Close))
			ema = bigClampInt64(new(big.Int).Quo(sum, pBig))
			out[i] = ema
		} else {
			num := new(big.Int).Mul(big.NewInt(bars[i].Close), big.NewInt(2))
			num.Add(num, new(big.Int).Mul(big.NewInt(ema), pMinus1))
			num.Quo(num, pPlus1)
			ema = bigClampInt64(num)
			out[i] = ema
		}
	}
	return out
}

func abs64(v int64) int64 {
	if v == math.MinInt64 {
		return math.MaxInt64
	}
	if v < 0 {
		return -v
	}
	return v
}

// PolicyComparisonReport summarizes Experiment 007 metrics across a batch of trades.
type PolicyComparisonReport struct {
	Policy             ExitPolicy
	Trades             int
	TotalNetRPPM       int64
	MeanNetRPPM        int64
	TailEventsGE4R     int
	TailCapturePPM     int64 // mean captured R / PostExitMFE on >=4R opportunities (ppm)
	MeanGivebackRPPM   int64 // mean (TradeMFE - NetR) on winning trades
	Worst5PctESRPPM    int64 // expected shortfall of worst 5% net R
	NetRPPMPer100Bars  int64 // time-normalized return
	TotalNetRPPMExTop3 int64 // net R after removing the 3 largest winners
}

// SummarizePolicy computes Experiment 007 comparison metrics from simulated outcomes.
func SummarizePolicy(policy ExitPolicy, outcomes []Outcome) PolicyComparisonReport {
	rep := PolicyComparisonReport{Policy: policy}
	var rs []int64
	var totalBars int64
	totalNetR := new(big.Int)
	tailSumPPM := new(big.Int)
	givebackSum := new(big.Int)
	var givebackN int64

	for _, o := range outcomes {
		if !o.Filled || o.ExitReason == ExitNoData {
			continue
		}
		rep.Trades++
		totalNetR.Add(totalNetR, big.NewInt(o.NetRPPM))
		totalBars += int64(max(o.BarsHeld, 1))
		rs = append(rs, o.NetRPPM)
		if o.PostExitMFERPPM >= 4_000_000 {
			rep.TailEventsGE4R++
			if o.PostExitMFERPPM > 0 && o.NetRPPM > 0 {
				num := new(big.Int).Mul(big.NewInt(o.NetRPPM), big.NewInt(1_000_000))
				num.Quo(num, big.NewInt(o.PostExitMFERPPM))
				tailSumPPM.Add(tailSumPPM, num)
			}
		}
		if o.NetRPPM > 0 && o.TradeMFERPPM >= o.NetRPPM {
			givebackSum.Add(givebackSum, new(big.Int).Sub(big.NewInt(o.TradeMFERPPM), big.NewInt(o.NetRPPM)))
			givebackN++
		}
	}
	if rep.Trades == 0 {
		return rep
	}
	rep.TotalNetRPPM = bigClampInt64(totalNetR)
	rep.MeanNetRPPM = bigClampInt64(new(big.Int).Quo(totalNetR, big.NewInt(int64(rep.Trades))))
	if rep.TailEventsGE4R > 0 {
		rep.TailCapturePPM = bigClampInt64(new(big.Int).Quo(tailSumPPM, big.NewInt(int64(rep.TailEventsGE4R))))
	}
	if givebackN > 0 {
		rep.MeanGivebackRPPM = bigClampInt64(new(big.Int).Quo(givebackSum, big.NewInt(givebackN)))
	}
	if totalBars > 0 {
		num := new(big.Int).Mul(totalNetR, big.NewInt(100))
		num.Quo(num, big.NewInt(totalBars))
		rep.NetRPPMPer100Bars = bigClampInt64(num)
	}

	sorted := slices.Clone(rs)
	slices.Sort(sorted)
	tailN := max(1, len(sorted)/20) // worst 5%
	worstSum := new(big.Int)
	for i := 0; i < tailN; i++ {
		worstSum.Add(worstSum, big.NewInt(sorted[i]))
	}
	rep.Worst5PctESRPPM = bigClampInt64(new(big.Int).Quo(worstSum, big.NewInt(int64(tailN))))

	// Net R excluding up to the 3 largest POSITIVE winners (never drop losers).
	removed := 0
	end := len(sorted)
	for end > 0 && removed < 3 && sorted[end-1] > 0 {
		end--
		removed++
	}
	exTop := new(big.Int)
	for i := 0; i < end; i++ {
		exTop.Add(exTop, big.NewInt(sorted[i]))
	}
	rep.TotalNetRPPMExTop3 = bigClampInt64(exTop)
	return rep
}
