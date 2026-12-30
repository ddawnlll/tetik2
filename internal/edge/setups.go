package edge

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	setupSweep = "sweep_reversal"
	setupFVG   = "target_first_fvg"

	// Geometry fixed by docs/lab/004-plan.md, "Setups".
	stopBufferDivisor = 20 // 0.05 x ATR beyond the reference
	stopFloorNum      = 6  // 1.2 x ATR(15m) = 6/5
	stopFloorDen      = 5
	maxFeeShare       = 5 // fees above 1/5 of the stop distance are rejected
	stopSwingBars     = 3 // bars before the displacement bar in its stop swing

	countNoTarget    = "no_target"
	countNoPrevDay   = "no_prev_day"  // the previous UTC day is missing or incomplete
	countBadGeometry = "bad_geometry" // a price or ATR the schema cannot store
)

// Funding is one settled funding rate.
type Funding struct{ AtMS, RatePPB int64 }

// Input is the history of one symbol, sorted by time.
type Input struct {
	Symbol  string
	M5      []Bar
	Funding []Funding
	BTC5    []Bar // BTCUSDT 5m bars, used only by btc_aligned
}

// Fees are the commission rates of the caller's configuration.
type Fees struct{ MakerBPS, TakerBPS int64 }

// Signal is one setup occurrence, armed or rejected.
type Signal struct {
	Symbol, Setup, Timeframe, Side string
	DecisionMS, ExpiresMS          int64
	Entry, Stop, Target, ATR       int64
	RejectReason                   string // empty = armed
	EvidenceJSON                   string // swing, pool, sweep and FVG bar times
	Conditions                     []Condition
}

// evidence holds bar open times.
type evidence struct {
	StopSwingMS    int64   `json:"stop_swing_ms"`
	PoolMS         []int64 `json:"pool_ms,omitempty"`
	SweepMS        int64   `json:"sweep_ms,omitempty"`
	BrokenSwingMS  int64   `json:"broken_swing_ms,omitempty"`
	CHoCHMS        int64   `json:"choch_ms,omitempty"`
	DisplacementMS int64   `json:"displacement_ms,omitempty"`
	FVGMS          int64   `json:"fvg_ms"`
	Target         string  `json:"target"` // equal_pool or previous_day
	TargetMS       []int64 `json:"target_ms"`
}

// found is a completed trigger, in the side's view.
type found struct {
	setup     string
	side      int
	fvg       gap
	reference int64
	evidence  evidence
}

type sweep struct {
	bar  int
	pool pool
}

// contiguous is everything that must not span a gap in the symbol's 5m bars.
type contiguous struct {
	nextMS                 int64 // open time of the only acceptable next bar
	m15, setup, higher, d1 bucket

	atr15    wilder
	previous *Bar // last complete UTC day
	dayStart int64
	dayHigh  int64 // current UTC day's high from closed 5m bars
	dayLow   int64 // current UTC day's low from closed 5m bars
	bias     structure
	levels   levels
	pending  [2][]sweep
	vol      rollingMedian
}

func newContiguous(step, biasStep int64) *contiguous {
	return &contiguous{
		m15: bucket{step: m15MS}, setup: bucket{step: step},
		higher: bucket{step: biasStep}, d1: bucket{step: dayMS},
		vol: rollingMedian{size: int(lookbackMS / step)},
	}
}

// btcFeed is BTC's structure on the setup timeframe.
type btcFeed struct {
	bars    []Bar // not yet seen
	nextMS  int64
	bucket  bucket
	state   structure
	closeMS int64 // close of the last complete bar
}

func (f *btcFeed) advance(untilMS int64) {
	for len(f.bars) > 0 && f.bars[0].CloseMS <= untilMS {
		m := f.bars[0]
		f.bars = f.bars[1:]
		if m.OpenMS != f.nextMS {
			f.bucket, f.state = bucket{step: f.bucket.step}, structure{}
		}
		f.nextMS = m.CloseMS
		if bar, ok := f.bucket.add(m); ok {
			f.state.add(bar)
			f.closeMS = bar.CloseMS
		}
	}
}

// geometryInput is what a plan needs besides the trigger, in the side's view
// except for pools, which are in the opposite one.
type geometryInput struct {
	close, atr, atr15, dayHigh int64
	dayReached                 bool // price already reached the previous day's extreme today
	pools                      []pool
}

// planned holds real prices.
type planned struct {
	entry, stop, target int64
	reject              string
	targetPool          *pool // nil when the previous day's extreme is nearer
}

// plan computes entry, stop and target. A non-empty count means that no signal
// can be emitted.
func plan(f found, g geometryInput, fees Fees) (planned, string) {
	if g.atr <= 0 {
		return planned{}, countBadGeometry
	}
	entry := f.fvg.twiceMid / 2
	risk := max(entry-(f.reference-g.atr/stopBufferDivisor), g.atr15*stopFloorNum/stopFloorDen)
	// ADR 0017, option B: a previous-day extreme already reached today is not a
	// target. Use the next unswept pool, or no target.
	target, ok := g.dayHigh, g.dayHigh > entry && !g.dayReached
	var nearest *pool
	for _, p := range g.pools {
		if price := -p.price; price > entry && (!ok || price < target) {
			target, ok, nearest = price, true, &p
		}
	}
	if !ok {
		return planned{}, countNoTarget
	}
	sign := signs[f.side]
	out := planned{entry: sign * entry, stop: sign * (entry - risk), target: sign * target, targetPool: nearest}
	if risk <= 0 || out.stop <= 0 {
		return planned{}, countBadGeometry
	}
	switch {
	case entry >= g.close:
		out.reject = "entry_not_passive"
	case target-entry < risk:
		out.reject = "rr_below_1"
	// Maker fee on the entry, taker fee on the stop exit.
	case maxFeeShare*(fees.MakerBPS*out.entry+fees.TakerBPS*out.stop) > bpsUnit*risk:
		out.reject = "fee_to_risk"
	}
	return out, ""
}

// sweepReversal updates the pending sweeps with the last bar and reports the
// trigger when a CHoCH and a valid FVG both exist since a sweep.
func (c *contiguous) sweepReversal(side int) (found, bool) {
	l := &c.levels
	bars := l.bars[side]
	t := len(bars) - 1
	open := c.pending[side][:0]
	for _, s := range c.pending[side] {
		if t-s.bar <= setupBars && bars[t].Low >= bars[s.bar].Low {
			open = append(open, s)
		}
	}
	if p := l.swept[side]; p != nil && l.discounted[side][t] {
		open = append(open, sweep{bar: t, pool: *p})
	}
	c.pending[side] = open
	choch, gaps := l.choch[side], l.gaps[side]
	if choch == nil || len(gaps) == 0 {
		return found{}, false
	}
	newest := gaps[len(gaps)-1]
	complete := 0 // sweeps are in time order, so the complete ones come first
	for complete < len(open) && open[complete].bar <= min(choch.bar, newest.bar) {
		complete++
	}
	if complete == 0 {
		return found{}, false
	}
	// Several sweeps can complete on one bar. The oldest has the lowest low,
	// because a lower one would have cancelled it, so its stop covers all.
	first := open[0]
	c.pending[side] = open[complete:]
	return found{
		setup: setupSweep, side: side, fvg: newest, reference: bars[first.bar].Low,
		evidence: evidence{
			StopSwingMS:   bars[first.bar].OpenMS,
			PoolMS:        []int64{bars[first.pool.older].OpenMS, bars[first.pool.newer].OpenMS},
			SweepMS:       bars[first.bar].OpenMS,
			BrokenSwingMS: bars[choch.swing].OpenMS,
			CHoCHMS:       bars[choch.bar].OpenMS,
			FVGMS:         bars[newest.bar].OpenMS,
		},
	}, true
}

// targetFirst reports a displacement bar followed by the bar that leaves its
// FVG open.
func (c *contiguous) targetFirst(side int) (found, bool) {
	l := &c.levels
	bars := l.bars[side]
	t := len(bars) - 1
	d := t - 1
	if d < stopSwingBars || bars[t].Low <= bars[d-1].High ||
		!l.discounted[side][d-1] || !l.displaced(side, d) {
		return found{}, false
	}
	lowest := d
	for i := d - stopSwingBars; i < d; i++ {
		if bars[i].Low < bars[lowest].Low {
			lowest = i
		}
	}
	return found{
		setup: setupFVG, side: side, reference: bars[lowest].Low,
		fvg: gap{bar: t, twiceMid: bars[t].Low + bars[d-1].High},
		evidence: evidence{
			StopSwingMS:    bars[lowest].OpenMS,
			DisplacementMS: bars[d].OpenMS,
			FVGMS:          bars[t].OpenMS,
		},
	}, true
}

func compareSignals(a, b Signal) int {
	return cmp.Or(cmp.Compare(a.DecisionMS, b.DecisionMS),
		cmp.Compare(a.Setup, b.Setup), cmp.Compare(a.Side, b.Side))
}

func checkInput(in Input, fees Fees) error {
	if in.Symbol == "" {
		return errors.New("edge: symbol is empty")
	}
	if min(fees.MakerBPS, fees.TakerBPS) < 0 || max(fees.MakerBPS, fees.TakerBPS) > maxFeeBPS {
		return errors.New("edge: fees out of range")
	}
	for i := 1; i < len(in.Funding); i++ {
		if in.Funding[i].AtMS <= in.Funding[i-1].AtMS {
			return fmt.Errorf("edge: funding %d: time is not increasing", i)
		}
	}
	if err := checkBars(in.Symbol, in.M5); err != nil {
		return err
	}
	return checkBars(btcSymbol, in.BTC5)
}

// Detect returns signals ordered by DecisionMS, then setup, then side,
// and counters such as no_target.
//
// It is one forward pass: when a setup bar closes at T, every tracker has seen
// exactly the data that closed or settled at or before T.
func Detect(in Input, timeframe string, fees Fees) ([]Signal, map[string]int, error) {
	step, biasStep := hourMS, 4*hourMS
	switch timeframe {
	case "1h":
	case "4h":
		step, biasStep = 4*hourMS, dayMS
	default:
		return nil, nil, fmt.Errorf("edge: unknown timeframe %q", timeframe)
	}
	if err := checkInput(in, fees); err != nil {
		return nil, nil, err
	}
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		return nil, nil, fmt.Errorf("edge: %w", err)
	}

	var signals []Signal
	counts := map[string]int{}
	btc := btcFeed{bucket: bucket{step: step}}
	if in.Symbol != btcSymbol {
		btc.bars = in.BTC5
	}
	settled := 0 // funding rates known so far
	var c *contiguous
	for _, m := range in.M5 {
		if c == nil || m.OpenMS != c.nextMS {
			c = newContiguous(step, biasStep)
		}
		c.nextMS = m.CloseMS
		c.observeDay(m)
		if b, ok := c.m15.add(m); ok {
			c.atr15.add(b)
		}
		if b, ok := c.d1.add(m); ok {
			c.previous = &b
		}
		if b, ok := c.higher.add(m); ok {
			c.bias.add(b)
		}
		bar, ok := c.setup.add(m)
		if !ok {
			continue
		}
		c.levels.add(bar)
		btc.advance(bar.CloseMS)
		for settled < len(in.Funding) && in.Funding[settled].AtMS <= bar.CloseMS {
			settled++
		}
		var volHigh *bool
		if c.levels.atr.ready() {
			volHigh = c.vol.aboveThenAdd(ratioPPB(c.levels.atr.value, bar.Close))
		}
		for _, setup := range []func(int) (found, bool){c.sweepReversal, c.targetFirst} {
			for side := range signs {
				f, ok := setup(side)
				if !ok {
					continue
				}
				signal, count, err := c.signal(f, fees)
				if err != nil {
					return nil, nil, err
				}
				if count != "" {
					counts[count]++
					continue
				}
				signal.Symbol, signal.Timeframe = in.Symbol, timeframe
				signal.Conditions = c.conditions(f, signal, volHigh, &btc, in.Funding[:settled], newYork)
				signals = append(signals, signal)
			}
		}
	}
	return signals, counts, nil
}

// observeDay tracks the UTC day range using only 5m bars that have closed.
func (c *contiguous) observeDay(m Bar) {
	day := m.OpenMS - m.OpenMS%dayMS
	if day != c.dayStart {
		c.dayStart, c.dayHigh, c.dayLow = day, m.High, m.Low
		return
	}
	c.dayHigh = max(c.dayHigh, m.High)
	c.dayLow = min(c.dayLow, m.Low)
}

// previousDayReached reports whether a 5m bar on the decision day, closed by
// the decision, touched the previous UTC day's extreme on side.
func previousDayReached(side int, previous Bar, dayHigh, dayLow int64) bool {
	if side == long {
		return dayHigh >= previous.High
	}
	return dayLow <= previous.Low
}

// signal turns a trigger on the last bar into prices and evidence.
func (c *contiguous) signal(f found, fees Fees) (Signal, string, error) {
	// Without the previous day the nearest target is unknown. A farther pool
	// would overstate the reward, so there is no signal.
	if c.previous == nil {
		return Signal{}, countNoPrevDay, nil
	}
	l := &c.levels
	bars := l.bars[f.side]
	bar := bars[len(bars)-1]
	atr15 := int64(0)
	if c.atr15.ready() {
		atr15 = c.atr15.value
	}
	reached := false
	if day := bar.CloseMS - bar.CloseMS%dayMS; c.dayStart == day {
		reached = previousDayReached(f.side, *c.previous, c.dayHigh, c.dayLow)
	}
	p, count := plan(f, geometryInput{
		close: bar.Close, atr: l.atrs[len(l.atrs)-1], atr15: atr15,
		dayHigh: c.previous.view(f.side).High, dayReached: reached,
		pools: l.pools[1-f.side],
	}, fees)
	if count != "" {
		return Signal{}, count, nil
	}
	f.evidence.Target, f.evidence.TargetMS = "previous_day", []int64{c.previous.OpenMS}
	if t := p.targetPool; t != nil {
		f.evidence.Target = "equal_pool"
		f.evidence.TargetMS = []int64{bars[t.older].OpenMS, bars[t.newer].OpenMS}
	}
	text, err := json.Marshal(f.evidence)
	if err != nil {
		return Signal{}, "", fmt.Errorf("edge: evidence: %w", err)
	}
	return Signal{
		Setup: f.setup, Side: sideNames[f.side],
		DecisionMS: bar.CloseMS, ExpiresMS: bar.CloseMS + setupBars*(bar.CloseMS-bar.OpenMS),
		Entry: p.entry, Stop: p.stop, Target: p.target, ATR: l.atr.value,
		RejectReason: p.reject, EvidenceJSON: string(text),
	}, "", nil
}

// conditions labels a signal on the last bar. Its prices are real ones.
func (c *contiguous) conditions(f found, s Signal, volHigh *bool, btc *btcFeed, settled []Funding, newYork *time.Location) []Condition {
	at, side, sign := s.DecisionMS, f.side, signs[f.side]
	bars := c.levels.bars[side]
	var biasMS, fundingMS int64
	if n := len(c.bias.bars[long]); n > 0 {
		biasMS = c.bias.bars[long][n-1].CloseMS
	}
	if len(settled) > 0 {
		fundingMS = settled[len(settled)-1].AtMS
	}
	var btcAligned *bool
	if btc.closeMS == at {
		btcAligned = aligned(&btc.state, side)
	}
	isRange, isTrend := regime(bars, s.ATR)
	return []Condition{
		condition("htf_aligned", aligned(&c.bias, side), biasMS),
		condition("regime_range", isRange, at),
		condition("regime_trend", isTrend, at),
		condition("band_edge", bandEdge(bars, sign*s.Entry), at),
		condition("ny_ldn_hours", newYorkHours(at, newYork), at),
		condition("vol_high", volHigh, at),
		condition("funding_extreme", fundingExtreme(settled, at, side), fundingMS),
		condition("btc_aligned", btcAligned, at),
		condition("rr_ge_2", rewardAtLeastTwice(sign*(s.Entry-s.Stop), sign*(s.Target-s.Entry)), at),
	}
}
