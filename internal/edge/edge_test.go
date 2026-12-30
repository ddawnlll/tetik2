package edge

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"tetik/internal/signals"
)

const unit = 100_000_000

var testFees = Fees{MakerBPS: 2, TakerBPS: 5}

func e8(v float64) int64 { return int64(math.Round(v * unit)) }

func readJSON(t *testing.T, name string, into any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatal(err)
	}
}

// setupRows returns the base series of a setup fixture.
func setupRows(t *testing.T, setup string) [][]float64 {
	t.Helper()
	var file map[string]json.RawMessage
	readJSON(t, "setups.json", &file)
	var series struct{ Bars [][]float64 }
	if err := json.Unmarshal(file[setup], &series); err != nil {
		t.Fatal(err)
	}
	return series.Bars
}

// buildBars turns fixture rows into consecutive bars of one timeframe.
func buildBars(rows [][]float64, startMS, step int64) []Bar {
	var bars []Bar
	for _, row := range rows {
		repeat := 1
		if len(row) == 5 {
			repeat = int(row[4])
		}
		for range repeat {
			open := startMS + int64(len(bars))*step
			bars = append(bars, Bar{OpenMS: open, CloseMS: open + step,
				Open: e8(row[0]), High: e8(row[1]), Low: e8(row[2]), Close: e8(row[3])})
		}
	}
	return bars
}

// split writes each bar as 5m bars: the first holds the range, the rest are
// flat at the close.
func split(bars []Bar) []Bar {
	var out []Bar
	for _, b := range bars {
		for at := b.OpenMS; at < b.CloseMS; at += m5MS {
			m := Bar{OpenMS: at, CloseMS: at + m5MS, Open: b.Close, High: b.Close, Low: b.Close, Close: b.Close}
			if at == b.OpenMS {
				m.Open, m.High, m.Low = b.Open, b.High, b.Low
			}
			out = append(out, m)
		}
	}
	return out
}

func mirrorBars(bars []Bar, around int64) []Bar {
	out := slices.Clone(bars)
	for i, b := range bars {
		out[i].Open, out[i].High, out[i].Low, out[i].Close =
			around-b.Open, around-b.Low, around-b.High, around-b.Close
	}
	return out
}

// sweepScript is an hourly double bottom, its sweep and the reversal, as offsets
// [open, high, low, close] from the starting price.
var sweepScript = [][4]float64{{0, 6, 0, 5}, {5, 10, 4, 5}, {5, 6, 1, 2}, {2, 3, -2, -1},
	{-1, 0, -5, -4}, {-4, -3, -10, -5}, {-5, -2, -6, -3}, {-3, -1, -5, -2}, {-2, 0, -4, -3}, {-3, -2, -7, -6},
	{-6, -5, -9.9, -7}, {-7, -4, -8, -5}, {-5, -3, -6, -4}, {-4, -3, -6, -5},
	{-5, -4, -12, -8}, {-8, -2, -8.5, -2.5}, {-2.5, 3, -3, 2}}

// synthetic is a seeded 5m walk that is pulled toward a slowly moving anchor.
// Every 100 hours it follows sweepScript, alternating long and short, every
// third pair on 4h bars, because a plain walk rarely completes a sweep_reversal.
func synthetic(seed uint64, n int, startMS int64) []Bar {
	r := rand.New(rand.NewPCG(seed, 15))
	bars := make([]Bar, n)
	price, anchor, volatility, scriptBase := 40_000.0, 40_000.0, 0.0012, 0.0
	for i := range bars {
		if i%288 == 0 {
			anchor *= math.Exp(0.02 * r.NormFloat64())
			volatility = 0.0012 * math.Exp(0.4*r.NormFloat64())
		}
		open := price
		price *= math.Exp(volatility*r.NormFloat64() + 0.004*math.Log(anchor/price))
		wick := func() float64 { return 1 + 0.5*volatility*math.Abs(r.NormFloat64()) }
		episode, slow := i/1200, 1
		if episode/2%3 == 2 {
			slow = 4
		}
		if at := i % 1200 / slow; episode > 0 && at < 12*len(sweepScript) {
			if i%1200 == 0 {
				scriptBase = open
			}
			// Each scripted bar walks open, extreme, other extreme, close.
			row := sweepScript[at/12]
			path := [4]float64{row[0], row[2], row[1], row[3]}
			if row[3] < row[0] {
				path[1], path[2] = row[1], row[2]
			}
			step := float64(i%1200%(12*slow)+1) / float64(4*slow)
			leg := min(int(step), 2)
			offset := path[leg] + (path[leg+1]-path[leg])*(step-float64(leg))
			price = scriptBase * (1 + 0.003*float64(1-2*(episode%2))*offset)
			wick = func() float64 { return 1 }
			if i%1200 == 12*slow*len(sweepScript)-1 {
				anchor = price
			}
		}
		at := startMS + int64(i)*m5MS
		bars[i] = Bar{OpenMS: at, CloseMS: at + m5MS, Open: e8(open), Close: e8(price),
			High: e8(max(open, price) * wick()), Low: e8(min(open, price) / wick()), QuoteVolume: unit}
	}
	return bars
}

func syntheticFunding(seed uint64, startMS, endMS int64) []Funding {
	r := rand.New(rand.NewPCG(seed, 8))
	var out []Funding
	for at := startMS; at <= endMS; at += 8 * hourMS {
		out = append(out, Funding{AtMS: at, RatePPB: 100_000 + r.Int64N(200_001) - 100_000})
	}
	return out
}

func ms(t *testing.T, value string) int64 {
	t.Helper()
	at, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return at.UnixMilli()
}

// remove drops count bars starting at index i.
func remove(bars []Bar, i, count int) []Bar {
	return slices.Delete(slices.Clone(bars), i, i+count)
}

func mustDetect(t *testing.T, in Input, timeframe string) ([]Signal, map[string]int) {
	t.Helper()
	got, counts, err := Detect(in, timeframe, testFees)
	if err != nil {
		t.Fatal(err)
	}
	return got, counts
}

func TestAggregateGapResets(t *testing.T) {
	m5 := synthetic(1, 288, 0)
	aggregate := func(bars []Bar, step int64) []Bar {
		var out []Bar
		k := bucket{step: step}
		next := int64(-1)
		for _, m := range bars {
			if m.OpenMS != next {
				k = bucket{step: step}
			}
			next = m.CloseMS
			if b, ok := k.add(m); ok {
				out = append(out, b)
			}
		}
		return out
	}
	for step, want := range map[int64]int{m15MS: 96, hourMS: 24, 4 * hourMS: 6, dayMS: 1} {
		got := aggregate(m5, step)
		if len(got) != want {
			t.Fatalf("step %d: %d bars, want %d", step, len(got), want)
		}
		size := int(step / m5MS)
		for i, b := range got {
			part := m5[i*size : (i+1)*size]
			high, low := band(part)
			if b != (Bar{part[0].OpenMS, part[0].OpenMS + step, part[0].Open, high, low,
				part[size-1].Close, int64(size) * unit}) {
				t.Fatalf("step %d bar %d: %+v", step, i, b)
			}
		}
		// Any single missing 5m bar removes exactly its own bucket.
		for _, missing := range []int{0, 1, 143, 144, 287} {
			short := aggregate(remove(m5, missing, 1), step)
			if len(short) != want-1 {
				t.Fatalf("step %d without %d: %d bars, want %d", step, missing, len(short), want-1)
			}
			for _, b := range short {
				if b.OpenMS == m5[missing].OpenMS/step*step {
					t.Fatalf("step %d: incomplete bucket was emitted", step)
				}
			}
		}
	}

	// After a gap Detect behaves as if history began there, on every timeframe.
	bars := synthetic(4, 40_000, ms(t, "2024-01-01T00:00:00Z"))
	for _, timeframe := range []string{"1h", "4h"} {
		full := Input{Symbol: "XUSDT", M5: remove(bars, 20_000, 1)}
		fresh := Input{Symbol: "XUSDT", M5: bars[20_001:]}
		all, _ := mustDetect(t, full, timeframe)
		want, _ := mustDetect(t, fresh, timeframe)
		var got []Signal
		for _, s := range all {
			if s.DecisionMS > bars[20_000].OpenMS {
				got = append(got, s)
			}
		}
		if len(want) == 0 || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %d signals after the gap, %d from a fresh start", timeframe, len(got), len(want))
		}
	}
	// A BTC gap restarts only btc_aligned.
	start := bars[0].OpenMS
	signalsAt := func(btc []Bar) []Signal {
		got, _ := mustDetect(t, Input{Symbol: "XUSDT", M5: bars, BTC5: btc}, "1h")
		return got
	}
	btc := synthetic(5, 40_000, start)
	gapped, freshBTC := signalsAt(remove(btc, 20_000, 1)), signalsAt(btc[20_001:])
	compared := 0
	for i := range gapped {
		if gapped[i].DecisionMS > btc[20_000].OpenMS {
			compared++
			if !reflect.DeepEqual(gapped[i], freshBTC[i]) {
				t.Fatalf("BTC gap: %+v\n%+v", gapped[i], freshBTC[i])
			}
		}
	}
	if compared == 0 {
		t.Fatal("no signal after the BTC gap")
	}
}

// trace lists what the detectors saw, as kind@bar.
func trace(bars []Bar) []string {
	var l levels
	var out []string
	valid := map[int]bool{}
	for t, b := range bars {
		emit := func(kind string) { out = append(out, kind+"@"+strconv.Itoa(t)) }
		swings, breakTrend, broken := [2]int{len(l.swings[long]), len(l.swings[short])}, l.trend, l.broken
		l.add(b)
		for side, name := range []string{"low", "high"} {
			if len(l.swings[side]) > swings[side] {
				emit("swing_" + name)
				broken[side] = false
			}
			if l.broken[side] && !broken[side] {
				emit([]string{"break_down", "break_up"}[side])
			}
			for _, p := range l.pools[side] {
				if p.known == t {
					out = append(out, fmt.Sprintf("%s_pool@%d:%g", name, t, float64(signs[side]*p.price)/unit))
				}
			}
			if p := l.swept[side]; p != nil {
				out = append(out, fmt.Sprintf("%s_sweep@%d:%g", name, t, float64(signs[side]*p.price)/unit))
			}
		}
		for side, name := range []string{"up", "down"} {
			if c := l.choch[side]; c != nil && c.bar == t {
				if breakTrend != -signs[side] {
					emit("choch_without_opposite_trend")
				}
				emit("choch_" + name)
			}
			if l.displaced(side, t) {
				emit("displacement_" + name)
			}
		}
		if l.discount(long) {
			emit("discount")
		}
		now := map[int]bool{}
		for _, g := range l.gaps[long] {
			now[g.bar] = true
			if g.bar == t {
				emit("fvg_up")
			}
		}
		for bar := range valid {
			if !now[bar] && t-bar <= setupBars {
				emit("fvg_up_invalid")
			}
		}
		valid = now
	}
	return out
}

func TestDetectorFixtures(t *testing.T) {
	var file struct {
		Cases []struct {
			Name, Detector string
			Bars           [][]float64
			Want           []string
		}
	}
	readJSON(t, "detectors.json", &file)
	if len(file.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range file.Cases {
		t.Run(c.Name, func(t *testing.T) {
			got := []string{}
			for _, event := range trace(buildBars(c.Bars, 0, hourMS)) {
				if strings.HasPrefix(event, c.Detector) ||
					c.Detector == "low_pool" && strings.HasPrefix(event, "low_sweep") {
					got = append(got, event)
				}
			}
			if !slices.Equal(got, c.Want) {
				t.Fatalf("got %v, want %v", got, c.Want)
			}
		})
	}
}

func TestSwingKnownOnlyAfterThreeBars(t *testing.T) {
	highs := []float64{11, 12, 13, 15, 14, 13, 12}
	var s structure
	for i, high := range highs {
		known := s.add(Bar{Open: e8(10), High: e8(high), Low: e8(9), Close: e8(10)})
		if known[short] != (i == 6) {
			t.Fatalf("bar %d: known = %v", i, known[short])
		}
	}
	if at, ok := s.newest(short); !ok || at != 3 {
		t.Fatalf("swing at %d, %v; want 3", at, ok)
	}
	// A close beyond the high before it is known is not a structure break.
	s = structure{}
	for _, high := range highs[:6] {
		s.add(Bar{Open: e8(10), High: e8(high), Low: e8(9), Close: e8(10)})
	}
	s.add(Bar{Open: e8(10), High: e8(17), Low: e8(9), Close: e8(16)})
	if s.trend != 0 {
		t.Fatal("an unconfirmed swing was broken")
	}
}

func TestSetupFixtures(t *testing.T) {
	type want struct {
		Bar                      int
		Entry, Reference, Target float64
	}
	var file map[string]json.RawMessage
	readJSON(t, "setups.json", &file)
	start := ms(t, "2024-01-01T00:00:00Z")
	for _, setup := range []string{setupSweep, setupFVG} {
		var series struct {
			Bars  [][]float64
			Cases []struct {
				Name    string
				Replace map[string][]float64
				Append  [][]float64
				Want    *want
			}
		}
		if err := json.Unmarshal(file[setup], &series); err != nil {
			t.Fatal(err)
		}
		for _, c := range series.Cases {
			t.Run(setup+"/"+c.Name, func(t *testing.T) {
				bars := buildBars(slices.Concat(series.Bars, c.Append), start, hourMS)
				for index, row := range c.Replace {
					i, err := strconv.Atoi(index)
					if err != nil {
						t.Fatal(err)
					}
					bars[i] = buildBars([][]float64{row}, bars[i].OpenMS, hourMS)[0]
				}
				check := func(bars []Bar, side string, price func(float64) int64) {
					t.Helper()
					all, _ := mustDetect(t, Input{Symbol: "XUSDT", M5: split(bars)}, "1h")
					all = slices.DeleteFunc(all, func(s Signal) bool { return s.Setup != setup })
					if c.Want == nil {
						if len(all) != 0 {
							t.Fatalf("near miss gave %+v", all)
						}
						return
					}
					if len(all) != 1 {
						t.Fatalf("got %d signals, want 1: %+v", len(all), all)
					}
					got := all[0]
					atr := referenceATR(bars[:c.Want.Bar+1])
					buffer := atr / 20
					if side == "short" {
						buffer = -buffer
					}
					w := Signal{Symbol: "XUSDT", Setup: setup, Timeframe: "1h", Side: side,
						DecisionMS: bars[c.Want.Bar].CloseMS, ExpiresMS: bars[c.Want.Bar].CloseMS + 12*hourMS,
						Entry: price(c.Want.Entry), Stop: price(c.Want.Reference) - buffer,
						Target: price(c.Want.Target), ATR: atr,
						EvidenceJSON: got.EvidenceJSON, Conditions: got.Conditions}
					if !reflect.DeepEqual(got, w) {
						t.Fatalf("got  %+v\nwant %+v", got, w)
					}
				}
				check(bars, "long", e8)
				check(mirrorBars(bars, e8(200)), "short", func(v float64) int64 { return e8(200 - v) })
			})
		}
	}
}

// TestPreviousDayTargetUsesOnlyClosedBars checks ADR 0017 option B through
// Detect: a bar after the decision must not skip the target, and a 5m bar that
// closed before it and touched the previous day's high exactly must skip it.
func TestPreviousDayTargetUsesOnlyClosedBars(t *testing.T) {
	start := ms(t, "2024-01-01T00:00:00Z")
	bars := buildBars(setupRows(t, setupFVG), start, hourMS)
	decision := bars[35].CloseMS
	atDecision := func(m5 []Bar) (Signal, bool, map[string]int) {
		all, counts := mustDetect(t, Input{Symbol: "XUSDT", M5: m5}, "1h")
		for _, s := range all {
			if s.Setup == setupFVG && s.DecisionMS == decision {
				return s, true, counts
			}
		}
		return Signal{}, false, counts
	}
	base := split(bars)
	baseline, ok, baseCounts := atDecision(base)
	if !ok {
		t.Fatal("the baseline has no signal at the decision")
	}
	var ev evidence
	if err := json.Unmarshal([]byte(baseline.EvidenceJSON), &ev); err != nil || ev.Target != "previous_day" {
		t.Fatalf("baseline evidence %s: %v", baseline.EvidenceJSON, err)
	}
	future := slices.Clone(base)
	future = append(future, Bar{OpenMS: decision, CloseMS: decision + m5MS, Open: e8(103), High: e8(110), Low: e8(103), Close: e8(103)})
	got, ok, _ := atDecision(future)
	if !ok || got.Target != baseline.Target || got.EvidenceJSON != baseline.EvidenceJSON {
		t.Fatalf("a bar after the decision changed the signal: %+v", got)
	}
	touched := slices.Clone(base)
	touched[24*12].High = e8(110) // hour 24 closes at 01:00; its first 5m bar is closed by then
	if _, ok, counts := atDecision(touched); ok || counts[countNoTarget] <= baseCounts[countNoTarget] {
		t.Fatalf("a touched previous-day high left a target: signal %v counts %v", ok, counts)
	}
}

func TestPreviousDayTargetAtMidnightIsNotReached(t *testing.T) {
	start := ms(t, "2023-12-31T12:00:00Z") // bar 35 closes at 2024-01-02T00:00:00Z
	bars := buildBars(setupRows(t, setupFVG), start, hourMS)
	decision := bars[35].CloseMS
	all, _ := mustDetect(t, Input{Symbol: "XUSDT", M5: split(bars)}, "1h")
	for _, s := range all {
		if s.Setup != setupFVG || s.DecisionMS != decision {
			continue
		}
		var ev evidence
		if err := json.Unmarshal([]byte(s.EvidenceJSON), &ev); err != nil || ev.Target != "previous_day" {
			t.Fatalf("a 00:00 decision skipped the previous-day target: %s (%v)", s.EvidenceJSON, err)
		}
		return
	}
	t.Fatal("no signal at the 00:00 decision")
}

// referenceATR is a second, direct Wilder ATR over whole bars.
func referenceATR(bars []Bar) int64 {
	var sum, atr int64
	for i := 1; i < len(bars); i++ {
		b, previous := bars[i], bars[i-1].Close
		tr := max(b.High-b.Low, b.High-previous, previous-b.Low)
		switch {
		case i < 14:
			sum += tr
		case i == 14:
			atr = (sum + tr) / 14
		default:
			atr = (13*atr + tr) / 14
		}
	}
	return atr
}

func TestSweepWindowEndsAfterTwelveBars(t *testing.T) {
	base := setupRows(t, setupSweep)
	base = base[:len(base)-2] // ends with the sweep bar
	// Wait quietly between the sweep and the trigger, then gap and break.
	for wait, want := range map[int]int{10: 1, 11: 0} {
		rows := slices.Clone(base)
		rows = append(rows, []float64{92, 96, 91.5, 93, float64(wait)},
			[]float64{93, 98, 92.5, 97.5}, []float64{97.5, 103, 97, 102})
		got, _ := mustDetect(t, Input{Symbol: "XUSDT", M5: split(buildBars(rows, ms(t, "2024-01-01T00:00:00Z"), hourMS))}, "1h")
		got = slices.DeleteFunc(got, func(s Signal) bool { return s.Setup != setupSweep })
		if len(got) != want {
			t.Errorf("trigger %d bars after the sweep: %d signals, want %d", wait+2, len(got), want)
		}
	}
}

func TestGeometry(t *testing.T) {
	base := func() found {
		return found{setup: setupFVG, side: long, fvg: gap{twiceMid: 2 * e8(100)}, reference: e8(95)}
	}
	in := geometryInput{close: e8(101), atr: e8(2), atr15: e8(1),
		dayHigh: e8(120), pools: []pool{{price: -e8(99)}, {price: -e8(130)}, {price: -e8(110)}}}
	tests := []struct {
		name          string
		change        func(*found, *geometryInput)
		stop, target  float64
		reject, count string
	}{
		{"nearest pool", func(*found, *geometryInput) {}, 94.9, 110, "", ""},
		{"previous day is nearer", func(_ *found, g *geometryInput) { g.dayHigh = e8(107) }, 94.9, 107, "", ""},
		{"stop moved out to the 15m floor", func(_ *found, g *geometryInput) { g.atr15 = e8(5) }, 94, 110, "", ""},
		{"entry at the close", func(_ *found, g *geometryInput) { g.close = e8(100); g.dayHigh = e8(101) }, 94.9, 101, "entry_not_passive", ""},
		{"reward below risk", func(_ *found, g *geometryInput) { g.dayHigh = e8(105) }, 94.9, 105, "rr_below_1", ""},
		{"reward equals risk", func(_ *found, g *geometryInput) { g.dayHigh = e8(105.1) }, 94.9, 105.1, "", ""},
		{"fees", func(f *found, g *geometryInput) { f.reference = e8(99.8); g.atr15 = 0 }, 99.7, 110, "fee_to_risk", ""},
		{"reward and fees both fail", func(f *found, g *geometryInput) { f.reference = e8(99.8); g.atr15 = 0; g.dayHigh = e8(100.1) }, 99.7, 100.1, "rr_below_1", ""},
		// With the taker fee on the entry price instead of the stop this is rejected.
		{"taker fee is on the stop", func(f *found, g *geometryInput) { f.reference = e8(99.7505); g.atr15 = 0 }, 99.6505, 110, "", ""},
		{"no target", func(_ *found, g *geometryInput) { g.pools = nil; g.dayHigh = e8(100) }, 0, 0, "", countNoTarget},
		{"stop below zero", func(f *found, g *geometryInput) { f.reference = e8(0.05) }, 0, 0, "", countBadGeometry},
		{"no ATR", func(_ *found, g *geometryInput) { g.atr = 0 }, 0, 0, "", countBadGeometry},
	}
	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			f, g := base(), in
			c.change(&f, &g)
			got, count := plan(f, g, testFees)
			if count != c.count {
				t.Fatalf("count %q, want %q", count, c.count)
			}
			if count == "" && (got.entry != e8(100) || got.stop != e8(c.stop) || got.target != e8(c.target) || got.reject != c.reject) {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestPreviousDayReached(t *testing.T) {
	previous := Bar{High: e8(110), Low: e8(90)}
	for _, tc := range []struct {
		name      string
		side      int
		high, low float64
		want      bool
	}{
		{"long not touched", long, 109.9, 95, false},
		{"long touched exactly", long, 110, 95, true},
		{"long above", long, 110.1, 95, true},
		{"short not touched", short, 105, 90.1, false},
		{"short touched exactly", short, 105, 90, true},
		{"short below", short, 105, 89.9, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := previousDayReached(tc.side, previous, e8(tc.high), e8(tc.low)); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPlanSkipsReachedPreviousDayTarget(t *testing.T) {
	longBase := func() (found, geometryInput) {
		f := found{setup: setupFVG, side: long, fvg: gap{twiceMid: 2 * e8(100)}, reference: e8(95)}
		g := geometryInput{close: e8(101), atr: e8(2), atr15: e8(1), dayHigh: e8(110), pools: []pool{{price: -e8(115)}}}
		return f, g
	}
	shortBase := func() (found, geometryInput) {
		f := found{setup: setupFVG, side: short, fvg: gap{twiceMid: -2 * e8(100)}, reference: -e8(105)}
		g := geometryInput{close: -e8(99), atr: e8(2), atr15: e8(1), dayHigh: -e8(90), pools: []pool{{price: e8(85)}}}
		return f, g
	}
	for _, tc := range []struct {
		name   string
		base   func() (found, geometryInput)
		change func(*geometryInput)
		target float64
		pool   bool
		count  string
	}{
		{"long previous day not touched", longBase, func(g *geometryInput) { g.dayReached = false }, 110, false, ""},
		{"long touched uses next pool", longBase, func(g *geometryInput) { g.dayReached = true }, 115, true, ""},
		{"long touched no target left", longBase, func(g *geometryInput) { g.dayReached, g.pools = true, nil }, 0, false, countNoTarget},
		{"short previous day not touched", shortBase, func(g *geometryInput) { g.dayReached = false }, 90, false, ""},
		{"short touched uses next pool", shortBase, func(g *geometryInput) { g.dayReached = true }, 85, true, ""},
		{"short touched no target left", shortBase, func(g *geometryInput) { g.dayReached, g.pools = true, nil }, 0, false, countNoTarget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, g := tc.base()
			tc.change(&g)
			got, count := plan(f, g, testFees)
			if count != tc.count {
				t.Fatalf("count %q, want %q", count, tc.count)
			}
			if count == "" && (got.target != e8(tc.target) || (got.targetPool != nil) != tc.pool) {
				t.Fatalf("got %+v, want target %v pool %v", got, tc.target, tc.pool)
			}
		})
	}
}

// TestStopFloorUsesFifteenMinuteATR makes every 5m bar span its whole hour, so
// that 1.2 x ATR(15m) is wider than the distance to the swing.
func TestStopFloorUsesFifteenMinuteATR(t *testing.T) {
	hours := buildBars(setupRows(t, setupFVG), ms(t, "2024-01-01T00:00:00Z"), hourMS)
	var m5, m15 []Bar
	for _, b := range hours {
		for i := range int64(12) {
			m := b
			m.OpenMS = b.OpenMS + i*m5MS
			m.CloseMS = m.OpenMS + m5MS
			if i > 0 {
				m.Open = b.Close
			}
			m5 = append(m5, m)
			if i%3 == 0 {
				m15 = append(m15, m)
			}
		}
	}
	got, _ := mustDetect(t, Input{Symbol: "XUSDT", M5: m5}, "1h")
	got = slices.DeleteFunc(got, func(s Signal) bool { return s.Setup != setupFVG })
	if len(got) != 1 {
		t.Fatalf("got %d signals: %+v", len(got), got)
	}
	floor := referenceATR(m15) * 6 / 5
	if swing := e8(98-92) + got[0].ATR/20; floor <= swing {
		t.Fatalf("the floor %d does not bind over %d", floor, swing)
	}
	if got[0].Entry-got[0].Stop != floor {
		t.Fatalf("stop distance %d, want %d", got[0].Entry-got[0].Stop, floor)
	}
}

// directTrend is a second, direct reading of the structure-break rule.
func directTrend(bars []Bar) int {
	trend, high, low := 0, -1, -1
	for t := range bars {
		if i := t - 3; i >= 3 {
			top, bottom := true, true
			for _, j := range []int{i - 3, i - 2, i - 1, i + 1, i + 2, i + 3} {
				top = top && bars[i].High > bars[j].High
				bottom = bottom && bars[i].Low < bars[j].Low
			}
			if top {
				high = i
			}
			if bottom {
				low = i
			}
		}
		if high >= 0 && bars[t].Close > bars[high].High {
			trend, high = 1, -1
		}
		if low >= 0 && bars[t].Close < bars[low].Low {
			trend, low = -1, -1
		}
	}
	return trend
}

// TestConditionsMatchDirectCalculation recomputes the conditions that depend on
// the side or on a long window from whole bars, end to end.
func TestConditionsMatchDirectCalculation(t *testing.T) {
	const n = 60_000 // 208 days
	start := ms(t, "2024-01-01T00:00:00Z")
	in := Input{Symbol: "XUSDT", M5: synthetic(21, n, start), BTC5: synthetic(22, n, start), Funding: syntheticFunding(21, start, start+n*m5MS)}
	group := func(m5 []Bar, size int) []Bar {
		var out []Bar
		for ; len(m5) >= size; m5 = m5[size:] {
			b := m5[0]
			for _, m := range m5[1:size] {
				b.High, b.Low, b.Close, b.CloseMS = max(b.High, m.High), min(b.Low, m.Low), m.Close, m.CloseMS
			}
			out = append(out, b)
		}
		return out
	}
	hours, fours, btc := group(in.M5, 12), group(in.M5, 48), group(in.BTC5, 12)
	ratio := make([]float64, len(hours))
	atr := 0.0
	for i := 1; i < len(hours); i++ {
		tr := float64(max(hours[i].High, hours[i-1].Close) - min(hours[i].Low, hours[i-1].Close))
		if i <= 14 {
			atr += tr / 14
		} else {
			atr += (tr - atr) / 14
		}
		ratio[i] = atr / float64(hours[i].Close)
	}
	seen := map[string]int{}
	got, _ := mustDetect(t, in, "1h")
	for _, s := range got {
		at := int((s.DecisionMS - start) / hourMS) // closed hours
		want := map[string]*bool{}
		direction, sign := 1, int64(1)
		if s.Side == "short" {
			direction, sign = -1, -1
		}
		if trend := directTrend(fours[:at/4]); trend != 0 {
			want["htf_aligned"] = new(trend == direction)
		}
		if trend := directTrend(btc[:at]); trend != 0 {
			want["btc_aligned"] = new(trend == direction)
		}
		if at >= 40 {
			high, low := hours[at-40].High, hours[at-40].Low
			for _, b := range hours[at-40 : at] {
				high, low = max(high, b.High), min(low, b.Low)
			}
			distance := s.Entry - low
			if sign < 0 {
				distance = high - s.Entry
			}
			want["band_edge"] = new(5*distance <= high-low)
		}
		if at-1-2160 >= 14 {
			window := slices.Sorted(slices.Values(ratio[at-1-2160 : at-1]))
			want["vol_high"] = new(ratio[at-1] > (window[1079]+window[1080])/2)
		}
		var rates []int64
		for _, f := range in.Funding {
			if f.AtMS <= s.DecisionMS && f.AtMS > s.DecisionMS-90*dayMS {
				rates = append(rates, sign*f.RatePPB)
			}
		}
		if len(rates) >= 200 {
			lower := 0
			for _, rate := range rates {
				if rate <= rates[len(rates)-1] {
					lower++
				}
			}
			want["funding_extreme"] = new(5*lower <= len(rates))
		}
		for _, c := range s.Conditions {
			switch c.ID {
			case "htf_aligned", "btc_aligned", "band_edge", "vol_high", "funding_extreme":
				if !reflect.DeepEqual(c.Value, want[c.ID]) {
					t.Fatalf("%s %s at hour %d: got nil=%t true=%t, want nil=%t true=%t", s.Side, c.ID, at,
						isNil(c.Value), isTrue(c.Value), isNil(want[c.ID]), isTrue(want[c.ID]))
				}
				if c.Value != nil {
					seen[fmt.Sprint(s.Side, " ", c.ID, " ", *c.Value)]++
				}
			}
		}
	}
	if len(seen) != 20 {
		t.Fatalf("not every side, condition and value was compared: %v", seen)
	}
}

func TestShortMirrorsLong(t *testing.T) {
	around := e8(100_000)
	bars := remove(synthetic(7, 60_000, ms(t, "2024-01-01T00:00:00Z")), 30_000, 7)
	flip := map[string]string{"long": "short", "short": "long"}
	for _, timeframe := range []string{"1h", "4h"} {
		up, upCounts := mustDetect(t, Input{Symbol: "XUSDT", M5: bars}, timeframe)
		down, downCounts := mustDetect(t, Input{Symbol: "XUSDT", M5: mirrorBars(bars, around)}, timeframe)
		if len(up) == 0 || len(up) != len(down) || !reflect.DeepEqual(upCounts, downCounts) {
			t.Fatalf("%s: %d and %d signals, counts %v and %v", timeframe, len(up), len(down), upCounts, downCounts)
		}
		for i := range down {
			s := &down[i]
			s.Side = flip[s.Side]
			s.Entry, s.Stop, s.Target = around-s.Entry, around-s.Stop, around-s.Target
		}
		slices.SortFunc(down, compareSignals)
		sides := map[string]int{}
		for i, a := range up {
			b := down[i]
			sides[a.Side]++
			near := func(x, y int64) bool { return x-y <= 1 && y-x <= 1 }
			if a.Setup != b.Setup || a.Side != b.Side || a.DecisionMS != b.DecisionMS || a.ExpiresMS != b.ExpiresMS ||
				!near(a.Entry, b.Entry) || !near(a.Stop, b.Stop) || !near(a.Target, b.Target) ||
				a.ATR != b.ATR || a.EvidenceJSON != b.EvidenceJSON {
				t.Fatalf("%s signal %d:\n%+v\n%+v", timeframe, i, a, b)
			}
		}
		if sides["long"] == 0 || sides["short"] == 0 {
			t.Fatalf("%s: one side is missing: %v", timeframe, sides)
		}
	}
}

func TestDetectTruncation(t *testing.T) {
	start := ms(t, "2023-10-01T00:00:00Z")
	const n = 60_000
	in := Input{Symbol: "XUSDT",
		M5:      remove(synthetic(11, n, start), 2_000, 5),
		BTC5:    remove(synthetic(12, n, start), 45_000, 30),
		Funding: syntheticFunding(13, start, start+n*m5MS)}
	total := 0
	for _, timeframe := range []string{"1h", "4h"} {
		all, _ := mustDetect(t, in, timeframe)
		total += len(all)
		t.Logf("%s: %d signals", timeframe, len(all))
		seen := map[string][3]int{} // nil, false, true
		kinds := map[string]int{}
		var wg sync.WaitGroup
		slots := make(chan struct{}, 4)
		for i, signal := range all {
			if i > 0 && !slices.IsSortedFunc(all[i-1:i+1], compareSignals) {
				t.Fatalf("%s signal %d is out of order", timeframe, i)
			}
			checkSchema(t, signal)
			kinds[signal.Setup+" "+signal.Side+" "+signal.RejectReason]++
			checkNewestInputs(t, signal)
			for _, c := range signal.Conditions {
				counts := seen[c.ID]
				switch {
				case c.Value == nil:
					counts[0]++
				case *c.Value:
					counts[2]++
				default:
					counts[1]++
				}
				seen[c.ID] = counts
			}
			// The cut is by time, so the run must reproduce every signal up to
			// and including this decision, and nothing else.
			last := i
			for last+1 < len(all) && all[last+1].DecisionMS == signal.DecisionMS {
				last++
			}
			wg.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				cut := func(bars []Bar) []Bar {
					end, _ := slices.BinarySearchFunc(bars, signal.DecisionMS, func(b Bar, at int64) int {
						if b.CloseMS <= at {
							return -1
						}
						return 1
					})
					return bars[:end:end]
				}
				funding := slices.DeleteFunc(slices.Clone(in.Funding), func(f Funding) bool { return f.AtMS > signal.DecisionMS })
				got, _, err := Detect(Input{Symbol: in.Symbol, M5: cut(in.M5), BTC5: cut(in.BTC5), Funding: funding}, timeframe, testFees)
				if err != nil || !reflect.DeepEqual(got, all[:last+1]) {
					t.Errorf("%s: cut at %d changed the signals (err %v)", timeframe, signal.DecisionMS, err)
				}
			})
		}
		wg.Wait()
		t.Logf("%s conditions [nil false true]: %v", timeframe, seen)
		t.Logf("%s kinds: %v", timeframe, kinds)
		if timeframe == "1h" {
			for _, setup := range []string{setupSweep, setupFVG} {
				for _, side := range sideNames {
					if kinds[setup+" "+side+" "] == 0 {
						t.Errorf("no armed %s %s", setup, side)
					}
				}
			}
			for id, counts := range seen {
				if counts[1] == 0 || counts[2] == 0 {
					t.Errorf("%s never took both values: %v", id, counts)
				}
			}
		}
	}
	if total < 50 {
		t.Fatalf("only %d signals, want at least 50", total)
	}
}

var conditionIDs = []string{"htf_aligned", "regime_range", "regime_trend", "band_edge", "ny_ldn_hours",
	"vol_high", "funding_extreme", "btc_aligned", "rr_ge_2"}

// checkSchema applies the constraints of docs/lab/004-schema.sql.
func checkSchema(t *testing.T, s Signal) {
	t.Helper()
	ordered := s.Stop < s.Entry && s.Entry < s.Target
	if s.Side == "short" {
		ordered = s.Stop > s.Entry && s.Entry > s.Target
	}
	if !ordered || min(s.Entry, s.Stop, s.Target, s.ATR) <= 0 || s.ExpiresMS <= s.DecisionMS || !json.Valid([]byte(s.EvidenceJSON)) {
		t.Fatalf("signal breaks the schema: %+v", s)
	}
	var ids []string
	for _, c := range s.Conditions {
		ids = append(ids, c.ID)
		if c.InputMS > s.DecisionMS || c.Value != nil && c.InputMS <= 0 {
			t.Fatalf("condition breaks the schema: %+v at %d", c, s.DecisionMS)
		}
	}
	if !slices.Equal(ids, conditionIDs) {
		t.Fatalf("conditions %v", ids)
	}
}

// checkNewestInputs checks which higher-timeframe bar, funding rate and day a
// signal of the synthetic series used.
func checkNewestInputs(t *testing.T, s Signal) {
	t.Helper()
	bias := map[string]int64{"1h": 4 * hourMS, "4h": dayMS}[s.Timeframe]
	for _, c := range s.Conditions {
		want := s.DecisionMS
		switch {
		case c.Value == nil:
			want = 0
		case c.ID == "htf_aligned":
			want -= want % bias
		case c.ID == "funding_extreme":
			want -= want % (8 * hourMS)
		}
		if c.InputMS != want {
			t.Fatalf("%s at %d used %d, want %d", c.ID, s.DecisionMS, c.InputMS, want)
		}
	}
	var e evidence
	if err := json.Unmarshal([]byte(s.EvidenceJSON), &e); err != nil {
		t.Fatal(err)
	}
	if day := s.DecisionMS - s.DecisionMS%dayMS - dayMS; e.Target == "previous_day" && !slices.Equal(e.TargetMS, []int64{day}) {
		t.Fatalf("day %v, want %d", e.TargetMS, day)
	}
}

func isNil(v *bool) bool   { return v == nil }
func isTrue(v *bool) bool  { return v != nil && *v }
func isFalse(v *bool) bool { return v != nil && !*v }

func TestConditionsMissingIsNil(t *testing.T) {
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	now := ms(t, "2024-06-01T00:00:00Z")
	flat := buildBars([][]float64{{100, 101, 99, 100, 40}}, 0, hourMS)
	rates := func(n int, lastMS int64) []Funding {
		out := make([]Funding, n)
		for i := range out {
			out[i] = Funding{AtMS: lastMS - int64(n-1-i)*8*hourMS, RatePPB: int64(i)}
		}
		return out
	}
	full := rollingMedian{size: 3}
	shortRange, shortTrend := regime(flat[:39], unit)
	noATRRange, noATRTrend := regime(flat, 0)
	checks := map[string]*bool{
		"aligned without a break":     aligned(&structure{}, long),
		"regime_range on 39 bars":     shortRange,
		"regime_trend on 39 bars":     shortTrend,
		"regime_range without ATR":    noATRRange,
		"regime_trend without ATR":    noATRTrend,
		"band_edge on 39 bars":        bandEdge(flat[:39], e8(99)),
		"ny_ldn_hours without a time": newYorkHours(0, newYork),
		"ny_ldn_hours without a zone": newYorkHours(now, nil),
		"vol_high, first bar":         full.aboveThenAdd(1),
		"vol_high, second bar":        full.aboveThenAdd(2),
		"vol_high, third bar":         full.aboveThenAdd(3),
		"funding_extreme, none":       fundingExtreme(nil, now, long),
		"funding_extreme, 199 rates":  fundingExtreme(rates(199, now), now, long),
		"funding_extreme, stale":      fundingExtreme(rates(260, now-8*hourMS-1), now, long),
		"rr_ge_2 without a target":    rewardAtLeastTwice(1, 0),
		"rr_ge_2 without a stop":      rewardAtLeastTwice(0, 1),
	}
	for name, value := range checks {
		if !isNil(value) {
			t.Errorf("%s = %v, want nil", name, *value)
		}
	}
	enough, _ := regime(flat, unit)
	present := map[string]*bool{
		"regime_range on 40 bars":    enough,
		"band_edge on 40 bars":       bandEdge(flat, e8(99)),
		"vol_high, fourth bar":       full.aboveThenAdd(4),
		"funding_extreme, 200 rates": fundingExtreme(rates(200, now-8*hourMS), now, long),
	}
	for name, value := range present {
		if isNil(value) {
			t.Errorf("%s is nil", name)
		}
	}

	// End to end: the fixture is too short for every input but two.
	got, _ := mustDetect(t, Input{Symbol: "XUSDT", M5: split(buildBars(setupRows(t, setupSweep), now, hourMS))}, "1h")
	if len(got) == 0 {
		t.Fatal("no signal")
	}
	for _, c := range got[len(got)-1].Conditions {
		present := c.ID == "ny_ldn_hours" || c.ID == "rr_ge_2"
		if isNil(c.Value) == present || isNil(c.Value) != (c.InputMS == 0) {
			t.Errorf("%s = %+v", c.ID, c)
		}
	}
	// btc_aligned is nil for BTCUSDT and when BTC lacks the decision bar.
	bars, btc := synthetic(4, 20_000, now), synthetic(5, 20_000, now)
	for name, in := range map[string]Input{
		"BTCUSDT":   {Symbol: "BTCUSDT", M5: bars, BTC5: bars},
		"stale BTC": {Symbol: "XUSDT", M5: bars, BTC5: btc[:200]},
	} {
		got, _ := mustDetect(t, in, "1h")
		checked := 0
		for _, s := range got {
			if s.DecisionMS > btc[200].CloseMS {
				checked++
				if c := s.Conditions[7]; c.ID != "btc_aligned" || !isNil(c.Value) {
					t.Errorf("%s: %+v", name, c)
				}
			}
		}
		if checked == 0 {
			t.Errorf("%s: no signal", name)
		}
	}
}

func TestConditionValues(t *testing.T) {
	now := ms(t, "2024-06-01T00:00:00Z")
	// 250 rates in the window; the last one has the given number of rates at or below it.
	funding := func(atOrBelow int) []Funding {
		out := make([]Funding, 0, 251)
		out = append(out, Funding{AtMS: now - 90*dayMS, RatePPB: -1_000_000}) // just outside
		for i := range 250 {
			rate := int64(10)
			if i < atOrBelow-1 {
				rate = -10
			}
			out = append(out, Funding{AtMS: now - int64(249-i)*8*hourMS, RatePPB: rate})
		}
		out[250].RatePPB = -10
		return out
	}
	negate := func(rates []Funding) []Funding {
		for i := range rates {
			rates[i].RatePPB = -rates[i].RatePPB
		}
		return rates
	}
	if !isTrue(fundingExtreme(funding(50), now, long)) || !isFalse(fundingExtreme(funding(51), now, long)) ||
		!isTrue(fundingExtreme(negate(funding(50)), now, short)) || !isFalse(fundingExtreme(negate(funding(51)), now, short)) ||
		!isFalse(fundingExtreme(funding(50), now, short)) {
		t.Error("funding_extreme boundary")
	}
	band := buildBars([][]float64{{100, 110, 100, 105, 40}}, 0, hourMS)
	if !isTrue(bandEdge(band, e8(102))) || !isFalse(bandEdge(band, e8(102)+1)) {
		t.Error("band_edge boundary")
	}
	if !isTrue(rewardAtLeastTwice(5, 10)) || !isFalse(rewardAtLeastTwice(5, 9)) {
		t.Error("rr_ge_2 boundary")
	}
	down := structure{trend: -1}
	if !isTrue(aligned(&down, short)) || !isFalse(aligned(&down, long)) {
		t.Error("aligned direction")
	}
	// The rolling median equals a direct one and never includes the current bar.
	r := rand.New(rand.NewPCG(3, 3))
	for _, size := range []int{4, 5} {
		m := rollingMedian{size: size}
		var past []int64
		for i := range 500 {
			value := r.Int64N(20)
			got := m.aboveThenAdd(value)
			if i >= size {
				window := slices.Sorted(slices.Values(past[i-size:]))
				if want := 2*value > window[(size-1)/2]+window[size/2]; got == nil || *got != want {
					t.Fatalf("median size %d bar %d", size, i)
				}
			}
			past = append(past, value)
		}
	}
	if ratioPPB(e8(500), e8(50_000)) != 10_000_000 || ratioPPB(maxPrice, 1) != math.MaxInt64/2 {
		t.Error("ratioPPB")
	}
}

// TestRegimeMatchesClassifyRegime compares with the production math.
func TestRegimeMatchesClassifyRegime(t *testing.T) {
	r := rand.New(rand.NewPCG(9, 9))
	kinds := map[signals.Kind]int{}
	for range 5_000 {
		price := int64(500_000)
		pull := r.Int64N(4)
		bars := make([]Bar, bandBars)
		candles := make([]signals.Candle, bandBars)
		for i := range bars {
			open := price
			price += r.Int64N(201) - 100 - (price-500_000)*pull/8
			bars[i] = Bar{Open: open, Close: price, High: max(open, price) + r.Int64N(50), Low: min(open, price) - r.Int64N(50)}
			candles[i] = signals.Candle{Open: open, Close: price, High: bars[i].High, Low: bars[i].Low, Closed: true}
		}
		atr := 10 * (6 + r.Int64N(12)) // whole USDT, exact in both units
		want := signals.ClassifyRegime(candles, float64(atr)/signals.TicksPerUSDT, signals.DefaultRegimeConfig()).Kind
		kinds[want]++
		isRange, isTrend := regime(bars, atr)
		if *isRange != (want == signals.KindRange) || *isTrend != (want == signals.KindTrend) {
			t.Fatalf("got range %v trend %v, want %s", *isRange, *isTrend, want)
		}
	}
	if len(kinds) != 3 {
		t.Fatalf("regimes seen: %v", kinds)
	}
}

func TestNewYorkHoursAcrossDST(t *testing.T) {
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for at, want := range map[string]bool{
		// 2024-03-10: UTC-5 before 07:00 UTC, UTC-4 after.
		"2024-03-09T07:59:59Z": false, "2024-03-09T08:00:00Z": true,
		"2024-03-09T20:59:59Z": true, "2024-03-09T21:00:00Z": false,
		"2024-03-10T06:59:59Z": false, "2024-03-10T07:00:00Z": true,
		"2024-03-10T19:59:59Z": true, "2024-03-10T20:00:00Z": false,
		"2024-03-11T06:59:59Z": false, "2024-03-11T07:00:00Z": true,
		// 2024-11-03: UTC-4 before 06:00 UTC, UTC-5 after.
		"2024-11-02T07:00:00Z": true, "2024-11-02T20:00:00Z": false,
		"2024-11-03T07:00:00Z": false, "2024-11-03T07:59:59Z": false,
		"2024-11-03T08:00:00Z": true, "2024-11-03T20:00:00Z": true,
		"2024-11-03T21:00:00Z": false,
	} {
		if got := newYorkHours(ms(t, at), newYork); got == nil || *got != want {
			t.Errorf("%s: want %v", at, want)
		}
	}
}

func TestDetectRejectsInvalidInput(t *testing.T) {
	good := synthetic(1, 24, 0)
	change := func(edit func([]Bar)) []Bar {
		bars := slices.Clone(good)
		edit(bars)
		return bars
	}
	bad := map[string]Input{
		"duplicate bar":    {Symbol: "X", M5: change(func(b []Bar) { b[1] = b[0] })},
		"misaligned bar":   {Symbol: "X", M5: change(func(b []Bar) { b[1].OpenMS++; b[1].CloseMS++ })},
		"inclusive close":  {Symbol: "X", M5: change(func(b []Bar) { b[1].CloseMS-- })},
		"zero price":       {Symbol: "X", M5: change(func(b []Bar) { b[1].Low = 0 })},
		"high under close": {Symbol: "X", M5: change(func(b []Bar) { b[1].High = b[1].Low })},
		"price too large":  {Symbol: "X", M5: change(func(b []Bar) { b[1].High = maxPrice + 1 })},
		"bad BTC bar":      {Symbol: "X", M5: good, BTC5: change(func(b []Bar) { b[23].Low = 0 })},
		"unsorted funding": {Symbol: "X", M5: good, Funding: []Funding{{AtMS: 2}, {AtMS: 2}}},
		"no symbol":        {M5: good},
	}
	for name, in := range bad {
		if _, _, err := Detect(in, "1h", testFees); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	ok := Input{Symbol: "X", M5: good}
	if _, _, err := Detect(ok, "15m", testFees); err == nil {
		t.Error("timeframe 15m was accepted")
	}
	if _, _, err := Detect(ok, "1h", Fees{MakerBPS: -1}); err == nil {
		t.Error("negative fee was accepted")
	}
	if _, _, err := Detect(ok, "1h", testFees); err != nil {
		t.Error(err)
	}
}

func BenchmarkDetect700k(b *testing.B) {
	const n = 700_000
	start := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	in := Input{Symbol: "XUSDT", M5: synthetic(21, n, start), BTC5: synthetic(22, n, start),
		Funding: syntheticFunding(23, start, start+n*m5MS)}
	for _, timeframe := range []string{"1h", "4h"} {
		b.Run(timeframe, func(b *testing.B) {
			for b.Loop() {
				got, _, err := Detect(in, timeframe, testFees)
				if err != nil {
					b.Fatal(err)
				}
				b.ReportMetric(float64(len(got)), "signals")
			}
		})
	}
}
