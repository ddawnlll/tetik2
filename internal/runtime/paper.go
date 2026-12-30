package runtime

import (
	"context"
	"errors"
	"math"
	"math/big"
	"time"

	"tetik/internal/guard"
	"tetik/internal/sim"
)

type position struct {
	Lots, Entry, Stop, Target int64
	Leverage                  uint32
	OpenedAfter               int64
	OpenedAt                  int64 `json:"opened_at_ms,omitempty"`
}
type paper struct {
	Wallet             int64              `json:"wallet_micro_usdt"`
	Realized           int64              `json:"realized_pnl_micro_usdt"`
	Fees               int64              `json:"fees_paid_micro_usdt"`
	Funding            int64              `json:"funding_micro_usdt,omitempty"`
	Position           *position          `json:"position"`
	Pending            *guard.Order       `json:"pending"`
	LastCandle         int64              `json:"last_kline_ms"`
	LastFundingMS      int64              `json:"last_funding_ms,omitempty"`
	Fills              uint64             `json:"fills"`
	Mark               int64              `json:"mark_ticks"`
	Observed           time.Time          `json:"observed_at"`
	Version            uint64             `json:"state_version"`
	PendingAfter       int64              `json:"pending_after_ms"`
	PendingExpireMS    int64              `json:"pending_expire_ms,omitempty"`
	PendingWakeID      uint64             `json:"pending_wake_id,omitempty"`
	ToolsMode          bool               `json:"tools_mode,omitempty"`
	ReviewOpen         *paperReviewOpen   `json:"review_open,omitempty"`
	ReviewOutbox       *paperReviewClosed `json:"review_outbox,omitempty"`
	Day                int64              `json:"day_utc,omitempty"`
	RealizedDay        int64              `json:"realized_day_micro_usdt,omitempty"` // PnL minus fees + funding since 00:00 UTC
	MakerBPS           uint32             `json:"maker_bps,omitempty"`
	TakerBPS           uint32             `json:"taker_bps,omitempty"`
	TargetMaker        bool               `json:"target_maker,omitempty"`
	StopSlippageBPS    uint32             `json:"stop_slippage_bps,omitempty"`
	MinTradeThroughBPS uint32             `json:"min_trade_through_bps,omitempty"`
}

const utcDayMS = 86_400_000

func (p *paper) feeRates() (maker, taker uint32) {
	maker, taker = p.MakerBPS, p.TakerBPS
	if maker == 0 && taker == 0 {
		return 2, 5
	}
	return maker, taker
}

// applyFunding settles one exchange funding event against an open paper
// position in exact integer micro-USDT. Duplicate, older, or pre-entry
// funding timestamps (atMS <= Position.OpenedAt) are ignored.
func (p *paper) applyFunding(atMS, rateE8 int64) error {
	if p.Position == nil || atMS <= p.LastFundingMS {
		return nil
	}
	if p.Position.OpenedAt > 0 && atMS <= p.Position.OpenedAt {
		return nil
	}
	if rateE8 == 0 {
		p.LastFundingMS = atMS
		return nil
	}
	lots := max(p.Position.Lots, -p.Position.Lots)
	notional, err := amount(p.Position.Entry, lots, 100)
	if err != nil {
		return err
	}
	side := sim.Long
	if p.Position.Lots < 0 {
		side = sim.Short
	}
	cashflow := sim.FundingMicroUSDT(notional, rateE8, side)
	wallet, err := sum(p.Wallet, cashflow)
	if err != nil {
		return err
	}
	funding, err := sum(p.Funding, cashflow)
	if err != nil {
		return err
	}
	p.rollDay(atMS)
	day, err := sum(p.RealizedDay, cashflow)
	if err != nil {
		return err
	}
	p.Wallet, p.Funding, p.RealizedDay, p.LastFundingMS = wallet, funding, day, atMS
	return nil
}

// rollDay resets RealizedDay when at falls on a later UTC day than p.Day.
func (p *paper) rollDay(at int64) {
	if day := at / utcDayMS; day > p.Day {
		p.Day, p.RealizedDay = day, 0
	}
}

type paperReviewOpen struct {
	Sequence              uint64
	At, Direction, Wallet int64
	EntryPrice            int64  `json:"entry_price,omitempty"`
	InitialStop           int64  `json:"initial_stop,omitempty"`
	MFETicks              int64  `json:"mfe_ticks,omitempty"`
	MAETicks              int64  `json:"mae_ticks,omitempty"`
	FeesStart             int64  `json:"fees_start,omitempty"`
	FundingStart          int64  `json:"funding_start,omitempty"`
	WakeID                uint64 `json:"wake_id,omitempty"`
}
type paperReviewClosed struct {
	Open         paperReviewOpen
	Closed, Net  int64
	ExitPrice    int64  `json:"exit_price,omitempty"`
	ExitReason   string `json:"exit_reason,omitempty"`
	FeesPaid     int64  `json:"fees_paid,omitempty"`
	FundingDelta int64  `json:"funding_delta,omitempty"`
}

func (p *paper) completeReview(at int64) error {
	return p.completeReviewDetail(at, 0, "")
}

func (p *paper) completeReviewDetail(at, exitPrice int64, reason string) error {
	if p.ReviewOpen == nil || p.Position != nil {
		return nil
	}
	if p.ReviewOutbox != nil {
		return errors.New("paper episode outbox not flushed")
	}
	if p.ReviewOpen.Wallet < 0 {
		return errors.New("invalid paper episode opening wallet")
	}
	net, err := sum(p.Wallet, -p.ReviewOpen.Wallet)
	if err != nil {
		return err
	}
	p.ReviewOutbox = &paperReviewClosed{
		Open:         *p.ReviewOpen,
		Closed:       max(at, p.ReviewOpen.At),
		Net:          net,
		ExitPrice:    exitPrice,
		ExitReason:   reason,
		FeesPaid:     p.Fees - p.ReviewOpen.FeesStart,
		FundingDelta: p.Funding - p.ReviewOpen.FundingStart,
	}
	p.ReviewOpen = nil
	return nil
}

func (p paper) validCheckpoint(now time.Time) bool {
	if p.Mark < 0 || p.Fees < 0 || p.LastCandle < 0 || p.LastCandle > now.UnixMilli() || p.Observed.After(now) || p.Day < 0 || p.Day == 0 && p.RealizedDay != 0 || p.Day > now.UnixMilli()/utcDayMS || p.Pending != nil && p.Position != nil {
		return false
	}
	if x := p.Position; x != nil && (x.Lots == 0 || x.Lots == math.MinInt64 || x.Entry <= 0 || x.Stop <= 0 || x.Target < 0 || x.Leverage == 0 || x.Leverage > guard.MaxLeverage || x.OpenedAfter < 0 || x.OpenedAfter > now.UnixMilli() || x.OpenedAt < 0 || x.OpenedAt > now.UnixMilli()) {
		return false
	}
	if x := p.Pending; x != nil && (x.Kind != "post_only" || x.Direction != -1 && x.Direction != 1 || x.Lots <= 0 || x.Entry <= 0 || x.Stop <= 0 || x.Target < 0 || x.Leverage == 0 || x.Leverage > guard.MaxLeverage || p.PendingAfter <= 0 || p.PendingAfter > now.UnixMilli()) {
		return false
	}
	validReview := func(x paperReviewOpen) bool {
		return x.Sequence > 0 && x.Sequence <= p.Fills && x.At > 0 && x.At <= now.UnixMilli() && (x.Direction == 1 || x.Direction == -1) && x.Wallet >= 0
	}
	if x := p.ReviewOpen; x != nil && (!p.ToolsMode || p.Position == nil || !validReview(*x) || p.ReviewOutbox != nil) {
		return false
	}
	if x := p.ReviewOutbox; x != nil && (!p.ToolsMode || p.Position != nil || !validReview(x.Open) || x.Closed < x.Open.At || x.Closed > now.UnixMilli()) {
		return false
	}
	return true
}

func amount(a, b, c int64) (int64, error) {
	n := big.NewInt(a)
	n.Mul(n, big.NewInt(b))
	n.Mul(n, big.NewInt(c))
	if !n.IsInt64() {
		return 0, errors.New("paper arithmetic overflow")
	}
	return n.Int64(), nil
}

func sum(values ...int64) (int64, error) {
	n := new(big.Int)
	for _, v := range values {
		n.Add(n, big.NewInt(v))
	}
	if !n.IsInt64() {
		return 0, errors.New("paper arithmetic overflow")
	}
	return n.Int64(), nil
}

func (p *paper) Balance(context.Context) (guard.Balance, error) {
	b := guard.Balance{Wallet: p.Wallet, Observed: p.Observed}
	var err error
	if p.Position != nil {
		b.Unrealized, err = amount(p.Mark-p.Position.Entry, p.Position.Lots, 100)
	}
	return b, err
}

func (p *paper) Reconstruct(context.Context) (int64, error) {
	return 0, errors.New("paper midnight evidence unavailable")
}

func (p *paper) enter(o guard.Order, price int64, maker bool) error {
	if p.Position != nil || price <= 0 || o.Lots <= 0 || o.Direction != 1 && o.Direction != -1 {
		return errors.New("invalid paper entry")
	}
	stop := o.Stop
	if stop == 0 {
		stop = guard.CrashStop(o.Direction, price, o.Leverage)
	}
	if stop <= 0 || o.Direction > 0 && stop >= price || o.Direction < 0 && stop <= price {
		return errors.New("invalid paper stop")
	}
	notional, err := amount(price, o.Lots, 100)
	if err != nil {
		return err
	}
	makerBPS, takerBPS := p.feeRates()
	bps := takerBPS
	if maker {
		bps = makerBPS
	}
	fee := sim.FeeMicroUSDT(notional, bps)
	wallet, err := sum(p.Wallet, -fee)
	if err != nil || wallet < 0 {
		return errors.New("paper margin unavailable")
	}
	fees, err := sum(p.Fees, fee)
	if err != nil {
		return err
	}
	day, err := sum(p.RealizedDay, -fee)
	if err != nil {
		return err
	}
	p.Wallet, p.Fees, p.RealizedDay = wallet, fees, day
	p.Position = &position{Lots: o.Direction * o.Lots, Entry: price, Stop: stop, Target: o.Target, Leverage: o.Leverage}
	p.Fills++
	return nil
}

func (p *paper) close(price, qty int64) error {
	return p.closeWithFee(price, qty, false)
}

func (p *paper) closeWithFee(price, qty int64, maker bool) error {
	pos := p.Position
	if pos == nil || price <= 0 || qty <= 0 || qty > max(pos.Lots, -pos.Lots) {
		return errors.New("invalid paper reduction")
	}
	direction := int64(1)
	if pos.Lots < 0 {
		direction = -1
	}
	pnl, err := amount(price-pos.Entry, qty*direction, 100)
	if err != nil {
		return err
	}
	notional, err := amount(price, qty, 100)
	if err != nil {
		return err
	}
	makerBPS, takerBPS := p.feeRates()
	bps := takerBPS
	if maker {
		bps = makerBPS
	}
	fee := sim.FeeMicroUSDT(notional, bps)
	wallet, err := sum(p.Wallet, pnl, -fee)
	if err != nil {
		return err
	}
	real, err := sum(p.Realized, pnl)
	if err != nil {
		return err
	}
	fees, err := sum(p.Fees, fee)
	if err != nil {
		return err
	}
	day, err := sum(p.RealizedDay, pnl, -fee)
	if err != nil {
		return err
	}
	p.Wallet, p.Realized, p.Fees, p.RealizedDay = wallet, real, fees, day
	next := *pos
	next.Lots -= qty * direction
	if next.Lots == 0 {
		p.Position = nil
	} else {
		p.Position = &next
	}
	p.Fills++
	return nil
}

// apply uses trade-through for maker orders and pessimistically executes an
// eligible stop before a target. Consistent with Experiment 004 and internal/sim,
// a passive limit order that fills on candle c can stop out on c but cannot book
// a target on c.
func (p *paper) apply(c candle) error {
	if c.At <= p.LastCandle {
		return nil
	}
	next := *p
	if next.ReviewOpen != nil {
		ro := *next.ReviewOpen
		next.ReviewOpen = &ro
	}
	next.rollDay(c.At)
	today := next.RealizedDay
	next.Mark = c.Close
	filledThisCandle := false
	if o := next.Pending; o != nil && next.PendingExpireMS > 0 && c.At >= next.PendingExpireMS {
		next.Pending = nil
		next.PendingAfter = 0
		next.PendingExpireMS = 0
		next.PendingWakeID = 0
	}
	if o := next.Pending; o != nil && c.At-59_999 >= next.PendingAfter {
		side := sim.Long
		if o.Direction < 0 {
			side = sim.Short
		}
		bar := sim.Bar{Open: c.Open, High: c.High, Low: c.Low, Close: c.Close}
		if sim.PassiveFilled(bar, side, o.Entry, next.MinTradeThroughBPS) {
			wallet, feesStart, fundingStart := next.Wallet, next.Fees, next.Funding
			wakeID := next.PendingWakeID
			if err := next.enter(*o, o.Entry, true); err != nil {
				return err
			}
			next.Position.OpenedAt = c.At
			if next.ToolsMode {
				next.ReviewOpen = &paperReviewOpen{
					Sequence:     next.Fills,
					At:           c.At,
					Direction:    o.Direction,
					Wallet:       wallet,
					EntryPrice:   o.Entry,
					InitialStop:  next.Position.Stop,
					FeesStart:    feesStart,
					FundingStart: fundingStart,
					WakeID:       wakeID,
				}
			}
			next.Pending = nil
			next.PendingAfter = 0
			next.PendingExpireMS = 0
			next.PendingWakeID = 0
			filledThisCandle = true
		}
	}
	if x := next.Position; x != nil && (x.OpenedAfter == 0 || c.At-59_999 >= x.OpenedAfter) {
		if next.ReviewOpen != nil {
			var fav, adv int64
			if x.Lots > 0 {
				if c.High > x.Entry {
					fav = c.High - x.Entry
				}
				if c.Low < x.Entry {
					adv = x.Entry - c.Low
				}
			} else {
				if c.Low < x.Entry {
					fav = x.Entry - c.Low
				}
				if c.High > x.Entry {
					adv = c.High - x.Entry
				}
			}
			// On a passive fill candle, pre-fill favorable spikes cannot be credited as MFE.
			if !filledThisCandle && fav > next.ReviewOpen.MFETicks {
				next.ReviewOpen.MFETicks = fav
			}
			if adv > next.ReviewOpen.MAETicks {
				next.ReviewOpen.MAETicks = adv
			}
		}
		stopHit := x.Lots > 0 && c.Low <= x.Stop || x.Lots < 0 && c.High >= x.Stop
		targetHit := !filledThisCandle && x.Target > 0 && (x.Lots > 0 && c.High >= x.Target || x.Lots < 0 && c.Low <= x.Target)
		price := int64(0)
		reason := ""
		makerExit := false
		if stopHit {
			price = x.Stop
			side := sim.Long
			if x.Lots > 0 {
				price = min(price, c.Open)
			} else {
				side = sim.Short
				price = max(price, c.Open)
			}
			if next.StopSlippageBPS > 0 {
				price = sim.ApplyAdverseSlippage(price, side, next.StopSlippageBPS, true)
			}
			reason = "stop"
		} else if targetHit {
			price = x.Target
			reason = "target"
			makerExit = next.TargetMaker
		}
		if price > 0 {
			if err := next.closeWithFee(price, max(x.Lots, -x.Lots), makerExit); err != nil {
				return err
			}
			if err := next.completeReviewDetail(c.At, price, reason); err != nil {
				return err
			}
		}
	}
	if c.At/utcDayMS < next.Day {
		// The day already rolled during a model call. A profit from the previous
		// day must not offset today's losses; a loss still counts.
		next.RealizedDay = min(next.RealizedDay, today)
	}
	next.LastCandle = c.At
	*p = next
	return nil
}
