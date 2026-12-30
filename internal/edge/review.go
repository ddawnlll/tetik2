package edge

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"html"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	reviewSeed     = 4004
	reviewPerGroup = 10
	reviewBars     = 100
)

// VerifyTruncation rebuilds n random armed discovery signals from data cut at
// their decision and compares everything stored at that moment.
func VerifyTruncation(ctx context.Context, marketPath, path string, n int) (checked int, failed []string, err error) {
	db, err := openReadOnly(path)
	if err != nil {
		return 0, nil, err
	}
	defer db.Close()
	run, err := readPlanRun(ctx, db)
	if err != nil {
		return 0, nil, err
	}
	members, err := readMembers(ctx, db)
	if err != nil {
		return 0, nil, err
	}
	sample, err := armedSignals(ctx, db, "discovery")
	if err != nil {
		return 0, nil, err
	}
	r := rand.New(rand.NewPCG(reviewSeed, 0))
	r.Shuffle(len(sample), func(i, j int) { sample[i], sample[j] = sample[j], sample[i] })
	sample = sample[:min(n, len(sample))]
	slices.SortStableFunc(sample, func(a, b storedSignal) int { return strings.Compare(a.Symbol, b.Symbol) })

	m, err := openMarket(marketPath)
	if err != nil {
		return 0, nil, err
	}
	defer m.db.Close()
	spans := memberSpans(members)
	btc, err := readSpans(ctx, m, btcSymbol, discoverySpans(spans[btcSymbol]))
	if err != nil {
		return 0, nil, err
	}
	if err := checkBars(btcSymbol, btc); err != nil {
		return 0, nil, err
	}
	for group := range chunksBy(sample, func(s storedSignal) string { return s.Symbol }) {
		symbol := group[0].Symbol
		wide, bars := discoverySpans(spans[symbol]), btc
		if symbol != btcSymbol {
			if bars, err = readSpans(ctx, m, symbol, wide); err != nil {
				return 0, nil, err
			}
			if err := checkBars(symbol, bars); err != nil {
				return 0, nil, err
			}
		}
		var settled []Funding
		for _, s := range wide {
			part, err := m.settled(ctx, symbol, s.from, s.to)
			if err != nil {
				return 0, nil, err
			}
			settled = append(settled, part...)
		}
		problems := make([]string, len(group))
		errs := make([]error, len(group))
		stored := make([][]Signal, len(group))
		for i, s := range group {
			if stored[i], err = storedAt(ctx, db, s.Signal); err != nil {
				return 0, nil, err
			}
		}
		var wait sync.WaitGroup
		slots := make(chan struct{}, max(1, runtime.GOMAXPROCS(0)-1))
		for i, s := range group {
			wait.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				at := s.DecisionMS
				in := Input{Symbol: symbol, M5: closedBy(bars, at), BTC5: closedBy(btc, at)}
				for _, f := range settled {
					if f.AtMS <= at {
						in.Funding = append(in.Funding, f)
					}
				}
				rebuilt, _, err := Detect(in, s.Timeframe, run.params.Fees)
				if err != nil {
					errs[i] = err
					return
				}
				rebuilt = slices.DeleteFunc(rebuilt, func(r Signal) bool { return r.DecisionMS != at })
				if !reflect.DeepEqual(rebuilt, stored[i]) {
					problems[i] = fmt.Sprintf("%s %s %s", symbol, s.Timeframe, minuteOf(at))
				}
			})
		}
		wait.Wait()
		for i := range group {
			if errs[i] != nil {
				return 0, nil, errs[i]
			}
			checked++
			if problems[i] != "" {
				failed = append(failed, problems[i])
			}
		}
	}
	return checked, failed, nil
}

// discoverySpans is what discovery signals need: nothing from the embargo or the
// holdout.
func discoverySpans(member []span) []span {
	var out []span
	for _, s := range withWarmup(member) {
		if s.from < embargoStartMS {
			out = append(out, span{s.from, min(s.to, embargoStartMS)})
		}
	}
	return out
}

func closedBy(bars []Bar, at int64) []Bar {
	n, _ := slices.BinarySearchFunc(bars, at, func(b Bar, at int64) int {
		if b.CloseMS <= at {
			return -1
		}
		return 1
	})
	return bars[:n]
}

// storedAt reads every signal of one symbol, timeframe and decision, in the
// order of Detect.
func storedAt(ctx context.Context, db *sql.DB, like Signal) ([]Signal, error) {
	rows, err := db.QueryContext(ctx, `SELECT s.setup_id, s.side, s.expires_ms, s.entry_e8, s.stop_e8, s.target_e8, s.atr_e8, COALESCE(s.reject_reason, ''), s.evidence_json, c.condition_id, c.value, COALESCE(c.input_ms, 0)
		FROM signals s JOIN conditions c USING (signal_id) WHERE s.symbol = ? AND s.timeframe = ? AND s.decision_ms = ?`, like.Symbol, like.Timeframe, like.DecisionMS)
	if err != nil {
		return nil, fmt.Errorf("edge: read signal: %w", err)
	}
	defer rows.Close()
	found := map[string]*Signal{}
	for rows.Next() {
		s := Signal{Symbol: like.Symbol, Timeframe: like.Timeframe, DecisionMS: like.DecisionMS}
		var c Condition
		var value sql.NullBool
		if err := rows.Scan(&s.Setup, &s.Side, &s.ExpiresMS, &s.Entry, &s.Stop, &s.Target, &s.ATR, &s.RejectReason, &s.EvidenceJSON, &c.ID, &value, &c.InputMS); err != nil {
			return nil, fmt.Errorf("edge: read signal: %w", err)
		}
		if value.Valid {
			c.Value = &value.Bool
		}
		key := s.Setup + s.Side
		if found[key] == nil {
			found[key] = &s
		}
		found[key].Conditions = append(found[key].Conditions, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("edge: read signal: %w", err)
	}
	var out []Signal
	for _, s := range found {
		slices.SortFunc(s.Conditions, func(a, b Condition) int {
			return slices.Index(familyConditions, a.ID) - slices.Index(familyConditions, b.ID)
		})
		out = append(out, *s)
	}
	slices.SortFunc(out, compareSignals)
	return out, nil
}

// WriteReview draws a fixed random sample of armed discovery signals, ten per
// setup and timeframe, for the owner's check by eye. A chart ends at the
// decision, so it cannot show how the trade went.
func WriteReview(ctx context.Context, marketPath, path, dir string) (int, error) {
	db, err := openReadOnly(path)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	all, err := armedSignals(ctx, db, "discovery")
	if err != nil {
		return 0, err
	}
	m, err := openMarket(marketPath)
	if err != nil {
		return 0, err
	}
	defer m.db.Close()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, fmt.Errorf("edge: %w", err)
	}
	index := strings.Builder{}
	index.WriteString("<!doctype html><meta charset=\"utf-8\"><title>Stage A review</title><body style=\"font-family:sans-serif;margin:24px\"><h1>Stage A review</h1><p>Every chart ends at the decision. Check that sweep, FVG, entry, stop and target sit where the setup says.</p>\n")
	count := 0
	for group, key := range [][2]string{{setupSweep, "1h"}, {setupSweep, "4h"}, {setupFVG, "1h"}, {setupFVG, "4h"}} {
		var sample []storedSignal
		for _, s := range all {
			if s.Setup == key[0] && s.Timeframe == key[1] {
				sample = append(sample, s)
			}
		}
		r := rand.New(rand.NewPCG(reviewSeed, uint64(group+1)))
		r.Shuffle(len(sample), func(i, j int) { sample[i], sample[j] = sample[j], sample[i] })
		for _, s := range sample[:min(reviewPerGroup, len(sample))] {
			count++
			chart, err := reviewChart(ctx, m, s.Signal)
			if err != nil {
				return 0, err
			}
			name := fmt.Sprintf("%02d-%s-%s-%d.svg", count, s.Setup, s.Timeframe, s.id)
			if err := os.WriteFile(filepath.Join(dir, name), []byte(chart), 0o644); err != nil {
				return 0, fmt.Errorf("edge: %w", err)
			}
			fmt.Fprintf(&index, "<p><img src=\"%s\" alt=\"%s\"></p>\n", name, name)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(index.String()), 0o644); err != nil {
		return 0, fmt.Errorf("edge: %w", err)
	}
	return count, nil
}

func reviewChart(ctx context.Context, m *market, s Signal) (string, error) {
	step, err := setupStep(s.Timeframe)
	if err != nil {
		return "", err
	}
	var e evidence
	if err := json.Unmarshal([]byte(s.EvidenceJSON), &e); err != nil {
		return "", fmt.Errorf("edge: evidence: %w", err)
	}
	// Show older pools too, up to twice the usual width.
	first := s.DecisionMS - reviewBars*step
	for _, at := range append(slices.Clone(e.PoolMS), e.TargetMS...) {
		if e.Target == "equal_pool" || slices.Contains(e.PoolMS, at) {
			first = min(first, at-5*step)
		}
	}
	first = max(first, s.DecisionMS-2*reviewBars*step)
	m5, err := m.bars(ctx, s.Symbol, "5m", m5MS, first, s.DecisionMS)
	if err != nil {
		return "", err
	}
	var bars []Bar
	k := bucket{step: step}
	for i, b := range m5 {
		if i > 0 && b.OpenMS != m5[i-1].CloseMS {
			k = bucket{step: step}
		}
		if bar, ok := k.add(b); ok {
			bars = append(bars, bar)
		}
	}
	return drawChart(s, e, bars, step), nil
}

// drawChart renders one signal as a static SVG. The colours are the validated
// default palette; every line also has a text label.
func drawChart(s Signal, e evidence, bars []Bar, step int64) string {
	const width, height, left, right, top, bottom = 1100.0, 460.0, 16.0, 150.0, 58.0, 34.0
	const ink, muted, grid, blue, orange, red, green = "#191919", "#666666", "#e7e7e7", "#257de0", "#f47230", "#dc3c3d", "#008a17"
	low, high := min(s.Entry, s.Stop, s.Target), max(s.Entry, s.Stop, s.Target)
	for _, b := range bars {
		low, high = min(low, b.Low), max(high, b.High)
	}
	first := s.DecisionMS
	if len(bars) > 0 {
		first = bars[0].OpenMS
	}
	slots := float64((s.DecisionMS-first)/step + setupBars) // plus the life of the order
	slot := (width - left - right) / slots
	x := func(at int64) float64 { return left + slot*float64(at-first)/float64(step) }
	y := func(price int64) float64 {
		return top + (height-top-bottom)*float64(high-price)/float64(max(high-low, 1))
	}
	price := func(v int64) string { return fmt.Sprintf("%.8g", float64(v)/1e8) }
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	p(`<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="0 0 %.0f %.0f" font-family="sans-serif" font-size="12">`, width, height, width, height)
	p(`<rect width="100%%" height="100%%" fill="#ffffff"/>`)
	p(`<text x="%.0f" y="22" font-size="15" fill="%s">%s %s %s %s</text>`, left, ink, html.EscapeString(s.Symbol), s.Setup, s.Timeframe, s.Side)
	p(`<text x="%.0f" y="40" fill="%s">decision %s UTC. The chart ends there; the lines run to the expiry of the order.</text>`, left, muted, minuteOf(s.DecisionMS))
	for at := first / dayMS * dayMS; at <= s.DecisionMS; at += dayMS * max(1, step*20/dayMS) {
		if at < first {
			continue
		}
		p(`<line x1="%.1f" x2="%.1f" y1="%.0f" y2="%.0f" stroke="%s"/>`, x(at), x(at), top, height-bottom, grid)
		p(`<text x="%.1f" y="%.0f" fill="%s">%s</text>`, x(at)+3, height-bottom+16, muted, time.UnixMilli(at).UTC().Format("2 Jan 2006"))
	}
	byOpen := map[int64]Bar{}
	for _, bar := range bars {
		byOpen[bar.OpenMS] = bar
	}
	side := slices.Index(sideNames[:], s.Side)
	gapLabel := func() {}
	if gap, ok := byOpen[e.FVGMS]; ok {
		if before, ok := byOpen[e.FVGMS-2*step]; ok {
			a, c := y(gap.Low), y(before.High)
			if side == short {
				a, c = y(before.Low), y(gap.High)
			}
			p(`<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s" fill-opacity="0.18"/>`, x(e.FVGMS-2*step), min(a, c), x(s.DecisionMS)-x(e.FVGMS-2*step), max(max(a, c)-min(a, c), 1), blue)
			gapLabel = func() {
				p(`<text x="%.1f" y="%.1f" text-anchor="end" fill="%s" stroke="#ffffff" stroke-width="4" paint-order="stroke">FVG</text>`, x(e.FVGMS-2*step)-4, (a+c)/2+4, ink)
			}
		}
	}
	for _, bar := range bars {
		middle, fill := x(bar.OpenMS)+slot/2, muted
		if bar.Close >= bar.Open {
			fill = "#ffffff"
		}
		p(`<line x1="%.1f" x2="%.1f" y1="%.1f" y2="%.1f" stroke="%s"/>`, middle, middle, y(bar.High), y(bar.Low), muted)
		p(`<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s" stroke="%s"/>`, x(bar.OpenMS)+slot*0.15, y(max(bar.Open, bar.Close)), slot*0.7,
			max(y(min(bar.Open, bar.Close))-y(max(bar.Open, bar.Close)), 1), fill, muted)
	}
	gapLabel()
	// extreme is the price that a swing or sweep on the given side is about.
	extreme := func(bar Bar, side int) int64 {
		if side == long {
			return bar.Low
		}
		return bar.High
	}
	pool := func(times []int64, side int, until int64, label string) {
		var prices []int64
		for _, at := range times {
			if bar, ok := byOpen[at]; ok {
				prices = append(prices, extreme(bar, side))
				p(`<circle cx="%.1f" cy="%.1f" r="4" fill="%s" stroke="#ffffff" stroke-width="2"/>`, x(at)+slot/2, y(extreme(bar, side)), orange)
			}
		}
		if len(prices) < len(times) || len(times) == 0 {
			note := left
			if label != "pool" {
				note += 200
			}
			p(`<text x="%.0f" y="%.0f" fill="%s">%s starts before this chart</text>`, note, top-4, muted, label)
			return
		}
		at := slices.Min(prices)
		if side == short {
			at = slices.Max(prices)
		}
		p(`<line x1="%.1f" x2="%.1f" y1="%.1f" y2="%.1f" stroke="%s" stroke-width="2" stroke-dasharray="5 4"/>`, x(slices.Min(times)), x(until), y(at), y(at), orange)
		p(`<text x="%.1f" y="%.1f" text-anchor="end" fill="%s" stroke="#ffffff" stroke-width="4" paint-order="stroke">%s</text>`, max(x(slices.Min(times))-4, 70), y(at)+4, ink, label)
	}
	if e.SweepMS > 0 {
		pool(e.PoolMS, side, e.SweepMS+step, "pool")
		if bar, ok := byOpen[e.SweepMS]; ok {
			at := y(extreme(bar, side)) + 18
			if side == short {
				at -= 26
			}
			p(`<text x="%.1f" y="%.1f" text-anchor="middle" font-weight="bold" fill="%s">sweep</text>`, x(e.SweepMS)+slot/2, at, ink)
		}
	}
	if e.Target == "equal_pool" {
		pool(e.TargetMS, 1-side, s.DecisionMS, "target pool")
	}
	targetName := "target"
	if e.Target == "previous_day" {
		targetName = "prev. day target"
	}
	labels := []struct {
		name   string
		value  int64
		colour string
	}{{targetName, s.Target, green}, {"entry", s.Entry, blue}, {"stop", s.Stop, red}}
	slices.SortFunc(labels, func(a, b struct {
		name   string
		value  int64
		colour string
	}) int {
		return int(max(min(b.value-a.value, 1), -1))
	})
	previous := 0.0
	for _, l := range labels {
		p(`<line x1="%.1f" x2="%.1f" y1="%.1f" y2="%.1f" stroke="%s" stroke-width="2"/>`, x(s.DecisionMS)-slot, width-right, y(l.value), y(l.value), l.colour)
		at := max(y(l.value)+4, previous+14)
		p(`<text x="%.1f" y="%.1f" fill="%s">%s %s</text>`, width-right+6, at, ink, l.name, price(l.value))
		previous = at
	}
	p(`</svg>`)
	return b.String()
}
