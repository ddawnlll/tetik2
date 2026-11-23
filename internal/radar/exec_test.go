package radar

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExecutionRequestFailsClosed(t *testing.T) {
	if err := GuardExecutionRequest(true); !errors.Is(err, ErrExecutionDisabled) {
		t.Fatalf("err = %v", err)
	}
	if err := GuardExecutionRequest(false); err != nil {
		t.Fatalf("dry run err = %v", err)
	}
}

func TestIntentFromPlanIsNeverExecutable(t *testing.T) {
	plan := bookPlan(10_000_000_000, 9_500_000_000, 11_000_000_000)
	intent := IntentFromPlan(plan)
	if !intent.DryRun || intent.Executable || intent.Verdict != "dry_run" {
		t.Fatalf("intent = %+v", intent)
	}
}

func TestDryRunExecWritesOnlyIntents(t *testing.T) {
	path, atMS := createSyntheticMarket(t)
	dataset, err := OpenDataset(path)
	if err != nil {
		t.Fatal(err)
	}
	defer dataset.Close()
	cfg := DefaultExecCfg()
	cfg.AtMS = atMS + 1
	cfg.Symbol = "AAAUSDT"
	cfg.IntentsPath = filepath.Join(t.TempDir(), "execution-intents.jsonl")
	cfg.Scan.MaxSymbols = 10
	report, err := DryRunExec(context.Background(), dataset, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Intents) == 0 {
		t.Fatalf("no intents: %+v", report)
	}
	for _, intent := range report.Intents {
		if !intent.DryRun || intent.Executable || intent.Verdict != "dry_run" {
			t.Fatalf("intent = %+v", intent)
		}
	}
	file, err := os.Open(cfg.IntentsPath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	lines := 0
	for scanner.Scan() {
		lines++
		var stored ExecIntent
		if err := json.Unmarshal(scanner.Bytes(), &stored); err != nil {
			t.Fatal(err)
		}
		if !stored.DryRun || stored.Executable {
			t.Fatalf("stored = %+v", stored)
		}
	}
	if lines != len(report.Intents) {
		t.Fatalf("lines = %d intents = %d", lines, len(report.Intents))
	}
}

func TestApplyInvalidTimestamp(t *testing.T) {
	path, _ := createSyntheticMarket(t)
	dataset, err := OpenDataset(path)
	if err != nil {
		t.Fatal(err)
	}
	defer dataset.Close()
	cfg := DefaultExecCfg()
	cfg.AtMS = 1
	cfg.WriteIntents = false
	cfg.Scan.MaxSymbols = 1
	// A tiny window should simply produce zero intents rather than an error.
	report, err := DryRunExec(context.Background(), dataset, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, intent := range report.Intents {
		if intent.Executable || !strings.EqualFold(intent.Verdict, "dry_run") {
			t.Fatalf("intent = %+v", intent)
		}
	}
}
