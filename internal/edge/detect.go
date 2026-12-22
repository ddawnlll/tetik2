package edge

import "math"

// Detector constants fixed by docs/lab/004-plan.md, "Setups", and card V3-04.
// They must not be tuned after a result has been seen.
const (
	swingSpan      = 3   // bars on each side, and the confirmation delay
	poolATRDivisor = 10  // equal levels lie within ATR/10
	poolMaxAge     = 200 // bars after the pool became known
	setupBars      = 12  // sweep window and entry validity
)

// breakEvent is a structure break at bar of the swing at swing.
type breakEvent struct{ bar, swing int }

// structure tracks swings and structure breaks on one timeframe. Index [long]
// holds lows; index [short] holds highs, seen as lows of the negated prices.
type structure struct {
	bars   [2][]Bar
	swings [2][]int // bar indices of known swings
	broken [2]bool  // the newest known swing has been broken
	trend  int64    // sign of the last break, 0 before the first
	choch  [2]*breakEvent
}

// add sees one closed bar and reports on which sides a swing became known.
func (s *structure) add(b Bar) (known [2]bool) {
	for side := range s.bars {
		s.bars[side] = append(s.bars[side], b.view(side))
	}
	t := len(s.bars[long]) - 1
	for side, bars := range s.bars {
		if at := t - swingSpan; isSwingLow(bars, at) {
			s.swings[side] = append(s.swings[side], at)
			s.broken[side] = false
			known[side] = true
		}
	}
	for side, bars := range s.bars {
		swing, ok := s.newest(side)
		if !ok || s.broken[side] || bars[t].Close >= bars[swing].Low {
			continue
		}
		s.broken[side] = true
		toward := 1 - side // losing a low is a break toward short
		if s.trend == -signs[toward] {
			s.choch[toward] = &breakEvent{bar: t, swing: swing}
		}
		s.trend = signs[toward]
	}
	return known
}

func (s *structure) newest(side int) (int, bool) {
	n := len(s.swings[side])
	if n == 0 {
		return 0, false
	}
	return s.swings[side][n-1], true
}

// discount reports whether the last close is on the favourable side of the
// midpoint between the newest known swings: discount for a long, premium for a
// short. It is false while either swing is unknown.
func (s *structure) discount(side int) bool {
	low, okLow := s.newest(side)
	high, okHigh := s.newest(1 - side)
	if !okLow || !okHigh {
		return false
	}
	bars := s.bars[side]
	return 2*bars[len(bars)-1].Close < bars[low].Low+bars[high].High
}

func isSwingLow(bars []Bar, at int) bool {
	if at < swingSpan || at+swingSpan >= len(bars) {
		return false
	}
	for i := 1; i <= swingSpan; i++ {
		if bars[at-i].Low <= bars[at].Low || bars[at+i].Low <= bars[at].Low {
			return false
		}
	}
	return true
}

// pool is a pair of equal swings; price is the outer one, in the side's view.
type pool struct {
	price               int64
	older, newer, known int
}

// gap is a fair value gap completed at bar; twiceMid is exact.
type gap struct {
	bar      int
	twiceMid int64
}

// levels is all detector state of the setup timeframe.
type levels struct {
	structure
	atr        wilder
	atrs       []int64   // per bar, 0 until ready
	discounted [2][]bool // discount per bar, as known at that bar
	pools      [2][]pool // alive after the last bar
	swept      [2]*pool  // outermost pool swept by the last bar
	gaps       [2][]gap  // bullish FVGs of the last setupBars bars, still valid
}

func (l *levels) add(b Bar) {
	known := l.structure.add(b)
	l.atr.add(b)
	atr := int64(0)
	if l.atr.ready() {
		atr = l.atr.value
	}
	l.atrs = append(l.atrs, atr)
	for side := range l.bars {
		l.discounted[side] = append(l.discounted[side], l.discount(side))
		l.updatePools(side)
		if known[side] && l.atr.ready() {
			l.pairNewestSwing(side)
		}
		l.updateGaps(side)
	}
}

// updatePools ends every pool the last bar traded through, except when the bar
// closes exactly on it. It is a sweep when the bar closes back inside.
func (l *levels) updatePools(side int) {
	t := len(l.bars[side]) - 1
	bar := l.bars[side][t]
	l.swept[side] = nil
	alive := l.pools[side][:0]
	for _, p := range l.pools[side] {
		switch {
		case t-p.known > poolMaxAge:
		case bar.Low >= p.price || bar.Close == p.price:
			alive = append(alive, p)
		case bar.Close > p.price && (l.swept[side] == nil || p.price < l.swept[side].price):
			l.swept[side] = &p
		}
	}
	l.pools[side] = alive
}

// pairNewestSwing adds a pool for every earlier swing equal to the newest one,
// unless a bar between the two already traded through the pool price: plan 004
// asks for unswept pools, and that level was already taken.
func (l *levels) pairNewestSwing(side int) {
	bars, swings := l.bars[side], l.swings[side]
	newer := swings[len(swings)-1]
	price, tolerance := bars[newer].Low, l.atr.value/poolATRDivisor
	between := int64(math.MaxInt64) // lowest low after bar i, before newer
	k := len(swings) - 2
	for i := newer - 1; k >= 0 && between >= price-tolerance; i-- {
		low := bars[i].Low
		if i == swings[k] {
			outer := min(low, price)
			if max(low, price)-outer <= tolerance && between >= outer {
				l.pools[side] = append(l.pools[side],
					pool{price: outer, older: i, newer: newer, known: len(bars) - 1})
			}
			k--
		}
		between = min(between, low)
	}
}

func (l *levels) updateGaps(side int) {
	bars := l.bars[side]
	t := len(bars) - 1
	valid := l.gaps[side][:0]
	for _, g := range l.gaps[side] {
		if t-g.bar <= setupBars && 2*bars[t].Close >= g.twiceMid {
			valid = append(valid, g)
		}
	}
	if t >= 2 && bars[t].Low > bars[t-2].High {
		valid = append(valid, gap{bar: t, twiceMid: bars[t].Low + bars[t-2].High})
	}
	l.gaps[side] = valid
}

// displaced reports a displacement bar at d: a body of at least 1.5 times the
// previous ATR and a close in the outer quarter of the range.
func (l *levels) displaced(side, d int) bool {
	if d < 1 || l.atrs[d-1] <= 0 {
		return false
	}
	bar := l.bars[side][d]
	return 2*(bar.Close-bar.Open) >= 3*l.atrs[d-1] &&
		4*(bar.High-bar.Close) <= bar.High-bar.Low
}
