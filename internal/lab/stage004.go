// This file holds experiment 004: rule R3 over all evidence items, and Stage B,
// which measures its false-alarm rate on the real trades with rotated labels.
//
// Nothing here evaluates the real, unrotated labels. That is Stage C.
package lab

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"

	"tetik/internal/edge"
)

// Fixed by docs/lab/004-plan.md, "Evidence unit" and "Stages and gates" B.
const (
	minIn004      = 50
	minOut004     = 200
	q004          = 0.05
	alpha004      = 0.05
	rotations004  = 1_000
	firstSeed004  = uint64(4100)
	seeds004      = 10
	conditionsN   = 9
	experiment004 = "004b"
)

var effects004 = [...]float64{0.25, 0.35, 0.50}

// Trade is one filled trade. Conditions are in the order of the plan.
type Trade struct {
	DecisionMS int64
	Symbol     string
	Cluster    string
	NetR       float64
	Conditions [conditionsN]int8 // -1 missing, 0 out, 1 in
}

// Verdict is R3 for one candidate. Means are adjusted to its direction, so a
// skip candidate shows negated values.
type Verdict struct {
	CandidateID     string
	NIn, NOut       int
	MeanIn, MeanOut float64
	PDiff, PIn      float64
	Underpowered    bool
	Promoted        bool
}

// family004 is the pre-registered family, conditions004 and groupKeys its axes.
var (
	family004     = edge.Candidates()
	conditions004 = func() (out []string) {
		for _, c := range family004[:2*conditionsN] {
			if !slices.Contains(out, c.Condition) {
				out = append(out, c.Condition)
			}
		}
		return out
	}()
)

func groupKeys() (out []string) {
	for _, c := range family004 {
		if key := c.Setup + "|" + c.Timeframe; !slices.Contains(out, key) {
			out = append(out, key)
		}
	}
	return out
}

// EvaluateR3 returns one verdict for each of the 72 candidates in a fixed
// order. The keys of groups are "setup|timeframe".
func EvaluateR3(groups map[string][]Trade) ([]Verdict, error) {
	return evaluate004(groups, false)
}

// itemSums collects one cluster: sum and count per condition and value.
type itemSums struct {
	sum   [conditionsN][2]float64
	count [conditionsN][2]int
}

// evaluate004 uses single trades as the unit when perTrade is set.
func evaluate004(groups map[string][]Trade, perTrade bool) ([]Verdict, error) {
	keys := groupKeys()
	for key := range groups {
		if !slices.Contains(keys, key) {
			return nil, fmt.Errorf("lab: unknown group %q", key)
		}
	}
	stats := map[string]*[conditionsN][2]runningStat{}
	for _, key := range keys {
		trades := groups[key]
		index := make(map[string]int, len(trades))
		items := make([]itemSums, 0, len(trades))
		for _, trade := range trades {
			if math.IsNaN(trade.NetR) || math.IsInf(trade.NetR, 0) {
				return nil, fmt.Errorf("lab: trade of %s at %d has no valid result", trade.Symbol, trade.DecisionMS)
			}
			at, known := index[trade.Cluster]
			if !known || perTrade {
				at = len(items)
				index[trade.Cluster] = at
				items = append(items, itemSums{})
			}
			for c, value := range trade.Conditions {
				if value == 0 || value == 1 {
					items[at].sum[c][value] += trade.NetR
					items[at].count[c][value]++
				}
			}
		}
		var group [conditionsN][2]runningStat
		for i := range items {
			for c := range group {
				for side := range 2 {
					if n := items[i].count[c][side]; n > 0 {
						group[c][side].Add(items[i].sum[c][side] / float64(n))
					}
				}
			}
		}
		stats[key] = &group
	}

	verdicts, p := make([]Verdict, len(family004)), make([]float64, len(family004))
	for i, candidate := range family004 {
		pair := stats[candidate.Setup+"|"+candidate.Timeframe][slices.Index(conditions004, candidate.Condition)]
		in, out := pair[1], pair[0]
		if candidate.Direction < 0 {
			in.Mean, out.Mean = -in.Mean, -out.Mean
		}
		v := Verdict{CandidateID: candidate.ID, NIn: in.N, NOut: out.N, MeanIn: in.Mean, MeanOut: out.Mean, PDiff: 1, PIn: 1}
		if v.Underpowered = in.N < minIn004 || out.N < minOut004; !v.Underpowered {
			v.PDiff, v.PIn = welchGreater(in, out).P, oneSampleGreater(in).P
		}
		verdicts[i], p[i] = v, v.PDiff
	}
	for i, rejected := range benjaminiHochberg(p, q004) {
		take := family004[i].Direction > 0
		verdicts[i].Promoted = rejected && (!take || verdicts[i].MeanIn > 0 && verdicts[i].PIn <= alpha004)
	}
	return verdicts, nil
}

// benjaminiHochberg reports which hypotheses are rejected at rate q.
func benjaminiHochberg(p []float64, q float64) []bool {
	sorted := slices.Sorted(slices.Values(p))
	limit := -1.0
	for i, value := range sorted {
		if value <= float64(i+1)*q/float64(len(p)) {
			limit = value
		}
	}
	out := make([]bool, len(p))
	for i, value := range p {
		out[i] = value <= limit
	}
	return out
}

// rotate moves the complete condition rows of each group by one random offset,
// at least a tenth of the trades from either end. Results, times and clusters
// stay. A group too small to rotate loses its labels, so the real ones are
// never evaluated.
func rotate(groups map[string][]Trade, seed uint64, rotation int) (map[string][]Trade, map[string]int) {
	out, offsets := make(map[string][]Trade, len(groups)), make(map[string]int, len(groups))
	for key, trades := range groups {
		n := len(trades)
		low := (n + 9) / 10
		moved := slices.Clone(trades)
		if n < 2 {
			for i := range moved {
				for c := range moved[i].Conditions {
					moved[i].Conditions[c] = -1
				}
			}
			out[key] = moved
			continue
		}
		offset := low + NewStream(fmt.Sprintf("004B|%d|%d|%s", seed, rotation, key)).IntN(n-2*low+1)
		for i := range moved {
			moved[i].Conditions = trades[(i+offset)%n].Conditions
		}
		out[key], offsets[key] = moved, offset
	}
	return out, offsets
}

// SeedResult counts the rotations of one master seed.
type SeedResult struct {
	Seed           uint64 `json:"seed"`
	Rotations      int    `json:"rotations"`
	FalseAlarms    int    `json:"rotations_with_a_promotion"`
	FalsePerTrade  int    `json:"rotations_with_a_promotion_per_trade"`
	Injected       int    `json:"rotations_with_an_injected_effect"`
	Detected       []int  `json:"detected"` // per effect size
	PoweredMinimum int    `json:"fewest_candidates_with_enough_items"`
}

// DetectionRow is the detection rate of one injected effect.
type DetectionRow struct {
	EffectR  float64 `json:"effect_r"`
	Detected int     `json:"detected"`
	Trials   int     `json:"trials"`
}

// Calibration is the result of Stage B. The digest covers everything else.
type Calibration struct {
	EpisodeDigest string         `json:"episode_digest"`
	Trades        map[string]int `json:"filled_trades"`
	Rotations     int            `json:"rotations"`
	FalseAlarms   int            `json:"rotations_with_a_promotion"`
	WilsonLow     float64        `json:"wilson_low"`
	WilsonHigh    float64        `json:"wilson_high"`
	FalsePerTrade int            `json:"rotations_with_a_promotion_per_trade"`
	Detection     []DetectionRow `json:"detection"`
	Seeds         []SeedResult   `json:"seeds"`
	Verdict       string         `json:"verdict"`
	Digest        string         `json:"-"`
}

// CalibrateConfig is the input of Stage B. Rotations is 1000 when zero; only
// tests set it.
type CalibrateConfig struct {
	DB, OutDir, Commit, Command string
	Workers, Rotations          int
}

// loadTrades reads the filled discovery trades with their labels, in the order
// that the rotation needs.
func loadTrades(ctx context.Context, path string) (map[string][]Trade, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("lab: %w", err)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=query_only(1)")
	if err != nil {
		return nil, fmt.Errorf("lab: open episodes: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var missing int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM signals LEFT JOIN outcomes USING (signal_id) WHERE status = 'armed' AND split = 'discovery' AND fill IS NULL`).Scan(&missing); err != nil {
		return nil, fmt.Errorf("lab: read episodes: %w", err)
	}
	if missing > 0 {
		return nil, fmt.Errorf("lab: %d discovery signals have no outcome; run `lab episodes settle` first", missing)
	}
	rows, err := db.QueryContext(ctx, `SELECT s.signal_id, s.setup_id || '|' || s.timeframe, s.decision_ms, s.symbol, s.cluster_key, o.net_r_ppm, COALESCE(c.condition_id, ''), c.value
		FROM signals s JOIN outcomes o USING (signal_id) LEFT JOIN conditions c USING (signal_id)
		WHERE o.fill = 'filled' AND s.split = 'discovery' ORDER BY s.decision_ms, s.symbol, s.signal_id`)
	if err != nil {
		return nil, fmt.Errorf("lab: read episodes: %w", err)
	}
	defer rows.Close()
	groups := map[string][]Trade{}
	current, labels := int64(-1), conditionsN
	for rows.Next() {
		var id, net int64
		var group, condition string
		var value sql.NullInt64
		t := Trade{}
		if err := rows.Scan(&id, &group, &t.DecisionMS, &t.Symbol, &t.Cluster, &net, &condition, &value); err != nil {
			return nil, fmt.Errorf("lab: read episodes: %w", err)
		}
		if id != current {
			if labels != conditionsN {
				return nil, fmt.Errorf("lab: signal %d has %d conditions", current, labels)
			}
			current, labels = id, 0
			t.NetR = float64(net) / 1e6
			groups[group] = append(groups[group], t)
		}
		at := slices.Index(conditions004, condition)
		if at < 0 {
			return nil, fmt.Errorf("lab: unknown condition %q", condition)
		}
		labels++
		label := int8(-1)
		if value.Valid {
			label = int8(value.Int64)
		}
		groups[group][len(groups[group])-1].Conditions[at] = label
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("lab: read episodes: %w", err)
	}
	if labels != conditionsN {
		return nil, fmt.Errorf("lab: signal %d has %d conditions", current, labels)
	}
	if len(groups) == 0 {
		return nil, errors.New("lab: no filled discovery trade; run `lab episodes settle` first")
	}
	return groups, nil
}

func calibrateSeed(ctx context.Context, groups map[string][]Trade, seed uint64, rotations int) (SeedResult, error) {
	out := SeedResult{Seed: seed, Rotations: rotations, Detected: make([]int, len(effects004)), PoweredMinimum: len(family004)}
	promoted := func(v Verdict) bool { return v.Promoted }
	for rotation := range rotations {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		rotated, _ := rotate(groups, seed, rotation)
		verdicts, err := EvaluateR3(rotated)
		if err != nil {
			return out, err
		}
		if slices.ContainsFunc(verdicts, promoted) {
			out.FalseAlarms++
		}
		single, err := evaluate004(rotated, true)
		if err != nil {
			return out, err
		}
		if slices.ContainsFunc(single, promoted) {
			out.FalsePerTrade++
		}
		var powered []int // take candidates that can be detected at all
		enough := 0
		for i, v := range verdicts {
			if !v.Underpowered {
				enough++
				if family004[i].Direction > 0 {
					powered = append(powered, i)
				}
			}
		}
		out.PoweredMinimum = min(out.PoweredMinimum, enough)
		if len(powered) == 0 {
			continue
		}
		out.Injected++
		target := powered[NewStream(fmt.Sprintf("004B|%d|%d|inject", seed, rotation)).IntN(len(powered))]
		key := family004[target].Setup + "|" + family004[target].Timeframe
		at := slices.Index(conditions004, family004[target].Condition)
		plain := rotated[key]
		for i, effect := range effects004 {
			shifted := slices.Clone(plain)
			for j := range shifted {
				if shifted[j].Conditions[at] == 1 {
					shifted[j].NetR += effect
				}
			}
			rotated[key] = shifted
			verdicts, err := EvaluateR3(rotated)
			if err != nil {
				return out, err
			}
			if verdicts[target].Promoted {
				out.Detected[i]++
			}
		}
	}
	return out, nil
}

func calibrate(ctx context.Context, groups map[string][]Trade, episodeDigest string, rotations, workers int) (Calibration, error) {
	results, errs := make([]SeedResult, seeds004), make([]error, seeds004)
	slots := make(chan struct{}, max(1, workers))
	var wait sync.WaitGroup
	for i := range results {
		wait.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			results[i], errs[i] = calibrateSeed(ctx, groups, firstSeed004+uint64(i), rotations)
		})
	}
	wait.Wait()
	if err := errors.Join(errs...); err != nil {
		return Calibration{}, err
	}
	return summarize(groups, episodeDigest, results)
}

// summarize adds the seeds up and applies the gate.
func summarize(groups map[string][]Trade, episodeDigest string, results []SeedResult) (Calibration, error) {
	out := Calibration{EpisodeDigest: episodeDigest, Trades: map[string]int{}, Seeds: results, Verdict: "FAIL"}
	for key, trades := range groups {
		out.Trades[key] = len(trades)
	}
	for i, effect := range effects004 {
		row := DetectionRow{EffectR: effect}
		for _, r := range results {
			row.Detected += r.Detected[i]
			row.Trials += r.Injected
		}
		out.Detection = append(out.Detection, row)
	}
	for _, r := range results {
		out.Rotations += r.Rotations
		out.FalseAlarms += r.FalseAlarms
		out.FalsePerTrade += r.FalsePerTrade
	}
	if out.Detection[0].Trials == 0 {
		return Calibration{}, errors.New("lab: no candidate has enough items in any rotation, so R3 cannot be tested")
	}
	out.WilsonLow, out.WilsonHigh = Wilson95(out.FalseAlarms, out.Rotations)
	if calibrationGatePass(out.FalseAlarms, out.Rotations) {
		out.Verdict = "PASS"
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return Calibration{}, fmt.Errorf("lab: %w", err)
	}
	out.Digest = fmt.Sprintf("%x", sha256.Sum256(encoded))
	return out, nil
}

// Calibrate runs Stage B twice, compares the digests, and writes one trial line
// per seed, the result file and the report. A finished run is not repeated. A
// run that stopped while writing can be completed: its logged seeds must be
// equal, and only what is missing is added.
func Calibrate(ctx context.Context, cfg CalibrateConfig) (Calibration, error) {
	rotations := cmp.Or(cfg.Rotations, rotations004)
	groups, err := loadTrades(ctx, cfg.DB)
	if err != nil {
		return Calibration{}, err
	}
	episodes, err := edge.Digest(ctx, cfg.DB)
	if err != nil {
		return Calibration{}, err
	}
	unlock, err := lockDir(filepath.Join(cfg.OutDir, "results"))
	if err != nil {
		return Calibration{}, err
	}
	defer unlock()
	trials := filepath.Join(cfg.OutDir, "trials.jsonl")
	resultPath, reportPath := filepath.Join(cfg.OutDir, "results", experiment004+".json"), filepath.Join(cfg.OutDir, "004-stage-b.md")
	logged, err := loggedRuns(trials, experiment004, episodes)
	if err != nil {
		return Calibration{}, err
	}
	if len(logged) == seeds004 && published(resultPath, reportPath, episodes) {
		return Calibration{}, errors.New("lab: Stage B has already run on these episodes")
	}
	runner := Runner{TrialsPath: trials, GitCommit: cfg.Commit}
	parameters := map[string]any{"rotations": rotations, "episode_digest": episodes}
	first, err := calibrateTwice(ctx, groups, episodes, rotations, cfg.Workers)
	if err != nil {
		if ctx.Err() == nil { // a failed run is a trial too
			_, err = runner.Run(ctx, experiment004, firstSeed004, parameters, func(context.Context) (any, error) { return nil, err })
		}
		return Calibration{}, err
	}
	parameters["verdict"] = first.Verdict
	for _, seed := range first.Seeds {
		earlier, ok := logged[seed.Seed]
		if !ok {
			continue
		}
		same, err := sameJSON([]any{earlier.Parameters, earlier.Result}, []any{parameters, seed})
		if err != nil {
			return Calibration{}, err
		}
		if !same {
			return Calibration{}, fmt.Errorf("lab: seed %d is logged with another result or verdict", seed.Seed)
		}
	}
	for _, seed := range first.Seeds {
		if _, ok := logged[seed.Seed]; ok {
			continue
		}
		if _, err := runner.Run(ctx, experiment004, seed.Seed, parameters, func(context.Context) (any, error) { return seed, nil }); err != nil {
			return Calibration{}, err
		}
	}
	encoded, err := json.MarshalIndent(first, "", "  ")
	if err != nil {
		return Calibration{}, fmt.Errorf("lab: %w", err)
	}
	if err := replaceFile(resultPath, append(encoded, '\n')); err != nil {
		return Calibration{}, fmt.Errorf("lab: %w", err)
	}
	if err := replaceFile(reportPath, []byte(reportStageB(first, cfg))); err != nil {
		return Calibration{}, fmt.Errorf("lab: %w", err)
	}
	return first, nil
}

// calibrateTwice returns a result only when two runs agree.
func calibrateTwice(ctx context.Context, groups map[string][]Trade, episodes string, rotations, workers int) (Calibration, error) {
	first, err := calibrate(ctx, groups, episodes, rotations, workers)
	if err != nil {
		return Calibration{}, err
	}
	second, err := calibrate(ctx, groups, episodes, rotations, workers)
	if err != nil {
		return Calibration{}, err
	}
	if first.Digest != second.Digest {
		return Calibration{}, fmt.Errorf("lab: two runs differ: %s and %s", first.Digest, second.Digest)
	}
	return first, nil
}

// lockDir makes sure that only one stage writes to a results directory. The
// lock ends with the process.
func lockDir(dir string) (unlock func() error, err error) {
	file, err := os.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("lab: results directory: %w", err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.Join(fmt.Errorf("lab: another stage is using %s: %w", dir, err), file.Close())
	}
	return file.Close, nil
}

// published reports whether the result file and the report are complete and
// belong to these episodes.
func published(resultPath, reportPath, episodes string) bool {
	raw, err := os.ReadFile(resultPath)
	var result Calibration
	if err != nil || json.Unmarshal(raw, &result) != nil || result.EpisodeDigest != episodes {
		return false
	}
	report, err := os.ReadFile(reportPath)
	return err == nil && strings.Contains(string(report), episodes)
}

// replaceFile never leaves a half-written file under the final name.
func replaceFile(path string, data []byte) error {
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, data, 0o644); err != nil {
		return errors.Join(err, os.Remove(temporary))
	}
	return os.Rename(temporary, path)
}

// loggedRuns returns the lines per seed that the append-only trial log holds for
// an experiment on the same episodes. Failed runs are left out.
func loggedRuns(trials, experiment, digest string) (map[uint64]TrialRecord, error) {
	raw, err := os.ReadFile(trials)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lab: %w", err)
	}
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		return nil, fmt.Errorf("lab: the last line of %s is damaged, the owner must decide how to repair it", trials)
	}
	out := map[uint64]TrialRecord{}
	number := 0
	for line := range strings.Lines(string(raw)) {
		number++
		var trial TrialRecord
		if err := json.Unmarshal([]byte(line), &trial); err != nil {
			return nil, fmt.Errorf("lab: line %d of %s is damaged, the owner must decide how to repair it: %w", number, trials, err)
		}
		if trial.ExperimentID != experiment || trial.Error != "" || trial.Parameters["episode_digest"] != digest {
			continue
		}
		if _, twice := out[trial.Seed]; twice {
			return nil, fmt.Errorf("lab: line %d of %s repeats seed %d", number, trials, trial.Seed)
		}
		out[trial.Seed] = trial
	}
	return out, nil
}

// sameJSON compares two values by their JSON form.
func sameJSON(a, b any) (bool, error) {
	var decoded [2]any
	for i, value := range []any{a, b} {
		encoded, err := json.Marshal(value)
		if err != nil {
			return false, fmt.Errorf("lab: %w", err)
		}
		if err := json.Unmarshal(encoded, &decoded[i]); err != nil {
			return false, fmt.Errorf("lab: %w", err)
		}
	}
	return reflect.DeepEqual(decoded[0], decoded[1]), nil
}

func reportStageB(r Calibration, cfg CalibrateConfig) string {
	share := func(count, total int) string {
		if total == 0 {
			return "not measurable"
		}
		low, high := Wilson95(count, total)
		return fmt.Sprintf("%d of %d = %.4f (Wilson 95%% %.4f to %.4f)", count, total, float64(count)/float64(total), low, high)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `# Experiment 004 - Stage B, calibration of R3

Verdict: %s

Rotated labels only. The real labels were not evaluated. A FAIL stops the experiment; Stage C is then not run.

| | |
| --- | --- |
| command | %s |
| git commit | %s |
| episode digest | %s |
| digest, first run | %s |
| digest, second run | %s |

## Gate

Share of rotations with at least one R3 promotion. PASS needs a lower bound of at most 0.05 and an upper bound of at most 0.065. Rotations reuse the same trades, so the interval is approximate. The rate can also be a little too low, because a rotation moves labels across the edges of days.

%s

## Without a gate

- Single trades as the unit: %s
- The smallest number of candidates with enough items in any rotation: %d of %d

An effect was added to the in-condition trades of one random take candidate that had enough items:

| added per trade | detected |
| --- | --- |
`, r.Verdict, cfg.Command, cfg.Commit, r.EpisodeDigest, r.Digest, r.Digest, share(r.FalseAlarms, r.Rotations), share(r.FalsePerTrade, r.Rotations),
		slices.MinFunc(r.Seeds, func(a, b SeedResult) int { return a.PoweredMinimum - b.PoweredMinimum }).PoweredMinimum, len(family004))
	for _, row := range r.Detection {
		fmt.Fprintf(&b, "| %.2f R | %s |\n", row.EffectR, share(row.Detected, row.Trials))
	}
	b.WriteString("\n## Filled discovery trades\n\n| setup | timeframe | trades |\n| --- | --- | --- |\n")
	for _, key := range groupKeys() {
		setup, timeframe, _ := strings.Cut(key, "|")
		fmt.Fprintf(&b, "| %s | %s | %d |\n", setup, timeframe, r.Trades[key])
	}
	b.WriteString("\n## Per seed\n\n| seed | rotations | with a promotion |\n| --- | --- | --- |\n")
	for _, s := range r.Seeds {
		fmt.Fprintf(&b, "| %d | %d | %d |\n", s.Seed, s.Rotations, s.FalseAlarms)
	}
	return b.String()
}
