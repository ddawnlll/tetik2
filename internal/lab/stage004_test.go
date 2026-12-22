package lab

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"tetik/internal/edge"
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
	// Better than the rest and above zero, but not reliably above zero.
	v = verdictOf(t, itemsTrades(wave(60, 0.05, 1), wave(300, -2, 0.3)), "htf_aligned", "take")
	if v.PDiff > 1e-6 || v.MeanIn <= 0 || v.PIn < 0.06 || v.PIn > 0.49 || v.Promoted {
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
				t := Trade{DecisionMS: int64(day) * 86_400_000, Symbol: fmt.Sprintf("S%d", n), Cluster: fmt.Sprintf("d%05d", day),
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
	t.Parallel()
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
	// The stream key is fixed by the card, so the offsets are too. They come
	// from SHA-256 of "tetik-lab-v1|004B|seed|rotation|setup|timeframe".
	small := map[string][]Trade{}
	for _, key := range groupKeys() {
		small[key] = groups[key][:11]
	}
	drawn := map[int]bool{}
	for rotation := range 200 {
		for _, seed := range []uint64{4100, 4101} {
			_, moved := rotate(small, seed, rotation)
			for key, offset := range moved {
				if want := 2 + NewStream(fmt.Sprintf("004B|%d|%d|%s", seed, rotation, key)).IntN(8); offset != want {
					t.Fatalf("offset %d for %s, want %d", offset, key, want)
				}
				drawn[offset] = true
			}
		}
	}
	for offset := 2; offset <= 9; offset++ {
		if !drawn[offset] {
			t.Errorf("offset %d of 11 is never drawn", offset)
		}
	}
	if len(drawn) != 8 {
		t.Errorf("offsets %v", drawn)
	}
}

// TestRotationNeverUsesRealLabels plants a huge effect in the real labels. A
// run that looked at them would raise an alarm in every rotation.
func TestRotationNeverUsesRealLabels(t *testing.T) {
	t.Parallel()
	groups := map[string][]Trade{}
	for g, key := range groupKeys() {
		rng := NewStream(fmt.Sprintf("test|planted|%d", g))
		for i := range 600 {
			trade := Trade{DecisionMS: int64(i), Symbol: "X", Cluster: fmt.Sprintf("c%d", i)}
			for c := range trade.Conditions {
				if rng.IntN(3) == 0 {
					trade.Conditions[c] = 1
				}
			}
			trade.NetR = rng.NormFloat64() + 3*float64(trade.Conditions[0])
			groups[key] = append(groups[key], trade)
		}
	}
	real, err := EvaluateR3(groups)
	if err != nil || !slices.ContainsFunc(real, func(v Verdict) bool { return v.Promoted }) {
		t.Fatalf("the planted effect is not visible: %v", err)
	}
	got, err := calibrateSeed(t.Context(), groups, 4100, 60)
	if err != nil || got.FalseAlarms > 12 || got.FalsePerTrade > 12 {
		t.Fatalf("%+v %v", got, err)
	}
}

// TestRotationSeedCounts repeats the counts of one seed step by step.
func TestRotationSeedCounts(t *testing.T) {
	t.Parallel()
	groups := correlatedWorld(450)
	const rotations = 25
	want := SeedResult{Seed: 4103, Rotations: rotations, Detected: make([]int, 3), PoweredMinimum: 72}
	any := func(verdicts []Verdict) bool {
		return slices.ContainsFunc(verdicts, func(v Verdict) bool { return v.Promoted })
	}
	evaluate := func(groups map[string][]Trade, single bool) []Verdict {
		t.Helper()
		verdicts, err := evaluate004(groups, single)
		if err != nil {
			t.Fatal(err)
		}
		return verdicts
	}
	for rotation := range rotations {
		labels, _ := rotate(groups, 4103, rotation)
		plain := evaluate(labels, false)
		if any(plain) {
			want.FalseAlarms++
		}
		// One cluster per trade is what "per single trade" means.
		apart := map[string][]Trade{}
		for key, trades := range labels {
			for i, trade := range trades {
				trade.Cluster = fmt.Sprint(i)
				apart[key] = append(apart[key], trade)
			}
		}
		if any(evaluate(apart, false)) {
			want.FalsePerTrade++
		}
		var takes []int
		powered := 0
		for i, v := range plain {
			if !v.Underpowered {
				powered++
				if strings.HasSuffix(v.CandidateID, "|take") {
					takes = append(takes, i)
				}
			}
		}
		want.PoweredMinimum = min(want.PoweredMinimum, powered)
		want.Injected++
		target := takes[NewStream(fmt.Sprintf("004B|4103|%d|inject", rotation)).IntN(len(takes))]
		part := strings.Split(plain[target].CandidateID, "|")
		condition := slices.Index(conditions004, part[2])
		for e, effect := range []float64{0.25, 0.35, 0.5} {
			changed := map[string][]Trade{}
			for key, trades := range labels {
				changed[key] = slices.Clone(trades)
				for i := range trades {
					if key == part[0]+"|"+part[1] && trades[i].Conditions[condition] == 1 {
						changed[key][i].NetR += effect
					}
				}
			}
			if evaluate(changed, false)[target].Promoted {
				want.Detected[e]++
			}
		}
	}
	got, err := calibrateSeed(t.Context(), groups, 4103, rotations)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v, %v", got, want, err)
	}
	if want.FalsePerTrade == want.FalseAlarms {
		t.Fatal("the fixture cannot tell trades from clusters")
	}
}

func TestRotationVerdictFollowsTheGate(t *testing.T) {
	seeds := func(alarms, perTrade, powered int) []SeedResult {
		var out []SeedResult
		for i := range seeds004 {
			out = append(out, SeedResult{Seed: firstSeed004 + uint64(i), Rotations: 1000, FalseAlarms: alarms, FalsePerTrade: perTrade, Injected: powered, Detected: []int{1, 2, 3}})
		}
		return out
	}
	for _, c := range []struct {
		alarms, perTrade int
		want             string
	}{{10, 900, "PASS"}, {50, 0, "PASS"}, {65, 0, "FAIL"}, {200, 0, "FAIL"}} {
		got, err := summarize(nil, "d", seeds(c.alarms, c.perTrade, 1000))
		if err != nil || got.Verdict != c.want || got.FalseAlarms != 10*c.alarms || got.FalsePerTrade != 10*c.perTrade || got.Rotations != 10_000 {
			t.Errorf("%d alarms: %+v, %v", c.alarms, got, err)
		}
	}
	// No candidate could be promoted at all, so nothing was tested.
	if got, err := summarize(nil, "d", seeds(0, 0, 0)); err == nil {
		t.Errorf("a run without enough data gave %s", got.Verdict)
	}
}

func TestRotationNullOnCorrelatedWorld(t *testing.T) {
	t.Parallel()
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
				// The broken learner ignores that trades of one day move together.
				single, err := evaluate004(labels, true)
				if err != nil {
					t.Error(err)
					return
				}
				if slices.ContainsFunc(single, func(v Verdict) bool { return v.Promoted }) {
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
	id := 1_000_000 // counts down, so the order must come from time and symbol
	for group, trades := range correlatedWorld(days) {
		setup, timeframe, _ := strings.Cut(group, "|")
		for i, trade := range trades {
			id--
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
	t.Parallel()
	db := calibrationDB(t, 450)
	groups, err := loadTrades(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	for group, want := range correlatedWorld(450) {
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

	// Any missing piece stops the run.
	for name, query := range map[string]string{
		"labels of a trade":       `DELETE FROM conditions WHERE signal_id = 999993`,
		"one label":               `DELETE FROM conditions WHERE signal_id = 999993 AND condition_id = 'vol_high'`,
		"the outcome of a signal": `DELETE FROM outcomes WHERE signal_id = 999993`,
	} {
		broken := filepath.Join(t.TempDir(), "broken.sqlite")
		data, err := os.ReadFile(db)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(broken, data, 0o600); err != nil {
			t.Fatal(err)
		}
		handle, err := sql.Open("sqlite", broken)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := handle.Exec(query); err != nil {
			t.Fatal(err)
		}
		handle.Close()
		if _, err := loadTrades(t.Context(), broken); err == nil {
			t.Errorf("%s can be missing", name)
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
		if _, err := Calibrate(context.Background(), CalibrateConfig{DB: db, OutDir: out, Commit: "c", Command: "test", Workers: workers, Rotations: 3}); err == nil {
			t.Fatal("Stage B ran twice on the same episodes")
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

const testPlan = "4865306d89b1e2384392b97253dcfd77bcbd8acbde67ed02933c186a96a47b01"

// world is a small settled database with its market.
type world struct {
	t      *testing.T
	cfg    StageConfig
	db     *sql.DB
	market *sql.DB
	id     int
}

const (
	worldStart   = int64(1_709_251_200_000) // 2024-03-01
	holdoutStart = int64(1_764_547_200_000) // 2025-12-01
)

func openDB(t *testing.T, path, schema string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return db
}

func newWorld(t *testing.T) *world {
	t.Helper()
	dir := t.TempDir()
	schema, err := os.ReadFile(filepath.Join("..", "..", "docs", "lab", "004-schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "results"), 0o755); err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, cfg: StageConfig{DB: filepath.Join(dir, "e.sqlite"), Market: filepath.Join(dir, "m.sqlite"), OutDir: dir, PlanSHA256: testPlan, Commit: strings.Repeat("b", 40), Command: "test"}}
	w.db = openDB(t, w.cfg.DB, string(schema))
	w.market = openDB(t, w.cfg.Market, `CREATE TABLE candles (symbol TEXT, interval TEXT, open_ms INTEGER, open_e8 INTEGER, high_e8 INTEGER, low_e8 INTEGER, close_e8 INTEGER, quote_volume_e8 INTEGER, PRIMARY KEY (symbol, interval, open_ms));
		CREATE TABLE funding (symbol TEXT, funding_ms INTEGER, rate_ppb INTEGER, PRIMARY KEY (symbol, funding_ms));`)
	hash := strings.Repeat("a", 64)
	w.exec(w.db, `INSERT INTO runs VALUES (1,'plan',?,?,?,'{}',1)`, testPlan, hash, w.cfg.Commit)
	w.exec(w.db, `INSERT INTO runs VALUES (2,'settle',?,?,?,'{"split":"discovery","costs":{"MakerBPS":2,"TakerBPS":5,"SlipBTCBPS":2,"SlipAltBPS":5}}',1)`, testPlan, hash, w.cfg.Commit)
	return w
}

func (w *world) exec(db interface {
	Exec(string, ...any) (sql.Result, error)
}, query string, args ...any) {
	w.t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		w.t.Fatal(err)
	}
}

// batch runs fill in one transaction.
func (w *world) batch(db *sql.DB, fill func(*sql.Tx)) {
	w.t.Helper()
	tx, err := db.Begin()
	if err != nil {
		w.t.Fatal(err)
	}
	defer tx.Rollback()
	fill(tx)
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
}

// signal stores one armed long target_first_fvg 1h signal: entry 100, stop 98,
// target 104. Only the first condition is known.
func (w *world) signal(tx *sql.Tx, at int64, cluster, split string, in bool) int {
	w.t.Helper()
	w.id++
	w.exec(tx, `INSERT INTO signals VALUES (?,1,'XUSDT','target_first_fvg','1h','long',?,?,?,?,10000000000,9800000000,10400000000,100000000,'armed',NULL,'{}')`, w.id, at, at+12*3_600_000, cluster, split)
	for c, name := range conditions004 {
		if c == 0 {
			w.exec(tx, `INSERT INTO conditions VALUES (?,?,?,0)`, w.id, name, in)
		} else {
			w.exec(tx, `INSERT INTO conditions VALUES (?,?,NULL,NULL)`, w.id, name)
		}
	}
	return w.id
}

func (w *world) bar(tx *sql.Tx, at int64, o, h, l, c float64) {
	w.t.Helper()
	e := func(v float64) int64 { return int64(math.Round(v * 1e8)) }
	w.exec(tx, `INSERT INTO candles VALUES ('XUSDT','5m',?,?,?,?,?,1)`, at, e(o), e(h), e(l), e(c))
}

func (w *world) funding(from, to int64) {
	w.batch(w.market, func(tx *sql.Tx) {
		for at := from; at < to; at += 8 * 3_600_000 {
			w.exec(tx, `INSERT INTO funding VALUES ('XUSDT',?,0)`, at)
		}
	})
}

// discovery stores 80 trades with and 240 without the condition, one per
// cluster, and a flat noisy month of prices. The condition adds edge.
func (w *world) discovery(edgeR float64) {
	rng := NewStream("test|discovery")
	w.batch(w.db, func(tx *sql.Tx) {
		for i := range 320 {
			in := i%4 == 0
			net := -0.05 + 0.8*rng.NormFloat64()
			if in {
				net += edgeR
			}
			at := worldStart + int64(i+1)*2*3_600_000
			id := w.signal(tx, at, fmt.Sprintf("c%04d", i), "discovery", in)
			w.exec(tx, `INSERT INTO outcomes (signal_id,run_id,fill,opened_ms,closed_ms,exit_e8,exit_reason,gross_r_ppm,fee_r_ppm,slip_r_ppm,funding_r_ppm,mae_r_ppm,mfe_r_ppm) VALUES (?,2,'filled',?,?,1,'stop',?,30000,20000,0,0,0)`,
				id, at, at, int64(net*1e6)+50_000)
		}
	})
	w.batch(w.market, func(tx *sql.Tx) {
		price := 100.0
		for at := worldStart; at < worldStart+33*dayMS; at += 300_000 {
			next := 100 + 0.98*(price-100) + 0.2*rng.NormFloat64()
			w.bar(tx, at, price, max(price, next)+0.1, min(price, next)-0.1, next)
			price = next
		}
	})
	w.funding(worldStart-dayMS, worldStart+34*dayMS)
}

// holdout stores one signal per day. Those with the condition reach the target
// and the others the stop.
func (w *world) holdout(in, out int) {
	w.batch(w.db, func(tx *sql.Tx) {
		for i := range in + out {
			at := holdoutStart + int64(i)*dayMS
			w.signal(tx, at, fmt.Sprintf("h%04d", i), "holdout", i < in)
		}
	})
	w.batch(w.market, func(tx *sql.Tx) {
		for i := range in + out {
			at := holdoutStart + int64(i)*dayMS
			w.bar(tx, at, 100, 100, 99, 99.5)
			// A little noise, so that the variance is not zero.
			if w.bar(tx, at+300_000, 99.5, 100, 99, 100); i < in {
				w.bar(tx, at+600_000, 100, 105, 99.5, 104)
			} else {
				w.bar(tx, at+600_000, 98-0.1*float64(i%5), 99, 90, 95)
			}
		}
	})
	w.funding(holdoutStart-dayMS, holdoutStart+int64(in+out+2)*dayMS)
}

func (w *world) stageB(change func(*Calibration)) {
	w.t.Helper()
	digest, err := edge.Digest(w.t.Context(), w.cfg.DB)
	if err != nil {
		w.t.Fatal(err)
	}
	b := Calibration{EpisodeDigest: digest, Rotations: 10_000, FalseAlarms: 100, Verdict: "PASS"}
	if change != nil {
		change(&b)
	}
	encoded, err := json.Marshal(b)
	if err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.cfg.OutDir, "results", "004b.json"), encoded, 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) mustDiscover() Discovery {
	w.t.Helper()
	w.stageB(nil)
	got, err := Discover(w.t.Context(), w.cfg)
	if err != nil {
		w.t.Fatal(err)
	}
	return got
}

func (w *world) count(query string) (n int) {
	w.t.Helper()
	if err := w.db.QueryRow(query).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *world) sealed() {
	w.t.Helper()
	if n := w.count(`SELECT (SELECT COUNT(*) FROM holdout_opens) + (SELECT COUNT(*) FROM outcomes JOIN signals USING (signal_id) WHERE split = 'holdout')`); n != 0 {
		w.t.Fatalf("the holdout was touched: %d rows", n)
	}
}

const planted = "target_first_fvg|1h|htf_aligned|take"

func TestDiscoverRequiresStageBPass(t *testing.T) {
	w := newWorld(t)
	w.discovery(1)
	if _, err := Discover(t.Context(), w.cfg); err == nil {
		t.Fatal("ran without Stage B")
	}
	for name, change := range map[string]func(*Calibration){
		"FAIL":            func(b *Calibration) { b.Verdict = "FAIL" },
		"no verdict":      func(b *Calibration) { b.Verdict = "" },
		"a short run":     func(b *Calibration) { b.Rotations, b.FalseAlarms = 100, 1 },
		"a wrong verdict": func(b *Calibration) { b.FalseAlarms = 900 },
		"other episodes":  func(b *Calibration) { b.EpisodeDigest = strings.Repeat("c", 64) },
	} {
		w.stageB(change)
		if _, err := Discover(t.Context(), w.cfg); err == nil {
			t.Errorf("ran after %s", name)
		}
	}
	other := w.cfg
	other.PlanSHA256 = strings.Repeat("d", 64)
	w.stageB(nil)
	if _, err := Discover(t.Context(), other); err == nil {
		t.Error("ran for another plan")
	}
	if _, err := os.Stat(filepath.Join(w.cfg.OutDir, "trials.jsonl")); err == nil {
		t.Error("a refused run was logged as a trial")
	}
	// None of the refusals used up the single run.
	if got := w.mustDiscover(); !slices.Equal(got.Survivors, []string{planted}) {
		t.Fatalf("survivors %v", got.Survivors)
	}
}

func TestDiscoverRunsOnce(t *testing.T) {
	w := newWorld(t)
	w.discovery(1)
	first := w.mustDiscover()
	if len(first.Candidates) != 72 || len(first.Baselines) != 4 || !slices.Equal(first.Survivors, []string{planted}) {
		t.Fatalf("%+v", first)
	}
	report, err := os.ReadFile(filepath.Join(w.cfg.OutDir, "004-report.md"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(report), "| take ") + strings.Count(string(report), " take |") + strings.Count(string(report), " skip |"); n < 72 || !strings.Contains(string(report), first.SurvivorsSHA256) {
		t.Fatalf("%d candidates in the report:\n%s", n, report)
	}
	base := first.Baselines[slices.IndexFunc(first.Baselines, func(b Baseline) bool { return b.Group == testGroup })]
	if base.Trades != 320 || math.Abs(base.AlwaysMeanR-base.AlwaysDoubleSlip-0.02) > 1e-9 || base.RandomMeanR == 0 {
		t.Fatalf("%+v", base)
	}
	again := func(name string) {
		t.Helper()
		if _, err := Discover(t.Context(), w.cfg); err == nil {
			t.Errorf("ran again %s", name)
		}
	}
	again("at once")
	if err := os.Remove(filepath.Join(w.cfg.OutDir, "results", "004c.json")); err != nil {
		t.Fatal(err)
	}
	again("without the result file")
	trials := filepath.Join(w.cfg.OutDir, "trials.jsonl")
	log, err := os.ReadFile(trials)
	if err != nil || strings.Count(string(log), "\n") != 1 {
		t.Fatalf("%v\n%s", err, log)
	}
	if err := os.Remove(trials); err != nil {
		t.Fatal(err)
	}
	again("without the trial log")
	// A rebuilt database is unmarked, but the trial log knows its digest.
	if err := os.WriteFile(trials, log, 0o600); err != nil {
		t.Fatal(err)
	}
	w.exec(w.db, `PRAGMA user_version = 0`)
	again("on a rebuilt database")
}

func TestHoldoutRequiresMatchingSurvivorHash(t *testing.T) {
	w := newWorld(t)
	w.discovery(1)
	w.holdout(30, 50)
	if _, err := OpenHoldout(t.Context(), w.cfg); err == nil {
		t.Fatal("opened before Stage C")
	}
	c := w.mustDiscover()
	path := filepath.Join(w.cfg.OutDir, "results", "004c.json")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	approved := w.cfg
	approved.SurvivorsSHA256, approved.ApprovedBy = c.SurvivorsSHA256, "test owner"
	refuse := func(name string, cfg StageConfig) {
		t.Helper()
		if _, err := OpenHoldout(t.Context(), cfg); err == nil {
			t.Errorf("opened with %s", name)
		}
		w.sealed()
		if _, err := os.Stat(filepath.Join(cfg.OutDir, "results", "004d.json")); err == nil {
			t.Errorf("a refusal for %s left a result file", name)
		}
	}
	refuse("no hash", w.cfg)
	wrong := approved
	wrong.SurvivorsSHA256 = strings.Repeat("0", 64)
	refuse("a wrong hash", wrong)
	wrong = approved
	wrong.ApprovedBy = ""
	refuse("no approver", wrong)
	wrong = approved
	wrong.PlanSHA256 = strings.Repeat("d", 64)
	refuse("another plan", wrong)
	// The list was changed after the approval.
	changed := strings.Replace(string(original), `"`+planted+`"`, `"`+planted+`", "target_first_fvg|1h|vol_high|take"`, 1)
	if err := os.WriteFile(path, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	refuse("a changed list", approved)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenHoldout(t.Context(), approved); err != nil {
		t.Fatal(err)
	}
}

func TestHoldoutOpensOnce(t *testing.T) {
	w := newWorld(t)
	w.discovery(1)
	w.holdout(30, 50)
	w.cfg.SurvivorsSHA256, w.cfg.ApprovedBy = w.mustDiscover().SurvivorsSHA256, "test owner"
	got, err := OpenHoldout(t.Context(), w.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Results) != 1 || got.Results[0].CandidateID != planted || got.Results[0].Verdict != "confirmed" || got.Results[0].NIn != 30 || got.Results[0].NOut != 50 || got.Results[0].MeanIn < 1.9 {
		t.Fatalf("%+v", got)
	}
	if n := w.count(`SELECT COUNT(*) FROM holdout_opens WHERE survivors_json = '["` + planted + `"]' AND approved_by = 'test owner'`); n != 1 {
		t.Fatalf("%d opening rows", n)
	}
	path := filepath.Join(w.cfg.OutDir, "results", "004d.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Exactly the format of the card.
	var file map[string]any
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	keys := slices.Sorted(maps.Keys(file))
	row := slices.Sorted(maps.Keys(file["results"].([]any)[0].(map[string]any)))
	if !slices.Equal(keys, []string{"plan_sha256", "results", "survivors_sha256"}) || !slices.Equal(row, []string{"candidate_id", "mean_in", "n_in", "n_out", "p", "verdict"}) {
		t.Fatalf("%v %v", keys, row)
	}
	if _, err := OpenHoldout(t.Context(), w.cfg); err == nil {
		t.Fatal("opened twice")
	}
	// Also without the result file.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenHoldout(t.Context(), w.cfg); err == nil {
		t.Fatal("opened twice")
	}
}

func TestHoldoutNoSurvivorsStaysSealed(t *testing.T) {
	w := newWorld(t)
	w.discovery(0)
	w.holdout(30, 50)
	c := w.mustDiscover()
	if len(c.Survivors) != 0 {
		t.Fatalf("survivors %v", c.Survivors)
	}
	report, err := os.ReadFile(filepath.Join(w.cfg.OutDir, "004-report.md"))
	if err != nil || !strings.Contains(string(report), "No edge found") {
		t.Fatalf("%v\n%s", err, report)
	}
	w.cfg.SurvivorsSHA256, w.cfg.ApprovedBy = c.SurvivorsSHA256, "test owner"
	if _, err := OpenHoldout(t.Context(), w.cfg); err == nil || !strings.Contains(err.Error(), "no edge found") {
		t.Fatalf("opened without survivors: %v", err)
	}
	w.sealed()
}

func TestHoldoutInconclusiveIsNotPass(t *testing.T) {
	var take, skip, other edge.Candidate
	for _, c := range family004 {
		switch c.ID {
		case planted:
			take = c
		case strings.Replace(planted, "take", "skip", 1):
			skip = c
		case strings.Replace(planted, "htf_aligned", "vol_high", 1):
			other = c
		}
	}
	verdict := func(in, out []float64, candidates ...edge.Candidate) string {
		t.Helper()
		got, err := confirm(map[string][]Trade{testGroup: itemsTrades(in, out)}, candidates)
		if err != nil {
			t.Fatal(err)
		}
		if got[0].Verdict == "inconclusive" && got[0].P != 1 {
			t.Errorf("inconclusive with p %v", got[0].P)
		}
		return got[0].Verdict
	}
	for _, c := range []struct {
		name string
		got  string
		want string
	}{
		{"19 in", verdict(wave(19, 2, 0.1), wave(100, 0, 0.1), take), "inconclusive"},
		{"39 out", verdict(wave(100, 2, 0.1), wave(39, 0, 0.1), take), "inconclusive"},
		{"20 in, 40 out", verdict(wave(20, 2, 0.1), wave(40, 0, 0.1), take), "confirmed"},
		{"losing take", verdict(wave(20, -1, 0.1), wave(40, -2, 0.1), take), "failed"},
		{"skip", verdict(wave(20, -1, 0.1), wave(40, 0, 0.1), skip), "confirmed"},
		{"skip of a winner", verdict(wave(20, 1, 0.1), wave(40, 0, 0.1), skip), "failed"},
		// p is about 0.035: enough alone, not in a family of two, although
		// the second survivor has no items.
		{"alone", verdict(wave(40, 0.35, 1), wave(80, 0, 1), take), "confirmed"},
		{"family of two", verdict(wave(40, 0.35, 1), wave(80, 0, 1), take, other), "failed"},
	} {
		if c.got != c.want {
			t.Errorf("%s: %s, want %s", c.name, c.got, c.want)
		}
	}
}

// driftWorld is a rising market for a quarter, and random long entries in it
// that the drift control itself simulates. choose picks one of three.
func driftPass(t *testing.T, choose func([]float64) float64) (passed, positive, sets int) {
	t.Helper()
	w := newWorld(t)
	const days = 95
	rng := NewStream("test|drift")
	w.batch(w.market, func(tx *sql.Tx) {
		price := 100.0
		for at := worldStart; at < worldStart+days*dayMS; at += 300_000 {
			next := price * (1 + 0.00006 + 0.0012*rng.NormFloat64())
			w.bar(tx, at, price, max(price, next)*1.0003, min(price, next)*0.9997, next)
			price = next
		}
	})
	w.funding(worldStart-dayMS, worldStart+days*dayMS)
	costs := edge.Costs{MakerBPS: 2, TakerBPS: 5, SlipBTCBPS: 2, SlipAltBPS: 5}
	const perSet = 80
	sets = 40
	var trades []edge.ControlTrade
	for i := range sets * perSet {
		trades = append(trades, edge.ControlTrade{ID: int64(i), Symbol: "XUSDT", Timeframe: "1h", Side: "long",
			OpenedMS: worldStart + int64(i%90)*dayMS, Entry: 100e8, Stop: 98e8, Target: 104e8})
	}
	run := func(name string, draws int) map[int64]float64 {
		got, err := edge.DriftControls(t.Context(), w.cfg.Market, trades, costs, draws, func(id int64, draw int) *rand.Rand {
			return NewStream(fmt.Sprintf("test|%s|%d|%d", name, id, draw))
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	picks := []map[int64]float64{run("a", 1), run("b", 1), run("c", 1)}
	controls := run("control", driftDraws)
	for set := range sets {
		var list []episode
		var in runningStat
		for i := set * perSet; i < (set+1)*perSet; i++ {
			e := episode{Control: trades[i]}
			e.NetR = choose([]float64{picks[0][int64(i)], picks[1][int64(i)], picks[2][int64(i)]})
			e.Cluster, e.Conditions[0] = fmt.Sprint(i/2), 1
			in.Add(e.NetR)
			list = append(list, e)
		}
		test, err := driftTest(list, 0, controls)
		if err != nil {
			t.Fatal(err)
		}
		if test.NIn != perSet/2 {
			t.Fatalf("%d clusters", test.NIn)
		}
		if test.P <= alpha004 {
			passed++
		}
		if oneSampleGreater(in).P <= alpha004 {
			positive++
		}
	}
	return passed, positive, sets
}

func TestDriftControlRejectsPureDrift(t *testing.T) {
	passed, positive, sets := driftPass(t, func(r []float64) float64 { return r[0] })
	t.Logf("%d of %d sets pass the control, %d look profitable", passed, sets, positive)
	// The market alone makes most sets look profitable. By chance 5% pass.
	if passed > 6 || positive < sets/2 {
		t.Fatal("drift passes as skill, or the market does not drift")
	}
}

func TestDriftControlAcceptsPlantedEdge(t *testing.T) {
	passed, _, sets := driftPass(t, func(r []float64) float64 { return slices.Max(r) })
	if passed < sets*9/10 {
		t.Fatalf("only %d of %d sets with real selection pass", passed, sets)
	}
}

func TestDriftTestPairsClusters(t *testing.T) {
	trade := func(id int64, cluster string, net float64, value int8) episode {
		e := episode{Control: edge.ControlTrade{ID: id}}
		e.Cluster, e.NetR, e.Conditions[2] = cluster, net, value
		return e
	}
	trades := []episode{trade(1, "a", 1, 1), trade(2, "a", 3, 1), trade(3, "b", 1, 1), trade(4, "b", 9, 0), trade(5, "c", 9, -1)}
	got, err := driftTest(trades, 2, map[int64]float64{1: 0, 2: 1, 3: 0.5})
	// a: 2 - 0.5 = 1.5, b: 1 - 0.5 = 0.5.
	if err != nil || got.NIn != 2 || got.MeanIn != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := driftTest(trades, 2, map[int64]float64{1: 0, 2: 1}); err == nil {
		t.Fatal("a trade without random entries was accepted")
	}
}
