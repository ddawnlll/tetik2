package radar

import "sort"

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
	Trades        uint32 `json:"trades"`
	Wins          uint32 `json:"wins"`
	Losses        uint32 `json:"losses"`
	WinRatePPM    int64  `json:"win_rate_ppm"`
	NetPnLMicro   int64  `json:"net_pnl_micro_usdt"`
	NetRPPM       int64  `json:"net_r_ppm_sum"`
	ExpectancyR   int64  `json:"expectancy_r_ppm"`
	ProfitFactor  int64  `json:"profit_factor_ppm"`
	MaxDrawdown   int64  `json:"max_drawdown_ppm"`
	FinalEquity   int64  `json:"final_equity_micro_usdt"`
	MaxConcurrent int    `json:"max_concurrent"`
	AvgHoldMS     int64  `json:"avg_hold_ms"`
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
	entryMS  int64
	exitMS   int64
	exit     int64
	stop     int64
	netMicro int64
	reason   ExitReason
	maePPM   int64
	mfePPM   int64
}

// Simulate runs every alert against the bars that followed it.
//
// Fills are conservative: a stop wins ties against a target inside the same
// five-minute bar. A gap fills at the bar open, not at the level.
func Simulate(alerts []Alert, data map[string][]Bar, cfg BookCfg) BookResult {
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

		outcome := walkForward(bars, fillIndex, entry, qty, plan, plan.CostPPM, cfg.BreakevenAfterRPPM)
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
		Metrics: aggregateMetrics(trades, equity, maxDrawdown, maxConcurrent),
		Skips:   skips,
	}
}

func walkForward(bars []Bar, start int, entry, qty int64, plan TradePlan, costPPM, breakevenAfterRPPM int64) walkResult {
	long := plan.Side == Long
	deadline := satAdd(plan.AtMS, plan.HoldMS)
	stop := plan.Stop
	partialPrice, partialShare, hasPartial := plan.Partial()
	partialDone := !hasPartial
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
		if favourable > best {
			best = favourable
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
				stop = entry
				partialDone = true
			}
		}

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
	return walkResult{
		entryMS:  bars[start].OpenMS,
		exitMS:   exitMS,
		exit:     exit,
		stop:     stop,
		netMicro: satSub(gross, cost),
		reason:   reason,
		maePPM:   worst,
		mfePPM:   best,
	}
}

func aggregateMetrics(trades []BookTrade, equity, maxDrawdown int64, maxConcurrent int) BookMetrics {
	var wins, losses uint32
	var net, rSum, grossWin, grossLoss, holdSum int64
	for _, trade := range trades {
		net = satAdd(net, trade.PnLMicro)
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
		Trades:        uint32(len(trades)),
		Wins:          wins,
		Losses:        losses,
		WinRatePPM:    mulDiv(int64(wins), 1_000_000, count),
		NetPnLMicro:   net,
		NetRPPM:       rSum,
		ExpectancyR:   rSum / count,
		ProfitFactor:  profitFactor,
		MaxDrawdown:   maxDrawdown,
		FinalEquity:   equity,
		MaxConcurrent: maxConcurrent,
		AvgHoldMS:     holdSum / count,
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
