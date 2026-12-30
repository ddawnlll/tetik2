package lab

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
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

// calibrationWorld has one group with enough trades for R3 and three small ones,
// which keeps the database small.
func calibrationWorld() map[string][]Trade {
	groups := correlatedWorld(450)
	for group := range groups {
		if group != testGroup {
			groups[group] = groups[group][:30]
		}
	}
	return groups
}

// calibrationDB stores the synthetic world in the real schema.
func calibrationDB(t *testing.T) string {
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
	for group, trades := range calibrationWorld() {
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

// finishInterrupted damages a finished run in several ways. Whatever is missing
// can be completed, and whatever contradicts the log stops the run.
func finishInterrupted(t *testing.T, cfg CalibrateConfig) {
	t.Helper()
	trials, report := filepath.Join(cfg.OutDir, "trials.jsonl"), filepath.Join(cfg.OutDir, "004-stage-b.md")
	result := filepath.Join(cfg.OutDir, "results", "004b.json")
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	full, goodReport, goodResult := read(trials), read(report), read(result)
	lines := strings.SplitAfter(full, "\n")
	three := strings.Join(lines[:3], "")
	verdict := "PASS"
	if strings.Contains(full, `"verdict":"PASS"`) {
		verdict = "FAIL"
	}
	verdictField := regexp.MustCompile(`"verdict":"[A-Z]+"`)
	for name, log := range map[string]string{
		"another result":  strings.Replace(three, `"seed":4101,"rotations":3`, `"seed":4101,"rotations":4`, 1),
		"another verdict": verdictField.ReplaceAllString(full, `"verdict":"`+verdict+`"`),
		"a repeated seed": full + lines[2],
		"a torn line":     full + lines[2][:40],
		"no last newline": strings.TrimSuffix(three, "\n"),
	} {
		if log == full || log == three {
			t.Fatalf("%s: unexpected log\n%s", name, full)
		}
		write(trials, log)
		write(report, "")
		if _, err := Calibrate(t.Context(), cfg); err == nil {
			t.Errorf("%s was accepted", name)
		}
		if read(report) != "" || read(trials) != log {
			t.Errorf("%s: something was written", name)
		}
	}
	// An empty report and seven missing seeds, as a full disk leaves them.
	write(trials, three)
	if _, err := Calibrate(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	if after := read(trials); !strings.HasPrefix(after, three) || strings.Count(after, "\n") != 10 || read(report) != goodReport || read(result) != goodResult {
		t.Fatalf("the completed run differs:\n%s", after)
	}
	// Files of other episodes do not count as finished.
	if published(result, report, strings.Repeat("0", 64)) {
		t.Error("files of other episodes count as published")
	}
	unlock, err := lockDir(filepath.Dir(result))
	if err != nil {
		t.Fatal(err)
	}
	write(report, "")
	if _, err := Calibrate(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "another stage") {
		t.Errorf("ran beside another stage: %v", err)
	}
	if err := unlock(); err != nil {
		t.Fatal(err)
	}
}

func TestRotationCalibrateReport(t *testing.T) {
	t.Parallel()
	db := calibrationDB(t)
	groups, err := loadTrades(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	for group, want := range calibrationWorld() {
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
		if workers == 2 {
			finishInterrupted(t, CalibrateConfig{DB: db, OutDir: out, Commit: "c", Command: "test", Workers: workers, Rotations: 3})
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

// TestRotationLoggedRuns: only finished runs of the same experiment on the same
// episodes count.
func TestRotationLoggedRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trials.jsonl")
	var log []byte
	for _, trial := range []TrialRecord{
		{ExperimentID: "004b", Seed: 1, Parameters: map[string]any{"episode_digest": "mine"}},
		{ExperimentID: "004c", Seed: 2, Parameters: map[string]any{"episode_digest": "mine"}},
		{ExperimentID: "004b", Seed: 3, Parameters: map[string]any{"episode_digest": "other"}},
		{ExperimentID: "004b", Seed: 4, Parameters: map[string]any{"episode_digest": "mine"}, Error: "stopped"},
	} {
		line, err := json.Marshal(trial)
		if err != nil {
			t.Fatal(err)
		}
		log = append(append(log, line...), '\n')
	}
	if err := os.WriteFile(path, log, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := loggedRuns(path, "004b", "mine")
	if err != nil || len(got) != 1 || got[1].Seed != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
}
