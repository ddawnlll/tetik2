package edge

import (
	"database/sql"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

var testCosts = Costs{MakerBPS: 2, TakerBPS: 5, SlipBTCBPS: 2, SlipAltBPS: 5}

const settleStart = int64(1_704_110_400_000) // 2024-01-01 12:00 UTC

func settleSignal(side string) Signal {
	s := Signal{Symbol: "XUSDT", Setup: setupFVG, Timeframe: "1h", Side: side, DecisionMS: settleStart, ExpiresMS: settleStart + 12*hourMS,
		Entry: e8(100), Stop: e8(98), Target: e8(104), ATR: e8(1)}
	if side == "short" {
		s.Stop, s.Target = e8(102), e8(96)
	}
	return s
}

func settleBars(rows [][]float64) []Bar {
	var out []Bar
	at := settleStart
	for _, row := range rows {
		if row == nil {
			at += m5MS
			continue
		}
		bars := buildBars([][]float64{row}, at, m5MS)
		out = append(out, bars...)
		at += int64(len(bars)) * m5MS
	}
	return out
}

func mustSettle(t *testing.T, s Signal, bars []Bar, funding []Funding) Outcome {
	t.Helper()
	got, err := Settle(s, bars, funding, testCosts)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSettleFixtures(t *testing.T) {
	var file struct {
		Cases []struct {
			Name, Side string
			Bars       [][]float64
			Want       struct {
				Fill, Reason               string
				Opened, Closed             int64
				Exit                       float64
				Gross, Fee, Slip, MAE, MFE int64
			}
		}
	}
	readJSON(t, filepath.Join("settle", "cases.json"), &file)
	if len(file.Cases) != 16 {
		t.Fatalf("%d cases", len(file.Cases))
	}
	for _, c := range file.Cases {
		t.Run(c.Name, func(t *testing.T) {
			side := "long"
			if c.Side != "" {
				side = c.Side
			}
			want := Outcome{Fill: c.Want.Fill}
			if c.Want.Fill == "filled" {
				want = Outcome{Fill: "filled", OpenedMS: settleStart + c.Want.Opened*m5MS, ClosedMS: settleStart + c.Want.Closed*m5MS,
					Exit: e8(c.Want.Exit), ExitReason: c.Want.Reason, GrossPPM: c.Want.Gross, FeePPM: c.Want.Fee, SlipPPM: c.Want.Slip,
					MAEPPM: c.Want.MAE, MFEPPM: c.Want.MFE}
			}
			if got := mustSettle(t, settleSignal(side), settleBars(c.Bars), nil); got != want {
				t.Fatalf("got  %+v\nwant %+v", got, want)
			}
		})
	}
	// BTCUSDT pays 2 bps slippage: 98 * 2 / 10000 / 2 = 0.0098 R.
	btc := settleSignal("long")
	btc.Symbol = btcSymbol
	if got := mustSettle(t, btc, settleBars([][]float64{{101, 101, 98, 99}}), nil); got.SlipPPM != 9_800 {
		t.Fatalf("BTC slippage %d", got.SlipPPM)
	}
	// Bars before the decision are never used.
	early := append(buildBars([][]float64{{100, 105, 90, 100, 12}}, settleStart-hourMS, m5MS), settleBars([][]float64{{101, 101, 100.5, 101, 144}})...)
	if got := mustSettle(t, settleSignal("long"), early, nil); got.Fill != "expired" {
		t.Fatalf("used a bar before the decision: %+v", got)
	}
	// On 4h, 24 bars are 96 hours.
	slow := settleSignal("long")
	slow.Timeframe, slow.ExpiresMS = "4h", settleStart+48*hourMS
	if got := mustSettle(t, slow, settleBars([][]float64{{101, 101, 99.5, 100}, {100, 101, 99.8, 100, 1200}}), nil); got.ExitReason != "time" || got.ClosedMS != settleStart+96*hourMS {
		t.Fatalf("4h time exit: %+v", got)
	}
}

// TestSettleRounding: gains round down and costs round up. R is 3 e8 units.
func TestSettleRounding(t *testing.T) {
	s := settleSignal("long")
	s.Entry, s.Stop, s.Target = 100_000, 99_997, 100_004
	bars := []Bar{
		{OpenMS: settleStart, CloseMS: settleStart + m5MS, Open: 100_001, High: 100_001, Low: 99_990, Close: 99_990},
	}
	got := mustSettle(t, s, bars, nil)
	// gross -1 R; fee (100000*2 + 99997*5)/10000/3 = 23.332833.. R; slip 99997*5/10000/3 = 16.6661666.. R.
	if got.GrossPPM != -1_000_000 || got.FeePPM != 23_332_834 || got.SlipPPM != 16_666_167 {
		t.Fatalf("%+v", got)
	}
	bars[0].Low = 99_990
	bars = append(bars, Bar{OpenMS: settleStart + m5MS, CloseMS: settleStart + 2*m5MS, Open: 100_000, High: 100_004, Low: 100_000, Close: 100_000})
	s.Stop = 99_970 // R = 30; gross 4/30 = 0.13333.. R, mae 10/30 = 0.33333.. R
	if got = mustSettle(t, s, bars, nil); got.GrossPPM != 133_333 || got.MFEPPM != 133_333 || got.MAEPPM != 333_334 {
		t.Fatalf("%+v", got)
	}
}

func settleAll(t *testing.T, signals []Signal, bars []Bar) []string {
	t.Helper()
	got, err := settleGroup(signals, bars, nil, testCosts)
	if err != nil {
		t.Fatal(err)
	}
	var fills []string
	for _, o := range got {
		fills = append(fills, o.Fill)
	}
	return fills
}

func TestSettleOverlap(t *testing.T) {
	// Opens in bar 0, then the target is hit in bar 30.
	path := [][]float64{{101, 101, 99, 100}, {100, 101, 99.5, 100, 29}, {100, 104, 99.5, 104}, {103, 103, 99, 100, 400}}
	at := func(bars int64) Signal {
		s := settleSignal("long")
		s.DecisionMS += bars * m5MS
		s.ExpiresMS += bars * m5MS
		return s
	}
	for _, tc := range []struct {
		name    string
		signals []Signal
		want    string
	}{
		{"arrives while open", []Signal{at(0), at(12)}, "[filled overlap]"},
		{"arrives with the exit bar", []Signal{at(0), at(30)}, "[filled overlap]"},
		{"arrives after the exit bar", []Signal{at(0), at(31)}, "[filled filled]"},
	} {
		if got := fmt.Sprint(settleAll(t, tc.signals, settleBars(path))); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}

	// A waits at 100. B, later but with a higher entry, fills first and blocks A.
	a, b := at(0), at(12)
	b.Entry, b.Stop, b.Target = e8(102), e8(97), e8(110)
	waiting := [][]float64{{103, 103, 102.5, 103, 12}, {103, 103, 101, 102}, {102, 103, 99, 100}, {100, 110, 99.5, 110}, {103, 103, 102.5, 103, 400}}
	if got := fmt.Sprint(settleAll(t, []Signal{a, b}, settleBars(waiting))); got != "[overlap filled]" {
		t.Errorf("the entry of A would fill while B is open: %s", got)
	}
	// An overlapping signal opens nothing, so it cannot block a third one.
	if got := fmt.Sprint(settleAll(t, []Signal{at(0), at(12), at(40)}, settleBars(path))); got != "[filled overlap filled]" {
		t.Errorf("chain: %s", got)
	}
	// A signal that would expire is an overlap too when it arrives while open.
	never := at(12)
	never.Entry, never.Stop = e8(90), e8(88)
	if got := fmt.Sprint(settleAll(t, []Signal{at(0), never}, settleBars(path))); got != "[filled overlap]" {
		t.Errorf("expiring signal: %s", got)
	}
	// So is one that arrives while open but would fill only after the exit.
	late := at(12)
	late.Entry, late.Stop = e8(99.3), e8(97)
	if got := fmt.Sprint(settleAll(t, []Signal{late}, settleBars(path))); got != "[filled]" {
		t.Errorf("late signal alone: %s", got)
	}
	if got := fmt.Sprint(settleAll(t, []Signal{at(0), late}, settleBars(path))); got != "[filled overlap]" {
		t.Errorf("late signal: %s", got)
	}
	// A trade that runs into a hole has no result, but it was open. Its end is
	// unknown, so it blocks until its latest possible exit.
	quietHole := [][]float64{{101, 101, 99, 100}, {100, 101, 99.5, 100, 36}, nil, {100, 101, 99, 100, 800}}
	if got := fmt.Sprint(settleAll(t, []Signal{at(0), at(12), at(200), at(288)}, settleBars(quietHole))); got != "[no_data overlap overlap filled]" {
		t.Errorf("a trade with a hole: %s", got)
	}
	// An order that had not filled before the hole blocks nothing.
	unfilled := at(0)
	unfilled.Entry, unfilled.Stop = e8(90), e8(88)
	if got := fmt.Sprint(settleAll(t, []Signal{unfilled, at(40)}, settleBars(quietHole))); got != "[no_data filled]" {
		t.Errorf("an unfilled order with a hole: %s", got)
	}
	// A time exit is at the open of its bar, so a signal at that moment is free.
	quiet := settleBars([][]float64{{101, 101, 99, 100}, {100, 101, 99.5, 100, 800}})
	if got := fmt.Sprint(settleAll(t, []Signal{at(0), at(288)}, quiet)); got != "[filled filled]" {
		t.Errorf("after a time exit: %s", got)
	}
}

func TestSettleShortMirrorsLong(t *testing.T) {
	r := rand.New(rand.NewPCG(17, 17))
	around, fills := e8(200), map[string]int{}
	for range 3_000 {
		bars, price := []Bar{}, e8(101)
		for i := range int64(500) {
			open := price
			price += r.Int64N(e8(0.8)) - e8(0.4)
			bars = append(bars, Bar{OpenMS: settleStart + i*m5MS, CloseMS: settleStart + (i+1)*m5MS, Open: open, Close: price,
				High: max(open, price) + r.Int64N(e8(0.2)), Low: min(open, price) - r.Int64N(e8(0.2))})
		}
		if r.IntN(10) == 0 {
			bars = remove(bars, 1+r.IntN(200), 1)
		}
		long, short := settleSignal("long"), settleSignal("short")
		funding := []Funding{{settleStart + 8*hourMS, 100_000}, {settleStart + 16*hourMS, -50_000}, {settleStart + 24*hourMS, 70_000}}
		var paid []Funding
		for _, f := range funding {
			paid = append(paid, Funding{f.AtMS, -f.RatePPB})
		}
		a, b := mustSettle(t, long, bars, funding), mustSettle(t, short, mirrorBars(bars, around), paid)
		fills[a.Fill+a.ExitReason]++
		// Fees and slippage depend on the price level, the rest does not.
		if a.Fill == "filled" {
			b.Exit = around - b.Exit
		}
		a.FeePPM, b.FeePPM, a.SlipPPM, b.SlipPPM = 0, 0, 0, 0
		if a != b {
			t.Fatalf("\n%+v\n%+v", a, b)
		}
	}
	for _, kind := range []string{"filledtarget", "filledstop", "filledtime", "no_data"} {
		if fills[kind] == 0 {
			t.Errorf("no %s in %v", kind, fills)
		}
	}
}

func TestSettleFundingBoundaries(t *testing.T) {
	// Opens in bar 0 (12:00) and hits the target in bar 48 (16:00).
	bars := settleBars([][]float64{{101, 101, 99, 100}, {100, 101, 99.5, 100, 47}, {100, 104, 99.5, 104}, {100, 100, 100, 100, 300}})
	open, closed := settleStart, settleStart+48*m5MS
	for _, tc := range []struct {
		name    string
		side    string
		funding []Funding
		want    int64
	}{
		// 0.01% of 100 is 0.01, or 0.005 R.
		{"inside", "long", []Funding{{open + hourMS, 100_000}}, 5_000},
		{"at the open", "long", []Funding{{open, 100_000}}, 0},
		{"at the open, stamped late", "long", []Funding{{open + 17, 100_000}}, 0},
		{"at the close", "long", []Funding{{closed, 100_000}}, 5_000},
		{"at the close, stamped late", "long", []Funding{{closed + 17, 100_000}}, 5_000},
		{"after the close", "long", []Funding{{closed + minuteMS, 100_000}}, 0},
		{"negative rate pays the long", "long", []Funding{{open + hourMS, -100_000}}, -5_000},
		{"two settlements", "long", []Funding{{open + hourMS, 100_000}, {closed, 300_000}}, 20_000},
		{"cost rounds up", "long", []Funding{{open + hourMS, 1}}, 1},
		{"gain rounds down", "long", []Funding{{open + hourMS, -1}}, 0},
	} {
		if got := mustSettle(t, settleSignal(tc.side), bars, tc.funding); got.FundingPPM != tc.want || got.ClosedMS != closed {
			t.Errorf("%s: %d, want %d (%+v)", tc.name, got.FundingPPM, tc.want, got)
		}
	}
	short := mirrorBars(bars, e8(200))
	for rate, want := range map[int64]int64{100_000: -5_000, -100_000: 5_000} {
		if got := mustSettle(t, settleSignal("short"), short, []Funding{{open + hourMS, rate}}); got.FundingPPM != want {
			t.Errorf("short at %d: %d, want %d", rate, got.FundingPPM, want)
		}
	}
	// A hole of more than eight hours around the trade means unknown funding.
	for _, tc := range []struct {
		at   []int64
		want bool
	}{
		{[]int64{open - 4*hourMS, open + 4*hourMS}, true},
		{[]int64{open - 8*hourMS, open, open + 8*hourMS}, true},
		{[]int64{open - 3*hourMS}, true},  // the next one is due after the close
		{[]int64{open - 4*hourMS}, false}, // one is due at the close and missing
		{[]int64{open - 4*hourMS - minuteMS, closed + 4*hourMS}, false},
		{[]int64{open + hourMS}, false},
		{nil, false},
	} {
		var settled []Funding
		for _, at := range tc.at {
			settled = append(settled, Funding{AtMS: at + 5})
		}
		if got := fundingKnown(settled, open, closed); got != tc.want {
			t.Errorf("funding known %v: %t", tc.at, got)
		}
	}
}

func TestSettleRefusesBadInput(t *testing.T) {
	good := settleSignal("long")
	bars := settleBars([][]float64{{101, 101, 99, 100}})
	for name, change := range map[string]func(*Signal, *Costs){
		"rejected signal": func(s *Signal, _ *Costs) { s.RejectReason = "rr_below_1" },
		"stop above":      func(s *Signal, _ *Costs) { s.Stop = e8(101) },
		"target below":    func(s *Signal, _ *Costs) { s.Target = e8(99) },
		"side":            func(s *Signal, _ *Costs) { s.Side = "" },
		"timeframe":       func(s *Signal, _ *Costs) { s.Timeframe = "2h" },
		"negative fee":    func(_ *Signal, c *Costs) { c.TakerBPS = -1 },
		"expiry":          func(s *Signal, _ *Costs) { s.ExpiresMS = s.DecisionMS },
	} {
		s, c := good, testCosts
		change(&s, &c)
		if got, err := Settle(s, bars, nil, c); err == nil {
			t.Errorf("%s was settled: %+v", name, got)
		}
	}
}

// settleConfig plans a small market and returns the settle input for it.
func settleConfig(t *testing.T) SettleConfig {
	t.Helper()
	plan := planConfig(planMarket(t), filepath.Join(t.TempDir(), "e.sqlite"))
	if err := Plan(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	return SettleConfig{Market: plan.Market, DB: plan.DB, Split: "discovery", Fees: plan.Fees, PlanSHA256: plan.PlanSHA256, Commit: plan.Commit, Now: plan.Now}
}

func TestSettleCostsAddUp(t *testing.T) {
	t.Parallel()
	cfg := settleConfig(t)
	if err := SettleAll(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	db, err := openReadOnly(cfg.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	count := func(query string) (n int) {
		t.Helper()
		if err := db.QueryRow(query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT COUNT(*) FROM outcomes WHERE fill = 'filled' AND funding_r_ppm <> 0`); n < 3 {
		t.Fatalf("only %d trades paid funding, the test proves little", n)
	}
	for name, query := range map[string]string{
		"net does not add up":        `SELECT COUNT(*) FROM outcomes WHERE fill = 'filled' AND net_r_ppm <> gross_r_ppm - fee_r_ppm - slip_r_ppm - funding_r_ppm`,
		"filled without a fee":       `SELECT COUNT(*) FROM outcomes WHERE fill = 'filled' AND fee_r_ppm <= 0`,
		"slippage on the wrong exit": `SELECT COUNT(*) FROM outcomes WHERE fill = 'filled' AND (slip_r_ppm > 0) = (exit_reason = 'target')`,
		"armed without an outcome":   `SELECT COUNT(*) FROM signals LEFT JOIN outcomes USING (signal_id) WHERE status = 'armed' AND split = 'discovery' AND fill IS NULL`,
		"outcome outside discovery":  `SELECT COUNT(*) FROM signals JOIN outcomes USING (signal_id) WHERE split <> 'discovery'`,
		"overlapping trades": `SELECT COUNT(*) FROM signals s JOIN outcomes o USING (signal_id) JOIN signals s2 ON s2.symbol = s.symbol AND s2.setup_id = s.setup_id AND s2.timeframe = s.timeframe AND s2.signal_id <> s.signal_id
			JOIN outcomes o2 ON o2.signal_id = s2.signal_id WHERE o.fill = 'filled' AND o2.fill = 'filled' AND o2.opened_ms >= o.opened_ms AND o2.opened_ms < o.closed_ms`,
	} {
		if n := count(query); n != 0 {
			t.Errorf("%d rows: %s", n, name)
		}
	}
	if err := SettleAll(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "already") {
		t.Fatalf("settled twice: %v", err)
	}
}

func TestSettleDeterministic(t *testing.T) {
	t.Parallel()
	var digests []string
	for i := range 2 {
		cfg := settleConfig(t)
		cfg.Now = time.UnixMilli(int64(5 + i))
		if err := SettleAll(t.Context(), cfg); err != nil {
			t.Fatal(err)
		}
		digest, err := Digest(t.Context(), cfg.DB)
		if err != nil {
			t.Fatal(err)
		}
		digests = append(digests, digest)
	}
	if digests[0] != digests[1] {
		t.Fatalf("digests differ: %v", digests)
	}
}

func TestSettleRefusesHoldout(t *testing.T) {
	for _, split := range []string{"holdout", "embargo", "", "all", "Discovery"} {
		path := filepath.Join(t.TempDir(), "never.sqlite")
		err := SettleAll(t.Context(), SettleConfig{Market: path, DB: path, Split: split})
		if err == nil || !strings.Contains(err.Error(), "discovery") {
			t.Errorf("split %q: %v", split, err)
		}
	}
	db, err := createEpisodes(filepath.Join(t.TempDir(), "e.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hash := strings.Repeat("a", 64)
	if _, err := db.Exec(`INSERT INTO runs VALUES (1,'plan',?,?,?,'{}',1)`, hash, hash, strings.Repeat("b", 40)); err != nil {
		t.Fatal(err)
	}
	for id, split := range []string{"discovery", "holdout"} {
		if _, err := db.Exec(`INSERT INTO signals VALUES (?,1,'X','sweep_reversal','1h','long',?,100,'c',?,10,9,12,1,'armed',NULL,'{}')`, id, id, split); err != nil {
			t.Fatal(err)
		}
	}
	insert := `INSERT INTO outcomes (signal_id, run_id, fill) VALUES (?, 1, 'expired')`
	if _, err := db.Exec(insert, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(insert, 1); err == nil || !strings.Contains(err.Error(), "holdout is sealed") {
		t.Fatalf("a holdout outcome was accepted: %v", err)
	}
	for _, name := range []string{"settle.go", "store.go", "plan.go"} {
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(string(source)), "into holdout_opens") {
			t.Errorf("%s can open the holdout", name)
		}
	}
}

// TestSettleReadsNoHoldoutPrice: a discovery trade that would need a bar of the
// holdout period stays without data.
func TestSettleReadsNoHoldoutPrice(t *testing.T) {
	s := settleSignal("long")
	s.Timeframe = "4h"
	s.DecisionMS = embargoStartMS - 4*hourMS
	s.ExpiresMS = s.DecisionMS + 48*hourMS
	from, to := settleWindow([]Signal{s})
	if from != s.DecisionMS || to != holdoutStartMS {
		t.Fatalf("window %d to %d", from, to)
	}
	s.DecisionMS -= 30 * dayMS
	s.ExpiresMS -= 30 * dayMS
	if _, to := settleWindow([]Signal{s}); to != s.ExpiresMS+96*hourMS {
		t.Fatalf("window ends %d hours after the expiry", (to-s.ExpiresMS)/hourMS)
	}
}

func TestSettleReport(t *testing.T) {
	t.Parallel()
	cfg := settleConfig(t)
	if err := SettleAll(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	checked, failed, err := VerifyTruncation(t.Context(), cfg.Market, cfg.DB, 8)
	if err != nil || checked != 8 || len(failed) != 0 {
		t.Fatalf("truncation: %d checked, %v, %v", checked, failed, err)
	}
	dir := filepath.Join(t.TempDir(), "review")
	charts, err := WriteReview(t.Context(), cfg.Market, cfg.DB, dir)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := WriteStageA(t.Context(), cfg.DB, StageAGates{SameDigest: "yes", TruncationChecked: checked, Charts: charts}, &out); err != nil {
		t.Fatal(err)
	}
	digest, err := Digest(t.Context(), cfg.DB)
	if err != nil || !strings.Contains(out.String(), digest) {
		t.Fatalf("no digest in the report: %v", err)
	}
	for _, forbidden := range []string{"mean", "win", "net", "profit factor", "htf_aligned", "rr_ge_2", "ny_ldn"} {
		if strings.Contains(strings.ToLower(out.String()), forbidden) {
			t.Errorf("the report mentions %q", forbidden)
		}
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.svg"))
	if err != nil || len(files) != charts || charts == 0 {
		t.Fatalf("%d files, %d charts, %v", len(files), charts, err)
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"<svg", "entry", "stop", "target", "FVG", "</svg>"} {
			if !strings.Contains(string(data), want) {
				t.Errorf("%s has no %s", file, want)
			}
		}
		if strings.Contains(file, setupSweep) && !strings.Contains(string(data), "sweep") {
			t.Errorf("%s does not mark the sweep", file)
		}
	}
	again := filepath.Join(t.TempDir(), "again")
	if _, err := WriteReview(t.Context(), cfg.Market, cfg.DB, again); err != nil {
		t.Fatal(err)
	}
	read := func(dir string) map[string]string {
		out := map[string]string{}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			out[e.Name()] = string(data)
		}
		return out
	}
	if !reflect.DeepEqual(read(dir), read(again)) {
		t.Fatal("the sample is not fixed")
	}
}

func execMarket(t *testing.T, path string, queries ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, query := range queries {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
}

// TestSettleStoresWhatSettleReturns repeats every stored result with the raw
// candles and rates of the market and the documented costs.
func TestSettleStoresWhatSettleReturns(t *testing.T) {
	t.Parallel()
	cfg := settleConfig(t)
	cfg.Fees = Fees{MakerBPS: 2, TakerBPS: 5}
	// Some rates are missing. Impossible candles far away must not be read.
	execMarket(t, cfg.Market, "DELETE FROM funding WHERE symbol = 'AAAUSDT' AND funding_ms / 28800000 % 5 = 0",
		"INSERT INTO candles SELECT symbol, interval, open_ms + 200*86400000, close_ms + 200*86400000, 5, 1, 9, 5, 0, 0, 0, 0, 0 FROM candles WHERE interval = '5m' AND open_ms % 86400000 = 0")
	if err := SettleAll(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	m, err := openMarket(cfg.Market)
	if err != nil {
		t.Fatal(err)
	}
	defer m.db.Close()
	db, err := openReadOnly(cfg.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	signals, err := armedSignals(t.Context(), db, "discovery")
	if err != nil {
		t.Fatal(err)
	}
	bars, funding := map[string][]Bar{}, map[string][]Funding{}
	seen := map[string]int{}
	for _, s := range signals {
		if bars[s.Symbol] == nil {
			if bars[s.Symbol], err = m.bars(t.Context(), s.Symbol, "5m", m5MS, 0, ms(t, "2025-07-26T00:00:00Z")); err != nil {
				t.Fatal(err)
			}
			if funding[s.Symbol], err = m.settled(t.Context(), s.Symbol, 0, holdoutStartMS); err != nil {
				t.Fatal(err)
			}
		}
		want, err := Settle(s.Signal, bars[s.Symbol], funding[s.Symbol], testCosts)
		if err != nil {
			t.Fatal(err)
		}
		var fill, reason string
		got := Outcome{}
		if err := db.QueryRow(`SELECT fill, COALESCE(opened_ms,0), COALESCE(closed_ms,0), COALESCE(exit_e8,0), COALESCE(exit_reason,''), COALESCE(gross_r_ppm,0), COALESCE(fee_r_ppm,0),
			COALESCE(slip_r_ppm,0), COALESCE(funding_r_ppm,0), COALESCE(mae_r_ppm,0), COALESCE(mfe_r_ppm,0) FROM outcomes WHERE signal_id = ?`, s.id).
			Scan(&fill, &got.OpenedMS, &got.ClosedMS, &got.Exit, &reason, &got.GrossPPM, &got.FeePPM, &got.SlipPPM, &got.FundingPPM, &got.MAEPPM, &got.MFEPPM); err != nil {
			t.Fatal(err)
		}
		got.Fill, got.ExitReason = fill, reason
		if fill == "overlap" {
			seen["overlap"]++
			continue
		}
		if want.Fill == "filled" && !fundingKnown(funding[s.Symbol], want.OpenedMS, want.ClosedMS) {
			seen["unknown funding"]++
			want = Outcome{Fill: "no_data"}
		}
		seen[want.Fill]++
		seen[s.Symbol+" "+want.ExitReason]++
		if got != want {
			t.Errorf("%s %s: stored %+v, want %+v", s.Symbol, minuteOf(s.DecisionMS), got, want)
		}
	}
	var params string
	if err := db.QueryRow(`SELECT params_json FROM runs WHERE stage = 'settle'`).Scan(&params); err != nil {
		t.Fatal(err)
	}
	if seen["filled"] < 10 || seen["unknown funding"] == 0 || seen["BTCUSDT stop"] == 0 || seen["AAAUSDT stop"] == 0 || !strings.Contains(params, fmt.Sprintf(`"trades_with_unknown_funding":%d`, seen["unknown funding"])) {
		t.Fatalf("the fixture is too weak: %v, %s", seen, params)
	}
}

func TestSettleRefusesOtherInputs(t *testing.T) {
	t.Parallel()
	cfg := settleConfig(t)
	refuse := func(name string, c SettleConfig) {
		t.Helper()
		if err := SettleAll(t.Context(), c); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	other := cfg
	other.PlanSHA256 = strings.Repeat("c", 64)
	refuse("another plan", other)
	other = cfg
	other.Fees.TakerBPS++
	refuse("another fee", other)
	db, err := openReadOnly(cfg.DB)
	if err != nil {
		t.Fatal(err)
	}
	signals, err := armedSignals(t.Context(), db, "discovery")
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	s := signals[len(signals)/2]
	execMarket(t, cfg.Market, fmt.Sprintf("UPDATE candles SET high_e8 = low_e8 - 1 WHERE symbol = '%s' AND interval = '5m' AND open_ms = %d", s.Symbol, s.DecisionMS))
	refuse("an impossible candle", cfg)
}

func TestSettleIgnoresOtherSplits(t *testing.T) {
	t.Parallel()
	cfg := settleConfig(t)
	db, err := openWritable(cfg.DB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO signals SELECT 1000000 + signal_id, run_id, symbol, setup_id, timeframe, side, decision_ms + 1, expires_ms, cluster_key, 'embargo', entry_e8, stop_e8, target_e8, atr_e8, status, reject_reason, evidence_json FROM signals WHERE status = 'armed'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if err := SettleAll(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	if db, err = openReadOnly(cfg.DB); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM outcomes WHERE signal_id > 1000000`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d outcomes outside discovery, %v", n, err)
	}
}

func TestSettleTruncationReportsDifferences(t *testing.T) {
	t.Parallel()
	cfg := settleConfig(t)
	// Candles of the holdout are impossible, so reading one is an error.
	execMarket(t, cfg.Market, fmt.Sprintf("INSERT INTO candles SELECT symbol, interval, %d, %d, 5, 1, 9, 5, 0, 0, 0, 0, 0 FROM candles WHERE interval = '5m' GROUP BY symbol", holdoutStartMS, holdoutStartMS+m5MS-1))
	db, err := openWritable(cfg.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, query := range []string{"DROP TRIGGER signals_immutable", "UPDATE signals SET target_e8 = target_e8 + 1 WHERE side = 'long'", "UPDATE universe SET to_ms = 1790000000000"} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	checked, failed, err := VerifyTruncation(t.Context(), cfg.Market, cfg.DB, 30)
	if err != nil || checked != 30 || len(failed) == 0 || len(failed) == checked {
		t.Fatalf("%d checked, %d different, %v", checked, len(failed), err)
	}
}

// TestSettleChartsShowNothingLater changes every candle from a decision on. The
// chart of that signal must stay the same.
func TestSettleChartsShowNothingLater(t *testing.T) {
	t.Parallel()
	cfg := settleConfig(t)
	db, err := openReadOnly(cfg.DB)
	if err != nil {
		t.Fatal(err)
	}
	signals, err := armedSignals(t.Context(), db, "discovery")
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	s := signals[len(signals)/2].Signal
	draw := func() string {
		t.Helper()
		m, err := openMarket(cfg.Market)
		if err != nil {
			t.Fatal(err)
		}
		defer m.db.Close()
		chart, err := reviewChart(t.Context(), m, s)
		if err != nil {
			t.Fatal(err)
		}
		return chart
	}
	before := draw()
	execMarket(t, cfg.Market, fmt.Sprintf("UPDATE candles SET high_e8 = 9 * high_e8, close_e8 = 9 * close_e8 WHERE open_ms >= %d", s.DecisionMS))
	if draw() != before {
		t.Fatal("the chart shows prices after the decision")
	}
	execMarket(t, cfg.Market, fmt.Sprintf("UPDATE candles SET high_e8 = 9 * high_e8 WHERE interval = '5m' AND open_ms = %d", s.DecisionMS-m5MS))
	if draw() == before {
		t.Fatal("the chart misses the last bar before the decision")
	}
}

// TestSettleChartGeometry reads the drawn positions back as prices.
func TestSettleChartGeometry(t *testing.T) {
	const step = hourMS
	bars := buildBars([][]float64{{100, 101, 99, 100}, {100, 102, 98, 101}, {101, 103, 97, 102}, {102, 104, 100, 103}, {103, 109, 102.5, 108}, {108, 111, 106, 110}}, settleStart-6*step, step)
	e := evidence{FVGMS: bars[5].OpenMS, PoolMS: []int64{bars[0].OpenMS, bars[1].OpenMS}, SweepMS: bars[2].OpenMS, Target: "equal_pool", TargetMS: []int64{bars[3].OpenMS, bars[4].OpenMS}}
	for _, side := range []string{"long", "short"} {
		s := Signal{Symbol: "XUSDT", Setup: setupSweep, Timeframe: "1h", Side: side, DecisionMS: settleStart, Entry: e8(105), Stop: e8(96), Target: e8(115)}
		shown, around := bars, e8(210)
		if side == "short" {
			shown = mirrorBars(bars, around)
			s.Entry, s.Stop, s.Target = around-s.Entry, around-s.Stop, around-s.Target
		}
		svg := drawChart(s, e, shown, step)
		number := func(pattern string, group int) float64 {
			t.Helper()
			match := regexp.MustCompile(pattern).FindAllStringSubmatch(svg, -1)
			if len(match) != 1 {
				t.Fatalf("%s: %d matches of %s in\n%s", side, len(match), pattern, svg)
			}
			v, err := strconv.ParseFloat(match[0][group], 64)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		line := func(colour string) float64 {
			return number(`<line [^>]*y1="([0-9.]+)" y2="[0-9.]+" stroke="`+colour+`" stroke-width="2"/>`, 1)
		}
		// Two known prices give the scale: stop and target are the extremes.
		target, stop := line("#008a17"), line("#dc3c3d")
		price := func(y float64) float64 {
			return float64(s.Target)/1e8 + (y-target)/(stop-target)*float64(s.Stop-s.Target)/1e8
		}
		view := func(v float64) float64 { // in the prices of the long case
			if side == "short" {
				return 210 - v
			}
			return v
		}
		near := func(name string, y, want float64) {
			t.Helper()
			if got := view(price(y)); math.Abs(got-want) > 0.03 {
				t.Errorf("%s: %s is drawn at %.2f, want %.2f", side, name, got, want)
			}
		}
		near("entry", line("#257de0"), 105)
		// The gap is between the high of bar 3 and the low of bar 5.
		y, height := number(`<rect x="[0-9.]+" y="([0-9.]+)" width="[0-9.]+" height="([0-9.]+)" fill="#257de0"`, 1), number(`<rect x="[0-9.]+" y="([0-9.]+)" width="[0-9.]+" height="([0-9.]+)" fill="#257de0"`, 2)
		near("one edge of the gap", y+(map[string]float64{"long": 0, "short": height})[side], 106)
		near("the other edge of the gap", y+(map[string]float64{"long": height, "short": 0})[side], 104)
		pools := regexp.MustCompile(`<line [^>]*y1="([0-9.]+)" y2="[0-9.]+" stroke="#f47230"`).FindAllStringSubmatch(svg, -1)
		if len(pools) != 2 {
			t.Fatalf("%s: %d pool lines", side, len(pools))
		}
		for i, want := range []float64{98, 109} { // lows of bars 0 and 1, highs of bars 3 and 4
			at, err := strconv.ParseFloat(pools[i][1], 64)
			if err != nil {
				t.Fatal(err)
			}
			near([]string{"pool", "target pool"}[i], at, want)
		}
		// Labels lie on top of the candles.
		if strings.LastIndex(svg, `stroke="#666666"/>`) > strings.Index(svg, ">FVG<") {
			t.Errorf("%s: candles hide the FVG label", side)
		}
	}
}

func TestSettleFundingIntervals(t *testing.T) {
	at := func(hours ...int64) (out []Funding) {
		for _, h := range hours {
			out = append(out, Funding{AtMS: h * hourMS})
		}
		return out
	}
	for _, c := range []struct {
		name    string
		settled []Funding
		want    bool
	}{
		{"every 8 hours", at(0, 8, 16, 24, 32, 40), true},
		{"every 4 hours", at(8, 12, 16, 20, 24, 28, 32), true},
		{"one of the 4 hour rates is missing", at(8, 12, 16, 24, 28, 32), false},
		{"one of the 8 hour rates is missing", at(0, 8, 24, 32), false},
		{"changes from 8 to 4 hours", at(0, 8, 16, 20, 24, 28), true},
		{"changes from 4 to 8 hours", at(8, 12, 16, 24, 32), true},
		{"hourly", at(15, 16, 17, 18, 19, 20, 21, 22, 23, 24), true},
		{"hourly with a hole", at(15, 16, 17, 18, 20, 21, 22, 23, 24), false},
	} {
		if got := fundingKnown(c.settled, 17*hourMS, 21*hourMS); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestSettleReadsRatesAfterTheTrade(t *testing.T) {
	at := utc(2025, 3, 1)
	if got := fundingEnd(at); got != at+dayMS {
		t.Errorf("rates end at %s", minuteOf(got))
	}
	if got := fundingEnd(holdoutStartMS - hourMS); got != holdoutStartMS {
		t.Errorf("rates end at %s", minuteOf(got))
	}
}

func TestSettleTruncationStaysInDiscovery(t *testing.T) {
	october, year := utc(2025, 10, 1), utc(2026, 10, 1)
	got := discoverySpans([]span{{october, holdoutStartMS + 31*dayMS}, {year, year + 90*dayMS}})
	if len(got) != 1 || got[0].from >= october || got[0].to != embargoStartMS {
		t.Fatalf("%+v", got)
	}
}
