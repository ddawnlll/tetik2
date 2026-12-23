// This file holds experiment 004: rule R3 over all evidence items, Stage B,
// which measures its false-alarm rate on rotated labels, Stage C, the single
// discovery run on the real labels, and Stage D, the single holdout run.
package lab

import (
	"cmp"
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
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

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

// groupStats holds the evidence items of one group per condition, out and in.
type groupStats [conditionsN][2]runningStat

// itemStats uses single trades as the unit when perTrade is set.
func itemStats(groups map[string][]Trade, perTrade bool) (map[string]*groupStats, error) {
	keys := groupKeys()
	for key := range groups {
		if !slices.Contains(keys, key) {
			return nil, fmt.Errorf("lab: unknown group %q", key)
		}
	}
	stats := map[string]*groupStats{}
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
		var group groupStats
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
	return stats, nil
}

// judge tests one candidate without the correction for the family.
func judge(stats map[string]*groupStats, candidate edge.Candidate, minIn, minOut int) Verdict {
	pair := stats[candidate.Setup+"|"+candidate.Timeframe][slices.Index(conditions004, candidate.Condition)]
	in, out := pair[1], pair[0]
	if candidate.Direction < 0 {
		in.Mean, out.Mean = -in.Mean, -out.Mean
	}
	v := Verdict{CandidateID: candidate.ID, NIn: in.N, NOut: out.N, MeanIn: in.Mean, MeanOut: out.Mean, PDiff: 1, PIn: 1}
	if v.Underpowered = in.N < minIn || out.N < minOut; !v.Underpowered {
		v.PDiff, v.PIn = welchGreater(in, out).P, oneSampleGreater(in).P
	}
	return v
}

func evaluate004(groups map[string][]Trade, perTrade bool) ([]Verdict, error) {
	stats, err := itemStats(groups, perTrade)
	if err != nil {
		return nil, err
	}
	verdicts, p := make([]Verdict, len(family004)), make([]float64, len(family004))
	for i, candidate := range family004 {
		verdicts[i] = judge(stats, candidate, minIn004, minOut004)
		p[i] = verdicts[i].PDiff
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

// episode is a filled trade with the fields that Stage C and D report on.
type episode struct {
	Trade
	Control edge.ControlTrade
	SlipR   float64
}

// loadTrades reads the filled discovery trades for the rotation.
func loadTrades(ctx context.Context, path string) (map[string][]Trade, error) {
	episodes, err := loadEpisodes(ctx, path, "discovery")
	if err != nil {
		return nil, err
	}
	return tradesOf(episodes, 0), nil
}

// tradesOf returns the trades with extra times the slippage taken off again.
func tradesOf(episodes map[string][]episode, extra float64) map[string][]Trade {
	groups := make(map[string][]Trade, len(episodes))
	for key, list := range episodes {
		for _, e := range list {
			e.NetR -= extra * e.SlipR
			groups[key] = append(groups[key], e.Trade)
		}
	}
	return groups
}

// loadEpisodes reads the filled trades of one split with their labels, in the
// order that the rotation needs.
func loadEpisodes(ctx context.Context, path, split string) (map[string][]episode, error) {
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
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM signals LEFT JOIN outcomes USING (signal_id) WHERE status = 'armed' AND split = ? AND fill IS NULL`, split).Scan(&missing); err != nil {
		return nil, fmt.Errorf("lab: read episodes: %w", err)
	}
	if missing > 0 {
		return nil, fmt.Errorf("lab: %d %s signals have no outcome; run `lab episodes settle` first", missing, split)
	}
	rows, err := db.QueryContext(ctx, `SELECT s.signal_id, s.setup_id || '|' || s.timeframe, s.decision_ms, s.symbol, s.cluster_key, s.timeframe, s.side,
			s.entry_e8, s.stop_e8, s.target_e8, o.opened_ms, o.net_r_ppm, o.slip_r_ppm, COALESCE(c.condition_id, ''), c.value
		FROM signals s JOIN outcomes o USING (signal_id) LEFT JOIN conditions c USING (signal_id)
		WHERE o.fill = 'filled' AND s.split = ? ORDER BY s.decision_ms, s.symbol, s.signal_id`, split)
	if err != nil {
		return nil, fmt.Errorf("lab: read episodes: %w", err)
	}
	defer rows.Close()
	groups := map[string][]episode{}
	current, labels := int64(-1), conditionsN
	for rows.Next() {
		var net, slip int64
		var group, condition string
		var value sql.NullInt64
		e := episode{}
		c := &e.Control
		if err := rows.Scan(&c.ID, &group, &e.DecisionMS, &e.Symbol, &e.Cluster, &c.Timeframe, &c.Side, &c.Entry, &c.Stop, &c.Target, &c.OpenedMS, &net, &slip, &condition, &value); err != nil {
			return nil, fmt.Errorf("lab: read episodes: %w", err)
		}
		if c.ID != current {
			if labels != conditionsN {
				return nil, fmt.Errorf("lab: signal %d has %d conditions", current, labels)
			}
			current, labels = c.ID, 0
			c.Symbol, e.NetR, e.SlipR = e.Symbol, float64(net)/1e6, float64(slip)/1e6
			groups[group] = append(groups[group], e)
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
		return nil, fmt.Errorf("lab: no filled %s trade; run `lab episodes settle` first", split)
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

// Fixed by docs/lab/004-plan.md, "Stages and gates" C and D.
const (
	driftDraws    = 20
	driftSeed     = 4200
	minInHoldout  = 20
	minOutHoldout = 40
)

// StageConfig is the input of Stage C and D.
type StageConfig struct {
	DB, Market, OutDir, PlanSHA256, Commit, Command string
	// Only Stage D reads these two.
	SurvivorsSHA256, ApprovedBy string
}

// DiscoveryRow is one of the 72 candidates in Stage C.
type DiscoveryRow struct {
	Verdict
	DriftDiff      *float64 // mean of trade minus random entry per cluster
	DriftP         *float64 // nil when the drift control was not needed
	Survivor       bool
	DoubleSlippage bool // promoted by R3 at double slippage
}

// Baseline compares one group of trades with the simple alternatives. Never
// entering earns 0.
type Baseline struct {
	Group                                      string
	Trades                                     int
	AlwaysMeanR, AlwaysDoubleSlip, RandomMeanR float64
}

// Slice is the result of one part of the trades of a group or a survivor.
type Slice struct {
	Subject, Dimension, Value string
	Trades                    int
	MeanR, MeanDoubleSlip     float64
}

// Discovery is the result of Stage C.
type Discovery struct {
	PlanSHA256      string         `json:"plan_sha256"`
	EpisodeDigest   string         `json:"episode_digest"`
	Survivors       []string       `json:"survivors"`
	SurvivorsSHA256 string         `json:"survivors_sha256"`
	Candidates      []DiscoveryRow `json:"candidates"`
	Baselines       []Baseline     `json:"baselines"`
	Slices          []Slice        `json:"slices"`
}

// HoldoutResult is one survivor in Stage D. MeanIn is adjusted to the direction
// of the candidate.
type HoldoutResult struct {
	CandidateID string  `json:"candidate_id"`
	NIn         int     `json:"n_in"`
	NOut        int     `json:"n_out"`
	MeanIn      float64 `json:"mean_in"`
	P           float64 `json:"p"`
	Verdict     string  `json:"verdict"`
}

// Holdout is the result of Stage D, in the format that `tetik lessons import`
// reads.
type Holdout struct {
	PlanSHA256      string          `json:"plan_sha256"`
	SurvivorsSHA256 string          `json:"survivors_sha256"`
	Results         []HoldoutResult `json:"results"`
}

func survivorHash(plan, digest string, survivors []string) (string, error) {
	encoded, err := json.Marshal([]any{plan, digest, survivors})
	if err != nil {
		return "", fmt.Errorf("lab: %w", err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(encoded)), nil
}

// checkStageB accepts only a complete, passing Stage B on the same episodes.
func checkStageB(dir, digest string) error {
	raw, err := os.ReadFile(filepath.Join(dir, "results", experiment004+".json"))
	if err != nil {
		return fmt.Errorf("lab: Stage B has no result: %w", err)
	}
	var b Calibration
	if err := json.Unmarshal(raw, &b); err != nil {
		return fmt.Errorf("lab: Stage B result: %w", err)
	}
	if b.Verdict != "PASS" || b.Rotations != rotations004*seeds004 || !calibrationGatePass(b.FalseAlarms, b.Rotations) {
		return errors.New("lab: Stage B did not pass, so Stage C must not run")
	}
	if b.EpisodeDigest != digest {
		return errors.New("lab: Stage B passed on other episodes")
	}
	return nil
}

// driftTest compares the in-condition trades of one candidate with their random
// entries: one difference of means per cluster, one-sided, against zero.
func driftTest(trades []episode, condition int, controls map[int64]float64) (testResult, error) {
	type pair struct {
		trade, random float64
		n             int
	}
	clusters := map[string]*pair{}
	var order []string
	for _, t := range trades {
		if t.Conditions[condition] != 1 {
			continue
		}
		random, ok := controls[t.Control.ID]
		if !ok {
			return testResult{}, fmt.Errorf("lab: signal %d has no random entries", t.Control.ID)
		}
		c := clusters[t.Cluster]
		if c == nil {
			c = &pair{}
			clusters[t.Cluster] = c
			order = append(order, t.Cluster)
		}
		c.trade += t.NetR
		c.random += random
		c.n++
	}
	var differences runningStat
	for _, key := range order {
		c := clusters[key]
		differences.Add((c.trade - c.random) / float64(c.n))
	}
	return oneSampleGreater(differences), nil
}

func (cfg StageConfig) checkPlan(ctx context.Context) (edge.Costs, error) {
	plan, costs, err := edge.DiscoveryRun(ctx, cfg.DB)
	if err != nil {
		return costs, err
	}
	if plan != cfg.PlanSHA256 {
		return costs, errors.New("lab: the episodes belong to another plan file")
	}
	return costs, nil
}

// Discover is Stage C. It runs once per episode dataset and only after Stage B
// has passed on the same data. When it stopped after the claim, the same commit
// can finish it, and only with the same result.
func Discover(ctx context.Context, cfg StageConfig) (Discovery, error) {
	costs, err := cfg.checkPlan(ctx)
	if err != nil {
		return Discovery{}, err
	}
	digest, err := edge.Digest(ctx, cfg.DB)
	if err != nil {
		return Discovery{}, err
	}
	if err := checkStageB(cfg.OutDir, digest); err != nil {
		return Discovery{}, err
	}
	resultPath, reportPath := filepath.Join(cfg.OutDir, "results", "004c.json"), filepath.Join(cfg.OutDir, "004-report.md")
	unlock, err := lockDir(filepath.Dir(resultPath))
	if err != nil {
		return Discovery{}, err
	}
	defer unlock()
	trials := filepath.Join(cfg.OutDir, "trials.jsonl")
	logged, err := loggedRuns(trials, "004c", digest)
	if err != nil {
		return Discovery{}, err
	}
	mark, err := edge.DiscoveryMark(ctx, cfg.DB)
	if err != nil {
		return Discovery{}, err
	}
	_, missing := os.Stat(resultPath)
	if len(logged) > 0 || mark == discoveryDone || mark == 0 && !errors.Is(missing, os.ErrNotExist) {
		return Discovery{}, errors.New("lab: discovery has already run")
	}
	out, err := discover(ctx, cfg, costs, digest)
	if err != nil {
		return Discovery{}, err
	}
	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return Discovery{}, fmt.Errorf("lab: %w", err)
	}
	encoded = append(encoded, '\n')
	// Nothing can be seen before the claim. The claim names the commit and the
	// result, so an interrupted run cannot continue as another one.
	sum := sha256.Sum256(append([]byte(cfg.Commit+"\n"), encoded...))
	claim := int32(binary.BigEndian.Uint32(sum[:4])>>2 | 1<<30)
	database, err := databaseName(cfg)
	if err != nil {
		return Discovery{}, err
	}
	runner := Runner{TrialsPath: trials, GitCommit: cfg.Commit}
	opened, err := loggedRuns(trials, "004c-open", digest)
	if err != nil {
		return Discovery{}, err
	}
	parameters := map[string]any{"episode_digest": digest, "claim": claim, "database": database}
	intent, intended := opened[driftSeed]
	if intended {
		same, err := sameJSON(intent.Parameters, parameters)
		if err != nil {
			return Discovery{}, err
		}
		if !same {
			return Discovery{}, errors.New("lab: discovery was started with another copy, another commit or other data, only the same run can finish it")
		}
	}
	if mark == 0 {
		if err := writable(trials, resultPath+".tmp", reportPath+".tmp"); err != nil {
			return Discovery{}, err
		}
		// The log knows about the run before anything else does, so another
		// copy of the database cannot start a second one.
		if !intended {
			if _, err := runner.Run(ctx, "004c-open", driftSeed, parameters, func(context.Context) (any, error) { return nil, nil }); err != nil {
				return Discovery{}, err
			}
		}
		if err := edge.MarkDiscovery(ctx, cfg.DB, 0, claim); err != nil {
			return Discovery{}, err
		}
	} else if mark != claim {
		return Discovery{}, errors.New("lab: discovery was started with another commit or other data, only the same run can finish it")
	}
	if err := errors.Join(replaceFile(reportPath, []byte(reportStageC(out, cfg))), replaceFile(resultPath, encoded)); err != nil {
		return Discovery{}, fmt.Errorf("lab: run the same command again to finish: %w", err)
	}
	// The log line comes after the files: it marks the run as finished.
	if _, err := runner.Run(ctx, "004c", driftSeed, map[string]any{"episode_digest": digest, "plan_sha256": cfg.PlanSHA256}, func(context.Context) (any, error) {
		return map[string]any{"survivors": out.Survivors, "survivors_sha256": out.SurvivorsSHA256}, nil
	}); err != nil {
		return Discovery{}, fmt.Errorf("lab: run the same command again to finish: %w", err)
	}
	return out, edge.MarkDiscovery(ctx, cfg.DB, claim, discoveryDone)
}

// discoveryDone is the mark of a finished discovery run. Claims are larger.
const discoveryDone = 4

// writable proves that files can be written, and leaves no new ones behind.
func writable(paths ...string) error {
	for _, path := range paths {
		_, missing := os.Stat(path)
		file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return fmt.Errorf("lab: %w", err)
		}
		if err := file.Close(); err != nil {
			return fmt.Errorf("lab: %w", err)
		}
		if errors.Is(missing, os.ErrNotExist) {
			if err := os.Remove(path); err != nil {
				return fmt.Errorf("lab: %w", err)
			}
		}
	}
	return nil
}

func discover(ctx context.Context, cfg StageConfig, costs edge.Costs, digest string) (Discovery, error) {
	episodes, err := loadEpisodes(ctx, cfg.DB, "discovery")
	if err != nil {
		return Discovery{}, err
	}
	var trades []edge.ControlTrade
	for _, key := range groupKeys() {
		for _, e := range episodes[key] {
			trades = append(trades, e.Control)
		}
	}
	controls, err := edge.DriftControls(ctx, cfg.Market, trades, costs, driftDraws, func(id int64, draw int) *rand.Rand {
		return NewStream(fmt.Sprintf("004C|%d|%d|%d", driftSeed, id, draw))
	})
	if err != nil {
		return Discovery{}, err
	}
	verdicts, err := EvaluateR3(tradesOf(episodes, 0))
	if err != nil {
		return Discovery{}, err
	}
	double, err := EvaluateR3(tradesOf(episodes, 1))
	if err != nil {
		return Discovery{}, err
	}
	out := Discovery{PlanSHA256: cfg.PlanSHA256, EpisodeDigest: digest, Survivors: []string{}}
	for _, key := range groupKeys() {
		row := Baseline{Group: key, Trades: len(episodes[key])}
		for _, e := range episodes[key] {
			n := float64(row.Trades)
			row.AlwaysMeanR += e.NetR / n
			row.AlwaysDoubleSlip += (e.NetR - e.SlipR) / n
			row.RandomMeanR += controls[e.Control.ID] / n
		}
		out.Baselines = append(out.Baselines, row)
		out.Slices = append(out.Slices, slicesOf(key, episodes[key])...)
	}
	for i, v := range verdicts {
		row := DiscoveryRow{Verdict: v, Survivor: v.Promoted, DoubleSlippage: double[i].Promoted}
		candidate := family004[i]
		condition, group := slices.Index(conditions004, candidate.Condition), episodes[candidate.Setup+"|"+candidate.Timeframe]
		if v.Promoted && candidate.Direction > 0 {
			test, err := driftTest(group, condition, controls)
			if err != nil {
				return Discovery{}, err
			}
			row.DriftDiff, row.DriftP = &test.MeanIn, &test.P
			row.Survivor = test.P <= alpha004
		}
		if row.Survivor {
			out.Survivors = append(out.Survivors, v.CandidateID)
			var in []episode
			for _, e := range group {
				if e.Conditions[condition] == 1 {
					in = append(in, e)
				}
			}
			out.Slices = append(out.Slices, slicesOf(v.CandidateID, in)...)
		}
		out.Candidates = append(out.Candidates, row)
	}
	out.SurvivorsSHA256, err = survivorHash(out.PlanSHA256, digest, out.Survivors)
	return out, err
}

// slicesOf splits trades by year, symbol and side.
func slicesOf(subject string, trades []episode) []Slice {
	rows := map[[2]string]*Slice{}
	for _, e := range trades {
		for _, part := range [][2]string{{"1 year", time.UnixMilli(e.DecisionMS).UTC().Format("2006")}, {"2 symbol", e.Symbol}, {"3 side", e.Control.Side}} {
			row := rows[part]
			if row == nil {
				row = &Slice{Subject: subject, Dimension: part[0][2:], Value: part[1]}
				rows[part] = row
			}
			row.Trades++
			row.MeanR += e.NetR
			row.MeanDoubleSlip += e.NetR - e.SlipR
		}
	}
	var out []Slice
	for _, part := range slices.SortedFunc(maps.Keys(rows), func(a, b [2]string) int { return slices.Compare(a[:], b[:]) }) {
		row := *rows[part]
		row.MeanR /= float64(row.Trades)
		row.MeanDoubleSlip /= float64(row.Trades)
		out = append(out, row)
	}
	return out
}

func reportStageC(r Discovery, cfg StageConfig) string {
	var b strings.Builder
	result := fmt.Sprintf("%d survivors. The holdout stays sealed until the owner approves exactly this list.", len(r.Survivors))
	if len(r.Survivors) == 0 {
		result = "No edge found. The holdout stays sealed."
	}
	fmt.Fprintf(&b, `# Experiment 004 - Stage C, discovery

Result: %s

| | |
| --- | --- |
| command | %s |
| git commit | %s |
| plan SHA-256 | %s |
| episode digest | %s |
| survivor list SHA-256 | %s |

`, result, cfg.Command, cfg.Commit, r.PlanSHA256, r.EpisodeDigest, r.SurvivorsSHA256)
	for _, id := range r.Survivors {
		fmt.Fprintf(&b, "- `%s`\n", id)
	}
	b.WriteString(`
## All 72 candidates

Means are in R per evidence item, negated for skip candidates. The drift control is run only for take candidates that pass R3.

| candidate | in | out | mean in | mean out | p | p in > 0 | R3 | drift p | survivor | R3 at double slippage |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
`)
	yes := map[bool]string{true: "yes", false: "no"}
	for _, c := range r.Candidates {
		rule, drift := yes[c.Promoted], "-"
		if c.Underpowered {
			rule = "UNDERPOWERED"
		}
		if c.DriftP != nil {
			drift = fmt.Sprintf("%.4f", *c.DriftP)
		}
		fmt.Fprintf(&b, "| %s | %d | %d | %.3f | %.3f | %.4f | %.4f | %s | %s | %s | %s |\n", strings.ReplaceAll(c.CandidateID, "|", " "),
			c.NIn, c.NOut, c.MeanIn, c.MeanOut, c.PDiff, c.PIn, rule, drift, yes[c.Survivor], yes[c.DoubleSlippage])
	}
	b.WriteString("\n## Baselines, mean net R per trade\n\n| group | trades | never enter | always enter | always enter, double slippage | random entry |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, g := range r.Baselines {
		fmt.Fprintf(&b, "| %s | %d | 0 | %.3f | %.3f | %.3f |\n", strings.ReplaceAll(g.Group, "|", " "), g.Trades, g.AlwaysMeanR, g.AlwaysDoubleSlip, g.RandomMeanR)
	}
	b.WriteString("\n## Per year, symbol and side\n\n| trades of | by | value | trades | mean net R | at double slippage |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, s := range r.Slices {
		fmt.Fprintf(&b, "| %s | %s | %s | %d | %.3f | %.3f |\n", strings.ReplaceAll(s.Subject, "|", " "), s.Dimension, s.Value, s.Trades, s.MeanR, s.MeanDoubleSlip)
	}
	return b.String()
}

// OpenHoldout is Stage D. It works once, only for the exact survivor list that
// the owner approved, and never without survivors. When it stopped after the
// opening, the same command finishes the run from the stored outcomes.
func OpenHoldout(ctx context.Context, cfg StageConfig) (Holdout, error) {
	if _, err := cfg.checkPlan(ctx); err != nil {
		return Holdout{}, err
	}
	raw, err := os.ReadFile(filepath.Join(cfg.OutDir, "results", "004c.json"))
	if err != nil {
		return Holdout{}, fmt.Errorf("lab: Stage C has no result: %w", err)
	}
	var c Discovery
	if err := json.Unmarshal(raw, &c); err != nil {
		return Holdout{}, fmt.Errorf("lab: Stage C result: %w", err)
	}
	hash, err := survivorHash(c.PlanSHA256, c.EpisodeDigest, c.Survivors)
	if err != nil {
		return Holdout{}, err
	}
	if c.PlanSHA256 != cfg.PlanSHA256 || hash != c.SurvivorsSHA256 || hash != cfg.SurvivorsSHA256 {
		return Holdout{}, errors.New("lab: the survivor list is not the approved one")
	}
	if len(c.Survivors) == 0 {
		return Holdout{}, errors.New("lab: no edge found in Stage C, the holdout stays sealed")
	}
	var survivors []edge.Candidate
	for _, candidate := range family004 {
		if slices.Contains(c.Survivors, candidate.ID) {
			survivors = append(survivors, candidate)
		}
	}
	if len(survivors) != len(c.Survivors) {
		return Holdout{}, errors.New("lab: the survivor list names unknown candidates")
	}
	resultPath, reportPath := filepath.Join(cfg.OutDir, "results", "004d.json"), filepath.Join(cfg.OutDir, "004-report.md")
	unlock, err := lockDir(filepath.Dir(resultPath))
	if err != nil {
		return Holdout{}, err
	}
	defer unlock()
	if _, err := os.Stat(resultPath); !errors.Is(err, os.ErrNotExist) {
		return Holdout{}, errors.New("lab: the holdout has already been opened")
	}
	trials := filepath.Join(cfg.OutDir, "trials.jsonl")
	logged, err := loggedRuns(trials, "004d", c.EpisodeDigest)
	if err != nil {
		return Holdout{}, err
	}
	finished, err := loggedRuns(trials, "004c", c.EpisodeDigest)
	if err != nil {
		return Holdout{}, err
	}
	if len(finished) != 1 {
		return Holdout{}, errors.New("lab: Stage C is not finished, run it again")
	}
	if same, err := sameJSON(finished[driftSeed].Result, map[string]any{"survivors": c.Survivors, "survivors_sha256": hash}); err != nil || !same {
		return Holdout{}, errors.Join(errors.New("lab: the trial log holds another Stage C result"), err)
	}
	opened, err := loggedRuns(trials, "004d-open", c.EpisodeDigest)
	if err != nil {
		return Holdout{}, err
	}
	digest, err := edge.SealedDigest(ctx, cfg.DB)
	if err != nil {
		return Holdout{}, err
	}
	if digest != c.EpisodeDigest {
		return Holdout{}, errors.New("lab: the episodes changed since Stage C")
	}
	database, err := databaseName(cfg)
	if err != nil {
		return Holdout{}, err
	}
	// The intent is logged before the opening. From then on only the same run
	// on the same file can go on.
	parameters := map[string]any{"episode_digest": c.EpisodeDigest, "survivors_sha256": hash, "approved_by": cfg.ApprovedBy, "database": database}
	intent, intended := opened[0]
	if intended {
		same, err := sameJSON(intent.Parameters, parameters)
		if err != nil {
			return Holdout{}, err
		}
		if !same || intent.GitCommit != cfg.Commit {
			return Holdout{}, errors.New("lab: the holdout of these episodes was already opened with another copy, commit, list or approver")
		}
	}
	status, err := edge.ReadHoldout(ctx, cfg.DB)
	if err != nil {
		return Holdout{}, err
	}
	runner := Runner{TrialsPath: trials, GitCommit: cfg.Commit}
	if status.Opened {
		if !intended {
			return Holdout{}, errors.New("lab: the holdout is open, but the trial log does not say so")
		}
		if !slices.Equal(status.Survivors, c.Survivors) || status.ApprovedBy != cfg.ApprovedBy {
			return Holdout{}, errors.New("lab: the holdout was opened for another list or by somebody else")
		}
	} else {
		if len(logged) > 0 {
			return Holdout{}, errors.New("lab: the holdout has a logged result, but this database is not open")
		}
		if err := edge.OpenHoldout(ctx, edge.HoldoutConfig{Market: cfg.Market, DB: cfg.DB, PlanSHA256: cfg.PlanSHA256, Commit: cfg.Commit,
			Survivors: c.Survivors, ApprovedBy: cfg.ApprovedBy, Now: time.Now(), Intent: func() error {
				if intended {
					return nil
				}
				_, err := runner.Run(ctx, "004d-open", 0, parameters, func(context.Context) (any, error) { return nil, nil })
				return err
			}}); err != nil {
			return Holdout{}, err
		}
		if status, err = edge.ReadHoldout(ctx, cfg.DB); err != nil {
			return Holdout{}, err
		}
	}
	episodes, err := loadEpisodes(ctx, cfg.DB, "holdout")
	if err != nil {
		return Holdout{}, err
	}
	out := Holdout{PlanSHA256: cfg.PlanSHA256, SurvivorsSHA256: hash}
	if out.Results, err = confirm(tradesOf(episodes, 0), survivors); err != nil {
		return Holdout{}, err
	}
	if earlier, ok := logged[0]; ok {
		same, err := sameJSON(earlier.Result, out.Results)
		if err != nil {
			return Holdout{}, err
		}
		if !same {
			return Holdout{}, errors.New("lab: the trial log holds another holdout result")
		}
	} else {
		if _, err := runner.Run(ctx, "004d", 0, parameters, func(context.Context) (any, error) { return out.Results, nil }); err != nil {
			return Holdout{}, err
		}
	}
	report, err := os.ReadFile(reportPath)
	if err != nil {
		return Holdout{}, fmt.Errorf("lab: Stage C report: %w", err)
	}
	stageC, _, _ := strings.Cut(string(report), stageDTitle)
	if err := replaceFile(reportPath, []byte(stageC+stageDTitle+reportStageD(out, status, cfg))); err != nil {
		return Holdout{}, fmt.Errorf("lab: %w", err)
	}
	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return Holdout{}, fmt.Errorf("lab: %w", err)
	}
	// The result file comes last: it marks the run as finished.
	if err := replaceFile(resultPath, append(encoded, '\n')); err != nil {
		return Holdout{}, fmt.Errorf("lab: %w", err)
	}
	return out, nil
}

// databaseName is the path of the database file, relative to the results.
func databaseName(cfg StageConfig) (string, error) {
	var paths [2]string
	for i, path := range []string{cfg.OutDir, cfg.DB} {
		full, err := filepath.Abs(path)
		if err == nil {
			full, err = filepath.EvalSymlinks(full)
		}
		if err != nil {
			return "", fmt.Errorf("lab: %w", err)
		}
		paths[i] = full
	}
	name, err := filepath.Rel(paths[0], paths[1])
	if err != nil {
		return "", fmt.Errorf("lab: %w", err)
	}
	return name, nil
}

// confirm applies Stage D. A survivor with too few items stays in the family
// with p = 1.
func confirm(groups map[string][]Trade, survivors []edge.Candidate) ([]HoldoutResult, error) {
	stats, err := itemStats(groups, false)
	if err != nil {
		return nil, err
	}
	out, p := make([]HoldoutResult, len(survivors)), make([]float64, len(survivors))
	for i, candidate := range survivors {
		v := judge(stats, candidate, minInHoldout, minOutHoldout)
		out[i] = HoldoutResult{CandidateID: v.CandidateID, NIn: v.NIn, NOut: v.NOut, MeanIn: v.MeanIn, P: v.PDiff, Verdict: "failed"}
		if v.Underpowered {
			out[i].Verdict = "inconclusive"
		}
		p[i] = v.PDiff
	}
	for i, rejected := range benjaminiHochberg(p, q004) {
		if rejected && out[i].Verdict == "failed" && (survivors[i].Direction < 0 || out[i].MeanIn > 0) {
			out[i].Verdict = "confirmed"
		}
	}
	return out, nil
}

const stageDTitle = "\n# Experiment 004 - Stage D, holdout\n"

func reportStageD(r Holdout, status edge.HoldoutStatus, cfg StageConfig) string {
	var b strings.Builder
	fmt.Fprintf(&b, `
Opened once, approved by %s. A confirmed candidate may enter paper only, and only after the owner has imported this result. Demo and live each need a separate approval.

Means are in R per evidence item, negated for skip candidates. %d of %d signals have no result, because data is missing or the trade was still open at the end of the data.

| | |
| --- | --- |
| command | %s |
| git commit | %s |
| survivor list SHA-256 | %s |

| candidate | in | out | mean in | p | verdict |
| --- | --- | --- | --- | --- | --- |
`, status.ApprovedBy, status.NoData, status.Signals, cfg.Command, cfg.Commit, r.SurvivorsSHA256)
	for _, c := range r.Results {
		fmt.Fprintf(&b, "| %s | %d | %d | %.3f | %.4f | %s |\n", strings.ReplaceAll(c.CandidateID, "|", " "), c.NIn, c.NOut, c.MeanIn, c.P, strings.ToUpper(c.Verdict))
	}
	return b.String()
}
