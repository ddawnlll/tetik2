// Command lab runs the offline experiments: the learning rules (stage-b),
// the edge research of plan 004 (episodes), and the offline quant experiment
// suites (feasibility, exp005, exp006, exp007, calibrate, ab-compare).
//
// It never touches exchange, network or LLM paths. Every stage-b seed run
// appends one audit line to docs/lab/trials.jsonl and writes deterministic
// result JSON plus markdown reports under docs/lab.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"time"

	"tetik/internal/config"
	"tetik/internal/edge"
	"tetik/internal/guard"
	"tetik/internal/lab"
	"tetik/internal/moe"
	"tetik/internal/radar"
	"tetik/internal/runtime"
	"tetik/internal/sim"
)

const (
	episodesUsage = "lab episodes plan|counts|digest|settle [--market PATH] [--db PATH] [--config DIR] [--plan PATH] [--commit SHA] [--out PATH] [--split discovery] [--compare PATH] [--review DIR]"
	offlineUsage  = "lab feasibility|exp005|exp006|exp007|calibrate|ab-compare|moe-route|kyle-scan|moe-parity|moe-paper-replay|micro100-replay [--in PATH] [--out PATH]"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}
	switch args[0] {
	case "episodes":
		if err := episodes(args[1:], stdout); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	case "edge":
		if err := edgeStages(args[1:]); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	case "stage-b":
		return runStageB(args[1:], stdout, stderr)
	case "feasibility":
		return runOfflineJSON("feasibility", args[1:], stdin, stdout, stderr, handleFeasibility)
	case "exp005":
		return runOfflineJSON("exp005", args[1:], stdin, stdout, stderr, handleExp005)
	case "exp006":
		return runOfflineJSON("exp006", args[1:], stdin, stdout, stderr, handleExp006)
	case "exp007":
		return runOfflineJSON("exp007", args[1:], stdin, stdout, stderr, handleExp007)
	case "calibrate":
		return runOfflineJSON("calibrate", args[1:], stdin, stdout, stderr, handleCalibrate)
	case "ab-compare":
		return runOfflineJSON("ab-compare", args[1:], stdin, stdout, stderr, handleABCompare)
	case "moe-route":
		return runOfflineJSON("moe-route", args[1:], stdin, stdout, stderr, handleMoERoute)
	case "kyle-scan":
		return runOfflineJSON("kyle-scan", args[1:], stdin, stdout, stderr, handleKyleScan)
	case "moe-parity":
		return runOfflineJSON("moe-parity", args[1:], stdin, stdout, stderr, handleMoEParity)
	case "moe-paper-replay":
		return runOfflineJSON("moe-paper-replay", args[1:], stdin, stdout, stderr, handleMoEPaperReplay)
	case "micro100-replay":
		return runOfflineJSON("micro100-replay", args[1:], stdin, stdout, stderr, handleMicro100Replay)
	default:
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: lab stage-b [--out DIR] [--trials PATH] [--commit SHA] [--command TEXT] [--workers N] [--determinism-check]")
	fmt.Fprintln(w, "       "+episodesUsage)
	fmt.Fprintln(w, "       "+edgeUsage)
	fmt.Fprintln(w, "       "+offlineUsage)
}

func runStageB(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("stage-b", flag.ContinueOnError)
	fs.SetOutput(stderr)
	out := fs.String("out", "docs/lab", "directory for reports and results")
	trials := fs.String("trials", "docs/lab/trials.jsonl", "append-only trial log")
	commit := fs.String("commit", "", "harness git commit (defaults to git rev-parse HEAD)")
	command := fs.String("command", "", "exact command recorded in reports (defaults to argv)")
	workers := fs.Int("workers", 2, "parallel workers (keep at most 2 on this host)")
	det := fs.Bool("determinism-check", false, "run the full computation twice and compare deterministic digests")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	commitVal := *commit
	if commitVal == "" {
		if outBytes, err := exec.Command("git", "rev-parse", "HEAD").Output(); err == nil {
			commitVal = strings.TrimSpace(string(outBytes))
		}
	}
	cmdVal := *command
	if cmdVal == "" {
		cmdVal = strings.Join(os.Args, " ")
	}
	res, err := lab.RunStageB(lab.StageBConfig{
		OutDir:           *out,
		TrialsPath:       *trials,
		Commit:           commitVal,
		Command:          cmdVal,
		Workers:          *workers,
		DeterminismCheck: *det,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "Stage B complete\n")
	detStr := "not-run"
	if res.R000.Determinism.Performed {
		detStr = fmt.Sprintf("%t", res.R000.Determinism.Identical)
	}
	fmt.Fprintf(stdout, "000 verdict: %s (broken_valid=%d broken_pass_any=%d baseline_checks=%t determinism=%s)\n",
		res.R000.Verdict, res.R000.BrokenValidCount, res.R000.BrokenPassAnyExperiment, res.R000.BaselineChecksPass, detStr)
	fmt.Fprintf(stdout, "001 verdict: %s\n", res.R001.Verdict)
	fmt.Fprintf(stdout, "002 gate: %s\n", gateWord(res.R002.Gate.Pass))
	for _, v := range res.R003.Verdicts {
		fmt.Fprintln(stdout, v.Decision)
	}
	return 0
}

func runOfflineJSON(name string, args []string, stdin io.Reader, stdout, stderr io.Writer, fn func([]byte) (any, error)) int {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	inPath := fs.String("in", "", "input JSON file (reads stdin when omitted)")
	outPath := fs.String("out", "", "output JSON file (writes stdout when omitted)")
	if err := parseAll(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(stderr, err)
		return 2
	}
	const maxInputBytes = 32 << 20
	var raw []byte
	var err error
	if *inPath != "" {
		raw, err = os.ReadFile(*inPath)
	} else {
		raw, err = io.ReadAll(io.LimitReader(stdin, maxInputBytes+1))
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if len(raw) > maxInputBytes {
		fmt.Fprintln(stderr, "input JSON exceeds size limit")
		return 1
	}
	result, err := fn(raw)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(result); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *outPath != "" {
		if err := os.WriteFile(*outPath, buf.Bytes(), 0o644); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	if _, err := stdout.Write(buf.Bytes()); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func decodeStrictJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

type feasibilityInput struct {
	Cases []guard.FeasibilityInput `json:"cases"`
}

func handleFeasibility(raw []byte) (any, error) {
	var batch feasibilityInput
	if err := decodeStrictJSON(raw, &batch); err == nil && len(batch.Cases) > 0 {
		reports := make([]guard.FeasibilityReport, len(batch.Cases))
		for i, c := range batch.Cases {
			reports[i] = guard.EvaluateFeasibility(c)
		}
		return map[string]any{"reports": reports}, nil
	}
	var single guard.FeasibilityInput
	if err := decodeStrictJSON(raw, &single); err != nil {
		return nil, err
	}
	return guard.EvaluateFeasibility(single), nil
}

type exp005Input struct {
	Orders        []sim.Order          `json:"orders"`
	BarSeries     [][]sim.Bar          `json:"bar_series"`
	FundingSeries [][]sim.FundingEvent `json:"funding_series,omitempty"`
	Contract      *sim.Contract        `json:"contract,omitempty"`
	CancelPolicy  sim.CancelPolicy     `json:"cancel_policy"`
}

func handleExp005(raw []byte) (any, error) {
	var in exp005Input
	if err := decodeStrictJSON(raw, &in); err != nil {
		return nil, err
	}
	if len(in.Orders) == 0 || len(in.Orders) != len(in.BarSeries) {
		return nil, errors.New("exp005 requires non-empty orders matching bar_series length")
	}
	c := sim.DefaultContract()
	if in.Contract != nil {
		c = *in.Contract
	}
	return sim.EvaluateFillQuality(in.Orders, in.BarSeries, in.FundingSeries, c, in.CancelPolicy), nil
}

type exp006Input struct {
	AltHourly map[string][]radar.Bar `json:"alt_hourly"`
	BTCHourly []radar.Bar            `json:"btc_hourly"`
	Config    *radar.RSConfig        `json:"config,omitempty"`
}

func handleExp006(raw []byte) (any, error) {
	var in exp006Input
	if err := decodeStrictJSON(raw, &in); err != nil {
		return nil, err
	}
	cfg := radar.DefaultRSConfig(radar.VariantFullRSCompression)
	if in.Config != nil {
		cfg = *in.Config
	}
	cands := radar.ScanRSBreakout(in.AltHourly, in.BTCHourly, cfg)
	if cands == nil {
		cands = []radar.RSCandidate{}
	}
	return map[string]any{"candidates": cands}, nil
}

type exp007Input struct {
	Orders        []sim.Order          `json:"orders"`
	BarSeries     [][]sim.Bar          `json:"bar_series"`
	FundingSeries [][]sim.FundingEvent `json:"funding_series,omitempty"`
	Contract      *sim.Contract        `json:"contract,omitempty"`
	Policies      []sim.TrailingConfig `json:"policies"`
}

func handleExp007(raw []byte) (any, error) {
	var in exp007Input
	if err := decodeStrictJSON(raw, &in); err != nil {
		return nil, err
	}
	if len(in.Orders) == 0 || len(in.Orders) != len(in.BarSeries) || len(in.Policies) == 0 {
		return nil, errors.New("exp007 requires non-empty orders, matching bar_series, and policies")
	}
	c := sim.DefaultContract()
	if in.Contract != nil {
		c = *in.Contract
	}
	reports := make([]sim.PolicyComparisonReport, 0, len(in.Policies))
	for _, pol := range in.Policies {
		outcomes := make([]sim.Outcome, 0, len(in.Orders))
		for i, ord := range in.Orders {
			var f []sim.FundingEvent
			if i < len(in.FundingSeries) {
				f = in.FundingSeries[i]
			}
			out, err := sim.SimulateExitPolicy(ord, in.BarSeries[i], f, c, pol)
			if err != nil {
				return nil, fmt.Errorf("policy %s order %d: %w", pol.Policy, i, err)
			}
			outcomes = append(outcomes, out)
		}
		reports = append(reports, sim.SummarizePolicy(pol.Policy, outcomes))
	}
	return map[string]any{"reports": reports}, nil
}

type calibrateInput struct {
	History            []radar.HistoricalOutcome `json:"history"`
	PriorAlpha         float64                   `json:"prior_alpha"`
	RiskMicroUSDT      int64                     `json:"risk_micro_usdt,omitempty"`
	ModelCostMicroUSDT int64                     `json:"model_cost_micro_usdt,omitempty"`
	TrainFeatures      [][]float64               `json:"train_features,omitempty"`
	TrainLabels        []bool                    `json:"train_labels,omitempty"`
	EvalFeatures       [][]float64               `json:"eval_features,omitempty"`
	L2                 float64                   `json:"l2,omitempty"`
	Epochs             int                       `json:"epochs,omitempty"`
	LR                 float64                   `json:"lr,omitempty"`
}

func handleCalibrate(raw []byte) (any, error) {
	var in calibrateInput
	if err := decodeStrictJSON(raw, &in); err != nil {
		return nil, err
	}
	est, err := radar.CalibrateEmpirical(in.History, in.PriorAlpha)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"empirical": est,
	}
	if in.RiskMicroUSDT > 0 {
		out["expected_value_micro_usdt"] = est.ExpectedValueMicroUSDT(in.RiskMicroUSDT, in.ModelCostMicroUSDT)
	}
	if len(in.TrainFeatures) > 0 {
		model, err := radar.FitLogistic(in.TrainFeatures, in.TrainLabels, in.L2, in.Epochs, in.LR)
		if err != nil {
			return nil, err
		}
		out["logistic_model"] = model
		if len(in.EvalFeatures) > 0 {
			preds := make([]float64, len(in.EvalFeatures))
			for i, row := range in.EvalFeatures {
				p, err := model.Predict(row)
				if err != nil {
					return nil, err
				}
				preds[i] = p
			}
			out["predictions"] = preds
		}
	}
	return out, nil
}

type abCompareInput struct {
	Candidates []runtime.ComparisonCandidate              `json:"candidates"`
	Decisions  map[runtime.PaperArm][]runtime.ArmDecision `json:"decisions"`
	Config     runtime.ABComparisonConfig                 `json:"config"`
	Stress     *runtime.StressConfig                      `json:"stress,omitempty"`
}

func handleABCompare(raw []byte) (any, error) {
	var in abCompareInput
	if err := decodeStrictJSON(raw, &in); err != nil {
		return nil, err
	}
	base, err := runtime.ComparePaperArms(in.Candidates, in.Decisions, in.Config)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"arms": base}
	if in.Stress != nil {
		stressed, err := runtime.StressComparePaperArms(in.Candidates, in.Decisions, in.Config, *in.Stress)
		if err != nil {
			return nil, err
		}
		out["stressed_arms"] = stressed
	}
	return out, nil
}

type moeRouteInput struct {
	Signals            []moe.CandidateSignal `json:"signals"`
	InitialEquityMicro int64                 `json:"initial_equity_micro"`
	Config             *moe.AllocationConfig `json:"config,omitempty"`
}

func handleMoERoute(raw []byte) (any, error) {
	var in moeRouteInput
	if err := decodeStrictJSON(raw, &in); err != nil {
		return nil, err
	}
	cfg := moe.DefaultAllocationConfig()
	if in.Config != nil {
		cfg = *in.Config
	}
	return moe.SimulatePortfolio(in.Signals, in.InitialEquityMicro, cfg)
}

type kyleScanInput struct {
	Assets         []moe.AssetFlowSnapshot `json:"assets"`
	PrevWeightsPPM map[string]int64        `json:"prev_weights_ppm,omitempty"`
	Config         *moe.KyleFlowConfig     `json:"config,omitempty"`
}

func handleKyleScan(raw []byte) (any, error) {
	var in kyleScanInput
	if err := decodeStrictJSON(raw, &in); err != nil {
		return nil, err
	}
	cfg := moe.DefaultKyleFlowConfig()
	if in.Config != nil {
		cfg = *in.Config
	}
	return moe.ComputeKyleFlowWeights(in.Assets, in.PrevWeightsPPM, cfg)
}

type moeParityInput struct {
	Sleeves                 []moe.RiskParitySleeve `json:"sleeves"`
	PortfolioRealizedVolPPM int64                  `json:"portfolio_realized_vol_ppm"`
	EquityMicro             int64                  `json:"equity_micro"`
	PeakEquityMicro         int64                  `json:"peak_equity_micro"`
	Config                  *moe.RiskParityConfig  `json:"config,omitempty"`
}

func handleMoEParity(raw []byte) (any, error) {
	var in moeParityInput
	if err := decodeStrictJSON(raw, &in); err != nil {
		return nil, err
	}
	cfg := moe.DefaultPerpOnlyMoEConfig()
	if in.Config != nil {
		cfg = *in.Config
	}
	return moe.AllocateRiskParityMoE(in.Sleeves, in.PortfolioRealizedVolPPM, in.EquityMicro, in.PeakEquityMicro, cfg)
}

type moePaperReplayInput struct {
	Config    *moe.PaperComparatorConfig `json:"config,omitempty"`
	Snapshots []moe.MultiSymbolSnapshot  `json:"snapshots"`
}

func handleMoEPaperReplay(raw []byte) (any, error) {
	var in moePaperReplayInput
	if err := decodeStrictJSON(raw, &in); err != nil {
		return nil, err
	}
	if len(in.Snapshots) == 0 {
		return nil, errors.New("moe-paper-replay requires at least one snapshot")
	}
	cfg := moe.DefaultPaperComparatorConfig()
	if in.Config != nil {
		cfg = *in.Config
	}
	cfg.MaxStaleSeconds = 0 // offline deterministic replay
	st, err := moe.NewPaperComparatorState(cfg)
	if err != nil {
		return nil, err
	}
	reports := make([]moe.PaperStepReport, 0, len(in.Snapshots))
	for _, snap := range in.Snapshots {
		rep, err := st.Step(snap, time.Time{})
		if err != nil {
			return nil, err
		}
		reports = append(reports, rep)
	}
	return map[string]any{
		"exchange_writes": 0,
		"steps":           reports,
		"final_state":     st,
	}, nil
}

type micro100ReplayInput struct {
	Config    *moe.Micro100PaperConfig  `json:"config,omitempty"`
	Snapshots []moe.MultiSymbolSnapshot `json:"snapshots"`
}

func handleMicro100Replay(raw []byte) (any, error) {
	var in micro100ReplayInput
	if err := decodeStrictJSON(raw, &in); err != nil {
		return nil, err
	}
	if len(in.Snapshots) == 0 {
		return nil, errors.New("micro100-replay requires at least one snapshot")
	}
	cfg := moe.DefaultMicro100PaperConfig()
	if in.Config != nil {
		cfg = *in.Config
	}
	cfg.MaxStaleSeconds = 0 // offline deterministic replay
	st, err := moe.NewMicro100PaperState(cfg)
	if err != nil {
		return nil, err
	}
	reports := make([]moe.Micro100StepReport, 0, len(in.Snapshots))
	for _, snap := range in.Snapshots {
		rep, err := st.Step(snap, time.Time{})
		if err != nil {
			return nil, err
		}
		reports = append(reports, rep)
	}
	return map[string]any{
		"exchange_writes": 0,
		"steps":           reports,
		"final_state":     st,
	}, nil
}

func episodes(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: " + episodesUsage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	fs := flag.NewFlagSet("episodes "+args[0], flag.ContinueOnError)
	db := fs.String("db", "var/lab/episodes.sqlite", "episode database")
	switch args[0] {
	case "plan", "settle":
		market := fs.String("market", "var/dataset/market.sqlite", "market database, opened read-only")
		dir := fs.String("config", "config", "directory with tetik.toml")
		plan := fs.String("plan", "docs/lab/004-plan.md", "approved plan, recorded by its hash")
		commit := fs.String("commit", "", "git commit (defaults to git rev-parse HEAD)")
		var split, compare, out, review *string
		if args[0] == "settle" {
			split = fs.String("split", "", "only discovery is accepted")
			compare = fs.String("compare", "", "second settled database whose digest must be equal")
			out = fs.String("out", "docs/lab/004-stage-a.md", "report file")
			review = fs.String("review", "var/lab/review", "directory for the charts")
		}
		if err := parseAll(fs, args[1:]); err != nil {
			return err
		}
		fees, err := config.LoadFees(*dir)
		if err != nil {
			return err
		}
		text, err := os.ReadFile(*plan)
		if err != nil {
			return err
		}
		if err := defaultCommit(commit); err != nil {
			return err
		}
		hash := fmt.Sprintf("%x", sha256.Sum256(text))
		rates := edge.Fees{MakerBPS: int64(fees.MakerBPS), TakerBPS: int64(fees.TakerBPS)}
		if args[0] == "plan" {
			return edge.Plan(ctx, edge.PlanConfig{Market: *market, DB: *db, PlanSHA256: hash, Commit: *commit, Now: time.Now(), Fees: rates})
		}
		if *compare != "" {
			if err := otherBuild(*db, *compare); err != nil {
				return err
			}
		}
		if settled, err := edge.SettledRun(ctx, *db); err == nil {
			if settled != hash || *split != "discovery" {
				return errors.New("this database is already settled, for another plan or split")
			}
			fmt.Println("already settled, checking the gates and writing the report again")
			return stageA(ctx, *market, *db, *compare, *out, *review)
		}
		if err := edge.SettleAll(ctx, edge.SettleConfig{Market: *market, DB: *db, Split: *split, PlanSHA256: hash, Commit: *commit, Now: time.Now(), Fees: rates}); err != nil {
			return err
		}
		return stageA(ctx, *market, *db, *compare, *out, *review)
	case "counts":
		out := fs.String("out", "docs/lab/004-counts.md", "report file")
		if err := parseAll(fs, args[1:]); err != nil {
			return err
		}
		var report strings.Builder
		if err := edge.WriteCounts(ctx, *db, &report); err != nil {
			return err
		}
		return os.WriteFile(*out, []byte(report.String()), 0o644)
	case "digest":
		if err := parseAll(fs, args[1:]); err != nil {
			return err
		}
		digest, err := edge.Digest(ctx, *db)
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, digest)
		return nil
	}
	return errors.New("usage: " + episodesUsage)
}

// otherBuild refuses to compare a database with itself.
func otherBuild(db, compare string) error {
	first, err := os.Stat(db)
	if err != nil {
		return err
	}
	second, err := os.Stat(compare)
	if err != nil {
		return err
	}
	if os.SameFile(first, second) {
		return errors.New("--compare needs a second database, not the same file")
	}
	return nil
}

// stageA checks the gates of a settled database and writes the report. A failed
// gate is in the report and is also an error.
func stageA(ctx context.Context, market, db, compare, out, review string) error {
	gates := edge.StageAGates{SameDigest: "not checked"}
	if compare != "" {
		first, err := edge.Digest(ctx, db)
		if err != nil {
			return err
		}
		second, err := edge.Digest(ctx, compare)
		if err != nil {
			return err
		}
		gates.SameDigest = "yes"
		if first != second {
			gates.SameDigest = "NO"
		}
	}
	var err error
	if gates.TruncationChecked, gates.TruncationFailed, err = edge.VerifyTruncation(ctx, market, db, 200); err != nil {
		return err
	}
	if gates.Charts, err = edge.WriteReview(ctx, market, db, review); err != nil {
		return err
	}
	var report strings.Builder
	if err := edge.WriteStageA(ctx, db, gates, &report); err != nil {
		return err
	}
	if err := os.WriteFile(out, []byte(report.String()), 0o644); err != nil {
		return err
	}
	if gates.SameDigest == "NO" || len(gates.TruncationFailed) > 0 {
		return errors.New("a Stage A gate failed, see " + out)
	}
	if gates.SameDigest != "yes" || gates.TruncationChecked < 200 || gates.Charts < 40 {
		fmt.Println("Stage A is not complete yet, see the gates in " + out)
	}
	return nil
}

func defaultCommit(commit *string) error {
	if *commit != "" {
		return nil
	}
	head, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		return fmt.Errorf("git commit: %w", err)
	}
	*commit = strings.TrimSpace(string(head))
	return nil
}

const edgeUsage = "lab edge calibrate [--db PATH] [--out DIR] [--workers N] [--commit SHA]"

// edgeStages runs the owner-gated stages of plan 004.
func edgeStages(args []string) error {
	if len(args) == 0 || args[0] != "calibrate" {
		return errors.New("usage: " + edgeUsage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	fs := flag.NewFlagSet("edge calibrate", flag.ContinueOnError)
	db := fs.String("db", "var/lab/episodes.sqlite", "settled episode database")
	out := fs.String("out", "docs/lab", "directory for the report, the result and the trial log")
	workers := fs.Int("workers", 2, "parallel workers")
	commit := fs.String("commit", "", "git commit (defaults to git rev-parse HEAD)")
	if err := parseAll(fs, args[1:]); err != nil {
		return err
	}
	if err := defaultCommit(commit); err != nil {
		return err
	}
	result, err := lab.Calibrate(ctx, lab.CalibrateConfig{DB: *db, OutDir: *out, Commit: *commit, Command: "lab edge " + strings.Join(args, " "), Workers: *workers})
	if err != nil {
		return err
	}
	fmt.Printf("Stage B verdict: %s (%d of %d rotations, digest %s)\n", result.Verdict, result.FalseAlarms, result.Rotations, result.Digest)
	if result.Verdict != "PASS" {
		return errors.New("Stage B failed, so the experiment stops here")
	}
	return nil
}

func parseAll(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	return nil
}

func gateWord(pass bool) string {
	if pass {
		return "PASS"
	}
	return "FAIL"
}
