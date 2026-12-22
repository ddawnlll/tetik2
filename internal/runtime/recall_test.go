package runtime

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"tetik/internal/learning"
	"tetik/internal/ledger"
	"tetik/internal/llm"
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
	// Only a verdict makes a lesson recallable. The counters do not.
	confirm(t, db, 2, 3)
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
		confirm(t, db, int64(5+i))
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

// confirm records a verdict as the import of a Stage D result does.
func confirm(t *testing.T, db *ledger.DB, ids ...int64) {
	t.Helper()
	if _, err := db.SQL().Exec(`CREATE TABLE IF NOT EXISTS go_lesson_verdict (id INTEGER PRIMARY KEY, lesson_id INTEGER NOT NULL, candidate_id TEXT NOT NULL,
		plan_sha256 TEXT NOT NULL, result_sha256 TEXT NOT NULL, result TEXT NOT NULL CHECK (result IN ('confirmed', 'revoked')), at_ms INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if _, err := db.SQL().Exec(`INSERT INTO go_lesson_verdict (lesson_id,candidate_id,plan_sha256,result_sha256,result,at_ms) VALUES (?,'c','p','r','confirmed',1)`, id); err != nil {
			t.Fatal(err)
		}
	}
}

// seenByTrader is everything about lessons that reaches the model.
func seenByTrader(t *testing.T, db *ledger.DB) string {
	t.Helper()
	s := shadow{db: db, paperActions: true}
	call := llm.ToolCall{ID: "1", Type: "function"}
	call.Function.Name, call.Function.Arguments = "recall_lessons", `{"scope":"range"}`
	answer, err := s.paperTool(t.Context(), call)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	return s.recallBlock(t.Context()) + string(encoded)
}

func lessonDB(t *testing.T, support, contradict int) *ledger.DB {
	t.Helper()
	db, err := ledger.Open(t.Context(), filepath.Join(t.TempDir(), "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.SQL().Exec(`INSERT INTO lessons(text,scope,status,support,contradict) VALUES('the idea','range','core',?,?)`, support, contradict); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestR0SupportedLessonIsNotRecalled(t *testing.T) {
	db := lessonDB(t, 100, 0)
	if seen := seenByTrader(t, db); strings.Contains(seen, "the idea") {
		t.Fatalf("a lesson without a verdict is shown: %s", seen)
	}
	// The same with an existing but unrelated verdict.
	confirm(t, db, 77)
	if seen := seenByTrader(t, db); strings.Contains(seen, "the idea") {
		t.Fatalf("a lesson without a verdict is shown: %s", seen)
	}
}

func TestConfirmedLessonIsRecalled(t *testing.T) {
	db := lessonDB(t, 0, 50)
	confirm(t, db, 1)
	if seen := seenByTrader(t, db); strings.Count(seen, "the idea") != 2 {
		t.Fatalf("the confirmed lesson is missing: %s", seen)
	}
}

func TestRevokedLessonIsNotRecalled(t *testing.T) {
	db := lessonDB(t, 100, 0)
	confirm(t, db, 1)
	if err := learning.Revoke(t.Context(), db, 1, 2); err != nil {
		t.Fatal(err)
	}
	if seen := seenByTrader(t, db); strings.Contains(seen, "the idea") {
		t.Fatalf("a revoked lesson is shown: %s", seen)
	}
}

func TestRecallBlockIsEmptyAfterReadError(t *testing.T) {
	db := lessonDB(t, 100, 0)
	confirm(t, db, 1)
	// Without this column the verdict cannot be read.
	if _, err := db.SQL().Exec(`ALTER TABLE go_lesson_verdict RENAME COLUMN result TO other`); err != nil {
		t.Fatal(err)
	}
	s := shadow{db: db, paperActions: true}
	if block := s.recallBlock(t.Context()); block != "" {
		t.Fatalf("a read error shows lessons: %s", block)
	}
	call := llm.ToolCall{ID: "1", Type: "function"}
	call.Function.Name, call.Function.Arguments = "recall_lessons", `{"scope":"range"}`
	if answer, err := s.paperTool(t.Context(), call); err == nil {
		t.Fatalf("a read error shows lessons: %v", answer)
	}
}

func TestReinforceCannotChangeRecall(t *testing.T) {
	db := lessonDB(t, 0, 0)
	if _, err := db.SQL().Exec(`INSERT INTO lessons(text,scope,status,support,contradict) VALUES('second idea','range','hypothesis',0,0),('unproven','range','hypothesis',9,0)`); err != nil {
		t.Fatal(err)
	}
	confirm(t, db, 1, 2)
	before := seenByTrader(t, db)
	for episode := int64(1); episode <= 40; episode++ {
		if _, err := db.SQL().Exec(`INSERT INTO episodes(id,mode,opened_ms,closed_ms,pnl_micro_usd) VALUES(?,'paper',1,2,5)`, episode); err != nil {
			t.Fatal(err)
		}
		for lesson, agrees := range map[int64]bool{1: true, 2: false, 3: true} {
			if err := learning.Reinforce(t.Context(), db, lesson, episode, agrees); err != nil {
				t.Fatal(err)
			}
		}
	}
	if after := seenByTrader(t, db); after != before || strings.Contains(after, "unproven") {
		t.Fatalf("evidence counters changed the prompt:\n%s\n%s", before, after)
	}
}
