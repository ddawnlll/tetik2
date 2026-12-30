package radar

import (
	"math"
	"math/big"
	"sort"
)

// FundingRate is one settled perpetual funding rate event (1e-8 fraction).
// Positive RateE8 means longs pay and shorts receive.
type FundingRate struct {
	AtMS   int64 `json:"at_ms"`
	RateE8 int64 `json:"rate_e8"`
}

// Alert is one scored candidate with its paper plan.
type Alert struct {
	Candidate Candidate `json:"candidate"`
	Plan      TradePlan `json:"plan"`
}

// BookCfg is the risk and execution policy of the paper opportunity book.
type BookCfg struct {
	StartEquityMicro   int64  `json:"start_equity_micro_usdt"`
	RiskPPM            int64  `json:"risk_ppm"`
	MaxConcurrent      int    `json:"max_concurrent"`
	MaxSameSide        int    `json:"max_same_side"`
	DailyLossPPM       int64  `json:"daily_loss_ppm"`
	CooldownMS         int64  `json:"cooldown_ms"`
	LossStreak         uint32 `json:"loss_streak"`
	BreakevenAfterRPPM int64  `json:"breakeven_after_r_ppm"`
	StepE8             int64  `json:"step_e8"`
}

// DefaultBookCfg is the replay paper book policy.
func DefaultBookCfg() BookCfg {
	return BookCfg{
		StartEquityMicro: 1_000_000_000,
		RiskPPM:          5_000,
		MaxConcurrent:    3,
		MaxSameSide:      2,
		DailyLossPPM:     30_000,
		CooldownMS:       4 * H1MS,
		LossStreak:       2,
		StepE8:           100_000,
	}
}

// ExitReason is why a paper position ended.
type ExitReason string

const (
	// ExitStop means the structural stop was hit.
	ExitStop ExitReason = "stop"
	// ExitTarget means the final target was hit.
	ExitTarget ExitReason = "target"
	// ExitTime means the holding time elapsed.
	ExitTime ExitReason = "time"
	// ExitEndOfData means the replay data ended first.
	ExitEndOfData ExitReason = "end_of_data"
	// ExitGap means the entry bar gapped through a level.
	ExitGap ExitReason = "gap"
)

// BookTrade is one closed paper trade.
type BookTrade struct {
	Symbol          string     `json:"symbol"`
	Strategy        Strategy   `json:"strategy"`
	Kind            Kind       `json:"kind"`
	Phase           Phase      `json:"phase"`
	ScoreTotal      int64      `json:"score_total"`
	ScoreProb       int64      `json:"score_probability"`
	ScoreDirection  int64      `json:"score_direction"`
	ScoreEntry      int64      `json:"score_entry"`
	ScoreExecutable int64      `json:"score_executability"`
	ScoreTrap       int64      `json:"score_trap"`
	Side            Side       `json:"side"`
	AlertMS         int64      `json:"alert_ms"`
	EntryMS         int64      `json:"entry_ms"`
	ExitMS          int64      `json:"exit_ms"`
	Entry           int64      `json:"entry_e8"`
	Exit            int64      `json:"exit_e8"`
	Stop            int64      `json:"stop_e8"`
	Target          int64      `json:"target_e8"`
	QtyE8           int64      `json:"qty_e8"`
	RiskMicro       int64      `json:"risk_micro_usdt"`
	FundingMicro    int64      `json:"funding_micro_usdt,omitempty"`
	PnLMicro        int64      `json:"pnl_micro_usdt"`
	RPPM            int64      `json:"r_ppm"`
	Reason          ExitReason `json:"reason"`
	EquityAfter     int64      `json:"equity_after_micro_usdt"`
	MAEPPM          int64      `json:"mae_ppm"`
	MFEPPM          int64      `json:"mfe_ppm"`
}

// Skips counts refused alerts by reason.
type Skips struct {
	Halt       uint32 `json:"halt"`
	Concurrent uint32 `json:"concurrent"`
	Side       uint32 `json:"side"`
	Cooldown   uint32 `json:"cooldown"`
	NoBars     uint32 `json:"no_bars"`
	Gap        uint32 `json:"gap"`
	Size       uint32 `json:"size"`
	Unfilled   uint32 `json:"unfilled"`
}

// Total is the total number of refused alerts.
func (s Skips) Total() uint32 {
	return s.Halt + s.Concurrent + s.Side + s.Cooldown + s.NoBars + s.Gap + s.Size + s.Unfilled
}

// BookMetrics is the aggregate outcome of the paper book.
type BookMetrics struct {
	Trades            uint32 `json:"trades"`
	Wins              uint32 `json:"wins"`
	Losses            uint32 `json:"losses"`
	WinRatePPM        int64  `json:"win_rate_ppm"`
	NetPnLMicro       int64  `json:"net_pnl_micro_usdt"`
	TotalFundingMicro int64  `json:"total_funding_micro_usdt,omitempty"`
	FundingIncluded   bool   `json:"funding_included"`
	NetRPPM           int64  `json:"net_r_ppm_sum"`
	ExpectancyR       int64  `json:"expectancy_r_ppm"`
	ProfitFactor      int64  `json:"profit_factor_ppm"`
	MaxDrawdown       int64  `json:"max_drawdown_ppm"`
	FinalEquity       int64  `json:"final_equity_micro_usdt"`
	MaxConcurrent     int    `json:"max_concurrent"`
	AvgHoldMS         int64  `json:"avg_hold_ms"`
}

// BookResult is the output of the opportunity book.
type BookResult struct {
	Trades  []BookTrade `json:"trades"`
	Metrics BookMetrics `json:"metrics"`
	Skips   Skips       `json:"skips"`
}

type openPosition struct {
	exitMS int64
	side   Side
}

type walkResult struct {
	entryMS      int64
	exitMS       int64
	exit         int64
	stop         int64
	fundingMicro int64
	netMicro     int64
	reason       ExitReason
	maePPM       int64
	mfePPM       int64
}

// Simulate runs every alert against the bars that followed it without
// historical funding (Metrics.FundingIncluded is explicitly false).
//
// Fills are conservative: a stop wins ties against a target inside the same
// five-minute bar. A gap fills at the bar open, not at the level.
func Simulate(alerts []Alert, data map[string][]Bar, cfg BookCfg) BookResult {
	return SimulateWithFunding(alerts, data, nil, cfg)
}

// SimulateWithFunding runs every alert against bars and settled perpetual
// funding rates per symbol. When funding is non-nil, Metrics.FundingIncluded is
// true and every funding event strictly after entry and at/before exit is
// settled against remaining open notional in exact integer micro-USDT.
func SimulateWithFunding(alerts []Alert, data map[string][]Bar, funding map[string][]FundingRate, cfg BookCfg) BookResult {
	fundingIncluded := funding != nil
	ordered := append([]Alert(nil), alerts...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Plan.AtMS != ordered[j].Plan.AtMS {
			return ordered[i].Plan.AtMS < ordered[j].Plan.AtMS
		}
		return ordered[i].Plan.Symbol < ordered[j].Plan.Symbol
	})

	equity := cfg.StartEquityMicro
	peak := equity
	var maxDrawdown int64
	trades := make([]BookTrade, 0)
	var skips Skips
	var open []openPosition
	lastExit := map[string]int64{}
	dayPnL := map[int64]int64{}
	var lossStreak uint32
	maxConcurrent := 0
	unitRisk := mulDiv(cfg.StartEquityMicro, cfg.RiskPPM, 1_000_000)

	for _, alert := range ordered {
		plan := alert.Plan
		day := plan.AtMS / DayMS
		if dayPnL[day] <= -mulDiv(cfg.DailyLossPPM, cfg.StartEquityMicro, 1_000_000) {
			skips.Halt++
			continue
		}
		retained := open[:0]
		for _, position := range open {
			if position.exitMS > plan.AtMS {
				retained = append(retained, position)
			}
		}
		open = retained
		if len(open) >= cfg.MaxConcurrent {
			skips.Concurrent++
			continue
		}
		sameSide := 0
		for _, position := range open {
			if position.side == plan.Side {
				sameSide++
			}
		}
		if sameSide >= cfg.MaxSameSide {
			skips.Side++
			continue
		}
		if last, ok := lastExit[plan.Symbol]; ok && satSub(plan.AtMS, last) < cfg.CooldownMS {
			skips.Cooldown++
			continue
		}
		bars, ok := data[plan.Symbol]
		if !ok {
			skips.NoBars++
			continue
		}
		start := -1
		for index, bar := range bars {
			if bar.OpenMS >= plan.AtMS {
				start = index
				break
			}
		}
		if start < 0 {
			skips.NoBars++
			continue
		}
		fillIndex := start
		entry := int64(0)
		if plan.EntryKind == EntryMarket {
			entry = bars[start].Open
		} else {
			deadline := satAdd(plan.AtMS, plan.EntryValidMS)
			filled := false
			for offset, bar := range bars[start:] {
				if bar.OpenMS > deadline {
					break
				}
				touched := (plan.Side == Long && bar.Low <= plan.Entry) ||
					(plan.Side == Short && bar.High >= plan.Entry)
				if touched {
					entry = plan.Entry
					if plan.Side == Long && bar.Open < entry {
						entry = bar.Open
					}
					if plan.Side == Short && bar.Open > entry {
						entry = bar.Open
					}
					fillIndex = start + offset
					filled = true
					break
				}
			}
			if !filled {
				skips.Unfilled++
				continue
			}
		}
		if entry <= 0 {
			skips.NoBars++
			continue
		}
		if (plan.Side == Long && entry <= plan.Stop) ||
			(plan.Side == Short && entry >= plan.Stop) ||
			(plan.Side == Long && entry >= plan.Target) ||
			(plan.Side == Short && entry <= plan.Target) {
			skips.Gap++
			continue
		}

		factor := int64(1_000_000)
		if lossStreak >= cfg.LossStreak {
			factor = 500_000
		}
		qty := mulDiv(plan.QtyE8, factor, 1_000_000)
		qty = qty / cfg.StepE8 * cfg.StepE8
		if qty < cfg.StepE8 {
			skips.Size++
			continue
		}
		risk := mulDiv(plan.RiskMicro, qty, plan.QtyE8)
		if risk <= 0 {
			skips.Size++
			continue
		}

		var symFunding []FundingRate
		if funding != nil {
			symFunding = funding[plan.Symbol]
		}
		outcome := walkForward(bars, fillIndex, entry, qty, plan, plan.CostPPM, cfg.BreakevenAfterRPPM, symFunding)
		net := outcome.netMicro
		equity = satAdd(equity, net)
		if equity > peak {
			peak = equity
		}
		if peak > 0 {
			drawdown := mulDiv(satSub(peak, equity), 1_000_000, peak)
			if drawdown > maxDrawdown {
				maxDrawdown = drawdown
			}
		}
		rPPM := mulDiv(net, 1_000_000, unitRisk)
		exitDay := outcome.exitMS / DayMS
		dayPnL[exitDay] = satAdd(dayPnL[exitDay], net)
		if net > 0 {
			lossStreak = 0
		} else {
			if lossStreak < ^uint32(0) {
				lossStreak++
			}
		}
		lastExit[plan.Symbol] = outcome.exitMS
		open = append(open, openPosition{exitMS: outcome.exitMS, side: plan.Side})
		if len(open) > maxConcurrent {
			maxConcurrent = len(open)
		}
		trades = append(trades, BookTrade{
			Symbol:          plan.Symbol,
			Strategy:        plan.Strategy,
			Kind:            alert.Candidate.Kind,
			Phase:           alert.Candidate.Phase,
			ScoreTotal:      alert.Candidate.Total,
			ScoreProb:       alert.Candidate.Axes.Probability,
			ScoreDirection:  alert.Candidate.Axes.Direction,
			ScoreEntry:      alert.Candidate.Axes.Entry,
			ScoreExecutable: alert.Candidate.Axes.Executability,
			ScoreTrap:       alert.Candidate.Axes.Trap,
			Side:            plan.Side,
			AlertMS:         plan.AtMS,
			EntryMS:         outcome.entryMS,
			ExitMS:          outcome.exitMS,
			Entry:           entry,
			Exit:            outcome.exit,
			Stop:            outcome.stop,
			Target:          plan.Target,
			QtyE8:           qty,
			RiskMicro:       risk,
			FundingMicro:    outcome.fundingMicro,
			PnLMicro:        net,
			RPPM:            rPPM,
			Reason:          outcome.reason,
			EquityAfter:     equity,
			MAEPPM:          outcome.maePPM,
			MFEPPM:          outcome.mfePPM,
		})
	}

	return BookResult{
		Trades:  trades,
		Metrics: aggregateMetrics(trades, equity, maxDrawdown, maxConcurrent, fundingIncluded),
		Skips:   skips,
	}
}

func walkForward(bars []Bar, start int, entry, qty int64, plan TradePlan, costPPM, breakevenAfterRPPM int64, funding []FundingRate) walkResult {
	long := plan.Side == Long
	deadline := satAdd(plan.AtMS, plan.HoldMS)
	stop := plan.Stop
	partialPrice, partialShare, hasPartial := plan.Partial()
	partialDone := !hasPartial
	var partialExitMS int64
	var partialQty int64
	var realized int64
	remaining := qty
	exit := bars[start].Close
	exitMS := bars[start].OpenMS
	reason := ExitEndOfData
	var worst, best int64
	initialDistance := absDiff(entry, plan.Stop)
	breakevenTriggerPPM := int64(1<<63 - 1)
	if breakevenAfterRPPM > 0 && initialDistance > 0 {
		breakevenTriggerPPM = mulDiv(initialDistance, breakevenAfterRPPM, entry)
	}
	armBreakeven := false

	for offset, bar := range bars[start:] {
		if armBreakeven {
			if long && stop < entry {
				stop = entry
			}
			if !long && stop > entry {
				stop = entry
			}
			armBreakeven = false
		}
		if bar.OpenMS > deadline && offset > 0 {
			exit = bar.Open
			exitMS = bar.OpenMS
			reason = ExitTime
			break
		}
		var adverse, favourable int64
		if long {
			adverse = mulDiv(satSub(bar.Low, entry), 1_000_000, entry)
			favourable = mulDiv(satSub(bar.High, entry), 1_000_000, entry)
		} else {
			adverse = mulDiv(satSub(entry, bar.High), 1_000_000, entry)
			favourable = mulDiv(satSub(entry, bar.Low), 1_000_000, entry)
		}
		if adverse < worst {
			worst = adverse
		}
		// On a passive limit fill bar, pre-fill favorable spikes cannot be credited as MFE.
		passiveFillBar := offset == 0 && plan.EntryKind == EntryLimit
		if !passiveFillBar && favourable > best {
			best = favourable
		}

		// Check stop FIRST (pessimistic ordering: stop beats partial and target
		// inside the same bar). A partial profit only executes when the bar did
		// not hit the stop, and arms breakeven for the NEXT bar.
		stopped := (long && bar.Low <= stop) || (!long && bar.High >= stop)
		if stopped {
			if long {
				exit = bar.Open
				if stop < exit {
					exit = stop
				}
			} else {
				exit = bar.Open
				if stop > exit {
					exit = stop
				}
			}
			exitMS = satAdd(bar.OpenMS, M5MS)
			reason = ExitStop
			break
		}

		// Conservative fill-bar rule (matching Experiment 004, internal/sim, paper.go,
		// and livepaper.go): passive limit fills cannot book partial or target on the fill bar.
		if passiveFillBar {
			exit = bar.Close
			exitMS = satAdd(bar.OpenMS, M5MS)
			continue
		}

		if !partialDone {
			touched := (long && bar.High >= partialPrice) || (!long && bar.Low <= partialPrice)
			if touched {
				part := mulDiv(qty, partialShare, 1_000_000)
				moved := satSub(partialPrice, entry)
				if !long {
					moved = -moved
				}
				realized = satAdd(realized, satMul(part, moved))
				remaining = satSub(remaining, part)
				partialQty = part
				partialExitMS = satAdd(bar.OpenMS, M5MS)
				armBreakeven = true
				partialDone = true
			}
		}

		reached := (long && bar.High >= plan.Target) || (!long && bar.Low <= plan.Target)
		if reached {
			exit = plan.Target
			exitMS = satAdd(bar.OpenMS, M5MS)
			reason = ExitTarget
			break
		}
		if best >= breakevenTriggerPPM {
			armBreakeven = true
		}
		exit = bar.Close
		exitMS = satAdd(bar.OpenMS, M5MS)
	}

	moved := satSub(exit, entry)
	if !long {
		moved = -moved
	}
	realized = satAdd(realized, satMul(remaining, moved))
	gross := realized / 10_000_000_000
	notional := mulDiv(entry, qty, 10_000_000_000)
	cost := mulDiv(notional, costPPM, 1_000_000)
	entryMS := bars[start].OpenMS
	var fundingMicro int64
	for _, f := range funding {
		if f.AtMS > entryMS && f.AtMS <= exitMS {
			openQty := qty
			if partialQty > 0 && partialExitMS > 0 && f.AtMS >= partialExitMS {
				openQty = satSub(qty, partialQty)
			}
			if openQty > 0 {
				openNotional := mulDiv(entry, openQty, 10_000_000_000)
				fundingMicro = satAdd(fundingMicro, bookFundingCashflow(openNotional, f.RateE8, plan.Side))
			}
		}
	}
	return walkResult{
		entryMS:      entryMS,
		exitMS:       exitMS,
		exit:         exit,
		stop:         stop,
		fundingMicro: fundingMicro,
		netMicro:     satAdd(satSub(gross, cost), fundingMicro),
		reason:       reason,
		maePPM:       worst,
		mfePPM:       best,
	}
}

// bookFundingCashflow returns exact integer funding cashflow in micro-USDT
// (negative = payment, positive = receipt), floored toward -inf (conservative).
func bookFundingCashflow(notionalMicro, rateE8 int64, side Side) int64 {
	if notionalMicro <= 0 || rateE8 == 0 {
		return 0
	}
	signedRate := -rateE8
	if side == Short {
		signedRate = rateE8
	}
	num := new(big.Int).Mul(big.NewInt(notionalMicro), big.NewInt(signedRate))
	den := big.NewInt(100_000_000)
	q, r := new(big.Int).QuoRem(num, den, new(big.Int))
	if r.Sign() < 0 {
		q.Sub(q, big.NewInt(1))
	}
	if !q.IsInt64() {
		if q.Sign() < 0 {
			return math.MinInt64
		}
		return math.MaxInt64
	}
	return q.Int64()
}

func aggregateMetrics(trades []BookTrade, equity, maxDrawdown int64, maxConcurrent int, fundingIncluded bool) BookMetrics {
	var wins, losses uint32
	var net, fundingSum, rSum, grossWin, grossLoss, holdSum int64
	for _, trade := range trades {
		net = satAdd(net, trade.PnLMicro)
		fundingSum = satAdd(fundingSum, trade.FundingMicro)
		rSum = satAdd(rSum, trade.RPPM)
		holdSum = satAdd(holdSum, satSub(trade.ExitMS, trade.EntryMS))
		if trade.PnLMicro > 0 {
			wins++
			grossWin = satAdd(grossWin, trade.PnLMicro)
		} else {
			losses++
			grossLoss = satAdd(grossLoss, abs64(trade.PnLMicro))
		}
	}
	count := int64(len(trades))
	if count == 0 {
		count = 1
	}
	profitFactor := int64(0)
	if grossLoss > 0 {
		profitFactor = mulDiv(grossWin, 1_000_000, grossLoss)
	}
	return BookMetrics{
		Trades:            uint32(len(trades)),
		Wins:              wins,
		Losses:            losses,
		WinRatePPM:        mulDiv(int64(wins), 1_000_000, count),
		NetPnLMicro:       net,
		TotalFundingMicro: fundingSum,
		FundingIncluded:   fundingIncluded,
		NetRPPM:           rSum,
		ExpectancyR:       rSum / count,
		ProfitFactor:      profitFactor,
		MaxDrawdown:       maxDrawdown,
		FinalEquity:       equity,
		MaxConcurrent:     maxConcurrent,
		AvgHoldMS:         holdSum / count,
	}
}

// MedianHold returns the median hold of the trade list.
func MedianHold(trades []BookTrade) int64 {
	holds := make([]int64, 0, len(trades))
	for _, trade := range trades {
		holds = append(holds, satSub(trade.ExitMS, trade.EntryMS))
	}
	return median(holds)
}
