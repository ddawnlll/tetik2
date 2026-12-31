package memory

import (
	"context"
	"path/filepath"
	"testing"
)

func TestMemoryStorePersistenceCausalRecallAndEvolution(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ai_memory.sqlite")
	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	// Verify default Phase 1-3 research knowledge seeded cleanly.
	allK, err := st.SearchKnowledge(ctx, "kyle", "", 10)
	if err != nil || len(allK) < 2 {
		t.Fatalf("expected seeded kyle knowledge entries, got %d err=%v", len(allK), err)
	}
	fals, err := st.SearchKnowledge(ctx, "", "falsified", 10)
	if err != nil || len(fals) < 4 {
		t.Fatalf("expected seeded falsified entries, got %d err=%v", len(fals), err)
	}

	// Record episode at T=1000, resolve at T=2000; recall at T=1500 must NOT see future outcome!
	id1, err := st.RecordEpisode(ctx, Episode{
		TraderID: "deepseek", DecisionMS: 1000, Regime: "range_chop",
		EquityBefore: 100.0, Experts: map[string]float64{"kyle_slow_mn": 0.8, "cash_reserve": 0.2},
		CashPct: 20, Thesis: "High dispersion in chop", RiskPlan: "20% stop",
	})
	if err != nil {
		t.Fatalf("RecordEpisode: %v", err)
	}
	if err := st.ResolveEpisode(ctx, id1, 2000, 104.5, "Kyle slow captured spread cleanly"); err != nil {
		t.Fatalf("ResolveEpisode: %v", err)
	}
	early, err := st.RecallEpisodes(ctx, "deepseek", 1500, "", 10)
	if err != nil {
		t.Fatalf("RecallEpisodes early: %v", err)
	}
	if len(early) != 0 {
		t.Fatalf("causal leak: episode resolved at 2000 visible at 1500: %+v", early)
	}
	later, err := st.RecallEpisodes(ctx, "deepseek", 2500, "range_chop", 10)
	if err != nil || len(later) != 1 || later[0].OutcomeStatus != "win" || later[0].PnLUSD != 4.5 {
		t.Fatalf("expected resolved win episode at 2500, got %+v err=%v", later, err)
	}

	// Reflection, playbook note, hypothesis queue.
	if _, err := st.AddReflection(ctx, Reflection{
		TraderID: "deepseek", CreatedMS: 2100, Regime: "range_chop", Category: "win_pattern",
		ExpertsTags: "kyle_slow_mn", Content: "20% cash buffer prevented shock whipsaw", Adjustment: "keep cash>=15% on low dispersion",
	}); err != nil {
		t.Fatalf("AddReflection: %v", err)
	}
	if err := st.UpsertPlaybookNote(ctx, "deepseek", PlaybookNote{
		NoteKey: "chop_cash", Regime: "range_chop", RuleText: "Hold 15-30% cash in low dispersion chop", Confidence: 0.72, Support: 1, UpdatedMS: 2100,
	}); err != nil {
		t.Fatalf("UpsertPlaybookNote: %v", err)
	}
	if _, err := st.ProposeHypothesis(ctx, Hypothesis{
		TraderID: "deepseek", CreatedMS: 2100, Statement: "Combine Kyle slow with Funding fade when funding > 30% ann",
		LogicSummary: "70/30 blend", ExpectedRegime: "bull_trend", FalsificationCondition: "Sharpe < Kyle standalone over 6m OOS",
	}); err != nil {
		t.Fatalf("ProposeHypothesis: %v", err)
	}
	_ = st.Close()

	// Re-open and confirm persistence!
	st2, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("re-Open: %v", err)
	}
	defer st2.Close()
	refs, err := st2.RecallReflections(ctx, "deepseek", 3000, 5)
	if err != nil || len(refs) != 1 {
		t.Fatalf("expected 1 persisted reflection, got %+v err=%v", refs, err)
	}
	pb, err := st2.RecallPlaybook(ctx, "deepseek", 3000, 5)
	if err != nil || len(pb) != 1 {
		t.Fatalf("expected 1 persisted playbook note, got %+v err=%v", pb, err)
	}
	hyps, err := st2.ListHypotheses(ctx, "deepseek", 3000, 5)
	if err != nil || len(hyps) != 1 || hyps[0].Status != "queued" {
		t.Fatalf("expected 1 persisted hypothesis, got %+v err=%v", hyps, err)
	}
}

func TestPaperCheckpointRollbackAndCorruption(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fail := true
	step := func(tx *Store) (any, any, error) {
		if _, err := tx.AddReflection(ctx, Reflection{TraderID: "arm", CreatedMS: 1, Content: "test"}); err != nil {
			return nil, nil, err
		}
		if fail {
			return nil, nil, context.Canceled
		}
		return "state", "report", nil
	}
	if err = st.CommitPaper(ctx, 0, 1, step); err != context.Canceled {
		t.Fatal(err)
	}
	refs, err := st.RecallReflections(ctx, "arm", 2, 10)
	if err != nil || len(refs) != 0 {
		t.Fatal("partial transaction", refs, err)
	}
	fail = false
	if err = st.CommitPaper(ctx, 0, 1, step); err != nil {
		t.Fatal(err)
	}
	if err = st.CommitPaper(ctx, 0, 1, step); err == nil {
		t.Fatal("duplicate step")
	}
	ms, raw, err := st.PaperState(ctx)
	if ms != 1 || string(raw) != `"state"` || err != nil {
		t.Fatal(ms, string(raw), err)
	}
	if _, err = st.db.ExecContext(ctx, "UPDATE paper_checkpoint_v1 SET state='{}'"); err != nil {
		t.Fatal(err)
	}
	if _, _, err = st.PaperState(ctx); err == nil {
		t.Fatal("corruption accepted")
	}
}

func TestPaperReceiptsProtectHistoryAndBlockCorruptHead(t *testing.T) {
	ctx := t.Context()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "verify.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	calls := 0
	step := func(*Store) (any, any, error) { calls++; return calls, calls, nil }
	for i := int64(1); i <= 3; i++ {
		if err := st.CommitPaper(ctx, i-1, i, step); err != nil {
			t.Fatal(err)
		}
	}
	if ms, _, err := st.PaperState(ctx); err != nil || ms != 3 {
		t.Fatal(ms, err)
	}
	for _, q := range []string{
		"UPDATE paper_steps_v1 SET report='0' WHERE as_of_ms=1",
		"DELETE FROM paper_steps_v1 WHERE as_of_ms=2",
		"INSERT OR REPLACE INTO paper_steps_v1 VALUES(1,'0')",
		"UPDATE paper_receipts_v1 SET previous_ms=0 WHERE as_of_ms=3",
		"DELETE FROM paper_receipts_v1 WHERE as_of_ms=2",
		"INSERT OR REPLACE INTO paper_receipts_v1 VALUES(1,0,zeroblob(32),zeroblob(32))",
	} {
		if _, err := st.db.ExecContext(ctx, q); err == nil {
			t.Fatal("accepted", q)
		}
	}
	// Simulate corruption below the trigger layer. Even a valid JSON payload
	// in an older hour must fail verification when the head itself is intact.
	if _, err := st.db.ExecContext(ctx, "DROP TRIGGER paper_steps_no_update; UPDATE paper_steps_v1 SET report='9' WHERE as_of_ms=1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.PaperState(ctx); err == nil {
		t.Fatal("accepted old report corruption")
	}
	if _, err := st.db.ExecContext(ctx, "UPDATE paper_steps_v1 SET report='9' WHERE as_of_ms=3"); err != nil {
		t.Fatal(err)
	}
	if err := st.CommitPaper(ctx, 3, 4, step); err == nil || calls != 3 {
		t.Fatal("called provider after head corruption", err, calls)
	}
}

func TestPaperReceiptFailureRollsBackWholeStep(t *testing.T) {
	ctx := t.Context()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "rollback.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.db.ExecContext(ctx, "CREATE TRIGGER fail_receipt BEFORE INSERT ON paper_receipts_v1 BEGIN SELECT RAISE(ABORT,'disk failure'); END"); err != nil {
		t.Fatal(err)
	}
	err = st.CommitPaper(ctx, 0, 1, func(tx *Store) (any, any, error) {
		_, err := tx.AddReflection(ctx, Reflection{TraderID: "test", CreatedMS: 1, Content: "rollback"})
		return "state", "report", err
	})
	if err == nil {
		t.Fatal("unexpected commit")
	}
	if ms, raw, err := st.PaperState(ctx); err != nil || ms != 0 || raw != nil {
		t.Fatal(ms, err)
	}
	if refs, err := st.RecallReflections(ctx, "test", 2, 10); err != nil || len(refs) != 0 {
		t.Fatal("leaked memory", err)
	}
}

func TestCausalResearchAndOutcomeFeedback(t *testing.T) {
	ctx := t.Context()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "history.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, ms := range []int64{ResearchAvailableMS - 1, ResearchAvailableMS} {
		hits, err := st.SearchKnowledgeAt(ctx, "kyle", "", 10, ms)
		if err != nil || (len(hits) > 0) != (ms == ResearchAvailableMS) {
			t.Fatal(ms, len(hits), err)
		}
	}
	id, err := st.RecordEpisode(ctx, Episode{TraderID: "trader", DecisionMS: 1, EquityBefore: 100, Regime: "range_chop"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.OpenRegime(ctx, "trader", id+1, 1); err == nil {
		t.Fatal("accepted wrong memory link")
	}
	if err := st.ResolveEpisode(ctx, id, 20, 99, "test"); err != nil {
		t.Fatal(err)
	}
	if err := st.ResolveEpisode(ctx, id, 21, 120, "rewrite"); err == nil {
		t.Fatal("rewrote resolved episode")
	}
	for _, tc := range []struct {
		trader, regime string
		ms             int64
		count          int
	}{
		{"trader", "range_chop", 19, 0}, {"other", "range_chop", 20, 0}, {"trader", "bull_trend", 20, 0}, {"trader", "range_chop", 20, 1},
	} {
		out, err := st.RecentOutcomes(ctx, tc.trader, tc.ms, tc.regime)
		if err != nil || len(out) != tc.count || len(out) > 0 && out[0].Status != "loss" {
			t.Fatal(tc, out, err)
		}
	}
}
