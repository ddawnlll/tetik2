package runtime

import (
	"context"
	"errors"
	"math"
	"math/big"
	"time"

	"tetik/internal/guard"
)

type position struct {
	Lots, Entry, Stop, Target int64
	Leverage                  uint32
	OpenedAfter               int64
}
type paper struct {
	Wallet       int64              `json:"wallet_micro_usdt"`
	Realized     int64              `json:"realized_pnl_micro_usdt"`
	Fees         int64              `json:"fees_paid_micro_usdt"`
	Position     *position          `json:"position"`
	Pending      *guard.Order       `json:"pending"`
	LastCandle   int64              `json:"last_kline_ms"`
	Fills        uint64             `json:"fills"`
	Mark         int64              `json:"mark_ticks"`
	Observed     time.Time          `json:"observed_at"`
	Version      uint64             `json:"state_version"`
	PendingAfter int64              `json:"pending_after_ms"`
	ToolsMode    bool               `json:"tools_mode,omitempty"`
	ReviewOpen   *paperReviewOpen   `json:"review_open,omitempty"`
	ReviewOutbox *paperReviewClosed `json:"review_outbox,omitempty"`
	Day          int64              `json:"day_utc,omitempty"`
	RealizedDay  int64              `json:"realized_day_micro_usdt,omitempty"` // PnL minus fees since 00:00 UTC
}

const utcDayMS = 86_400_000

// rollDay resets RealizedDay when at falls on a later UTC day than p.Day.
func (p *paper) rollDay(at int64) {
	if day := at / utcDayMS; day > p.Day {
		p.Day, p.RealizedDay = day, 0
	}
}

type paperReviewOpen struct {
	Sequence              uint64
	At, Direction, Wallet int64
}
type paperReviewClosed struct {
	Open        paperReviewOpen
	Closed, Net int64
}

func (p *paper) completeReview(at int64) error {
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
	p.ReviewOutbox = &paperReviewClosed{*p.ReviewOpen, max(at, p.ReviewOpen.At), net}
	p.ReviewOpen = nil
	return nil
}

func (p paper) validCheckpoint(now time.Time) bool {
	if p.Mark < 0 || p.Fees < 0 || p.LastCandle < 0 || p.LastCandle > now.UnixMilli() || p.Observed.After(now) || p.Day < 0 || p.Day == 0 && p.RealizedDay != 0 || p.Day > now.UnixMilli()/utcDayMS || p.Pending != nil && p.Position != nil {
		return false
	}
	if x := p.Position; x != nil && (x.Lots == 0 || x.Lots == math.MinInt64 || x.Entry <= 0 || x.Stop <= 0 || x.Target < 0 || x.Leverage == 0 || x.Leverage > guard.MaxLeverage || x.OpenedAfter < 0 || x.OpenedAfter > now.UnixMilli()) {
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
	bps := int64(5)
	if maker {
		bps = 2
	}
	fee := notional/10_000*bps + (notional%10_000)*bps/10_000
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
	fee := notional / 2_000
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
// eligible stop before a target, including on the entry candle.
func (p *paper) apply(c candle) error {
	if c.At <= p.LastCandle {
		return nil
	}
	next := *p
	next.rollDay(c.At)
	today := next.RealizedDay
	next.Mark = c.Close
	if o := next.Pending; o != nil && c.At-59_999 >= next.PendingAfter && (o.Direction > 0 && c.Low < o.Entry || o.Direction < 0 && c.High > o.Entry) {
		wallet := next.Wallet
		if err := next.enter(*o, o.Entry, true); err != nil {
			return err
		}
		if next.ToolsMode {
			next.ReviewOpen = &paperReviewOpen{next.Fills, c.At, o.Direction, wallet}
		}
		next.Pending = nil
		next.PendingAfter = 0
	}
	if x := next.Position; x != nil && (x.OpenedAfter == 0 || c.At-59_999 >= x.OpenedAfter) {
		stopHit := x.Lots > 0 && c.Low <= x.Stop || x.Lots < 0 && c.High >= x.Stop
		targetHit := x.Target > 0 && (x.Lots > 0 && c.High >= x.Target || x.Lots < 0 && c.Low <= x.Target)
		price := int64(0)
		if stopHit {
			price = x.Stop
			if x.Lots > 0 {
				price = min(price, c.Open)
			} else {
				price = max(price, c.Open)
			}
		} else if targetHit {
			price = x.Target
		}
		if price > 0 {
			if err := next.close(price, max(x.Lots, -x.Lots)); err != nil {
				return err
			}
			if err := next.completeReview(c.At); err != nil {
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
