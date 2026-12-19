// This file tests the deterministic stream and trial recorder skeleton.
//
// It verifies that seeds are reproducible, that each recorded run appends
// exactly one canonical JSON line including failures, and that the required
// trial fields survive a round trip through the append-only file.
package lab

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNewStreamDeterministicPerKey(t *testing.T) {
	a := NewStream("001|a|1100|0|rng").Uint64()
	b := NewStream("001|a|1100|0|rng").Uint64()
	if a != b {
		t.Fatalf("same key gave %d then %d", a, b)
	}
	c := NewStream("001|a|1100|1|rng").Uint64()
	if a == c {
		t.Fatalf("different keys gave same first value %d", a)
	}
}

func TestRunnerAppendsOneLinePerRunIncludingFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trials.jsonl")
	fixed := time.Date(2026, 12, 19, 10, 0, 0, 123456789, time.UTC)
	runner := Runner{
		TrialsPath: path,
		GitCommit:  "abc123",
		Now:        func() time.Time { return fixed },
	}
	params := map[string]any{"variant": "001a", "b": true, "a": 1}
	got, err := runner.Run(context.Background(), "001", 1100, params, func(context.Context) (any, error) {
		return map[string]any{"false_promotion_rate": 0.24, "n": 100}, nil
	})
	if err != nil {
		t.Fatalf("success run: %v", err)
	}
	if got.ExperimentID != "001" || got.GitCommit != "abc123" || got.Seed != 1100 {
		t.Fatalf("unexpected record: %+v", got)
	}
	if got.Timestamp != fixed.Format(time.RFC3339Nano) {
		t.Fatalf("timestamp %q", got.Timestamp)
	}

	wantErr := errors.New("boom")
	if _, err := runner.Run(context.Background(), "001", 1101, nil, func(context.Context) (any, error) {
		return "partial", wantErr
	}); !errors.Is(err, wantErr) {
		t.Fatalf("failure run err = %v", err)
	}

	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	var lines []string
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 {
		t.Fatalf("want 2 trial lines, got %d: %q", len(lines), lines)
	}
	for i, line := range lines {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("line %d is not JSON: %v", i, err)
		}
		for _, field := range []string{"experiment_id", "git_commit", "seed", "parameters", "result", "timestamp"} {
			if _, ok := record[field]; !ok {
				t.Fatalf("line %d missing field %q: %s", i, field, line)
			}
		}
	}
	var second map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatal(err)
	}
	if second["error"] != "boom" {
		t.Fatalf("failure line error field: %v", second["error"])
	}
	if params["a"] != 1 {
		t.Fatalf("caller params mutated: %v", params)
	}
}

func TestRunnerSerializesStableBytesIgnoringTimestamp(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	run := func(name string) string {
		path := filepath.Join(dir, name)
		runner := Runner{TrialsPath: path, GitCommit: "abc123", Now: func() time.Time { return now }}
		params := map[string]any{"z": 1, "a": 2}
		if _, err := runner.Run(context.Background(), "002", 2100, params, func(context.Context) (any, error) {
			return map[string]any{"detection_rate": 0.8, "median_trades": 42}, nil
		}); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	first := run("one.jsonl")
	second := run("two.jsonl")
	if first != second {
		t.Fatalf("same run produced different bytes:\n%s\n%s", first, second)
	}
}
