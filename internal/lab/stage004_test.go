package lab

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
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
	"time"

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

// prepared runs statements in one transaction and parses each text only once,
// which matters under the race detector.
func prepared(t *testing.T, tx *sql.Tx) func(query string, args ...any) {
	statements := map[string]*sql.Stmt{}
	return func(query string, args ...any) {
		t.Helper()
		statement := statements[query]
		if statement == nil {
			var err error
			if statement, err = tx.Prepare(query); err != nil {
				t.Fatal(err)
			}
			statements[query] = statement
		}
		if _, err := statement.Exec(args...); err != nil {
			t.Fatal(err)
		}
	}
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
	exec := prepared(t, tx)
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

const testPlan = "3cdeb4374bfdf1aab9768112882071444f588e1ff1901be3b921c8d8691ea901"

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
	w.exec(w.db, `INSERT INTO runs VALUES (2,'settle',?,?,?,'{"split":"discovery","costs":{"MakerBPS":2,"TakerBPS":5,"SlipBTCBPS":2,"SlipAltBPS":7}}',1)`, testPlan, hash, w.cfg.Commit)
	return w
}

func (w *world) exec(db *sql.DB, query string, args ...any) {
	w.t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		w.t.Fatal(err)
	}
}

type insert func(query string, args ...any)

// batch runs fill in one transaction.
func (w *world) batch(db *sql.DB, fill func(insert)) {
	w.t.Helper()
	tx, err := db.Begin()
	if err != nil {
		w.t.Fatal(err)
	}
	defer tx.Rollback()
	fill(prepared(w.t, tx))
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
}

// signal stores one armed long target_first_fvg 1h signal: entry 100, stop 98,
// target 104. Only the first condition is known.
func (w *world) signal(tx insert, at int64, cluster, split string, in bool) int {
	w.t.Helper()
	w.id++
	tx(`INSERT INTO signals VALUES (?,1,'XUSDT','target_first_fvg','1h','long',?,?,?,?,10000000000,9800000000,10400000000,100000000,'armed',NULL,'{}')`, w.id, at, at+12*3_600_000, cluster, split)
	for c, name := range conditions004 {
		if c == 0 {
			tx(`INSERT INTO conditions VALUES (?,?,?,0)`, w.id, name, in)
		} else {
			tx(`INSERT INTO conditions VALUES (?,?,NULL,NULL)`, w.id, name)
		}
	}
	return w.id
}

func (w *world) bar(tx insert, at int64, o, h, l, c float64) {
	w.t.Helper()
	e := func(v float64) int64 { return int64(math.Round(v * 1e8)) }
	tx(`INSERT INTO candles VALUES ('XUSDT','5m',?,?,?,?,?,1)`, at, e(o), e(h), e(l), e(c))
}

func (w *world) funding(from, to int64) {
	w.batch(w.market, func(tx insert) {
		for at := from; at < to; at += 8 * 3_600_000 {
			tx(`INSERT INTO funding VALUES ('XUSDT',?,0)`, at)
		}
	})
}

// discovery stores 80 trades with and 240 without the condition, one per
// cluster, and a flat noisy month of prices. The condition adds edge.
func (w *world) discovery(edgeR float64) { w.trades(edgeR-0.05, -0.05, 20_000, 0) }

// trades takes the mean results with and without the condition, the slippage of
// the trades with it, and the rise of the market per bar.
func (w *world) trades(meanIn, meanOut float64, slipIn int64, rise float64) {
	rng := NewStream("test|discovery")
	w.batch(w.db, func(tx insert) {
		for i := range 320 {
			in := i%4 == 0
			mean, slip := meanOut, int64(20_000)
			if in {
				mean, slip = meanIn, slipIn
			}
			net := mean + 0.8*rng.NormFloat64()
			at := worldStart + int64(i+1)*2*3_600_000
			id := w.signal(tx, at, fmt.Sprintf("c%04d", i), "discovery", in)
			tx(`INSERT INTO outcomes (signal_id,run_id,fill,opened_ms,closed_ms,exit_e8,exit_reason,gross_r_ppm,fee_r_ppm,slip_r_ppm,funding_r_ppm,mae_r_ppm,mfe_r_ppm) VALUES (?,2,'filled',?,?,1,'stop',?,30000,?,0,0,0)`,
				id, at, at, int64(net*1e6)+30_000+slip, slip)
		}
	})
	w.batch(w.market, func(tx insert) {
		price := 100.0
		for at := worldStart; at < worldStart+33*dayMS; at += 300_000 {
			level := 100 + rise*float64((at-worldStart)/300_000)
			next := level + 0.98*(price-level) + 0.2*rng.NormFloat64()
			w.bar(tx, at, price, max(price, next)+0.1, min(price, next)-0.1, next)
			price = next
		}
	})
	w.funding(worldStart-dayMS, worldStart+34*dayMS)
}

// holdout stores one signal per day. Those with the condition reach the target
// and the others the stop.
func (w *world) holdout(in, out int) {
	w.batch(w.db, func(tx insert) {
		for i := range in + out {
			at := holdoutStart + int64(i)*dayMS
			w.signal(tx, at, fmt.Sprintf("h%04d", i), "holdout", i < in)
		}
	})
	w.batch(w.market, func(tx insert) {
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
	t.Parallel()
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
	t.Parallel()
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
	if err != nil || strings.Count(string(log), "\n") != 2 {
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
	t.Parallel()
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
	t.Parallel()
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
	if err := edge.OpenHoldout(t.Context(), edge.HoldoutConfig{Market: w.cfg.Market, DB: w.cfg.DB, PlanSHA256: testPlan, Commit: w.cfg.Commit, Survivors: []string{planted}, ApprovedBy: "test owner", Now: time.UnixMilli(1)}); err == nil || !strings.Contains(err.Error(), "already") {
		t.Fatalf("a second opening: %v", err)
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
	// The stored costs are used: 7 bps of slippage and 2 + 5 bps of fees on a
	// stop at 98 with a risk of 2.
	if n := w.count(`SELECT COUNT(*) FROM signals JOIN outcomes USING (signal_id) WHERE split = 'holdout' AND exit_e8 = 9800000000 AND slip_r_ppm = 34300 AND fee_r_ppm = 34500`); n != 10 {
		t.Fatalf("%d stops at 98 have the stored costs", n)
	}
}

// TestHoldoutFinishesTheSameOpening stops the run after the opening and after
// the log line. The same command must finish it with the same result.
func TestHoldoutFinishesTheSameOpening(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.discovery(1)
	w.holdout(30, 50)
	w.cfg.SurvivorsSHA256, w.cfg.ApprovedBy = w.mustDiscover().SurvivorsSHA256, "test owner"
	want, err := OpenHoldout(t.Context(), w.cfg)
	if err != nil {
		t.Fatal(err)
	}
	result, trials, report := filepath.Join(w.cfg.OutDir, "results", "004d.json"), filepath.Join(w.cfg.OutDir, "trials.jsonl"), filepath.Join(w.cfg.OutDir, "004-report.md")
	log, err := os.ReadFile(trials)
	if err != nil {
		t.Fatal(err)
	}
	finished, err := os.ReadFile(report)
	if err != nil || strings.Count(string(finished), "Stage D, holdout") != 1 || !strings.Contains(string(finished), "0 of 80 signals have no result") {
		t.Fatalf("%v\n%s", err, finished)
	}
	lines := strings.SplitAfter(string(log), "\n")
	for name, left := range map[string]string{"before the log line": lines[0] + lines[1] + lines[2], "after the log line": string(log)} {
		if err := os.Remove(result); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(trials, []byte(left), 0o600); err != nil {
			t.Fatal(err)
		}
		approver, commit := w.cfg, w.cfg
		approver.ApprovedBy, commit.Commit = "somebody else", strings.Repeat("c", 40)
		for _, other := range []StageConfig{approver, commit} {
			if _, err := OpenHoldout(t.Context(), other); err == nil {
				t.Fatalf("%s: finished by another run", name)
			}
		}
		got, err := OpenHoldout(t.Context(), w.cfg)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %+v, %v", name, got, err)
		}
		after, err := os.ReadFile(trials)
		if err != nil || strings.Count(string(after), "\n") != 4 {
			t.Fatalf("%s: %v\n%s", name, err, after)
		}
		again, err := os.ReadFile(report)
		if err != nil || string(again) != string(finished) {
			t.Fatalf("%s: the report changed: %v", name, err)
		}
	}
	if n := w.count(`SELECT COUNT(*) FROM holdout_opens`); n != 1 {
		t.Fatalf("%d openings", n)
	}
	// A log with another result stops it.
	if err := os.Remove(result); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trials, []byte(strings.Replace(string(log), `"n_in":30`, `"n_in":31`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenHoldout(t.Context(), w.cfg); err == nil {
		t.Fatal("a contradicting log was accepted")
	}
	// The same candidates and approver, but other episodes, other survivors in
	// the database, or an opening that nobody logged.
	refuse := func(name, left, message string) {
		t.Helper()
		if err := os.WriteFile(trials, []byte(left), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenHoldout(t.Context(), w.cfg); err == nil || !strings.Contains(err.Error(), message) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	refuse("no intent", lines[0]+lines[1], "does not say so")
	refuse("another Stage C result", lines[0]+strings.Replace(lines[1], w.cfg.SurvivorsSHA256, "0", 1), "another Stage C result")
	refuse("unfinished Stage C", lines[0], "Stage C is not finished")
	w.exec(w.db, `UPDATE holdout_opens SET survivors_json = '["other"]'`)
	refuse("another list", lines[0]+lines[1]+lines[2], "another list")
	w.exec(w.db, `UPDATE holdout_opens SET survivors_json = '["`+planted+`"]'`)
	w.batch(w.db, func(tx insert) { w.signal(tx, worldStart, "extra", "discovery", true) })
	refuse("other episodes", lines[0]+lines[1]+lines[2], "episodes changed")
}

func TestHoldoutRefusesASecondCopy(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.discovery(1)
	w.holdout(30, 50)
	w.cfg.SurvivorsSHA256, w.cfg.ApprovedBy = w.mustDiscover().SurvivorsSHA256, "test owner"
	data, err := os.ReadFile(w.cfg.DB)
	if err != nil {
		t.Fatal(err)
	}
	copied := w.cfg
	copied.DB = filepath.Join(t.TempDir(), "copy.sqlite")
	if err := os.WriteFile(copied.DB, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenHoldout(t.Context(), w.cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(w.cfg.OutDir, "results", "004d.json")); err != nil {
		t.Fatal(err)
	}
	trials := filepath.Join(w.cfg.OutDir, "trials.jsonl")
	log, err := os.ReadFile(trials)
	if err != nil {
		t.Fatal(err)
	}
	// With the result line, and after a stop right behind the opening.
	lines := strings.SplitAfter(string(log), "\n")
	for _, left := range []string{string(log), lines[0] + lines[1] + lines[2]} {
		if err := os.WriteFile(trials, []byte(left), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenHoldout(t.Context(), copied); err == nil || !strings.Contains(err.Error(), "another copy") {
			t.Fatalf("a second copy was opened: %v", err)
		}
	}
	if status, err := edge.ReadHoldout(t.Context(), copied.DB); err != nil || status.Opened {
		t.Fatalf("%+v %v", status, err)
	}
}

// TestHoldoutNeedsCompleteMarket: missing data must not use up the only opening.
func TestHoldoutNeedsCompleteMarket(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.discovery(1)
	w.holdout(30, 50)
	w.cfg.SurvivorsSHA256, w.cfg.ApprovedBy = w.mustDiscover().SurvivorsSHA256, "test owner"
	w.exec(w.market, `CREATE TABLE kept AS SELECT * FROM candles WHERE open_ms >= ?`, holdoutStart)
	for name, days := range map[string]int64{"no candles": 0, "35 days": 35, "71 of 80 days": 71} {
		w.exec(w.market, `DELETE FROM candles WHERE open_ms >= ?`, holdoutStart+days*dayMS)
		if _, err := OpenHoldout(t.Context(), w.cfg); err == nil || !strings.Contains(err.Error(), "stays sealed") {
			t.Errorf("%s: %v", name, err)
		}
		w.sealed()
		w.exec(w.market, `INSERT OR IGNORE INTO candles SELECT * FROM kept`)
	}
	// Eight of 80 are allowed, and the report says so.
	w.exec(w.market, `DELETE FROM candles WHERE open_ms >= ?`, holdoutStart+72*dayMS)
	if _, err := OpenHoldout(t.Context(), w.cfg); err != nil {
		t.Fatal(err)
	}
	report, err := os.ReadFile(filepath.Join(w.cfg.OutDir, "004-report.md"))
	if err != nil || !strings.Contains(string(report), "8 of 80 signals have no result") {
		t.Fatalf("%v\n%s", err, report)
	}
}

// TestDiscoverDropsDrift: in a market that only rises, trades with the
// condition look excellent and pass R3, but random entries do as well.
func TestDiscoverDropsDrift(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.trades(1.7, 0.2, 20_000, 0.05)
	got := w.mustDiscover()
	row := got.Candidates[slices.IndexFunc(got.Candidates, func(c DiscoveryRow) bool { return c.CandidateID == planted })]
	if !row.Promoted || row.DriftP == nil || *row.DriftP <= 0.05 || row.Survivor || len(got.Survivors) != 0 {
		t.Fatalf("%+v, survivors %v", row, got.Survivors)
	}
}

func TestDiscoverNumbers(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.trades(0.9, -0.05, 850_000, 0) // the edge is gone at double slippage
	got := w.mustDiscover()
	row := got.Candidates[slices.IndexFunc(got.Candidates, func(c DiscoveryRow) bool { return c.CandidateID == planted })]
	if !row.Promoted || !row.Survivor || row.DoubleSlippage {
		t.Fatalf("%+v", row)
	}
	// Random entries, with the key and the number of draws of the card.
	var trades []edge.ControlTrade
	for id := range 320 {
		trades = append(trades, edge.ControlTrade{ID: int64(id + 1), Symbol: "XUSDT", Timeframe: "1h", Side: "long", OpenedMS: worldStart + int64(id+1)*2*3_600_000, Entry: 100e8, Stop: 98e8, Target: 104e8})
	}
	controls, err := edge.DriftControls(t.Context(), w.cfg.Market, trades, edge.Costs{MakerBPS: 2, TakerBPS: 5, SlipBTCBPS: 2, SlipAltBPS: 7}, 20, func(id int64, draw int) *rand.Rand {
		return NewStream(fmt.Sprintf("004C|4200|%d|%d", id, draw))
	})
	if err != nil {
		t.Fatal(err)
	}
	random, difference := 0.0, 0.0
	for id, value := range controls {
		random += value / 320
		if id%4 == 1 {
			difference -= value / 80
		}
	}
	mean := func(expression, where string) (v float64) {
		t.Helper()
		if err := w.db.QueryRow(`SELECT AVG(` + expression + `) / 1e6 FROM outcomes WHERE ` + where).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	const in = `signal_id % 4 = 1`
	near := func(name string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-9 {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
	near("drift difference", *row.DriftDiff, mean("net_r_ppm", in)+difference)
	base := got.Baselines[slices.IndexFunc(got.Baselines, func(b Baseline) bool { return b.Group == testGroup })]
	near("random entry", base.RandomMeanR, random)
	near("always enter", base.AlwaysMeanR, mean("net_r_ppm", "1"))
	near("always enter at double slippage", base.AlwaysDoubleSlip, mean("net_r_ppm - slip_r_ppm", "1"))
	seen := 0
	for _, s := range got.Slices {
		where, trades := "1", 320
		if s.Subject == planted {
			where, trades = in, 80
		}
		seen++
		if s.Trades != trades {
			t.Errorf("%+v", s)
		}
		near(s.Subject+" "+s.Value, s.MeanR, mean("net_r_ppm", where))
		near(s.Subject+" "+s.Value+" at double slippage", s.MeanDoubleSlip, mean("net_r_ppm - slip_r_ppm", where))
	}
	if seen != 6 {
		t.Errorf("%d slices", seen)
	}
}

// TestDiscoverCannotLoseItsResult: outputs that cannot be written stop the run
// before it is used up.
func TestDiscoverCannotLoseItsResult(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.discovery(1)
	w.stageB(nil)
	for _, blocked := range []string{"trials.jsonl", "004-report.md.tmp", filepath.Join("results", "004c.json.tmp")} {
		path := filepath.Join(w.cfg.OutDir, blocked)
		if err := os.MkdirAll(filepath.Join(path, "x"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := Discover(t.Context(), w.cfg); err == nil {
			t.Fatalf("ran although %s cannot be written", blocked)
		}
		if n := w.count(`PRAGMA user_version`); n != 0 {
			t.Fatalf("%s: the run is used up", blocked)
		}
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
	if got := w.mustDiscover(); len(got.Survivors) != 1 {
		t.Fatalf("%v", got.Survivors)
	}
	if left, err := filepath.Glob(filepath.Join(w.cfg.OutDir, "*", "*.tmp")); err != nil || len(left) != 0 {
		t.Fatalf("%v %v", left, err)
	}
}

func TestHoldoutNoSurvivorsStaysSealed(t *testing.T) {
	t.Parallel()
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
	w.batch(w.market, func(tx insert) {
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
	t.Parallel()
	passed, positive, sets := driftPass(t, func(r []float64) float64 { return r[0] })
	t.Logf("%d of %d sets pass the control, %d look profitable", passed, sets, positive)
	// The market alone makes most sets look profitable. By chance 5% pass.
	if passed > 6 || positive < sets/2 {
		t.Fatal("drift passes as skill, or the market does not drift")
	}
}

func TestDriftControlAcceptsPlantedEdge(t *testing.T) {
	t.Parallel()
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

// TestDiscoverFinishesTheSameRun stops the run at every point after the claim.
func TestDiscoverFinishesTheSameRun(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.discovery(1)
	data, err := os.ReadFile(w.cfg.DB)
	if err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(t.TempDir(), "copy.sqlite")
	if err := os.WriteFile(copied, data, 0o600); err != nil {
		t.Fatal(err)
	}
	want := w.mustDiscover()
	if n := w.count(`PRAGMA user_version`); n != discoveryDone {
		t.Fatalf("mark %d", n)
	}
	result, trials, report := filepath.Join(w.cfg.OutDir, "results", "004c.json"), filepath.Join(w.cfg.OutDir, "trials.jsonl"), filepath.Join(w.cfg.OutDir, "004-report.md")
	encoded, err := os.ReadFile(result)
	if err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(trials)
	if err != nil {
		t.Fatal(err)
	}
	intent := strings.SplitAfter(string(log), "\n")[0]
	sum := sha256.Sum256(append([]byte(w.cfg.Commit+"\n"), encoded...))
	claim := binary.BigEndian.Uint32(sum[:4])>>2 | 1<<30
	for name, gone := range map[string][]string{"before the files": {report, result}, "before the result": {result}, "before the log line": nil} {
		for _, path := range gone {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(trials, []byte(intent), 0o600); err != nil {
			t.Fatal(err)
		}
		// Another copy, which nobody claimed, cannot start a second run.
		if len(gone) > 0 {
			for _, commit := range []string{w.cfg.Commit, strings.Repeat("c", 40)} {
				second := w.cfg
				second.DB, second.Commit = copied, commit
				if _, err := Discover(t.Context(), second); err == nil || !strings.Contains(err.Error(), "another copy") {
					t.Fatalf("%s: a second copy: %v", name, err)
				}
			}
		}
		w.exec(w.db, fmt.Sprintf(`PRAGMA user_version = %d`, claim))
		other := w.cfg
		other.Commit = strings.Repeat("c", 40)
		if _, err := Discover(t.Context(), other); err == nil || !strings.Contains(err.Error(), "another commit") {
			t.Fatalf("%s: another commit: %v", name, err)
		}
		got, err := Discover(t.Context(), w.cfg)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %+v, %v", name, got, err)
		}
		again, err := os.ReadFile(result)
		if err != nil || string(again) != string(encoded) {
			t.Fatalf("%s: other result: %v", name, err)
		}
		if n := w.count(`PRAGMA user_version`); n != discoveryDone {
			t.Fatalf("%s: mark %d", name, n)
		}
	}
	// The claim in the database holds without the log as well.
	if err := errors.Join(os.Remove(trials), os.Remove(result)); err != nil {
		t.Fatal(err)
	}
	w.exec(w.db, fmt.Sprintf(`PRAGMA user_version = %d`, claim))
	other := w.cfg
	other.Commit = strings.Repeat("c", 40)
	if _, err := Discover(t.Context(), other); err == nil || !strings.Contains(err.Error(), "another commit") {
		t.Fatalf("without the log: %v", err)
	}
	if _, err := Discover(t.Context(), w.cfg); err != nil {
		t.Fatal(err)
	}
	// A run that has not finished cannot continue with other prices.
	if err := os.Remove(result); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trials, []byte(intent), 0o600); err != nil {
		t.Fatal(err)
	}
	w.exec(w.db, fmt.Sprintf(`PRAGMA user_version = %d`, claim))
	w.exec(w.market, `UPDATE candles SET open_e8 = open_e8 - 100000000, low_e8 = low_e8 - 100000000`)
	if _, err := Discover(t.Context(), w.cfg); err == nil || !strings.Contains(err.Error(), "other data") {
		t.Fatalf("other prices: %v", err)
	}
	if _, err := os.Stat(result); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused run wrote a result")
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
