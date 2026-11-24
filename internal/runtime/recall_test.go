package runtime

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"tetik/internal/ledger"
)

func TestRecallBlockIsRankedBoundedAndCompleteLines(t *testing.T) {
	ctx := t.Context()
	db, err := ledger.Open(ctx, filepath.Join(t.TempDir(), "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	seed := []struct {
		text          string
		status        string
		support, deny int
	}{
		{"unproven idea", "hypothesis", 3, 0},
		{"supported range lesson", "supported", 12, 1},
		{"core trend lesson", "core", 31, 4},
		{"retired lesson", "retired", 4, 20},
	}
	for _, l := range seed {
		if _, err := db.SQL().ExecContext(ctx, `INSERT INTO lessons(text,scope,status,support,contradict) VALUES(?,?,?,?,?)`, l.text, "range", l.status, l.support, l.deny); err != nil {
			t.Fatal(err)
		}
	}
	s := shadow{db: db}
	first := s.recallBlock(ctx)
	if first != s.recallBlock(ctx) {
		t.Fatal("recall rendering is not deterministic")
	}
	if !strings.Contains(first, "core trend lesson") || !strings.Contains(first, "supported range lesson") {
		t.Fatalf("missing supported lessons: %q", first)
	}
	if strings.Contains(first, "unproven idea") || strings.Contains(first, "retired lesson") {
		t.Fatalf("unsupported lesson leaked into prompt: %q", first)
	}
	if strings.Index(first, "id=3") > strings.Index(first, "id=2") {
		t.Fatalf("weaker lesson ranked first: %q", first)
	}
	for i := 0; i < 60; i++ {
		if _, err := db.SQL().ExecContext(ctx, `INSERT INTO lessons(text,scope,status,support,contradict) VALUES(?,?,?,?,?)`, fmt.Sprintf("lesson %02d %s", i, strings.Repeat("x", 400)), "trend", "supported", 12, 0); err != nil {
			t.Fatal(err)
		}
	}
	block := s.recallBlock(ctx)
	if tokens(block) > recallTokenBudget || len(block) == 0 {
		t.Fatalf("block exceeded budget: %d tokens", tokens(block))
	}
	if strings.Count(block, "\n") < 2 || !strings.HasSuffix(block, "\n") {
		t.Fatalf("block is not whole lines: %q", block[len(block)-40:])
	}
	lines := strings.Split(strings.TrimSuffix(block, "\n"), "\n")
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "- id=") {
		t.Fatalf("truncated recall item: %q", last)
	}
}
