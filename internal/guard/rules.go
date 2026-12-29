// Package guard implements fail-closed trade admission in integer units.
package guard

import (
	"encoding/json"
	"math"
	"math/bits"
	"strings"
	"time"
)

// Owner rules are fixed to the reference envelope. They cannot be changed by a tool.
const (
	Symbol       = "BTCUSDT"
	MaxLeverage  = 20
	MaxAge       = 3 * time.Second
	percentScale = 100_000_000
)

// Call is a Trader tool request. Numeric JSON arguments retain exact spelling.
type Call struct {
	Tool string                     `json:"tool"`
	Args map[string]json.RawMessage `json:"arguments"`
}

// Account contains integer lots, ticks, and micro-USDT from authoritative state.
// Stop is the currently active protective stop in ticks (zero when unknown or unset).
type Account struct{ Position, Entry, Balance, Realized, Stop int64 }

// Market is a timestamped quote in integer ticks.
type Market struct {
	Last, Mark, Bid, Ask int64
	At                   time.Time
}

// Policy stores percentages as millionths of a percentage point.
type Policy struct {
	RiskPct, DailyLossPct int64
	Leverage              uint32
}

// DefaultPolicy matches the reference seed's static sizing and daily rules.
func DefaultPolicy() Policy { return Policy{3_000_000, 12_000_000, 20} }

// Verdict returns an empty clause on allow, or the stable reference denial code.
// Qty is nonzero when the guard adjusts the permitted order size (e.g. Condition::Medium).
type Verdict struct {
	Clause string
	Qty    int64
}

// Allowed reports whether the rule evaluation succeeded.
func (v Verdict) Allowed() bool { return v.Clause == "" }
func deny(code string) Verdict  { return Verdict{Clause: code} }

func integer(v json.RawMessage) int64 {
	var n int64
	if json.Unmarshal(v, &n) != nil {
		return 0
	}
	return n
}
func rawWord(v json.RawMessage) string {
	var s string
	_ = json.Unmarshal(v, &s)
	return s
}
func word(v json.RawMessage) string { return strings.ToLower(rawWord(v)) }
func side(v json.RawMessage) int64 {
	switch word(v) {
	case "buy", "long":
		return 1
	case "sell", "short":
		return -1
	}
	return 0
}
func reducing(c Call) bool { var b bool; return json.Unmarshal(c.Args["reduce_only"], &b) == nil && b }
func positiveDifference(a, b int64) int64 {
	if a > b {
		return a - b
	}
	return b - a
}
func fresh(now, observed time.Time) bool {
	return !observed.IsZero() && !observed.After(now) && now.Sub(observed) <= MaxAge
}

// mulDiv computes floor(a*b/d), saturating when the result cannot fit uint64.
func mulDiv(a, b, d uint64) uint64 {
	hi, lo := bits.Mul64(a, b)
	if hi >= d {
		return math.MaxUint64
	}
	q, _ := bits.Div64(hi, lo, d)
	return q
}
func productGE(a, b, c, d uint64) bool {
	hi, lo := bits.Mul64(a, b)
	pi, pl := bits.Mul64(c, d)
	return hi > pi || hi == pi && lo >= pl
}

// CrashStop returns the owner envelope's crash stop, or zero if invalid.
func CrashStop(direction, entry int64, leverage uint32) int64 {
	if entry <= 0 || leverage == 0 || leverage > MaxLeverage {
		return 0
	}
	hi, lo := bits.Mul64(uint64(entry), 85)
	d, r := bits.Div64(hi, lo, 100*uint64(leverage))
	if r != 0 {
		d++
	}
	switch direction {
	case 1:
		return entry - int64(d)
	case -1:
		if d <= uint64(math.MaxInt64-entry) {
			return entry + int64(d)
		}
	}
	return 0
}

func protective(direction, ref, stop int64) bool {
	return direction > 0 && stop < ref || direction < 0 && stop > ref
}
func exit(c Call, a Account) Verdict {
	if v, ok := c.Args["side"]; ok {
		s := side(v)
		if s == 0 {
			return deny("side_invalid")
		}
		if a.Position == 0 {
			return deny("exit_exceeds_position")
		}
		if s > 0 && a.Position > 0 || s < 0 && a.Position < 0 {
			return deny("exit_not_reducing")
		}
	}
	var n int64
	raw := c.Args["qty_lots"]
	if string(raw) == "null" || json.Unmarshal(raw, &n) != nil || n < 0 {
		return deny("qty_invalid")
	}
	if n == 0 || a.Position >= 0 && n > a.Position || a.Position < 0 && -n < a.Position {
		return deny("exit_exceeds_position")
	}
	return Verdict{}
}

func management(c Call, a Account, m Market) Verdict {
	switch c.Tool {
	case "close", "cancel":
		return Verdict{}
	case "set_stop", "set_target":
		if m.Last <= 0 {
			return deny("market_unavailable")
		}
		s := int64(1)
		if a.Position < 0 {
			s = -1
		}
		if v, ok := c.Args["side"]; ok {
			close := side(v)
			if close == 0 {
				return deny("side_invalid")
			}
			if close == s {
				return deny("exit_not_reducing")
			}
		}
		p := integer(c.Args["price"])
		if c.Tool == "set_target" {
			if p <= 0 {
				return deny("target_invalid")
			}
			if !protective(-s, m.Last, p) {
				return deny("target_not_protective")
			}
			return Verdict{}
		}
		if p <= 0 {
			return deny("stop_invalid")
		}
		if !protective(s, m.Last, p) {
			return deny("stop_not_protective")
		}
		if a.Entry <= 0 {
			return deny("position_entry_unavailable")
		}
		if a.Stop > 0 && (s > 0 && p < a.Stop || s < 0 && p > a.Stop) {
			return deny("stop_widening_forbidden")
		}
		crash := CrashStop(s, a.Entry, MaxLeverage)
		if crash <= 0 {
			return deny("stop_invalid")
		}
		bound := positiveDifference(a.Entry, crash)
		// ADR 0009/0018 two-case bound: risk stops on the losing side (and
		// breakeven, where |entry - stop| == 0 <= bound) are bounded against
		// entry; strictly profit-locking stops on the winning side of entry
		// are bounded against the current market price.
		lockIn := s > 0 && p > a.Entry || s < 0 && p < a.Entry
		ref := a.Entry
		if lockIn {
			ref = m.Last
		}
		if positiveDifference(ref, p) > bound {
			return deny("stop_beyond_crash")
		}
		return Verdict{}
	default:
		return exit(c, a)
	}
}

func bypass(c Call, a Account) bool {
	if c.Tool == "cancel" {
		return true
	}
	if a.Position == 0 {
		return false
	}
	switch c.Tool {
	case "close", "set_stop", "set_target":
		return true
	case "reduce":
		return exit(c, a).Allowed()
	case "place_order":
		switch rawWord(c.Args["side"]) {
		case "buy", "BUY", "sell", "SELL":
			return reducing(c) && exit(c, a).Allowed()
		}
	}
	return false
}

func check(c Call, a Account, m Market, p Policy) Verdict {
	switch c.Tool {
	case "close", "cancel", "backtest", "get_candles", "get_chart", "get_dossier", "get_orderbook", "get_state", "get_stats", "get_structure", "memory_read", "memory_write", "preflight", "query", "run_python", "sleep", "stop_check":
		return Verdict{}
	case "reduce":
		return exit(c, a)
	case "set_stop", "set_target":
		return deny("position_required")
	case "update_risk_policy":
		if a.Position == 0 {
			return Verdict{}
		}
		return deny("policy_change_requires_flat")
	case "place_order":
		if reducing(c) {
			return exit(c, a)
		}
	default:
		return deny("unknown_tool")
	}
	if m.Last <= 0 || m.Mark <= 0 || m.Bid <= 0 || m.Ask < m.Bid {
		return deny("market_unavailable")
	}
	for _, rule := range []struct{ key, value, code string }{{"symbol", "btcusdt", "symbol_not_allowed"}, {"margin_mode", "isolated", "margin_mode_not_allowed"}, {"position_mode", "one_way", "position_mode_not_allowed"}} {
		if v, ok := c.Args[rule.key]; ok && word(v) != rule.value {
			return deny(rule.code)
		}
	}
	s := side(c.Args["side"])
	if s == 0 {
		return deny("side_invalid")
	}
	qty := integer(c.Args["qty_lots"])
	if qty <= 0 {
		return deny("qty_invalid")
	}
	var lev uint64
	if v, ok := c.Args["leverage"]; !ok || string(v) == "null" || json.Unmarshal(v, &lev) != nil {
		return deny("leverage_missing")
	}
	if lev == 0 || lev > MaxLeverage {
		return deny("leverage_not_allowed")
	}
	if lev > uint64(p.Leverage) {
		return deny("policy_leverage")
	}
	if a.Realized == math.MinInt64 {
		return deny("policy_daily_loss_unavailable")
	}
	if a.Balance <= 0 || p.DailyLossPct <= 0 || p.DailyLossPct > percentScale || a.Realized < 0 && productGE(uint64(-a.Realized), percentScale, uint64(a.Balance), uint64(p.DailyLossPct)) {
		return deny("policy_daily_loss")
	}
	if p.RiskPct <= 0 || p.RiskPct > percentScale {
		return deny("policy_risk_budget")
	}
	budget := mulDiv(uint64(a.Balance), uint64(p.RiskPct), percentScale)
	if budget == 0 {
		return deny("policy_risk_budget")
	}
	ref := m.Last
	for _, k := range []string{"price", "entry", "entry_price"} {
		if v, ok := c.Args[k]; ok {
			ref = integer(v)
			break
		}
	}
	if ref <= 0 {
		return deny("price_invalid")
	}
	stop := CrashStop(s, ref, uint32(lev))
	for _, k := range []string{"stop_price", "stop"} {
		if v, ok := c.Args[k]; ok && string(v) != "null" {
			stop = integer(v)
			break
		}
	}
	if stop <= 0 || stop == ref {
		return deny("stop_invalid")
	}
	if !protective(s, ref, stop) {
		return deny("stop_not_protective")
	}
	for _, k := range []string{"take_profit", "target"} {
		if v, ok := c.Args[k]; ok {
			target := integer(v)
			if target <= 0 || !protective(-s, ref, target) {
				return deny("target_invalid")
			}
			break
		}
	}
	// Divide by 100 before multiplying to avoid overflowing at extreme inputs.
	if uint64(qty) > budget/100/uint64(positiveDifference(ref, stop)) {
		return deny("risk_too_high")
	}
	if uint64(qty) > mulDiv(uint64(a.Balance), lev, 100)/uint64(ref) {
		return deny("notional_cap")
	}
	return Verdict{}
}
