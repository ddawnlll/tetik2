package replay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// DiscoverRecordings finds recording directories under root. A directory with
// at least one segment is itself a recording; otherwise its immediate children
// that contain segments are returned in sorted order.
func DiscoverRecordings(root string) ([]string, error) {
	if root == "" {
		return nil, errors.New("recording root is empty")
	}
	info, err := os.Stat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", root)
	}
	if hasSegment(root) {
		return []string{root}, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var recordings []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(root, entry.Name())
		if hasSegment(path) {
			recordings = append(recordings, path)
		}
	}
	sort.Strings(recordings)
	return recordings, nil
}

func hasSegment(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() && isSegment(entry.Name()) {
			return true
		}
	}
	return false
}

// Gym replays every recording under root with at most maxParallel runs at once.
// Results keep discovery order regardless of completion order.
func Gym(ctx context.Context, root string, maxParallel int) ([]Report, error) {
	recordings, err := DiscoverRecordings(root)
	if err != nil {
		return nil, err
	}
	if len(recordings) == 0 {
		return nil, nil
	}
	if maxParallel < 1 {
		maxParallel = 1
	}
	permits := make(chan struct{}, maxParallel)
	reports := make([]Report, len(recordings))
	errs := make([]error, len(recordings))
	var wait sync.WaitGroup
	for index, recording := range recordings {
		index, recording := index, recording
		wait.Add(1)
		go func() {
			defer wait.Done()
			select {
			case permits <- struct{}{}:
			case <-ctx.Done():
				errs[index] = ctx.Err()
				return
			}
			defer func() { <-permits }()
			report, err := Play(ctx, recording, Strict)
			if err != nil {
				errs[index] = err
				return
			}
			reports[index] = report
		}()
	}
	wait.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return reports, nil
}

// Backtest plays one recording and writes its JSON report, creating parent
// directories when needed.
func Backtest(ctx context.Context, recording, out string) (Report, error) {
	report, err := Play(ctx, recording, Strict)
	if err != nil {
		return Report{}, err
	}
	if out != "" {
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return Report{}, err
		}
		encoded, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return Report{}, err
		}
		if err := os.WriteFile(out, append(encoded, '\n'), 0o644); err != nil {
			return Report{}, err
		}
	}
	return report, nil
}

// ScenarioCheck is one assertion inside a field scenario.
type ScenarioCheck struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

// ScenarioReport is the result of one field scenario.
type ScenarioReport struct {
	ID     string          `json:"id"`
	Passed bool            `json:"passed"`
	Checks []ScenarioCheck `json:"checks"`
}

// GraduationReport is the gym report. It never claims live readiness while a
// blocker remains.
type GraduationReport struct {
	GeneratedAt int64            `json:"generated_at"`
	Scenarios   []ScenarioReport `json:"scenarios"`
	Runs        []Report         `json:"runs"`
	Blockers    []string         `json:"blockers"`
}

// BuildGraduationReport computes blockers from what actually ran.
func BuildGraduationReport(generatedAt int64, scenarios []ScenarioReport, runs []Report) GraduationReport {
	var blockers []string
	failedScenario := false
	for _, scenario := range scenarios {
		if !scenario.Passed {
			failedScenario = true
		}
	}
	if failedScenario {
		blockers = append(blockers, "a field scenario failed")
	}
	if len(scenarios) == 0 {
		blockers = append(blockers, "no field scenarios were run")
	}
	if len(runs) == 0 {
		blockers = append(blockers, "no recorded replay runs")
	}
	allNoDecisions := len(runs) > 0
	for _, run := range runs {
		if run.Decisions != 0 {
			allNoDecisions = false
		}
	}
	if allNoDecisions {
		blockers = append(blockers, "decision replay is not implemented; no trades were simulated")
	}
	blockers = append(blockers, "graduation statistics need owner-labelled live trades")
	return GraduationReport{GeneratedAt: generatedAt, Scenarios: scenarios, Runs: runs, Blockers: blockers}
}

// LiveReady reports whether no blocker remains.
func (report GraduationReport) LiveReady() bool { return len(report.Blockers) == 0 }

// RenderMarkdown renders the report in the reference format.
func (report GraduationReport) RenderMarkdown() string {
	var builder strings.Builder
	builder.WriteString("# Tetik graduation report\n\n")
	builder.WriteString("Generated: ")
	builder.WriteString(time.UnixMilli(report.GeneratedAt).UTC().Format(time.RFC3339))
	builder.WriteString("\n\n")
	builder.WriteString("Live ready: ")
	if report.LiveReady() {
		builder.WriteString("yes")
	} else {
		builder.WriteString("no")
	}
	builder.WriteString("\n\n")

	builder.WriteString("## Field scenarios\n\n")
	if len(report.Scenarios) == 0 {
		builder.WriteString("No field scenarios were run.\n\n")
	} else {
		builder.WriteString("| Scenario | Result | Checks |\n| --- | --- | --- |\n")
		for _, scenario := range report.Scenarios {
			passed := 0
			for _, check := range scenario.Checks {
				if check.Passed {
					passed++
				}
			}
			result := "FAIL"
			if scenario.Passed {
				result = "PASS"
			}
			fmt.Fprintf(&builder, "| `%s` | %s | %d/%d |\n", scenario.ID, result, passed, len(scenario.Checks))
		}
		builder.WriteString("\n")
		for _, scenario := range report.Scenarios {
			fmt.Fprintf(&builder, "### `%s`\n\n", scenario.ID)
			for _, check := range scenario.Checks {
				result := "FAIL"
				if check.Passed {
					result = "PASS"
				}
				fmt.Fprintf(&builder, "- %s `%s`: %s\n", result, check.Name, check.Detail)
			}
			builder.WriteString("\n")
		}
	}

	builder.WriteString("## Strict replay runs\n\n")
	if len(report.Runs) == 0 {
		builder.WriteString("No recording was replayed.\n\n")
	} else {
		builder.WriteString("| Recording | Events | Decisions | Net micro-USDT | Hash |\n")
		builder.WriteString("| --- | --- | --- | --- | --- |\n")
		for _, run := range report.Runs {
			fmt.Fprintf(&builder, "| `%s` | %d | %d | %d | `%s` |\n",
				run.Recording, run.Events, run.Decisions, run.NetMicroUSD, run.LedgerHash)
		}
		builder.WriteString("\n")
	}

	builder.WriteString("## Graduation metrics\n\n")
	for _, label := range []string{
		"Net expected return per trade",
		"Block bootstrap confidence interval",
		"Rules-only arm difference",
		"Do-nothing arm difference",
		"Process score",
		"Calibration (Brier)",
		"Maximum drawdown",
		"Trades per day",
		"LLM latency",
		"Memory contribution",
	} {
		fmt.Fprintf(&builder, "- %s: n/a\n", label)
	}
	builder.WriteString("\n## Blockers\n\n")
	if len(report.Blockers) == 0 {
		builder.WriteString("None.\n")
	} else {
		for _, blocker := range report.Blockers {
			fmt.Fprintf(&builder, "- %s\n", blocker)
		}
	}
	return builder.String()
}

// WriteMarkdown writes the rendered report, creating parent directories.
func (report GraduationReport) WriteMarkdown(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(report.RenderMarkdown()), 0o644)
}
