// Command lab runs the offline learning-rule experiments (Stage B).
//
// It never touches exchange, network or LLM paths. Every seed run appends one
// audit line to docs/lab/trials.jsonl and writes deterministic result JSON plus
// markdown reports under docs/lab.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"tetik/internal/lab"
)

func main() {
	if len(os.Args) < 2 || os.Args[1] != "stage-b" {
		fmt.Fprintln(os.Stderr, "usage: lab stage-b [--out DIR] [--trials PATH] [--commit SHA] [--command TEXT] [--workers N] [--determinism-check]")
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

func gateWord(pass bool) string {
	if pass {
		return "PASS"
	}
	return "FAIL"
}
