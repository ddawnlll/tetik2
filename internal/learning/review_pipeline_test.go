package learning

import (
	"path/filepath"
	"testing"

	"tetik/internal/ledger"
)

func TestReviewPipelineFullLifecycleAndAppendOnlyTriggers(t *testing.T) {
	ctx := t.Context()
	db, err := ledger.Open(ctx, filepath.Join(t.TempDir(), "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. Journal approved, rejected, and unfilled candidates.
	c1 := CandidateJournalEntry{
		CandidateID:      "BTCUSDT-1-1800000000000",
		Symbol:           "BTCUSDT",
		Setup:            "target_first_fvg|1h",
		Direction:        "long",
		Decision:         "approved",
		EntryTicks:       700_000,
		StopTicks:        696_000,
		TargetTicks:      708_000,
		Invalidation:     "close below L2",
		ExpiresAtMS:      1_800_043_200_000,
		EstCostMicroUSDT: 49_000,
		AllowedExits:     "fixed_2r,atr_trailing",
		DecisionAtMS:     1_800_000_000_000,
		WakeID:           1,
	}
	if _, err := RecordCandidate(ctx, db, c1); err != nil {
		t.Fatalf("record approved candidate: %v", err)
	}
	c2 := c1
	c2.CandidateID = "BTCUSDT-2-1800003600000"
	c2.Decision = "rejected"
	c2.WakeID = 2
	if _, err := RecordCandidate(ctx, db, c2); err != nil {
		t.Fatalf("record rejected candidate: %v", err)
	}
	c3 := c1
	c3.CandidateID = "BTCUSDT-3-1800007200000"
	c3.Decision = "unfilled"
	c3.WakeID = 3
	if _, err := RecordCandidate(ctx, db, c3); err != nil {
		t.Fatalf("record unfilled candidate: %v", err)
	}

	// Duplicate immutable candidate_id must fail.
	if _, err := RecordCandidate(ctx, db, c1); err == nil {
		t.Fatal("duplicate candidate_id accepted")
	}

	// Inverted stop/target geometry and invalid expiry/shadow-outcome timestamps must fail closed.
	badStop := c1
	badStop.CandidateID = "BTCUSDT-bad-stop"
	badStop.StopTicks = badStop.EntryTicks + 100
	if _, err := RecordCandidate(ctx, db, badStop); err == nil {
		t.Fatal("long candidate with stop above entry accepted")
	}
	badExp := c1
	badExp.CandidateID = "BTCUSDT-bad-exp"
	badExp.ExpiresAtMS = badExp.DecisionAtMS
	if _, err := RecordCandidate(ctx, db, badExp); err == nil {
		t.Fatal("candidate with expires_at_ms <= decision_at_ms accepted")
	}
	if _, err := RecordCandidateShadowOutcome(ctx, db, CandidateShadowOutcome{
		CandidateID:  c1.CandidateID,
		Filled:       true,
		NetMicroUSDT: 100,
		NetRPPM:      100,
		ExitReason:   "target",
		ResolvedAtMS: c1.DecisionAtMS - 1,
	}); err == nil {
		t.Fatal("shadow outcome preceding candidate decision accepted")
	}

	// Record shadow outcome for the rejected candidate (opportunity cost tracking).
	if _, err := RecordCandidateShadowOutcome(ctx, db, CandidateShadowOutcome{
		CandidateID:  c2.CandidateID,
		Filled:       true,
		NetMicroUSDT: 750_000,
		NetRPPM:      1_875_000,
		ExitReason:   "target",
		ResolvedAtMS: 1_800_010_800_000,
	}); err != nil {
		t.Fatalf("record shadow outcome: %v", err)
	}
	rejected, err := ListCandidates(ctx, db, "rejected", 10)
	if err != nil || len(rejected) != 1 || rejected[0].ShadowOutcome == nil || rejected[0].ShadowOutcome.NetMicroUSDT != 750_000 {
		t.Fatalf("list rejected with shadow outcome wrong: %+v err=%v", rejected, err)
	}

	// 2. Blind review MUST have OutcomeHidden=true.
	if _, err := RecordBlindReview(ctx, db, BlindReview{
		CandidateID:      c1.CandidateID,
		ReviewerModel:    "deepseek-v4.1-flash",
		ProcessScorePPM:  850_000,
		DataQualityOK:    true,
		DataQualityNotes: "all 1h/4h/taker fields fresh",
		ProcessNotes:     "followed invalidation rule",
		OutcomeHidden:    false,
		ReviewedAtMS:     1_800_001_000_000,
	}); err == nil {
		t.Fatal("blind review accepted with OutcomeHidden=false")
	}

	blindID, err := RecordBlindReview(ctx, db, BlindReview{
		CandidateID:      c1.CandidateID,
		EpisodeID:        1,
		ReviewerModel:    "deepseek-v4.1-flash",
		ProcessScorePPM:  850_000,
		DataQualityOK:    true,
		DataQualityNotes: "all 1h/4h/taker fields fresh",
		ProcessNotes:     "followed invalidation rule",
		OutcomeHidden:    true,
		ReviewedAtMS:     1_800_001_000_000,
	})
	if err != nil || blindID <= 0 {
		t.Fatalf("blind review failed: id=%d err=%v", blindID, err)
	}

	// 3. Unblinded review requires valid blind_review_id, matching candidate, non-earlier timestamp, and valid 6-category taxonomy.
	if _, err := RecordUnblindedReview(ctx, db, UnblindedReview{
		CauseTags:            []string{"chased_entry", "execution_slippage"},
		BlindReviewID:        9999,
		CandidateID:          c1.CandidateID,
		ErrorCategory:        ErrorFill,
		RealizedNetRPPM:      -1_000_000,
		RealizedNetMicroUSDT: -400_000,
		AnalysisNotes:        "no blind review",
		ReviewedAtMS:         1_800_002_000_000,
	}); err == nil {
		t.Fatal("unblinded review succeeded without matching blind review")
	}
	if _, err := RecordUnblindedReview(ctx, db, UnblindedReview{
		CauseTags:            []string{"chased_entry", "execution_slippage"},
		BlindReviewID:        blindID,
		CandidateID:          c1.CandidateID,
		ErrorCategory:        ErrorCategory("bad_luck"),
		RealizedNetRPPM:      -1_000_000,
		RealizedNetMicroUSDT: -400_000,
		AnalysisNotes:        "invalid taxonomy",
		ReviewedAtMS:         1_800_002_000_000,
	}); err == nil {
		t.Fatal("invalid error taxonomy accepted")
	}

	unblindID, err := RecordUnblindedReview(ctx, db, UnblindedReview{
		CauseTags:            []string{"chased_entry", "execution_slippage"},
		BlindReviewID:        blindID,
		CandidateID:          c1.CandidateID,
		EpisodeID:            1,
		ErrorCategory:        ErrorFill,
		RealizedNetRPPM:      -1_050_000,
		RealizedNetMicroUSDT: -420_000,
		AnalysisNotes:        "adverse taker sweep right before fill",
		ReviewedAtMS:         1_800_002_000_000,
	})
	if err != nil || unblindID <= 0 {
		t.Fatalf("unblinded review failed: id=%d err=%v", unblindID, err)
	}

	var causes string
	if err := db.SQL().QueryRowContext(ctx, `SELECT cause_tags FROM go_review_causes WHERE review_id=?`, unblindID).Scan(&causes); err != nil || causes != `["chased_entry","execution_slippage"]` {
		t.Fatal(causes, err)
	}
	for _, tags := range [][]string{nil, {}, {"chased_entry", "chased_entry"}, {"unverified_tag"}} {
		if _, err := reviewCauses(tags); err == nil {
			t.Fatal("invalid review", tags)
		}
	}

	// 4. Hypothesis queue requires all falsifiability & scope fields and NEVER modifies live recallable lessons.
	if _, err := EnqueueHypothesis(ctx, db, HypothesisItem{
		UnblindedReviewID: unblindID,
		Statement:         "Cancel passive FVG bids when 5m taker imbalance < -40%",
		Scope:             "target_first_fvg|1h",
		Metric:            "incremental_net_usdt_per_signal",
		// Missing CounterExample and FalsificationCondition!
		Universe:        "BTCUSDT",
		Direction:       "long",
		DataSource:      "binance_futures_1m",
		StrategyVersion: "exp005_v1",
		CreatedAtMS:     1_800_003_000_000,
	}); err == nil {
		t.Fatal("hypothesis missing counter_example/falsification_condition accepted")
	}

	hypID, err := EnqueueHypothesis(ctx, db, HypothesisItem{
		UnblindedReviewID:      unblindID,
		Statement:              "Cancel passive FVG bids when 5m taker imbalance <= -40%",
		CounterExample:         "Strong trend pullbacks where brief sell climax fills passive bids and rebounds +3R",
		Scope:                  "target_first_fvg|1h",
		Metric:                 "incremental_net_usdt_per_signal",
		FalsificationCondition: "Incremental net USDT per eligible signal <= 0 or 95% block-bootstrap CI lower bound <= 0 on OOS",
		Universe:               "BTCUSDT",
		Direction:              "long",
		DataSource:             "binance_futures_1m",
		StrategyVersion:        "exp005_v1",
		CreatedAtMS:            1_800_003_000_000,
	})
	if err != nil || hypID <= 0 {
		t.Fatalf("enqueue hypothesis failed: id=%d err=%v", hypID, err)
	}
	queued, err := ListHypotheses(ctx, db, 10)
	if err != nil || len(queued) != 1 || queued[0].Status != "queued" {
		t.Fatalf("list hypotheses wrong: %+v err=%v", queued, err)
	}
	// Verify live recallable lessons were NEVER mutated!
	liveLessons, err := Recallable(ctx, db, "", 10)
	if err != nil || len(liveLessons) != 0 {
		t.Fatalf("hypothesis queue mutated live lessons: %+v err=%v", liveLessons, err)
	}

	// 5. Verify append-only triggers reject UPDATE and DELETE on all tables.
	for _, stmt := range []string{
		`UPDATE go_candidate_journal SET decision='rejected' WHERE id=1`,
		`DELETE FROM go_candidate_journal WHERE id=1`,
		`UPDATE go_candidate_shadow_outcome SET net_micro_usdt=0 WHERE id=1`,
		`DELETE FROM go_candidate_shadow_outcome WHERE id=1`,
		`UPDATE go_review_blind SET process_score_ppm=0 WHERE id=1`,
		`DELETE FROM go_review_blind WHERE id=1`,
		`UPDATE go_review_unblinded SET error_category='exit' WHERE id=1`,
		`DELETE FROM go_review_unblinded WHERE id=1`,
		`UPDATE go_review_causes SET cause_tags='[]' WHERE review_id=1`,
		`DELETE FROM go_review_causes WHERE review_id=1`,
		`UPDATE go_hypothesis_queue SET statement='mutated' WHERE id=1`,
		`DELETE FROM go_hypothesis_queue WHERE id=1`,
	} {
		if _, err := db.SQL().ExecContext(ctx, stmt); err == nil {
			t.Fatalf("append-only trigger did not abort: %s", stmt)
		}
	}
}
