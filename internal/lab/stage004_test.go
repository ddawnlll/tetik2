package lab

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const testGroup = "target_first_fvg|1h"

// itemsTrades gives one trade per cluster, so every trade is one item.
func itemsTrades(in, out []float64) []Trade {
	var trades []Trade
	add := func(value int8, r float64) {
		t := Trade{DecisionMS: int64(len(trades)) * 86_400_000, Symbol: "X", Cluster: fmt.Sprintf("c%04d", len(trades)), NetR: r}
		for i := range t.Conditions {
			t.Conditions[i] = -1
		}
		t.Conditions[0] = value
		trades = append(trades, t)
	}
	for _, r := range in {
		add(1, r)
	}
	for _, r := range out {
		add(0, r)
	}
	return trades
}

// wave alternates around a mean, so that the variance is known.
func wave(n int, mean, swing float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = mean + swing*float64(1-2*(i%2))
	}
	return out
}

func verdictOf(t *testing.T, trades []Trade, condition, word string) Verdict {
	t.Helper()
	verdicts, err := EvaluateR3(map[string][]Trade{testGroup: trades})
	if err != nil {
		t.Fatal(err)
	}
	if len(verdicts) != 72 {
		t.Fatalf("%d verdicts", len(verdicts))
	}
	for _, v := range verdicts {
		if v.CandidateID == testGroup+"|"+condition+"|"+word {
			return v
		}
	}
	t.Fatalf("no verdict for %s %s", condition, word)
	return Verdict{}
}

func TestR3BenjaminiHochberg72(t *testing.T) {
	// The limits are rank x 0.05 / 72: 0.000694, 0.001389, 0.002083, 0.002778,
	// 0.003472. Rank 3 fails its own limit, but rank 4 passes, so the first four
	// are rejected. Rank 5 is just above its limit.
	p := make([]float64, 72)
	for i := range p {
		p[i] = 1
	}
	p[10], p[20], p[30], p[40], p[50] = 0.0001, 0.0013, 0.0022, 0.0027, 0.0035
	got := []int{}
	for i, rejected := range benjaminiHochberg(p, 0.05) {
		if rejected {
			got = append(got, i)
		}
	}
	if !slices.Equal(got, []int{10, 20, 30, 40}) {
		t.Fatalf("rejected %v", got)
	}
	// Exactly at the limit counts.
	p = slices.Repeat([]float64{1}, 72)
	p[71] = 0.05 / 72
	if !benjaminiHochberg(p, 0.05)[71] {
		t.Fatal("a p-value at its limit was kept")
	}
	p[71] = math.Nextafter(0.05/72, 1)
	if slices.Contains(benjaminiHochberg(p, 0.05), true) {
		t.Fatal("a p-value above its limit was rejected")
	}
}

func TestR3ItemsAreClusterMeans(t *testing.T) {
	// Cluster a: in {1, 3} and out {5}. Cluster b: in {4}, unknown {100}.
	trades := []Trade{
		{Cluster: "a", NetR: 1, Conditions: [9]int8{1}}, {Cluster: "a", NetR: 3, Conditions: [9]int8{1}},
		{Cluster: "a", NetR: 5}, {Cluster: "b", NetR: 4, Conditions: [9]int8{1}}, {Cluster: "b", NetR: 100, Conditions: [9]int8{-1}},
	}
	v := verdictOf(t, trades, "htf_aligned", "take")
	if v.NIn != 2 || v.NOut != 1 || v.MeanIn != 3 || v.MeanOut != 5 || !v.Underpowered || v.PDiff != 1 {
		t.Fatalf("%+v", v)
	}
}

func TestR3UnderpoweredStaysInFamily(t *testing.T) {
	for _, tc := range []struct {
		in, out int
		under   bool
	}{{49, 200, true}, {50, 199, true}, {50, 200, false}} {
		v := verdictOf(t, itemsTrades(wave(tc.in, 2, 0.1), wave(tc.out, 0, 0.1)), "htf_aligned", "take")
		if v.Underpowered != tc.under || v.Promoted == tc.under || tc.under && v.PDiff != 1 {
			t.Errorf("%d in, %d out: %+v", tc.in, tc.out, v)
		}
	}
	// A p-value between 0.05/72 and 0.05 is not enough, however few candidates
	// have data: M stays 72.
	v := verdictOf(t, itemsTrades(wave(50, 0.42, 1), wave(200, 0, 1)), "htf_aligned", "take")
	if v.PDiff < 0.05/72 || v.PDiff > 0.05 || v.Promoted {
		t.Fatalf("%+v", v)
	}
	empty, err := EvaluateR3(nil)
	if err != nil || len(empty) != 72 {
		t.Fatalf("%d verdicts, %v", len(empty), err)
	}
	if _, err := EvaluateR3(map[string][]Trade{"other|1h": nil}); err == nil {
		t.Fatal("an unknown group was accepted")
	}
	if _, err := EvaluateR3(map[string][]Trade{testGroup: {{NetR: math.NaN()}}}); err == nil {
		t.Fatal("a NaN result was accepted")
	}
}

func TestR3SkipNegates(t *testing.T) {
	bad := itemsTrades(wave(60, -1, 0.5), wave(300, 0, 0.5))
	take, skip := verdictOf(t, bad, "htf_aligned", "take"), verdictOf(t, bad, "htf_aligned", "skip")
	if take.Promoted || !skip.Promoted || math.Abs(take.PDiff+skip.PDiff-1) > 1e-9 {
		t.Fatalf("take %+v\nskip %+v", take, skip)
	}
	if skip.MeanIn != 1 || take.MeanIn != -1 { // direction-adjusted
		t.Fatalf("means: take %v, skip %v", take.MeanIn, skip.MeanIn)
	}
}

func TestR3TakeNeedsPositiveMean(t *testing.T) {
	// Much better than the rest, but still losing.
	v := verdictOf(t, itemsTrades(wave(60, -0.2, 0.3), wave(300, -1, 0.3)), "htf_aligned", "take")
	if v.PDiff > 1e-6 || v.Promoted || v.PIn < 0.99 {
		t.Fatalf("%+v", v)
	}
	v = verdictOf(t, itemsTrades(wave(60, 0.2, 0.3), wave(300, -1, 0.3)), "htf_aligned", "take")
	if !v.Promoted || v.PIn > 0.05 {
		t.Fatalf("%+v", v)
	}
	// A skip needs no positive mean of its own.
	if v = verdictOf(t, itemsTrades(wave(60, 0.2, 0.3), wave(300, 1, 0.3)), "htf_aligned", "skip"); !v.Promoted {
		t.Fatalf("%+v", v)
	}
}

func TestR3UsesAllItems(t *testing.T) {
	trades := itemsTrades(wave(100, 0, 1), wave(400, 0, 1))
	before := verdictOf(t, trades, "htf_aligned", "take")
	for _, i := range []int{400, 450, 499} {
		changed := slices.Clone(trades)
		changed[i].NetR += 50
		if after := verdictOf(t, changed, "htf_aligned", "take"); after.PDiff == before.PDiff || after.NOut != 400 {
			t.Errorf("item %d is ignored: %+v", i+1, after)
		}
	}
}

// correlatedWorld has several trades on each day whose results have correlation
// 0.4, and conditions that hold for streaks of days. Nothing predicts anything.
func correlatedWorld(days int) map[string][]Trade {
	groups := map[string][]Trade{}
	for _, group := range groupKeys() {
		rng := NewStream("test|world|" + group)
		state := [9]float64{}
		for day := range days {
			common := rng.NormFloat64()
			for i := range state {
				state[i] = 0.7*state[i] + rng.NormFloat64()
			}
			for n := range 2 {
				t := Trade{DecisionMS: int64(day)*86_400_000 + int64(n), Symbol: fmt.Sprintf("S%d", n), Cluster: fmt.Sprintf("d%05d", day),
					NetR: -0.05 + math.Sqrt(0.4)*common + math.Sqrt(0.6)*rng.NormFloat64()}
				for i := range t.Conditions {
					if state[i]+0.5*rng.NormFloat64() > 0.4 {
						t.Conditions[i] = 1
					}
					if rng.IntN(50) == 0 {
						t.Conditions[i] = -1
					}
				}
				groups[group] = append(groups[group], t)
			}
		}
	}
	return groups
}

func TestRotationPreservesOutcomes(t *testing.T) {
	groups := correlatedWorld(100)
	before := correlatedWorld(100)
	key := func(rows [][9]int8) string {
		text := make([]string, len(rows))
		for i, row := range rows {
			text[i] = fmt.Sprint(row)
		}
		slices.Sort(text)
		return strings.Join(text, "")
	}
	rows := func(trades []Trade) (out [][9]int8) {
		for _, trade := range trades {
			out = append(out, trade.Conditions)
		}
		return out
	}
	offsets := map[int]bool{}
	for rotation := range 200 {
		got, moved := rotate(groups, 4100, rotation)
		for group, trades := range got {
			original, n := groups[group], len(trades)
			offset := moved[group]
			if low := (n + 9) / 10; offset < low || offset > n-low {
				t.Fatalf("offset %d of %d", offset, n)
			}
			offsets[offset] = true
			for i, trade := range trades {
				plain, want := trade, original[i]
				plain.Conditions, want.Conditions = [9]int8{}, [9]int8{}
				if plain != want {
					t.Fatalf("trade %d changed: %+v, want %+v", i, plain, want)
				}
				if trade.Conditions != original[(i+offset)%n].Conditions {
					t.Fatalf("row %d is not the row %d later", i, offset)
				}
			}
			if key(rows(trades)) != key(rows(original)) {
				t.Fatal("the set of condition rows changed")
			}
		}
		again, _ := rotate(groups, 4100, rotation)
		if !reflect.DeepEqual(got, again) {
			t.Fatal("the rotation is not reproducible")
		}
	}
	if !reflect.DeepEqual(groups, before) {
		t.Fatal("rotate changed its input")
	}
	if len(offsets) < 100 {
		t.Fatalf("only %d different offsets", len(offsets))
	}
}

func TestRotationNullOnCorrelatedWorld(t *testing.T) {
	groups := correlatedWorld(450)
	const rotations = 2_000
	var alarms, brokenAlarms atomic.Int64
	var wait sync.WaitGroup
	workers := runtime.GOMAXPROCS(0)
	for worker := range workers {
		wait.Go(func() {
			for rotation := worker; rotation < rotations; rotation += workers {
				labels, _ := rotate(groups, 4100, rotation)
				verdicts, err := EvaluateR3(labels)
				if err != nil {
					t.Error(err)
					return
				}
				if slices.ContainsFunc(verdicts, func(v Verdict) bool { return v.Promoted }) {
					alarms.Add(1)
				}
				// The broken learner promotes on any single p-value below 0.05.
				if slices.ContainsFunc(verdicts, func(v Verdict) bool { return v.PDiff <= 0.05 }) {
					brokenAlarms.Add(1)
				}
			}
		})
	}
	wait.Wait()
	false1, broken := int(alarms.Load()), int(brokenAlarms.Load())
	if !calibrationGatePass(false1, rotations) {
		t.Errorf("R3 raised %d false alarms in %d rotations", false1, rotations)
	}
	if calibrationGatePass(broken, rotations) {
		t.Errorf("the broken learner passed with %d false alarms", broken)
	}
	t.Logf("R3 %d, broken %d of %d", false1, broken, rotations)
}

// calibrationDB stores the synthetic world in the real schema.
func calibrationDB(t *testing.T, days int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "episodes.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	schema, err := os.ReadFile(filepath.Join("..", "..", "docs", "lab", "004-schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	hash := strings.Repeat("a", 64)
	for id, stage := range []string{"plan", "settle"} {
		exec(`INSERT INTO runs VALUES (?,?,?,?,?,'{}',1)`, id+1, stage, hash, hash, strings.Repeat("b", 40))
	}
	id := 0
	for group, trades := range correlatedWorld(days) {
		setup, timeframe, _ := strings.Cut(group, "|")
		for i, trade := range trades {
			id++
			split := "discovery"
			if i == len(trades)-1 {
				split = "embargo" // must be ignored
			}
			exec(`INSERT INTO signals VALUES (?,1,?,?,?,'long',?,?,?,?,10,9,12,1,'armed',NULL,'{}')`, id, trade.Symbol, setup, timeframe, trade.DecisionMS, trade.DecisionMS+10, trade.Cluster, split)
			for c, value := range trade.Conditions {
				if value < 0 {
					exec(`INSERT INTO conditions VALUES (?,?,NULL,NULL)`, id, conditions004[c])
				} else {
					exec(`INSERT INTO conditions VALUES (?,?,?,0)`, id, conditions004[c], value)
				}
			}
			exec(`INSERT INTO outcomes (signal_id,run_id,fill,opened_ms,closed_ms,exit_e8,exit_reason,gross_r_ppm,fee_r_ppm,slip_r_ppm,funding_r_ppm,mae_r_ppm,mfe_r_ppm) VALUES (?,2,'filled',?,?,1,'stop',?,0,0,0,0,0)`,
				id, trade.DecisionMS, trade.DecisionMS, int64(trade.NetR*1e6))
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRotationCalibrateReport(t *testing.T) {
	db := calibrationDB(t, 40)
	groups, err := loadTrades(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	for group, want := range correlatedWorld(40) {
		got := groups[group]
		if len(got) != len(want)-1 {
			t.Fatalf("%s: %d trades, want %d", group, len(got), len(want)-1)
		}
		for i := range got {
			if got[i].DecisionMS != want[i].DecisionMS || got[i].Symbol != want[i].Symbol || got[i].Cluster != want[i].Cluster || got[i].Conditions != want[i].Conditions || math.Abs(got[i].NetR-want[i].NetR) > 1e-6 {
				t.Fatalf("trade %d: %+v, want %+v", i, got[i], want[i])
			}
		}
	}

	run := func(workers int) (Calibration, string) {
		out := t.TempDir()
		if err := os.MkdirAll(filepath.Join(out, "results"), 0o755); err != nil {
			t.Fatal(err)
		}
		result, err := Calibrate(context.Background(), CalibrateConfig{DB: db, OutDir: out, Commit: "c", Command: "test", Workers: workers, Rotations: 3})
		if err != nil {
			t.Fatal(err)
		}
		trials, err := os.ReadFile(filepath.Join(out, "trials.jsonl"))
		if err != nil || strings.Count(string(trials), "\n") != 10 || strings.Count(string(trials), `"experiment_id":"004b"`) != 10 {
			t.Fatalf("trial lines: %v\n%s", err, trials)
		}
		report, err := os.ReadFile(filepath.Join(out, "004-stage-b.md"))
		if err != nil {
			t.Fatal(err)
		}
		return result, string(report)
	}
	one, report := run(1)
	two, _ := run(2)
	if one.Digest != two.Digest || len(one.Digest) != 64 || !reflect.DeepEqual(one.Seeds, two.Seeds) {
		t.Fatalf("the worker count changed the result: %s, %s", one.Digest, two.Digest)
	}
	if one.Rotations != 30 || len(one.Seeds) != 10 || one.Seeds[0].Seed != 4100 || one.Seeds[9].Seed != 4109 || len(one.Detection) != 3 {
		t.Fatalf("%+v", one)
	}
	if !strings.Contains(report, "Verdict: "+one.Verdict) || strings.Count(report, one.Digest) != 2 {
		t.Fatalf("report:\n%s", report)
	}
	// The report covers rotated labels only and must not hint at real results.
	for _, forbidden := range []string{"mean", "win rate", "htf_aligned"} {
		if strings.Contains(strings.ToLower(report), forbidden) {
			t.Errorf("the report mentions %q", forbidden)
		}
	}
}

func TestRotationDetectsInjectedEffect(t *testing.T) {
	groups := correlatedWorld(450)
	got, err := calibrateSeed(t.Context(), groups, 4100, 40)
	if err != nil {
		t.Fatal(err)
	}
	if got.Injected != 40 || got.PoweredMinimum < 36 || len(got.Detected) != len(effects004) {
		t.Fatalf("%+v", got)
	}
	// More effect is found more often, and half an R is found in most rotations.
	if !slices.IsSorted(got.Detected) || got.Detected[0] == got.Detected[2] || got.Detected[2] < 20 || got.FalseAlarms > 10 {
		t.Fatalf("%+v", got)
	}
}

func TestRotationHidesGroupsTooSmall(t *testing.T) {
	groups := map[string][]Trade{testGroup: {{Symbol: "X", Cluster: "a", NetR: 1, Conditions: [9]int8{1, 0, 1}}}}
	got, _ := rotate(groups, 4100, 0)
	if got[testGroup][0].Conditions != [9]int8{-1, -1, -1, -1, -1, -1, -1, -1, -1} {
		t.Fatalf("a real label survived: %+v", got)
	}
}
