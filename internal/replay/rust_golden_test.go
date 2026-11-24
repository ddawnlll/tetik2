package replay

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type day1ReportGolden struct {
	Events       uint64 `json:"events"`
	Decisions    uint64 `json:"decisions"`
	NetMicroUSDT int64  `json:"net_micro_usdt"`
	DurationMS   uint64 `json:"duration_ms"`
	LedgerHash   string `json:"ledger_hash"`
	SkippedBytes uint64 `json:"skipped_bytes"`
	StoppedAt    *int64 `json:"stopped_at"`
}

type canonicalJSONGolden struct {
	Cases []struct {
		Name              string `json:"name"`
		Kind              string `json:"kind"`
		InputJSON         string `json:"input_json"`
		ExpectedCanonical string `json:"expected_canonical"`
	} `json:"cases"`
}

func TestRustGoldenReplayDay1(t *testing.T) {
	day1Dir := filepath.Join("..", "..", "testdata", "rust", "replay", "day1")
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "rust", "replay", "day1_report.json"))
	if err != nil {
		t.Fatalf("read day1 report golden: %v", err)
	}
	var want day1ReportGolden
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("unmarshal day1 report golden: %v", err)
	}

	got, err := Play(context.Background(), day1Dir, Strict)
	if err != nil {
		t.Fatalf("Play(day1): %v", err)
	}
	if got.Events != want.Events {
		t.Errorf("Events = %d, want %d", got.Events, want.Events)
	}
	if got.Decisions != want.Decisions {
		t.Errorf("Decisions = %d, want %d", got.Decisions, want.Decisions)
	}
	if got.Fills != 4 {
		t.Errorf("Fills = %d, want 4", got.Fills)
	}
	if got.NetMicroUSD != want.NetMicroUSDT {
		t.Errorf("NetMicroUSD = %d, want %d", got.NetMicroUSD, want.NetMicroUSDT)
	}
	if got.DurationMS != want.DurationMS {
		t.Errorf("DurationMS = %d, want %d", got.DurationMS, want.DurationMS)
	}
	if got.LedgerHash != want.LedgerHash {
		t.Errorf("LedgerHash = %q, want %q", got.LedgerHash, want.LedgerHash)
	}
	if got.SkippedBytes != want.SkippedBytes {
		t.Errorf("SkippedBytes = %d, want %d", got.SkippedBytes, want.SkippedBytes)
	}
	if (got.StoppedAt == nil) != (want.StoppedAt == nil) || (got.StoppedAt != nil && *got.StoppedAt != *want.StoppedAt) {
		t.Errorf("StoppedAt = %v, want %v", got.StoppedAt, want.StoppedAt)
	}
}

func TestRustGoldenCanonicalJSON(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "rust", "canonical_json.json"))
	if err != nil {
		t.Fatalf("read canonical_json golden: %v", err)
	}
	var g canonicalJSONGolden
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatalf("unmarshal canonical_json golden: %v", err)
	}
	for _, tc := range g.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			got, err := CanonicalJSON([]byte(tc.InputJSON))
			if err != nil {
				t.Fatalf("CanonicalJSON error: %v", err)
			}
			if string(got) != tc.ExpectedCanonical {
				t.Errorf("CanonicalJSON mismatch:\n got: %s\nwant: %s", string(got), tc.ExpectedCanonical)
			}
		})
	}
}
