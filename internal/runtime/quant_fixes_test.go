package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"tetik/internal/guard"
	"tetik/internal/learning"
	"tetik/internal/ledger"
	"tetik/internal/llm"
	"tetik/internal/sim"
)

func TestPaperSetStopProfitLockAndForbidsWidening(t *testing.T) {
	ctx := t.Context()
	at := time.UnixMilli(1_800_000_000_000)
	clock := func() time.Time { return at }
	lastPrice := "72000.0"
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"symbol":"BTCUSDT","bidPrice":%q,"askPrice":%q,"time":%d}`, lastPrice, lastPrice, at.UnixMilli())
	}))
	defer fixture.Close()

	dir := t.TempDir()
	db, err := ledger.Open(ctx, filepath.Join(dir, "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	p := paper{
		Wallet:    20_000_000,
		Version:   1,
		ToolsMode: true,
		Position:  &position{Lots: 1, Entry: 700_000, Stop: 690_000, Leverage: 20},
	}
	s := &shadow{
		db:           db,
		paper:        &p,
		gate:         guard.New(db.SQL(), &p, clock),
		now:          clock,
		checkpoint:   filepath.Join(dir, "checkpoint.json"),
		paperActions: true,
		feed:         publicFeed{base: fixture.URL, http: fixture.Client()},
	}
	setStop := func(price int64, ver uint64) error {
		_, err := s.paperTool(ctx, llm.ToolCall{
			ID: "st", Type: "function",
			Function: llm.FunctionCall{Name: "set_stop", Arguments: fmt.Sprintf(`{"price":%d,"state_version":%d}`, price, ver)},
		})
		return err
	}

	// 1. Move stop to breakeven (700,000) -> allowed.
	if err := setStop(700_000, 1); err != nil {
		t.Fatalf("breakeven denied: %v", err)
	}
	if p.Position.Stop != 700_000 || p.Version != 2 {
		t.Fatalf("stop not updated to BE: %+v", p.Position)
	}

	// 2. Price rallies to 78,000; move stop to profit-lock 760,000 (60,000 ticks > entry crash bound 29,750, but only 20,000 below last 780,000) -> allowed!
	lastPrice = "78000.0"
	if err := setStop(760_000, 2); err != nil {
		t.Fatalf("profit-lock stop denied: %v", err)
	}
	if p.Position.Stop != 760_000 || p.Version != 3 {
		t.Fatalf("stop not updated to profit-lock: %+v", p.Position)
	}

	// 3. Attempting to widen stop back down to 755,000 -> mathematically refused in guard!
	if err := setStop(755_000, 3); err == nil || !strings.Contains(err.Error(), "stop_widening_forbidden") {
		t.Fatalf("widening was not refused: %v", err)
	}
	if p.Position.Stop != 760_000 || p.Version != 3 {
		t.Fatalf("failed widening mutated state: %+v", p.Position)
	}
}

func TestPaperDoesNotBookTargetOnFillCandleAndAppliesFunding(t *testing.T) {
	p := paper{
		Wallet:       20_000_000,
		ToolsMode:    true,
		Pending:      &guard.Order{Direction: 1, Lots: 1, Entry: 700_000, Stop: 695_000, Target: 710_000, Leverage: 20, Kind: "post_only"},
		PendingAfter: 0,
	}
	// Fill candle trades through 700,000 (Low=699,000) AND spikes above Target=710,000 (High=712,000).
	// Conservative contract: target MUST NOT trigger on the fill candle!
	fillCandle := candle{At: 60_000, Open: 701_000, High: 712_000, Low: 699_000, Close: 705_000}
	if err := p.apply(fillCandle); err != nil {
		t.Fatal(err)
	}
	if p.Position == nil || p.Fills != 1 {
		t.Fatalf("fill-candle target was wrongly credited: %+v", p)
	}

	// Apply settled positive funding rate (0.01% = 10_000 e8) -> long pays 7,000 micro-USDT on 70,000,000 notional.
	if err := p.applyFunding(90_000, 10_000); err != nil {
		t.Fatal(err)
	}
	if p.Funding != -7_000 {
		t.Fatalf("funding = %d, want -7000", p.Funding)
	}
	// Duplicate funding timestamp is ignored.
	if err := p.applyFunding(90_000, 10_000); err != nil || p.Funding != -7_000 {
		t.Fatalf("duplicate funding applied: %d %v", p.Funding, err)
	}

	// Next candle hits target -> now target IS credited!
	nextCandle := candle{At: 120_000, Open: 705_000, High: 711_000, Low: 704_000, Close: 710_500}
	if err := p.apply(nextCandle); err != nil {
		t.Fatal(err)
	}
	if p.Position != nil || p.Fills != 2 || p.ReviewOutbox == nil || p.ReviewOutbox.ExitReason != "target" || p.ReviewOutbox.FundingDelta != -7_000 {
		t.Fatalf("target close or review detail wrong: pos=%+v outbox=%+v", p.Position, p.ReviewOutbox)
	}
}

func TestPaperDailyBreakerTripsOnCandleTickAndCancelsPending(t *testing.T) {
	r, ctx := wakeRig(t)
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	// Open a 5-lot long at 700,000 with wide stop 680,000 (not yet stopped).
	// Wallet = 20,000,000; -25% drawdown = -5,000,000 -> -10,000 ticks * 5 lots * 100 = -5,000,000 unrealized!
	if err := r.s.paper.enter(guard.Order{Direction: 1, Lots: 5, Entry: 700_000, Stop: 680_000, Leverage: 20}, 700_000, false); err != nil {
		t.Fatal(err)
	}
	r.s.seen = *r.s.paper
	r.bar = func(at int64) candle {
		return candle{At: at, Open: 695_000, High: 695_000, Low: 689_000, Close: 689_000}
	}
	r.minutes(ctx, 1)

	// Breaker must now be tripped in guard_state even though no LLM Admit() occurred!
	var tripped int
	if err := r.s.db.SQL().QueryRowContext(ctx, `SELECT tripped FROM guard_state ORDER BY day_utc DESC LIMIT 1`).Scan(&tripped); err != nil || tripped != 1 {
		t.Fatalf("daily breaker did not trip on 1m candle tick: tripped=%d err=%v", tripped, err)
	}
	// Open position remains alive (not illegally force-closed without exchange stop), and protection still works.
	if r.s.paper.Position == nil {
		t.Fatal("open position disappeared unexpectedly")
	}
}

func TestWakeOneMutationPerWakeEffortPromptHashDriftAndRevokeRefresh(t *testing.T) {
	r, ctx := wakeRig(t)
	r.s.reasoningEffort = "high"
	r.s.paper.Pending = &guard.Order{Direction: 1, Lots: 1, Entry: 690000, Stop: 686000, Leverage: 20, Kind: "post_only"}
	r.s.paper.PendingAfter = r.now.UnixMilli()
	pendingID := r.s.paper.pendingID()

	// Insert and confirm one BTC-compatible lesson AND one altcoin-only btc_aligned lesson.
	if _, err := r.s.db.SQL().ExecContext(ctx, `INSERT INTO lessons(id,text,scope,status,support,contradict) VALUES (1,'valid htf lesson','target_first_fvg|1h','hypothesis',0,0),(2,'altcoin btc_aligned lesson','target_first_fvg|1h','hypothesis',0,0)`); err != nil {
		t.Fatal(err)
	}
	confirm(t, r.s.db, 1, 2)
	if _, err := r.s.db.SQL().ExecContext(ctx, `UPDATE go_lesson_verdict SET candidate_id='target_first_fvg|1h|btc_aligned|take' WHERE lesson_id=2`); err != nil {
		t.Fatal(err)
	}

	var seenRequests []llm.Request
	var mu sync.Mutex
	r.model = func(call int, req llm.Request) (int, string) {
		mu.Lock()
		seenRequests = append(seenRequests, req)
		mu.Unlock()
		switch call {
		case 1:
			// Turn 1 of wake 1: cancel_order at current version 2 (1st mutation -> succeeds, advances version to 3).
			return 200, fmt.Sprintf(`{"model":"deepseek-v4.1-flash-drifted","choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"cancel_order","arguments":"{\"state_version\":2,\"client_id\":\"%s\"}"}}]}}],"usage":{"prompt_tokens":100,"completion_tokens":20}}`, pendingID)
		case 2:
			// Turn 2 of wake 1: try a 2nd mutating action in the same wake at version 3 -> must be rejected!
			return 200, `{"model":"deepseek-v4.1-flash-drifted","choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c2","type":"function","function":{"name":"cancel_order","arguments":"{\"state_version\":3}"}}]}}],"usage":{"prompt_tokens":120,"completion_tokens":20}}`
		default:
			return 200, `{"model":"deepseek-v4.1-flash","choices":[{"message":{"role":"assistant","content":"done"}}],"usage":{"prompt_tokens":100,"completion_tokens":10}}`
		}
	}

	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	if len(seenRequests) < 3 {
		mu.Unlock()
		t.Fatalf("expected >= 3 turns on wake 1, got %d", len(seenRequests))
	}
	req0 := seenRequests[0]
	req2 := seenRequests[2]
	mu.Unlock()

	// 1. ReasoningEffort passed through.
	if req0.ReasoningEffort != "high" {
		t.Fatalf("reasoning_effort = %q, want high", req0.ReasoningEffort)
	}
	// 2. btc_aligned lesson filtered out, valid htf lesson included.
	if !strings.Contains(req0.Messages[0].Content, "valid htf lesson") || strings.Contains(req0.Messages[0].Content, "btc_aligned") {
		t.Fatalf("system prompt recall filtering wrong: %q", req0.Messages[0].Content)
	}
	// 3. Second mutating action in same wake was rejected!
	lastToolMsg := req2.Messages[len(req2.Messages)-1]
	if lastToolMsg.Role != "tool" || !strings.Contains(lastToolMsg.Content, "one mutating action per wake") {
		t.Fatalf("second mutation in same wake not rejected: %+v", lastToolMsg)
	}
	// 4. prompt_sha hashed the effective system prompt (including recalled lessons), not only static s.trader.
	wantSHA := fmt.Sprintf("%x", sha256.Sum256([]byte(req0.Messages[0].Content)))
	var gotSHA string
	if err := r.s.db.SQL().QueryRowContext(ctx, `SELECT prompt_sha FROM llm_steps ORDER BY id ASC LIMIT 1`).Scan(&gotSHA); err != nil || gotSHA != wantSHA {
		t.Fatalf("prompt_sha = %q, want %q (err=%v)", gotSHA, wantSHA, err)
	}
	// 5. Silent model drift emitted shadow_model_drift event.
	events, err := r.s.db.Events(ctx)
	if err != nil {
		t.Fatal(err)
	}
	driftSeen := false
	for _, e := range events {
		if e.Kind == "shadow_model_drift" {
			driftSeen = true
		}
	}
	if !driftSeen {
		t.Fatal("model version drift was not recorded")
	}

	// 6. Revoke lesson 1 while session is open; next wake MUST drop it from s.thread[0]!
	if err := learning.Revoke(ctx, r.s.db, 1, r.now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	r.minutes(ctx, 60) // trigger 1h close wake
	mu.Lock()
	latestSys := seenRequests[len(seenRequests)-1].Messages[0].Content
	mu.Unlock()
	if strings.Contains(latestSys, "valid htf lesson") {
		t.Fatalf("revoked lesson remained in open session system prompt: %q", latestSys)
	}
}

func TestAsyncWakeDoesNotBlockStopProtectionOnSlowLLM(t *testing.T) {
	r, ctx := wakeRig(t)
	r.s.asyncWake = true
	releaseModel := make(chan struct{})
	startedModel := make(chan struct{}, 1)
	r.model = func(_ int, _ llm.Request) (int, string) {
		select {
		case startedModel <- struct{}{}:
		default:
		}
		<-releaseModel
		return 200, textReply("slow reply")
	}

	// First poll starts async startup wake (blocked in model HTTP call).
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-startedModel:
	case <-time.After(2 * time.Second):
		t.Fatal("async wake did not start")
	}

	// Open a long position while the LLM is STILL BLOCKED!
	r.s.mu.Lock()
	if err := r.s.paper.enter(guard.Order{Direction: 1, Lots: 1, Entry: 700_000, Stop: 696_000, Leverage: 20}, 700_000, false); err != nil {
		r.s.mu.Unlock()
		t.Fatal(err)
	}
	r.s.mu.Unlock()

	// Next 1m candle hits stop at 696,000 while LLM is STILL BLOCKED.
	r.bar = func(at int64) candle {
		return candle{At: at, Open: 700_000, High: 700_000, Low: 695_500, Close: 696_000}
	}
	r.now = r.now.Add(time.Minute)
	done := make(chan error, 1)
	go func() { done <- r.s.poll(ctx) }()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("poll failed while LLM blocked: %v", err)
		}
	case <-time.After(2 * time.Second):
		close(releaseModel)
		t.Fatal("poll was blocked by slow LLM call!")
	}

	r.s.mu.Lock()
	closed := r.s.paper.Position == nil
	r.s.mu.Unlock()
	close(releaseModel)
	r.s.wakeWG.Wait()

	if !closed {
		t.Fatal("stop loss was not executed while LLM was slow")
	}
}

func TestValidateCandidateDecisionFailsClosed(t *testing.T) {
	allowed := map[string]bool{"rsi_14": true, "cvd_1e8": true, "fill_prob": true}
	now := int64(1_800_000_000_000)

	valid := `{"candidate_id":"cand-1","action":"approve","thesis":"Strong RS breakout with positive taker delta","counter_evidence":"Funding elevated near 8h settlement","invalidation_condition":"Loss of 6h compression base","evidence_field_ids":["cvd_1e8","fill_prob"],"expires_at_ms":1800000060000}`
	if dec, err := ValidateCandidateDecision([]byte(valid), "cand-1", allowed, now); err != nil || dec.Action != "approve" {
		t.Fatalf("valid decision rejected: %+v %v", dec, err)
	}

	badCases := map[string]string{
		"unknown price field":        `{"candidate_id":"cand-1","action":"approve","thesis":"t","counter_evidence":"c","invalidation_condition":"i","evidence_field_ids":["cvd_1e8"],"expires_at_ms":1800000060000,"price":700000}`,
		"expired":                    `{"candidate_id":"cand-1","action":"approve","thesis":"t","counter_evidence":"c","invalidation_condition":"i","evidence_field_ids":["cvd_1e8"],"expires_at_ms":1800000000000}`,
		"missing counter evidence":   `{"candidate_id":"cand-1","action":"approve","thesis":"t","counter_evidence":"","invalidation_condition":"i","evidence_field_ids":["cvd_1e8"],"expires_at_ms":1800000060000}`,
		"ungrounded field id":        `{"candidate_id":"cand-1","action":"approve","thesis":"t","counter_evidence":"c","invalidation_condition":"i","evidence_field_ids":["invented_field"],"expires_at_ms":1800000060000}`,
		"prob override without rule": `{"candidate_id":"cand-1","action":"approve","thesis":"t","counter_evidence":"c","invalidation_condition":"i","evidence_field_ids":["cvd_1e8"],"expires_at_ms":1800000060000,"predicted_win_prob":0.7}`,
		"invalid action":             `{"candidate_id":"cand-1","action":"buy_now","thesis":"t","counter_evidence":"c","invalidation_condition":"i","evidence_field_ids":["cvd_1e8"],"expires_at_ms":1800000060000}`,
	}
	for name, raw := range badCases {
		if _, err := ValidateCandidateDecision([]byte(raw), "cand-1", allowed, now); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestComparePaperArmsLockedABCAndDelayedMechanical(t *testing.T) {
	c := sim.DefaultContract()
	c.MinTradeThroughBPS = 0
	c.StopSlippageBPS = 0

	// Build 6 candidates across 6 days: 3 winners (+2R), 3 losers (-1R).
	// Arm A (mechanical): takes all 6.
	// Arm B (DeepSeek): filters out all 3 losers and takes all 3 winners, paying small LLM cost.
	// Arm C (Muse): takes all 6 AND pays huge LLM cost (worse than A!).
	// Arm A-delayed: mechanical with 10m latency that misses quick fills on winners.
	var cands []ComparisonCandidate
	var decA, decADelayed, decB, decC []ArmDecision
	pWin, pLose := 0.80, 0.20

	for day := int64(0); day < 6; day++ {
		baseMS := day * 86_400_000
		isWin := day%2 == 0
		bars := []sim.Bar{
			{OpenMS: baseMS, CloseMS: baseMS + 300_000, Open: 700_500, High: 701_000, Low: 699_000, Close: 700_500},
		}
		if isWin {
			bars = append(bars, sim.Bar{OpenMS: baseMS + 300_000, CloseMS: baseMS + 600_000, Open: 700_500, High: 712_000, Low: 700_000, Close: 711_000})
		} else {
			bars = append(bars, sim.Bar{OpenMS: baseMS + 300_000, CloseMS: baseMS + 600_000, Open: 700_500, High: 701_000, Low: 694_000, Close: 694_000})
		}
		cands = append(cands, ComparisonCandidate{
			ID:     fmt.Sprintf("cand-%d", day),
			DayUTC: day,
			Order: sim.Order{
				Side:          sim.Long,
				Kind:          sim.KindPostOnly,
				Lots:          1,
				Entry:         700_000,
				Stop:          695_000,
				Target:        710_000,
				SignalMS:      baseMS,
				SignalValidMS: baseMS + 600_000,
			},
			Bars: bars,
		})
		decA = append(decA, ArmDecision{Action: "approve"})
		decADelayed = append(decADelayed, ArmDecision{Action: "approve", LatencyMS: 300_000}) // misses bar 0 fill!
		if isWin {
			decB = append(decB, ArmDecision{Action: "approve", ModelCostMicro: 5_000, PredictedWinProb: &pWin})
		} else {
			decB = append(decB, ArmDecision{Action: "reject", ModelCostMicro: 5_000, PredictedWinProb: &pLose})
		}
		decC = append(decC, ArmDecision{Action: "approve", ModelCostMicro: 500_000})
	}

	reports, err := ComparePaperArms(cands, map[PaperArm][]ArmDecision{
		ArmMechanical:        decA,
		ArmMechanicalDelayed: decADelayed,
		ArmDeepSeek:          decB,
		ArmMuse:              decC,
	}, ABComparisonConfig{
		InitialEquityMicro: 20_000_000,
		DailyLossLimitPPM:  120_000,
		Contract:           c,
		BootstrapBlockDays: 2,
		BootstrapSamples:   200,
		BootstrapSeed:      7,
	})
	if err != nil {
		t.Fatal(err)
	}

	repA := reports[ArmMechanical]
	repADel := reports[ArmMechanicalDelayed]
	repB := reports[ArmDeepSeek]
	repC := reports[ArmMuse]

	if repA.Filled != 6 || repB.Filled != 3 || repB.Rejected != 3 {
		t.Fatalf("unexpected fill counts: A=%d B=%d/%d", repA.Filled, repB.Filled, repB.Rejected)
	}
	// Delayed mechanical missed the 3 quick winner fills on bar 0 -> fewer fills and lower PnL than A!
	if repADel.Filled >= repA.Filled || repADel.NetPnLMicro >= repA.NetPnLMicro {
		t.Fatalf("latency drag not captured: A=%+v A_del=%+v", repA, repADel)
	}
	// DeepSeek filtered out 3 losers: positive incremental PnL vs A, negative opportunity cost (saved money!), good Brier score!
	if repB.IncrementalNetVsAMicro <= 0 || repB.OpportunityCostMicro >= 0 || !repB.HasBrierScore || repB.BrierScore > 0.05 {
		t.Fatalf("DeepSeek arm metrics wrong: %+v", repB)
	}
	// Muse paid 500k micro-USDT per decision with no edge -> negative incremental PnL vs A!
	if repC.IncrementalNetVsAMicro >= 0 || repC.TotalModelCostMicro != 3_000_000 {
		t.Fatalf("Muse cost drag not reflected: %+v", repC)
	}
}

func TestPaperAndSimContractExactPnLParity(t *testing.T) {
	// P0 deliverable: identical candles, funding, and contract MUST produce the
	// exact same fills, fees, funding, and net PnL in both sim.SimulateTrade and
	// runtime.paper (down to the single micro-USDT).
	contract := sim.DefaultContract() // maker=2, taker=5, targetMaker=true, stopSlip=2, minTradeThrough=1bp

	cases := []struct {
		name    string
		side    sim.Side
		entry   int64
		stop    int64
		target  int64
		candles []candle
		funding []sim.FundingEvent
	}{
		{
			name:   "long_target_with_funding",
			side:   sim.Long,
			entry:  700_000,
			stop:   695_000,
			target: 710_000,
			candles: []candle{
				{At: 60_000, Open: 701_000, High: 712_000, Low: 699_000, Close: 705_000},  // fills passive (target suppressed!)
				{At: 120_000, Open: 705_000, High: 711_000, Low: 704_000, Close: 710_500}, // hits target
			},
			funding: []sim.FundingEvent{{AtMS: 90_000, RateE8: 10_000}},
		},
		{
			name:   "short_gap_stop_with_slippage",
			side:   sim.Short,
			entry:  700_000,
			stop:   705_000,
			target: 690_000,
			candles: []candle{
				{At: 60_000, Open: 699_000, High: 701_000, Low: 698_000, Close: 699_500},  // fills passive short
				{At: 120_000, Open: 707_000, High: 708_000, Low: 706_000, Close: 707_500}, // gaps above stop
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bars := make([]sim.Bar, len(tc.candles))
			for i, c := range tc.candles {
				bars[i] = sim.Bar{OpenMS: c.At - 59_999, CloseMS: c.At, Open: c.Open, High: c.High, Low: c.Low, Close: c.Close}
			}
			simOrd := sim.Order{
				Side:          tc.side,
				Kind:          sim.KindPostOnly,
				Lots:          2,
				Entry:         tc.entry,
				Stop:          tc.stop,
				Target:        tc.target,
				SignalMS:      1,
				SignalValidMS: 600_000,
			}
			simOut, err := sim.SimulateTrade(simOrd, bars, tc.funding, contract)
			if err != nil || !simOut.Filled {
				t.Fatalf("sim failed: %+v %v", simOut, err)
			}

			const startWallet = int64(50_000_000)
			p := paper{
				Wallet:             startWallet,
				ToolsMode:          true,
				MakerBPS:           contract.MakerBPS,
				TakerBPS:           contract.TakerBPS,
				TargetMaker:        contract.TargetMaker,
				StopSlippageBPS:    contract.StopSlippageBPS,
				MinTradeThroughBPS: contract.MinTradeThroughBPS,
				Pending: &guard.Order{
					Direction: int64(tc.side),
					Lots:      2,
					Entry:     tc.entry,
					Stop:      tc.stop,
					Target:    tc.target,
					Leverage:  20,
					Kind:      "post_only",
				},
				PendingAfter: 1,
			}
			for _, c := range tc.candles {
				for _, f := range tc.funding {
					if p.Position != nil && f.AtMS <= c.At {
						if err := p.applyFunding(f.AtMS, f.RateE8); err != nil {
							t.Fatal(err)
						}
					}
				}
				if err := p.apply(c); err != nil {
					t.Fatal(err)
				}
			}
			if p.Position != nil || p.ReviewOutbox == nil {
				t.Fatalf("paper did not close cleanly: pos=%+v outbox=%+v", p.Position, p.ReviewOutbox)
			}
			paperNet := p.Wallet - startWallet
			if p.ReviewOutbox.ExitPrice != simOut.ExitPrice {
				t.Fatalf("exit price mismatch: paper=%d sim=%d", p.ReviewOutbox.ExitPrice, simOut.ExitPrice)
			}
			if p.Fees != simOut.FeesMicroUSDT {
				t.Fatalf("fees mismatch: paper=%d sim=%d", p.Fees, simOut.FeesMicroUSDT)
			}
			if p.Funding != simOut.FundingMicroUSDT {
				t.Fatalf("funding mismatch: paper=%d sim=%d", p.Funding, simOut.FundingMicroUSDT)
			}
			if paperNet != simOut.NetPnLMicroUSDT {
				t.Fatalf("net PnL mismatch: paper=%d sim=%d", paperNet, simOut.NetPnLMicroUSDT)
			}
		})
	}
}

func TestPaperIgnoresPreEntryFundingLinksLimitWakeIDAndSuppressesFillBarMFE(t *testing.T) {
	p := paper{
		Wallet:        20_000_000,
		ToolsMode:     true,
		Pending:       &guard.Order{Direction: 1, Lots: 1, Entry: 700_000, Stop: 695_000, Target: 720_000, Leverage: 20, Kind: "post_only"},
		PendingAfter:  0,
		PendingWakeID: 42,
	}
	// Fill bar trades through 700,000 AND spikes to 715,000: MFE must remain 0 on fill bar!
	if err := p.apply(candle{At: 600_000, Open: 701_000, High: 715_000, Low: 699_000, Close: 700_500}); err != nil {
		t.Fatal(err)
	}
	if p.Position == nil || p.ReviewOpen == nil {
		t.Fatalf("order did not fill: %+v", p)
	}
	if p.ReviewOpen.WakeID != 42 {
		t.Fatalf("limit fill lost WakeID: got %d, want 42", p.ReviewOpen.WakeID)
	}
	if p.ReviewOpen.MFETicks != 0 {
		t.Fatalf("fill-bar favorable spike was credited to MFETicks: %d", p.ReviewOpen.MFETicks)
	}
	// Funding event from BEFORE OpenedAt (600_000) must NOT be charged!
	if err := p.applyFunding(500_000, 10_000); err != nil {
		t.Fatal(err)
	}
	if p.Funding != 0 {
		t.Fatalf("pre-entry funding was charged: %d", p.Funding)
	}
	// Funding event AFTER OpenedAt IS charged!
	if err := p.applyFunding(700_000, 10_000); err != nil {
		t.Fatal(err)
	}
	if p.Funding != -7_000 {
		t.Fatalf("post-entry funding = %d, want -7000", p.Funding)
	}
}

func TestModelPricingLoadedPerRoleMuseVsDeepSeek(t *testing.T) {
	t.Setenv("OPENCODE_GO_API_KEY", "test-key")
	cfgDir := filepath.Join("..", "..", "config")
	dsModel, dsEffort, dsMaxTokens, dsPrices, _, _, err := modelFromConfigForRole(cfgDir, "trader_deepseek")
	if err != nil {
		t.Fatal(err)
	}
	museModel, museEffort, museMaxTokens, musePrices, _, _, err := modelFromConfigForRole(cfgDir, "trader_muse")
	if err != nil {
		t.Fatal(err)
	}
	if dsModel != "deepseek-v4.1-flash" || dsEffort != "high" || dsMaxTokens != 12288 || dsPrices.Input != 150_000 || dsPrices.Output != 600_000 || dsPrices.PeakMultiplier != 2 {
		t.Fatalf("unexpected deepseek config: %s %s max=%d %+v", dsModel, dsEffort, dsMaxTokens, dsPrices)
	}
	if museModel != "muse-ember-1.1" || museEffort != "max" || museMaxTokens != 16384 || musePrices.Input != 70_000 || musePrices.Output != 350_000 || musePrices.Cache != 2_000 || musePrices.PeakMultiplier != 1 {
		t.Fatalf("unexpected muse config: %s %s max=%d %+v", museModel, museEffort, museMaxTokens, musePrices)
	}

	// Verify shadow.recordUsage bills Muse at live OpenCode Go Muse prices even during DeepSeek peak UTC hours!
	dir := t.TempDir()
	db, err := ledger.Open(t.Context(), filepath.Join(dir, "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &shadow{db: db, model: museModel, prices: musePrices}
	peakNow := time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC) // Tuesday 02:00 UTC (DeepSeek peak)
	reply := llm.Reply{Model: museModel}
	reply.Usage.Input = 10_000
	reply.Usage.Output = 1_000
	if reason, err := s.recordUsage(t.Context(), peakNow, reply, "sys"); err != nil || reason != "" {
		t.Fatalf("recordUsage failed: reason=%q err=%v", reason, err)
	}
	var cost int64
	if err := db.SQL().QueryRow(`SELECT cost_micro_usd FROM llm_steps LIMIT 1`).Scan(&cost); err != nil {
		t.Fatal(err)
	}
	// 10,000 * 70,000 / 1e6 + 1,000 * 350,000 / 1e6 = 700 + 350 = 1,050 micro-USD ($0.00105).
	if cost != 1_050 {
		t.Fatalf("muse cost = %d, want 1050 (DeepSeek peak would be 4200)", cost)
	}

	// Verify real OpenCode Go gateway billing metadata overrides estimated list cost
	// and separates quota allowance from cash cost (0 while covered by Go subscription).
	zeroCash := 0.0
	reply2 := llm.Reply{Model: dsModel}
	reply2.Usage.Input = 78
	reply2.Usage.Output = 371
	reply2.Usage.OutputDetails.Reasoning = 156
	reply2.Usage.Cost = &zeroCash
	reply2.Usage.OpenCode = &llm.OpenCodeBilling{
		BillingSource: "go",
		ListCost:      0.0002343,
		Allowance:     0.00014058,
	}
	if reason, err := s.recordUsage(t.Context(), peakNow, reply2, "sys"); err != nil || reason != "" {
		t.Fatalf("recordUsage opencode billing failed: reason=%q err=%v", reason, err)
	}
	var recordedAllowance int64
	if err := db.SQL().QueryRow(`SELECT cost_micro_usd FROM budget ORDER BY rowid DESC LIMIT 1`).Scan(&recordedAllowance); err != nil {
		t.Fatal(err)
	}
	if recordedAllowance != 141 {
		t.Fatalf("recorded quota allowance = %d, want 141 micro-USD", recordedAllowance)
	}
	events, err := db.Events(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var detailJSON string
	for _, ev := range events {
		if ev.Kind == "shadow_usage_detail" {
			detailJSON = string(ev.JSON)
		}
	}
	if !strings.Contains(detailJSON, `"cash_cost_micro_usd":0`) || !strings.Contains(detailJSON, `"reasoning_tokens":156`) || !strings.Contains(detailJSON, `"billing_source":"go"`) {
		t.Fatalf("unexpected shadow_usage_detail: %s", detailJSON)
	}
}

func TestRunLoopZeroDurationCancelsAsyncWakeOnFatalAndPaperToolReleasesLock(t *testing.T) {
	// 1. runLoop with duration=0 must cancel an in-flight async wake immediately on fatal error.
	r, ctx := wakeRig(t)
	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()
	r.s.asyncWake = true
	r.s.resilience.MaxBackfillCandles = 5
	started := make(chan struct{}, 1)
	canceled := make(chan struct{}, 1)
	// Replace client with one that observes request cancellation cleanly.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		select {
		case started <- struct{}{}:
		default:
		}
		<-req.Context().Done()
		select {
		case canceled <- struct{}{}:
		default:
		}
	}))
	defer srv.Close()
	defer srv.CloseClientConnections()
	t.Setenv("TEST_CANCEL_KEY", "k")
	cl, err := llm.New(srv.URL, "TEST_CANCEL_KEY", 30*time.Second, 1)
	if err != nil {
		t.Fatal(err)
	}
	r.s.client = cl
	pollCount := 0
	r.s.wait = func(wctx context.Context, _ time.Duration) {
		pollCount++
		if pollCount == 1 {
			<-started
			// Induce a fatal backfill gap (> MaxBackfillCandles=5) on poll 2.
			r.now = r.now.Add(time.Hour)
		}
	}
	var out bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- runLoop(runCtx, 0, &out, r.s) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected fatal gap error")
		}
	case <-time.After(3 * time.Second):
		runCancel()
		t.Fatal("runLoop(duration=0) hung waiting for uncanceled async wake!")
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("in-flight async wake request was not canceled")
	}

	// 2. ComparePaperArms: daily loss lock blocks opportunity cost attribution and model cost can trip daily lock.
	c := sim.DefaultContract()
	c.MinTradeThroughBPS = 0
	bars := []sim.Bar{
		{OpenMS: 0, CloseMS: 300_000, Open: 700_500, High: 701_000, Low: 699_000, Close: 700_500},
		{OpenMS: 300_000, CloseMS: 600_000, Open: 700_500, High: 712_000, Low: 700_000, Close: 711_000},
	}
	cand := ComparisonCandidate{
		ID: "c1", DayUTC: 1,
		Order: sim.Order{Side: sim.Long, Kind: sim.KindPostOnly, Lots: 1, Entry: 700_000, Stop: 695_000, Target: 710_000, SignalMS: 0, SignalValidMS: 600_000},
		Bars:  bars,
	}
	reps, err := ComparePaperArms(
		[]ComparisonCandidate{cand, cand},
		map[PaperArm][]ArmDecision{
			ArmDeepSeek: {
				// First decision's model cost (2.5M / 20M = 12.5% >= 12% limit) trips daily lock!
				{Action: "reject", ModelCostMicro: 2_500_000},
				// Second rejection occurs while dayLocked -> must NOT be counted as opportunity cost!
				{Action: "reject", ModelCostMicro: 0},
			},
		},
		ABComparisonConfig{InitialEquityMicro: 20_000_000, DailyLossLimitPPM: 120_000, Contract: c},
	)
	if err != nil {
		t.Fatal(err)
	}
	if reps[ArmDeepSeek].OpportunityCostMicro != 0 {
		t.Fatalf("rejected candidate during daily lock charged to opportunity cost: %d", reps[ArmDeepSeek].OpportunityCostMicro)
	}
}

func TestAsyncPaperToolReleasesMutexDuringSlowQuoteAndRejectsStaleVersion(t *testing.T) {
	ctx := t.Context()
	at := time.UnixMilli(1_800_000_000_000)
	var clockMu sync.Mutex
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return at
	}

	quoteEntered := make(chan struct{}, 1)
	releaseQuote := make(chan struct{})
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case quoteEntered <- struct{}{}:
		default:
		}
		<-releaseQuote
		fmt.Fprintf(w, `{"symbol":"BTCUSDT","bidPrice":"70000.0","askPrice":"70000.1","time":%d}`, clock().UnixMilli())
	}))
	defer fixture.Close()

	dir := t.TempDir()
	db, err := ledger.Open(ctx, filepath.Join(dir, "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	p := paper{
		Wallet:    20_000_000,
		Version:   1,
		ToolsMode: true,
		Position:  &position{Lots: 1, Entry: 700_000, Stop: 690_000, Leverage: 20},
	}
	s := &shadow{
		db:           db,
		paper:        &p,
		gate:         guard.New(db.SQL(), &p, clock),
		now:          clock,
		checkpoint:   filepath.Join(dir, "checkpoint.json"),
		paperActions: true,
		asyncWake:    true,
		feed:         publicFeed{base: fixture.URL, http: fixture.Client()},
	}

	// Run paperTool("set_stop") with s.mu locked (matching async wake contract).
	toolDone := make(chan error, 1)
	go func() {
		s.mu.Lock()
		_, err := s.paperTool(ctx, llm.ToolCall{
			ID: "st", Type: "function",
			Function: llm.FunctionCall{Name: "set_stop", Arguments: `{"price":695000,"state_version":1}`},
		})
		s.mu.Unlock()
		toolDone <- err
	}()

	// Wait until paperTool is blocked inside the slow quote HTTP call.
	select {
	case <-quoteEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("paperTool did not enter quote HTTP request")
	}

	// Acquire s.mu immediately while quote HTTP is STILL blocked (proves lock was released!),
	// and advance s.paper.Version as if a 1m candle executed concurrently.
	acquired := make(chan struct{})
	go func() {
		s.mu.Lock()
		s.paper.Version++
		s.mu.Unlock()
		close(acquired)
	}()
	select {
	case <-acquired:
	case <-time.After(2 * time.Second):
		close(releaseQuote)
		t.Fatal("s.mu was held across slow quote HTTP request!")
	}

	close(releaseQuote)
	select {
	case err := <-toolDone:
		if err == nil || !strings.Contains(err.Error(), "stale_state_version") {
			t.Fatalf("concurrent version advance was not rejected: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("paperTool did not finish")
	}
}

func TestPollDailyBreakerErrorFailsClosedAndSkipsWake(t *testing.T) {
	r, ctx := wakeRig(t)
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	callsBefore := r.calls

	// Place a resting pending order and an open losing position that trips the 25%
	// breaker, while simulating a SQLite write error on guard_state UPDATE so
	// CheckDailyBreaker returns a real error (even when cancelPaperPending succeeds).
	r.s.paper.Pending = &guard.Order{Direction: 1, Lots: 1, Entry: 690_000, Stop: 685_000, Leverage: 20, Kind: "post_only"}
	r.s.paper.PendingAfter = r.now.UnixMilli()
	// Also force equity down >25% (-6M on 20M opening) so CheckDailyBreaker attempts to trip.
	r.s.paper.Wallet = 14_000_000
	r.s.seen = *r.s.paper

	if _, err := r.s.db.SQL().ExecContext(ctx, `CREATE TRIGGER fail_guard_trip BEFORE UPDATE ON guard_state BEGIN SELECT RAISE(ABORT, 'simulated disk write failure'); END`); err != nil {
		t.Fatal(err)
	}
	r.now = r.now.Add(time.Minute)
	r.s.due = "close_1h" // ensure a wake WOULD fire if chkErr were swallowed!

	err := r.s.poll(ctx)
	if err == nil {
		t.Fatal("expected CheckDailyBreaker error to fail closed, got nil")
	}
	if r.s.paper.Pending != nil {
		t.Fatal("resting pending order was not cancelled on breaker error")
	}
	if !r.s.halted {
		t.Fatal("shadow was not halted on breaker error")
	}
	if r.calls != callsBefore {
		t.Fatalf("wake fired despite CheckDailyBreaker error: calls=%d before=%d", r.calls, callsBefore)
	}

	// Second sub-case: no pending order at all (cancelPaperPending returns nil) —
	// the exact bug where chkErr used to be swallowed!
	r2, ctx2 := wakeRig(t)
	if err := r2.s.poll(ctx2); err != nil {
		t.Fatal(err)
	}
	callsBefore2 := r2.calls
	r2.s.paper.Wallet = 14_000_000
	r2.s.seen = *r2.s.paper
	if _, err := r2.s.db.SQL().ExecContext(ctx2, `CREATE TRIGGER fail_guard_trip2 BEFORE UPDATE ON guard_state BEGIN SELECT RAISE(ABORT, 'simulated disk write failure'); END`); err != nil {
		t.Fatal(err)
	}
	r2.now = r2.now.Add(time.Minute)
	r2.s.due = "close_1h"
	if err := r2.s.poll(ctx2); err == nil {
		t.Fatal("CheckDailyBreaker error with no pending order was swallowed!")
	}
	if !r2.s.halted || r2.calls != callsBefore2 {
		t.Fatalf("fail-closed invariant broken: halted=%v calls=%d before=%d", r2.s.halted, r2.calls, callsBefore2)
	}
}

func TestPollSettles8hUTCFundingBetweenWakesBeforeExit(t *testing.T) {
	r, ctx := wakeRig(t)
	// Align on the rig's same UTC day at 15:55:01 UTC so the next 8h funding
	// boundary is 16:00:00 UTC (same UTC day as wakeRig's bootstrap guard_state!).
	dayStart := r.now.UTC().Truncate(24 * time.Hour)
	baseTime := dayStart.Add(15*time.Hour + 55*time.Minute + time.Second)
	r.now = baseTime
	r.s.started = baseTime
	r.s.wakeOn = nil // no scheduled 1h/4h wakes between entry and exit

	fundingAt := dayStart.Add(16 * time.Hour).UnixMilli()
	// Wrap the rig's feed with a server that serves fundingRate at 08:00:00 UTC (+0.01% = 10_000 e8).
	origFeed := r.s.feed
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/fapi/v1/fundingRate" {
			fmt.Fprintf(w, `[{"symbol":"BTCUSDT","fundingTime":%d,"fundingRate":"0.00010000"}]`, fundingAt)
			return
		}
		// Forward other endpoints to original rig server.
		proxyReq, _ := http.NewRequestWithContext(req.Context(), req.Method, origFeed.base+req.URL.RequestURI(), nil)
		resp, err := origFeed.http.Do(proxyReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer srv.Close()
	r.s.feed = publicFeed{base: srv.URL, http: srv.Client()}

	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	// Open a 1-lot long at 700,000 (notional = 70,000,000 micro-USDT) at 07:55 UTC, stop 695,000.
	walletBefore := r.s.paper.Wallet
	if err := r.s.paper.enter(guard.Order{Direction: 1, Lots: 1, Entry: 700_000, Stop: 695_000, Leverage: 20}, 700_000, false); err != nil {
		t.Fatal(err)
	}
	r.s.paper.Position.OpenedAt = r.s.paper.LastCandle
	r.s.paper.ReviewOpen = &paperReviewOpen{
		Sequence:     r.s.paper.Fills,
		At:           r.s.paper.LastCandle,
		Direction:    1,
		Wallet:       walletBefore,
		EntryPrice:   700_000,
		InitialStop:  695_000,
		FeesStart:    0,
		FundingStart: 0,
	}
	r.s.seen = *r.s.paper

	// Advance 5 minutes to 08:00:01 UTC -> newest closed candle is 07:59:59.999 (before 08:00 funding).
	r.minutes(ctx, 5)
	if r.s.paper.Funding != 0 || r.s.paper.Position == nil {
		t.Fatalf("unexpected pre-08:00 state: funding=%d pos=%+v", r.s.paper.Funding, r.s.paper.Position)
	}

	// Next candle (08:00:00..08:00:59.999) crosses 08:00:00 UTC AND hits the stop at 695,000!
	r.bar = func(at int64) candle {
		return candle{At: at, Open: 700_000, High: 700_000, Low: 694_500, Close: 695_000}
	}
	r.minutes(ctx, 1)

	// Funding (-7,000 micro-USDT on 70,000,000 notional @ +0.01%) MUST be settled BEFORE the stop closed the position!
	if r.s.paper.Position != nil {
		t.Fatal("position did not close on 08:00 stop candle")
	}
	if r.s.paper.Funding != -7_000 || r.s.paper.LastFundingMS != fundingAt {
		t.Fatalf("8h UTC funding missed between wakes: funding=%d lastFunding=%d want=-7000 at %d", r.s.paper.Funding, r.s.paper.LastFundingMS, fundingAt)
	}
	// Verify funding was also recorded in go_paper_episode_detail and NOT double-charged on the closed wake!
	var fundingDelta int64
	if err := r.s.db.SQL().QueryRowContext(ctx, `SELECT funding_micro_usd FROM go_paper_episode_detail ORDER BY episode_id DESC LIMIT 1`).Scan(&fundingDelta); err != nil || fundingDelta != -7_000 {
		t.Fatalf("episode detail funding_micro_usd = %d err=%v, want -7000", fundingDelta, err)
	}
}

func TestShadowCandidateModeSchemaEnforcementAndPromptTemplateExpansion(t *testing.T) {
	// 1. Verify loadPromptTemplate expands {% include %} directives cleanly in shipped prompts/trader.md.
	expanded, err := loadPromptTemplate("../../prompts", "trader.md")
	if err != nil {
		t.Fatalf("loadPromptTemplate(trader.md): %v", err)
	}
	if strings.Contains(expanded, "{%") || !strings.Contains(expanded, "You run the house, not the bet.") || !strings.Contains(expanded, "## Output contract") {
		t.Fatalf("trader.md includes were not expanded properly")
	}
	// Reject path traversal.
	if _, err := loadPromptTemplate("../../prompts", "../config/tetik.toml"); err == nil {
		t.Fatal("accepted path traversal in loadPromptTemplate")
	}

	// 2. Verify candidateMode attaches ResponseFormat, omits trading tools, validates schema, and fails closed on bad/truncated replies.
	schemaBytes, err := os.ReadFile("../../prompts/schemas/paper_decision.json")
	if err != nil {
		t.Fatal(err)
	}
	respFmt, err := buildCandidateResponseFormat(schemaBytes)
	if err != nil {
		t.Fatal(err)
	}

	r, ctx := wakeRig(t)
	r.s.candidateMode = true
	r.s.responseFormat = respFmt
	r.s.role = "trader_muse"

	var lastReq llm.Request
	r.model = func(call int, req llm.Request) (int, string) {
		lastReq = req
		// Extract candidate_id from user message observation.
		var obs struct {
			CandidateID string `json:"candidate_id"`
		}
		_ = json.Unmarshal([]byte(req.Messages[len(req.Messages)-1].Content), &obs)
		switch call {
		case 1:
			// Valid structured decision citing real dossier field "candles_1m".
			payload := fmt.Sprintf(`{"candidate_id":%q,"action":"wait","thesis":"waiting for 1h sweep confirmation","counter_evidence":"no volume expansion yet","invalidation_condition":"close below 1h low","evidence_field_ids":["candles_1m","PX"],"expires_at_ms":%d}`, obs.CandidateID, r.now.Add(time.Hour).UnixMilli())
			raw, _ := json.Marshal(payload)
			return 200, fmt.Sprintf(`{"model":"muse-ember-1.1","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%s}}],"usage":{"prompt_tokens":100,"completion_tokens":40}}`, string(raw))
		case 2:
			// Invalid decision: ungrounded field ID -> must fail closed!
			payload := fmt.Sprintf(`{"candidate_id":%q,"action":"approve","thesis":"looks good","counter_evidence":"none","invalidation_condition":"stop hit","evidence_field_ids":["HALLUCINATED_FIELD"],"expires_at_ms":%d}`, obs.CandidateID, r.now.Add(time.Hour).UnixMilli())
			raw, _ := json.Marshal(payload)
			return 200, fmt.Sprintf(`{"model":"muse-ember-1.1","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%s}}],"usage":{"prompt_tokens":100,"completion_tokens":40}}`, string(raw))
		default:
			// Truncated reply (finish_reason == "length") -> must fail closed!
			return 200, `{"model":"muse-ember-1.1","choices":[{"finish_reason":"length","message":{"role":"assistant","content":"{\"action\":\"wait\""}}],"usage":{"prompt_tokens":100,"completion_tokens":1200}}`
		}
	}

	// Wake 1: valid candidate decision.
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	if len(lastReq.Tools) != 0 {
		t.Fatalf("candidate mode must not attach trading tools, got %d", len(lastReq.Tools))
	}
	if len(lastReq.ResponseFormat) == 0 || !strings.Contains(string(lastReq.ResponseFormat), "paper_candidate_decision") {
		t.Fatalf("candidate mode missing ResponseFormat: %s", string(lastReq.ResponseFormat))
	}
	if valid, _ := r.s.decision["valid"].(bool); !valid {
		t.Fatalf("valid candidate decision was rejected: %+v", r.s.decision)
	}
	var recordedRole string
	if err := r.s.db.SQL().QueryRowContext(ctx, `SELECT role FROM llm_steps ORDER BY id DESC LIMIT 1`).Scan(&recordedRole); err != nil || recordedRole != "trader_muse" {
		t.Fatalf("llm_steps role = %q, want trader_muse (err=%v)", recordedRole, err)
	}

	// Wake 2 (1h close): ungrounded field fails closed!
	r.minutes(ctx, 60)
	if valid, _ := r.s.decision["valid"].(bool); valid {
		t.Fatalf("ungrounded candidate decision was accepted: %+v", r.s.decision)
	}

	// Wake 3 (after retry backoff): truncated reply fails closed!
	r.s.modelRetryAt = time.Time{}
	r.minutes(ctx, 60)
	if valid, _ := r.s.decision["valid"].(bool); valid || r.s.decision["error"] != "truncated_reply" {
		t.Fatalf("truncated reply was not rejected fail-closed: %+v", r.s.decision)
	}

	// 3. Verify runShadow rejects invalid contract flag bounds before touching network/creds.
	if err := runShadow(ctx, []string{"--stop-slippage-bps", "2000"}, io.Discard); err == nil {
		t.Fatal("accepted stop-slippage-bps > 1000")
	}
	if err := runShadow(ctx, []string{"--pending-ttl", "-1s"}, io.Discard); err == nil {
		t.Fatal("accepted negative pending-ttl")
	}
}

func TestComparePaperArmsMetricsRuinAdjustedCIAndStress(t *testing.T) {
	// Build 6 days of altcoin candidates: days 0,2,4 win (+2R); days 1,3,5 lose (-1R).
	// Arm A approves all (including losers); Arm B rejects losers with low cost and
	// 1 tool error; Arm C has tiny ruin threshold tested separately.
	var cands []ComparisonCandidate
	var decA, decB []ArmDecision
	for d := int64(0); d < 6; d++ {
		t0 := (1000 + d) * 86_400_000
		win := d%2 == 0
		bars := []sim.Bar{
			{OpenMS: t0, CloseMS: t0 + 60_000, Open: 700_000, High: 700_500, Low: 699_500, Close: 700_000},
		}
		if win {
			bars = append(bars, sim.Bar{OpenMS: t0 + 60_000, CloseMS: t0 + 120_000, Open: 700_000, High: 710_000, Low: 699_500, Close: 709_000})
		} else {
			bars = append(bars, sim.Bar{OpenMS: t0 + 60_000, CloseMS: t0 + 120_000, Open: 700_000, High: 700_500, Low: 694_000, Close: 695_000})
		}
		cands = append(cands, ComparisonCandidate{
			ID:     fmt.Sprintf("c-%d", d),
			Symbol: "ETHUSDT",
			DayUTC: 1000 + d,
			Order:  sim.Order{Side: sim.Long, Kind: sim.KindMarket, Lots: 1, Entry: 700_000, Stop: 695_000, Target: 710_000, SignalMS: t0},
			Bars:   bars,
		})
		decA = append(decA, ArmDecision{Action: "approve", LatencyMS: 50})
		actB := "reject"
		if win {
			actB = "approve"
		}
		decB = append(decB, ArmDecision{
			Action:         actB,
			ModelCostMicro: 5_000,
			LatencyMS:      100 + d*100,
			ToolError:      d == 1,
		})
	}

	cfg := ABComparisonConfig{
		InitialEquityMicro:       20_000_000,
		MinExecutableEquityMicro: 10_000_000,
		DailyLossLimitPPM:        250_000,
		Contract:                 sim.DefaultContract(),
		BootstrapBlockDays:       2,
		BootstrapSamples:         400,
		BootstrapSeed:            7,
		TotalComparisons:         2,
	}
	reps, err := ComparePaperArms(cands, map[PaperArm][]ArmDecision{ArmMechanical: decA, ArmDeepSeek: decB}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	repB := reps[ArmDeepSeek]
	if repB.LatencyP95MS != 600 || repB.ToolErrorRatePPM != 166_666 || repB.FillRatePPM != 1_000_000 || repB.FeeSharePPM <= 0 {
		t.Fatalf("new operational metrics wrong: %+v", repB)
	}
	if repB.AdjustedAlpha != 0.025 || repB.IncrementalDailyAdjCILow > repB.IncrementalDailyCILow || !repB.BeatsBaselineAdjusted {
		t.Fatalf("multiple-comparison adjusted CI wrong: %+v", repB)
	}

	// Ruin floor test: once equity drops below MinExecutableEquityMicro, further approved trades are skipped!
	ruinCfg := cfg
	ruinCfg.InitialEquityMicro = 10_100_000
	ruinCfg.MinExecutableEquityMicro = 10_000_000
	ruinDecs := make([]ArmDecision, len(cands))
	for i := range ruinDecs {
		ruinDecs[i] = ArmDecision{Action: "approve", ModelCostMicro: 60_000} // 2 decisions drop equity below 10_000_000
	}
	// Make day 0 a loser too so equity drops immediately below 10M.
	candsLoss := append([]ComparisonCandidate(nil), cands...)
	candsLoss[0] = cands[1]
	candsLoss[0].DayUTC = 1000
	ruinReps, err := ComparePaperArms(candsLoss, map[PaperArm][]ArmDecision{ArmMechanical: ruinDecs}, ruinCfg)
	if err != nil {
		t.Fatal(err)
	}
	if !ruinReps[ArmMechanical].RuinBreached || ruinReps[ArmMechanical].InfeasibleCapitalSkips == 0 {
		t.Fatalf("ruin floor did not halt infeasible trading: %+v", ruinReps[ArmMechanical])
	}

	// Stress test: 2x slippage + taker on target + adverse funding + 5% correlated BTC shock on ETHUSDT MUST worsen PnL!
	stressed, err := StressComparePaperArms(cands, map[PaperArm][]ArmDecision{ArmMechanical: decA, ArmDeepSeek: decB}, cfg, DefaultStressConfig())
	if err != nil {
		t.Fatal(err)
	}
	if stressed[ArmDeepSeek].NetPnLMicro >= repB.NetPnLMicro {
		t.Fatalf("stress test did not degrade altcoin PnL: base=%d stressed=%d", repB.NetPnLMicro, stressed[ArmDeepSeek].NetPnLMicro)
	}
}

func TestReviewRound2RegressionsBreakerPersistCandidateDossierAndStressFills(t *testing.T) {
	// 1. CheckDailyBreaker error must persist halted=true in statusPath before returning.
	r, ctx := wakeRig(t)
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	r.s.paper.Wallet = 14_000_000
	r.s.seen = *r.s.paper
	if _, err := r.s.db.SQL().ExecContext(ctx, `CREATE TRIGGER fail_guard_persist BEFORE UPDATE ON guard_state BEGIN SELECT RAISE(ABORT, 'disk fail'); END`); err != nil {
		t.Fatal(err)
	}
	r.now = r.now.Add(time.Minute)
	if err := r.s.poll(ctx); err == nil {
		t.Fatal("expected CheckDailyBreaker error")
	}
	stateRaw, err := os.ReadFile(r.s.statusPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stateRaw), `"halted": true`) {
		t.Fatalf("status.json did not persist halted=true on breaker error: %s", string(stateRaw))
	}

	// 2. Standalone candidate mode (paperActions=false, candidateMode=true) must still fetch
	// multi-timeframe dossier (5m/15m/1h/4h), and paper_decision.json must list every property
	// in required (OpenAI strict:true compliance) and accept nullable optional fields.
	schemaBytes, err := os.ReadFile("../../prompts/schemas/paper_decision.json")
	if err != nil {
		t.Fatal(err)
	}
	var schemaDoc struct {
		Required   []string       `json:"required"`
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(schemaBytes, &schemaDoc); err != nil {
		t.Fatal(err)
	}
	reqSet := map[string]bool{}
	for _, k := range schemaDoc.Required {
		reqSet[k] = true
	}
	for prop := range schemaDoc.Properties {
		if !reqSet[prop] {
			t.Fatalf("paper_decision.json property %q missing from required (breaks OpenAI strict:true)", prop)
		}
	}
	if _, err := ValidateCandidateDecision(
		[]byte(`{"candidate_id":"c1","action":"wait","thesis":"t","counter_evidence":"c","invalidation_condition":"i","evidence_field_ids":["candles_1m"],"expires_at_ms":2000,"predicted_win_prob":null,"prob_adjustment_rule_id":null}`),
		"c1", map[string]bool{"candles_1m": true}, 1000,
	); err != nil {
		t.Fatalf("ValidateCandidateDecision rejected nullable optional fields: %v", err)
	}

	rCand, ctxCand := wakeRig(t)
	rCand.s.paperActions = false
	rCand.s.candidateMode = true
	var gotObs map[string]any
	rCand.model = func(_ int, req llm.Request) (int, string) {
		_ = json.Unmarshal([]byte(req.Messages[len(req.Messages)-1].Content), &gotObs)
		cid, _ := gotObs["candidate_id"].(string)
		payload := fmt.Sprintf(`{"candidate_id":%q,"action":"wait","thesis":"ok","counter_evidence":"none","invalidation_condition":"low","evidence_field_ids":["candles_1m","timeframes"],"expires_at_ms":%d,"predicted_win_prob":null,"prob_adjustment_rule_id":null}`, cid, rCand.now.Add(time.Hour).UnixMilli())
		raw, _ := json.Marshal(payload)
		return 200, fmt.Sprintf(`{"model":"deepseek-v4.1-flash","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%s}}],"usage":{"prompt_tokens":50,"completion_tokens":20}}`, string(raw))
	}
	if err := rCand.s.poll(ctxCand); err != nil {
		t.Fatal(err)
	}
	if rCand.s.dossier == nil || len(rCand.s.dossier.Timeframes) < 5 {
		t.Fatalf("standalone candidate mode missing multi-timeframe dossier: %+v", rCand.s.dossier)
	}

	// 3. StressComparePaperArms:
	// (a) Passive limit filling on bar 1 (NOT bar 0) with empty Funding MUST still incur synthetic adverse funding.
	t0 := int64(1_800_000_000_000)
	bar1FillCand := ComparisonCandidate{
		ID: "passive-bar1", Symbol: "BTCUSDT", DayUTC: 1000,
		Order: sim.Order{Side: sim.Long, Kind: sim.KindPostOnly, Lots: 1, Entry: 700_000, Stop: 695_000, Target: 710_000, SignalMS: t0},
		Bars: []sim.Bar{
			{OpenMS: t0, CloseMS: t0 + 60_000, Open: 702_000, High: 703_000, Low: 701_000, Close: 701_500},
			{OpenMS: t0 + 60_000, CloseMS: t0 + 120_000, Open: 701_500, High: 702_000, Low: 699_000, Close: 700_500},
			{OpenMS: t0 + 120_000, CloseMS: t0 + 180_000, Open: 700_500, High: 711_000, Low: 700_000, Close: 710_500},
		},
	}
	baseCfg := ABComparisonConfig{InitialEquityMicro: 20_000_000, Contract: sim.DefaultContract()}
	decs1 := map[PaperArm][]ArmDecision{ArmMechanical: {{Action: "approve"}}}
	baseRes, err := ComparePaperArms([]ComparisonCandidate{bar1FillCand}, decs1, baseCfg)
	if err != nil {
		t.Fatal(err)
	}
	fundOnlyStress := StressConfig{SlippageMultiplier: 1, TakerOnTarget: false, AdverseFundingAddE8: 50_000}
	stressedRes, err := StressComparePaperArms([]ComparisonCandidate{bar1FillCand}, decs1, baseCfg, fundOnlyStress)
	if err != nil {
		t.Fatal(err)
	}
	if stressedRes[ArmMechanical].NetPnLMicro >= baseRes[ArmMechanical].NetPnLMicro {
		t.Fatalf("synthetic adverse funding missed bar-1 passive limit fill: base=%d stressed=%d", baseRes[ArmMechanical].NetPnLMicro, stressedRes[ArmMechanical].NetPnLMicro)
	}

	// (b) Correlated BTC shock MUST NOT fabricate a phantom fill on an unfilled passive altcoin limit!
	unfilledAlt := ComparisonCandidate{
		ID: "unfilled-alt", Symbol: "ETHUSDT", DayUTC: 1000,
		Order: sim.Order{Side: sim.Long, Kind: sim.KindPostOnly, Lots: 1, Entry: 690_000, Stop: 685_000, Target: 705_000, SignalMS: t0},
		Bars: []sim.Bar{
			{OpenMS: t0, CloseMS: t0 + 60_000, Open: 700_000, High: 701_000, Low: 695_000, Close: 700_500},
			{OpenMS: t0 + 60_000, CloseMS: t0 + 120_000, Open: 700_500, High: 708_000, Low: 699_000, Close: 707_000},
		},
	}
	shockRes, err := StressComparePaperArms([]ComparisonCandidate{unfilledAlt}, decs1, baseCfg, DefaultStressConfig())
	if err != nil {
		t.Fatal(err)
	}
	if shockRes[ArmMechanical].Filled != 0 {
		t.Fatalf("correlated shock fabricated phantom fill on unfilled passive limit: %+v", shockRes[ArmMechanical])
	}

	// (c) Single-day loss on days[0] reports RecoveryDays == 1 (not 0), and NaN PredictedWinProb fails closed.
	lossDay := ComparisonCandidate{
		ID: "loss-day0", Symbol: "BTCUSDT", DayUTC: 1000,
		Order: sim.Order{Side: sim.Long, Kind: sim.KindMarket, Lots: 1, Entry: 700_000, Stop: 695_000, Target: 710_000, SignalMS: t0},
		Bars: []sim.Bar{
			{OpenMS: t0, CloseMS: t0 + 60_000, Open: 700_000, High: 700_500, Low: 694_000, Close: 694_500},
		},
	}
	lossRep, err := ComparePaperArms([]ComparisonCandidate{lossDay}, decs1, baseCfg)
	if err != nil {
		t.Fatal(err)
	}
	if lossRep[ArmMechanical].RecoveryDays != 1 {
		t.Fatalf("day-0 unrecovered drawdown RecoveryDays = %d, want 1", lossRep[ArmMechanical].RecoveryDays)
	}
	nanProb := math.NaN()
	if _, err := ComparePaperArms([]ComparisonCandidate{lossDay}, map[PaperArm][]ArmDecision{
		ArmMechanical: {{Action: "approve", PredictedWinProb: &nanProb}},
	}, baseCfg); err == nil {
		t.Fatal("ComparePaperArms accepted NaN PredictedWinProb")
	}
}
