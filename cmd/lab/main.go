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
	"strings"
	"time"

	"tetik/internal/config"
	"tetik/internal/edge"
	"tetik/internal/lab"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "episodes" {
		if err := episodes(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) < 2 || os.Args[1] != "stage-b" {
		fmt.Fprintln(os.Stderr, "usage: lab stage-b [--out DIR] [--trials PATH] [--commit SHA] [--command TEXT] [--workers N] [--determinism-check]\n       "+episodesUsage)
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

const episodesUsage = "lab episodes plan|counts|digest [--market PATH] [--db PATH] [--config DIR] [--plan PATH] [--commit SHA] [--out PATH]"

func episodes(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: " + episodesUsage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	fs := flag.NewFlagSet("episodes "+args[0], flag.ContinueOnError)
	db := fs.String("db", "var/lab/episodes.sqlite", "episode database")
	switch args[0] {
	case "plan":
		market := fs.String("market", "var/dataset/market.sqlite", "market database, opened read-only")
		dir := fs.String("config", "config", "directory with tetik.toml")
		plan := fs.String("plan", "docs/lab/004-plan.md", "approved plan, recorded by its hash")
		commit := fs.String("commit", "", "git commit (defaults to git rev-parse HEAD)")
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
		if *commit == "" {
			head, err := exec.Command("git", "rev-parse", "HEAD").Output()
			if err != nil {
				return fmt.Errorf("git commit: %w", err)
			}
			*commit = strings.TrimSpace(string(head))
		}
		return edge.Plan(ctx, edge.PlanConfig{
			Market: *market, DB: *db, PlanSHA256: fmt.Sprintf("%x", sha256.Sum256(text)), Commit: *commit, Now: time.Now(),
			Fees: edge.Fees{MakerBPS: int64(fees.MakerBPS), TakerBPS: int64(fees.TakerBPS)},
		})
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
