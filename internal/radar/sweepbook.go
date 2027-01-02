package radar

// This file is the paper book of Strategy B (ScanSweepFlow). The same step runs
// on history (`radar sweep-replay`) and forward (`radar sweep-paper`), so the two
// results can be compared. It reads public data only and never creates an order.

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
)

// SweepBookCfg is the frozen policy of the book (ADR 0024).
type SweepBookCfg struct {
	StartMicro   int64 `json:"start_micro_usdt"`
	RiskPPM      int64 `json:"risk_ppm"`
	MaxOpen      int   `json:"max_open"`
	MaxLeverage  int64 `json:"max_leverage"` // all positions together
	TakerBPS     int64 `json:"taker_bps"`
	SlipMajorBPS int64 `json:"slip_major_bps"`
	SlipAltBPS   int64 `json:"slip_alt_bps"`
	TargetR      int64 `json:"target_r"`
	FrameMS      int64 `json:"frame_ms"`
	HoldMS       int64 `json:"hold_ms"`
	TrendBars    int   `json:"trend_bars,omitempty"` // 0: no trend filter
}

// DefaultSweepBookCfg holds 3R and 48h, the variant named in docs/REBUILD.md.
func DefaultSweepBookCfg() SweepBookCfg {
	return SweepBookCfg{StartMicro: 100_000_000, RiskPPM: 10_000, MaxOpen: 5, MaxLeverage: 3, TakerBPS: 5,
		SlipMajorBPS: 2, SlipAltBPS: 5, TargetR: 3, FrameMS: H1MS, HoldMS: 48 * H1MS}
}

// TrendSweepBookCfg trades only in the direction of BTC's 30-day trend and lets
// winners run further (ADR 0026).
func TrendSweepBookCfg() SweepBookCfg {
	c := DefaultSweepBookCfg()
	c.TargetR, c.HoldMS, c.TrendBars = 5, 96*H1MS, 720
	return c
}

// SweepTrend is 1 when the newest of n closes is above their mean and -1
// otherwise. 0 means unknown: too few bars, or a gap.
func SweepTrend(bars []Bar, n int, frameMS int64) int {
	if n < 2 || len(bars) < n {
		return 0
	}
	bars = bars[len(bars)-n:]
	sum := new(big.Int)
	for i, b := range bars {
		if b.Close <= 0 || i > 0 && b.OpenMS != bars[i-1].OpenMS+frameMS {
			return 0
		}
		sum.Add(sum, big.NewInt(b.Close))
	}
	last := new(big.Int).Mul(big.NewInt(bars[n-1].Close), big.NewInt(int64(n)))
	if last.Cmp(sum) > 0 {
		return 1
	}
	return -1
}

// SymbolRules are the exchange's size limits for one contract.
type SymbolRules struct {
	StepE8        int64 `json:"step_e8"`
	MinQtyE8      int64 `json:"min_qty_e8"`
	MinNotionalE6 int64 `json:"min_notional_micro_usdt"`
}

// SweepFunding is one settled funding event.
type SweepFunding struct {
	AtMS   int64
	RateE8 int64
}

// SweepPosition is one open paper position.
type SweepPosition struct {
	Symbol       string `json:"symbol"`
	Side         Side   `json:"side"`
	SignalMS     int64  `json:"signal_ms"`
	EntryMS      int64  `json:"entry_ms"`
	Entry        int64  `json:"entry_e8"`
	QtyE8        int64  `json:"qty_e8"`
	Stop         int64  `json:"stop_e8"`
	Target       int64  `json:"target_e8"`
	RiskMicro    int64  `json:"risk_micro_usdt"`
	FundingMicro int64  `json:"funding_micro_usdt"` // negative when paid
	FundedToMS   int64  `json:"funded_to_ms"`
	NextBarMS    int64  `json:"next_bar_ms"`
}

// SweepTrade is one closed position. R is the net result over the price risk.
type SweepTrade struct {
	SweepPosition
	ExitMS   int64      `json:"exit_ms"`
	Exit     int64      `json:"exit_e8"`
	FeeMicro int64      `json:"fee_micro_usdt"`
	PnLMicro int64      `json:"pnl_micro_usdt"`
	RPPM     int64      `json:"r_ppm"`
	Reason   ExitReason `json:"reason"`
}

// SweepState is the whole durable book.
type SweepState struct {
	Version          int              `json:"version"`
	Cfg              SweepBookCfg     `json:"config"`
	Symbols          []string         `json:"symbols"`
	StartedMS        int64            `json:"started_ms"`
	WalletMicro      int64            `json:"wallet_micro_usdt"`
	PeakMicro        int64            `json:"peak_micro_usdt"`
	MaxDrawdownMicro int64            `json:"max_drawdown_micro_usdt"`
	Scanned          map[string]int64 `json:"scanned"` // newest bar already searched, per symbol
	Signals          int              `json:"signals"`
	Skipped          map[string]int   `json:"skipped"`
	Positions        []SweepPosition  `json:"positions"`
	Trades           []SweepTrade     `json:"trades"`
}

// NewSweepState starts an empty book.
func NewSweepState(cfg SweepBookCfg, symbols []string, nowMS int64) *SweepState {
	return &SweepState{Version: 1, Cfg: cfg, Symbols: slices.Clone(symbols), StartedMS: nowMS, WalletMicro: cfg.StartMicro, PeakMicro: cfg.StartMicro,
		Scanned: map[string]int64{}, Skipped: map[string]int{}, Positions: []SweepPosition{}, Trades: []SweepTrade{}}
}

func (s *SweepState) position(symbol string) int {
	return slices.IndexFunc(s.Positions, func(p SweepPosition) bool { return p.Symbol == symbol })
}

func (c SweepBookCfg) slipBPS(symbol string) int64 {
	if symbol == "BTCUSDT" || symbol == "ETHUSDT" {
		return c.SlipMajorBPS
	}
	return c.SlipAltBPS
}

// worse moves a fill against the trader: up when buying, down when selling.
func worse(price, bps int64, buying bool) int64 {
	slip := mulDiv(price, bps, 10_000) + 1
	if buying {
		return satAdd(price, slip)
	}
	return satSub(price, slip)
}

func notionalMicro(price, qty int64) int64 { return mulDiv(price, qty, 10_000_000_000) }

// Manage applies funding, stop, target and time exit from every closed bar the
// position has not seen. bars must be contiguous; a gap is an error, because an
// unseen bar could have hit the stop.
func (s *SweepState) Manage(symbol string, bars []Bar, funding []SweepFunding) error {
	i := s.position(symbol)
	if i < 0 {
		return nil
	}
	p := s.Positions[i]
	long := p.Side == Long
	for _, b := range bars {
		if b.OpenMS < p.NextBarMS {
			continue
		}
		if b.OpenMS != p.NextBarMS {
			return fmt.Errorf("%s: missing bar before %d", symbol, b.OpenMS)
		}
		end := b.OpenMS + s.Cfg.FrameMS
		// An event at the bar's open is settled before the bar trades. The entry
		// itself happens after an event at the same time.
		for _, f := range funding {
			if f.AtMS <= p.FundedToMS || f.AtMS >= end {
				continue
			}
			cash := mulDiv(notionalMicro(b.Open, p.QtyE8), f.RateE8, 100_000_000)
			if long {
				cash = -cash
			}
			p.FundingMicro = satAdd(p.FundingMicro, cash)
			p.FundedToMS = f.AtMS
		}
		exit, reason := int64(0), ExitReason("")
		slip := s.Cfg.slipBPS(symbol)
		switch {
		case long && b.Low <= p.Stop:
			exit, reason = worse(min(b.Open, p.Stop), slip, false), ExitStop
		case !long && b.High >= p.Stop:
			exit, reason = worse(max(b.Open, p.Stop), slip, true), ExitStop
		case long && b.High >= p.Target, !long && b.Low <= p.Target:
			exit, reason = p.Target, ExitTarget
		case end >= p.SignalMS+s.Cfg.FrameMS+s.Cfg.HoldMS:
			exit, reason = worse(b.Close, slip, !long), ExitTime
		}
		p.NextBarMS = end
		if reason != "" {
			s.close(i, p, exit, end, reason)
			return nil
		}
	}
	s.Positions[i] = p
	return nil
}

func (s *SweepState) close(i int, p SweepPosition, exit, atMS int64, reason ExitReason) {
	moved := satSub(exit, p.Entry)
	if p.Side == Short {
		moved = -moved
	}
	fee := mulDiv(notionalMicro(p.Entry, p.QtyE8), s.Cfg.TakerBPS, 10_000) + mulDiv(notionalMicro(exit, p.QtyE8), s.Cfg.TakerBPS, 10_000) + 2
	pnl := satAdd(satSub(notionalMicro(moved, p.QtyE8), fee), p.FundingMicro)
	s.Trades = append(s.Trades, SweepTrade{SweepPosition: p, ExitMS: atMS, Exit: exit, FeeMicro: fee, PnLMicro: pnl, RPPM: mulDiv(pnl, 1_000_000, max(p.RiskMicro, 1)), Reason: reason})
	s.Positions = slices.Delete(s.Positions, i, i+1)
	s.WalletMicro = satAdd(s.WalletMicro, pnl)
	s.PeakMicro = max(s.PeakMicro, s.WalletMicro)
	s.MaxDrawdownMicro = max(s.MaxDrawdownMicro, s.PeakMicro-s.WalletMicro)
}

// Search looks for a signal on the newest closed bar and opens a position at
// price, the market price right after that bar. Every bar is searched once.
// trend is SweepTrend of BTC; a book without TrendBars ignores it.
func (s *SweepState) Search(symbol string, bars []Bar, price, nowMS int64, rules SymbolRules, trend int) error {
	if len(bars) == 0 {
		return errors.New(symbol + ": no closed bars")
	}
	last := bars[len(bars)-1].OpenMS
	if last <= s.Scanned[symbol] {
		return nil
	}
	for i := 1; i < len(bars); i++ {
		if bars[i].OpenMS != bars[i-1].OpenMS+s.Cfg.FrameMS {
			return errors.New(symbol + ": bars are not contiguous")
		}
	}
	s.Scanned[symbol] = last
	c := ScanSweepFlow(symbol, bars, nil, DefaultSweepFlowConfig())
	if c == nil {
		return nil
	}
	s.Signals++
	skip := func(why string) error { s.Skipped[why]++; return nil }
	if s.position(symbol) >= 0 {
		return skip("already_open")
	}
	if len(s.Positions) >= s.Cfg.MaxOpen {
		return skip("max_open")
	}
	long := c.Side == Long
	if s.Cfg.TrendBars > 0 {
		if trend == 0 {
			return skip("trend_unknown")
		}
		if long != (trend > 0) {
			return skip("against_trend")
		}
	}
	slip := s.Cfg.slipBPS(symbol)
	entry := worse(price, slip, long)
	dist := satSub(entry, c.Stop)
	if !long {
		dist = -dist
	}
	if price <= 0 || dist <= 0 {
		return skip("beyond_stop")
	}
	target := satAdd(entry, satMul(dist, s.Cfg.TargetR))
	if !long {
		target = satSub(entry, satMul(dist, s.Cfg.TargetR))
	}
	if target <= 0 {
		return skip("target_below_zero")
	}
	if rules.StepE8 <= 0 || rules.MinQtyE8 <= 0 || rules.MinNotionalE6 <= 0 {
		return skip("no_size_rules") // not trading, or the exchange sent no limits
	}
	// The stop loss includes both fees and the exit slippage.
	lossPerUnit := satAdd(dist, mulDiv(entry, 2*s.Cfg.TakerBPS+slip, 10_000))
	risk := mulDiv(s.WalletMicro, s.Cfg.RiskPPM, 1_000_000)
	qty := mulDiv(risk, 10_000_000_000, lossPerUnit)
	free := satMul(s.WalletMicro, s.Cfg.MaxLeverage)
	for _, p := range s.Positions {
		free = satSub(free, notionalMicro(p.Entry, p.QtyE8))
	}
	qty = min(qty, mulDiv(max(free, 0), 10_000_000_000, entry))
	qty -= qty % rules.StepE8
	if qty < rules.MinQtyE8 || notionalMicro(entry, qty) < rules.MinNotionalE6 {
		return skip("below_minimum_size")
	}
	s.Positions = append(s.Positions, SweepPosition{Symbol: symbol, Side: c.Side, SignalMS: c.AtMS, EntryMS: nowMS, Entry: entry, QtyE8: qty, Stop: c.Stop, Target: target,
		RiskMicro: notionalMicro(dist, qty), FundedToMS: nowMS, NextBarMS: last + s.Cfg.FrameMS})
	return nil
}

// SweepStats summarizes closed trades. Floats are for reporting only.
type SweepStats struct {
	Trades int     `json:"trades"`
	Wins   int     `json:"wins"`
	SumR   float64 `json:"sum_r"`
	MeanR  float64 `json:"mean_r"`
	TStat  float64 `json:"t_stat"`
}

// StatsOf returns the result of the trades that keep accepts.
func StatsOf(trades []SweepTrade, keep func(SweepTrade) bool) SweepStats {
	var s SweepStats
	var squares float64
	for _, t := range trades {
		if keep != nil && !keep(t) {
			continue
		}
		r := float64(t.RPPM) / 1e6
		s.Trades++
		s.SumR += r
		squares += r * r
		if t.PnLMicro > 0 {
			s.Wins++
		}
	}
	if n := float64(s.Trades); n > 1 {
		s.MeanR = s.SumR / n
		if sd := math.Sqrt((squares - n*s.MeanR*s.MeanR) / (n - 1)); sd > 0 {
			s.TStat = s.MeanR / (sd / math.Sqrt(n))
		}
	} else {
		s.MeanR = s.SumR
	}
	return s
}
