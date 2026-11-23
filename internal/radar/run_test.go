package radar

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunHelpIsShadowOnly(t *testing.T) {
	var out bytes.Buffer
	if err := Run(context.Background(), "help", nil, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "never signs") {
		t.Fatalf("help = %q", out.String())
	}
	if !strings.Contains(out.String(), "radar-exec") {
		t.Fatalf("help = %q", out.String())
	}
}

func TestRunRejectsUnknownFamily(t *testing.T) {
	var out bytes.Buffer
	if err := Run(context.Background(), "orders", nil, &out); err == nil {
		t.Fatal("expected error")
	}
}

func TestRadarExecRefusesExecuteBeforeTouchingData(t *testing.T) {
	var out bytes.Buffer
	err := Run(context.Background(), "radar-exec", []string{"--execute"}, &out)
	if !errors.Is(err, ErrExecutionDisabled) {
		t.Fatalf("err = %v", err)
	}
}

func TestRadarScanCommand(t *testing.T) {
	path, atMS := createSyntheticMarket(t)
	storePath := filepath.Join(t.TempDir(), "radar.sqlite")
	reportPath := filepath.Join(t.TempDir(), "scan.json")
	var out bytes.Buffer
	err := Run(context.Background(), "radar", []string{
		"scan",
		"--at", timeFromMS(atMS),
		"--dataset", path,
		"--store", storePath,
		"--report", reportPath,
		"--symbols", "10",
		"--top", "5",
	}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "candidates=") {
		t.Fatalf("out = %q", out.String())
	}
}

func TestPaperFamilyIsAnAliasForOpportunity(t *testing.T) {
	path, atMS := createSyntheticMarket(t)
	storePath := filepath.Join(t.TempDir(), "radar.sqlite")
	reportPath := filepath.Join(t.TempDir(), "paper.json")
	var out bytes.Buffer
	err := Run(context.Background(), "paper", []string{
		"simulate",
		"--from", timeFromMS(atMS - 6*DayMS),
		"--to", timeFromMS(atMS + 1),
		"--dataset", path,
		"--store", storePath,
		"--report", reportPath,
		"--symbols", "10",
	}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "book") {
		t.Fatalf("out = %q", out.String())
	}
}

func TestRadarPaperSubcommand(t *testing.T) {
	path, atMS := createSyntheticMarket(t)
	storePath := filepath.Join(t.TempDir(), "radar.sqlite")
	reportPath := filepath.Join(t.TempDir(), "paper.json")
	var out bytes.Buffer
	err := Run(context.Background(), "radar", []string{
		"paper",
		"simulate",
		"--from", timeFromMS(atMS - 6*DayMS),
		"--to", timeFromMS(atMS + 1),
		"--dataset", path,
		"--store", storePath,
		"--report", reportPath,
		"--symbols", "10",
	}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "book") {
		t.Fatalf("out = %q", out.String())
	}
}

func TestRadarExecDryRunCommand(t *testing.T) {
	path, atMS := createSyntheticMarket(t)
	storePath := filepath.Join(t.TempDir(), "radar.sqlite")
	intentsPath := filepath.Join(t.TempDir(), "intents.jsonl")
	var out bytes.Buffer
	err := Run(context.Background(), "radar-exec", []string{
		"--at", timeFromMS(atMS + 1),
		"--dataset", path,
		"--store", storePath,
		"--intents", intentsPath,
		"--symbol", "AAAUSDT",
		"--top", "10",
		"--json",
	}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"dry_run": true`) || !strings.Contains(out.String(), `"executable": false`) {
		t.Fatalf("out = %q", out.String())
	}
}
