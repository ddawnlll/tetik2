// Command lab runs the offline experiments: the learning rules (stage-b) and
// the edge research of plan 004 (episodes).
//
// It never touches exchange, network or LLM paths. Every stage-b seed run
// appends one audit line to docs/lab/trials.jsonl and writes deterministic
// result JSON plus markdown reports under docs/lab.
package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"time"

	"tetik/internal/config"
	"tetik/internal/edge"
	"tetik/internal/lab"
)

func main() {
	commands := map[string]func([]string) error{"episodes": episodes, "edge": edgeStages}
	if len(os.Args) > 1 && commands[os.Args[1]] != nil {
		if err := commands[os.Args[1]](os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) < 2 || os.Args[1] != "stage-b" {
		fmt.Fprintln(os.Stderr, "usage: lab stage-b [--out DIR] [--trials PATH] [--commit SHA] [--command TEXT] [--workers N] [--determinism-check]\n       "+episodesUsage+"\n       "+edgeUsage)
		os.Exit(2)
	}
	fs := flag.NewFlagSet("stage-b", flag.ExitOnError)
	out := fs.String("out", "docs/lab", "directory for reports and results")
	trials := fs.String("trials", "docs/lab/trials.jsonl", "append-only trial log")
	commit := fs.String("commit", "", "harness git commit (defaults to git rev-parse HEAD)")
	command := fs.String("command", "", "exact command recorded in reports (defaults to argv)")
	workers := fs.Int("workers", 2, "parallel workers (keep at most 2 on this host)")
	det := fs.Bool("determinism-check", false, "run the full computation twice and compare deterministic digests")
	if err := fs.Parse(os.Args[2:]); err != nil {
		os.Exit(2)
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
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("Stage B complete\n")
	detStr := "not-run"
	if res.R000.Determinism.Performed {
		detStr = fmt.Sprintf("%t", res.R000.Determinism.Identical)
	}
	fmt.Printf("000 verdict: %s (broken_valid=%d broken_pass_any=%d baseline_checks=%t determinism=%s)\n",
		res.R000.Verdict, res.R000.BrokenValidCount, res.R000.BrokenPassAnyExperiment, res.R000.BaselineChecksPass, detStr)
	fmt.Printf("001 verdict: %s\n", res.R001.Verdict)
	fmt.Printf("002 gate: %s\n", gateWord(res.R002.Gate.Pass))
	for _, v := range res.R003.Verdicts {
		fmt.Println(v.Decision)
	}
}

const episodesUsage = "lab episodes plan|counts|digest|settle [--market PATH] [--db PATH] [--config DIR] [--plan PATH] [--commit SHA] [--out PATH] [--split discovery] [--compare PATH] [--review DIR]"

func episodes(args []string) error {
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
		fmt.Println(digest)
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

const edgeUsage = `lab edge calibrate [--db PATH] [--out DIR] [--workers N] [--commit SHA]
       lab edge discover [--db PATH] [--market PATH] [--plan PATH] [--out DIR] [--commit SHA]
       lab edge holdout --survivors-sha256 HEX --approved-by NAME [same flags as discover]`

// edgeStages runs the owner-gated stages of plan 004. Discover and holdout can
// each run only once.
func edgeStages(args []string) error {
	if len(args) == 0 || !slices.Contains([]string{"calibrate", "discover", "holdout"}, args[0]) {
		return errors.New("usage: " + edgeUsage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	stage := args[0]
	fs := flag.NewFlagSet("edge "+stage, flag.ContinueOnError)
	db := fs.String("db", "var/lab/episodes.sqlite", "settled episode database")
	out := fs.String("out", "docs/lab", "directory for the report, the result and the trial log")
	commit := fs.String("commit", "", "git commit (defaults to git rev-parse HEAD)")
	command := "lab edge " + strings.Join(args, " ")
	if stage == "calibrate" {
		workers := fs.Int("workers", 2, "parallel workers")
		if err := errors.Join(parseAll(fs, args[1:]), defaultCommit(commit)); err != nil {
			return err
		}
		result, err := lab.Calibrate(ctx, lab.CalibrateConfig{DB: *db, OutDir: *out, Commit: *commit, Command: command, Workers: *workers})
		if err != nil {
			return err
		}
		fmt.Printf("Stage B verdict: %s (%d of %d rotations, digest %s)\n", result.Verdict, result.FalseAlarms, result.Rotations, result.Digest)
		if result.Verdict != "PASS" {
			return errors.New("Stage B failed, so the experiment stops here")
		}
		return nil
	}

	market := fs.String("market", "var/dataset/market.sqlite", "market data of tetik dataset sync")
	plan := fs.String("plan", "docs/lab/004-plan.md", "approved plan")
	var survivors, approvedBy *string
	if stage == "holdout" {
		survivors = fs.String("survivors-sha256", "", "hash of the approved survivor list in 004-report.md")
		approvedBy = fs.String("approved-by", "", "owner who approved this list")
	}
	if err := errors.Join(parseAll(fs, args[1:]), defaultCommit(commit)); err != nil {
		return err
	}
	text, err := os.ReadFile(*plan)
	if err != nil {
		return err
	}
	cfg := lab.StageConfig{DB: *db, Market: *market, OutDir: *out, PlanSHA256: fmt.Sprintf("%x", sha256.Sum256(text)), Commit: *commit, Command: command}
	if stage == "discover" {
		result, err := lab.Discover(ctx, cfg)
		if err != nil {
			return err
		}
		fmt.Printf("Stage C: %d survivors, list SHA-256 %s\n", len(result.Survivors), result.SurvivorsSHA256)
		return nil
	}
	cfg.SurvivorsSHA256, cfg.ApprovedBy = *survivors, *approvedBy
	result, err := lab.OpenHoldout(ctx, cfg)
	if err != nil {
		return err
	}
	for _, r := range result.Results {
		fmt.Printf("%s: %s\n", r.CandidateID, r.Verdict)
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
