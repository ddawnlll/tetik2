package guard

import (
	"sync"
	"time"
)

// Order is resolved from a single version of the market dossier before preflight.
type Order struct {
	Direction, Lots, Entry, Stop, Target int64
	Leverage                             uint32
	Kind                                 string
}

// PreflightView is authoritative context for a proposed entry.
type PreflightView struct {
	Version          uint64
	ATR15Ticks       int64
	Range            bool
	RangePositionPct int
	NoTrade          bool
	MaxLots          int64
}

// Preflight grants are exact, single-use, and invalidated by a state version change.
type Preflight struct {
	mu        sync.Mutex
	order     Order
	version   uint64
	at        time.Time
	available bool
}

// Grant evaluates conservative default fee, noise, regime, and directive rules.
func (p *Preflight) Grant(order Order, v PreflightView, now time.Time) Verdict {
	p.mu.Lock()
	defer p.mu.Unlock()
	if order.Entry <= 0 || order.Lots <= 0 || order.Direction != 1 && order.Direction != -1 || order.Leverage < 1 || order.Leverage > MaxLeverage {
		return deny("order_invalid")
	}
	var bps uint64
	switch order.Kind {
	case "limit", "post_only":
		bps = 7
	case "market":
		bps = 10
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
		if !productGE(distance, 2_000, uint64(order.Entry), bps) {
			return deny("fee_to_risk_high")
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
