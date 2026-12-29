package arena

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"tetik/internal/aitrader"
	"tetik/internal/experts"
	"tetik/internal/llm"
	"tetik/internal/memory"
	"tetik/internal/moe"
)

func TestPreviewProtectionAndHalt(t *testing.T) {
	a := New(DefaultConfig(), nil, nil)
	arm := a.Arms[ArmDynamicMath]
	v := experts.MarketView{AsOfMS: 1, Prices: map[string]float64{"A": 10}, FuturesFilters: map[string]moe.ExchangeSymbolFilter{"A": {MinQty: .1, StepSize: .1, MinNotionalUSD: 5}}}
	sigs := map[string]experts.Signal{"s": {Valid: true, TargetWeights: map[string]float64{"A": 1}}}
	d := aitrader.Decision{ExpertWeights: map[string]float64{"s": 1}, TargetGross: 1, StopLossPct: .1}
	preview := a.preview(arm, v, sigs, d).(map[string]any)
	if len(arm.Positions) != 0 || arm.EquityUSD != 100 {
		t.Fatal("preview mutated book")
	}
	arm.CurrentDecision = d
	a.rebalanceArm(arm, v, sigs)
	if arm.Stops["A"] != 9 || arm.GrossLeverage != preview["gross_leverage"] || arm.FeesAndSlipUSD != preview["fees"] {
		t.Fatal("preview mismatch", preview)
	}
	arm.CurrentDecision.StopLossPct = .2
	a.rebalanceArm(arm, v, sigs)
	if arm.Stops["A"] != 9 {
		t.Fatal("widened stop")
	}
	if err := a.Step(context.Background(), v, nil, nil, nil, nil); err == nil || len(arm.Positions) != 1 || a.StepsCompleted != 0 {
		t.Fatal("missing evidence changed book")
	}
	a.markAndProtect(arm, v, map[string]float64{"A": 11}, map[string]float64{"A": 8}, map[string]float64{"A": .001}, "day", map[string][]moe.HourlyFlowBar{"A": {{Open: 10, Low: 8, High: 11}}})
	a.rebalanceArm(arm, v, sigs)
	if arm.StopOutsCount != 1 || arm.FundingNetUSD >= 0 || len(arm.Positions) != 0 {
		t.Fatal("stop/funding/reentry")
	}
	arm.EquityUSD = 78
	a.checkRisk(arm)
	if !arm.DailyLossHalted || !arm.HardHalted {
		t.Fatal("loss thresholds")
	}
	arm.EquityUSD = 100
	v.AsOfMS++
	a.markAndProtect(arm, v, nil, nil, nil, "tomorrow", nil)
	a.rebalanceArm(arm, v, sigs)
	if arm.DailyLossHalted || !arm.HardHalted || len(arm.Positions) > 0 {
		t.Fatal("hard halt reset")
	}
}

func TestWakeCooldownAndDeadline(t *testing.T) {
	a := New(DefaultConfig(), nil, nil)
	const h = 3600000
	arm := &ArmState{LastWakeMS: h, NextWakeMS: 25 * h}
	if a.evaluateWakeTrigger(arm, 2*h, true) != "" || a.evaluateWakeTrigger(arm, 25*h, false) != "scheduled_review" {
		t.Fatal("wake scheduling")
	}
	arm.BlockedMS = 2 * h
	if a.evaluateWakeTrigger(arm, 13*h, false) != "stop_review" {
		t.Fatal("missed stop")
	}
}

func TestReconcileRejectsUnexplainedPositionAndCash(t *testing.T) {
	a := New(DefaultConfig(), nil, nil)
	arm := a.Arms[ArmAlgoOptSlow]
	before := *arm
	arm.Positions = map[string]moe.Micro100Position{"A": {Qty: 1, LastMarkPrice: 10}}
	arm.Stops = map[string]float64{"A": 8}
	if _, err := arm.audit(before, 1); err == nil {
		t.Fatal("unexplained position")
	}
	arm.ExecutedOrders++
	book, err := arm.audit(before, 1)
	if err != nil || len(book.Changes) != 1 || book.Changes[0].ID != ArmAlgoOptSlow+"/1/A" {
		t.Fatal(book, err)
	}
	arm.EquityUSD++
	if err := arm.reconcile(); err == nil {
		t.Fatal("unexplained equity")
	}
}

func TestFirstCrossedHourAndGapSlippage(t *testing.T) {
	bars := []moe.HourlyFlowBar{{Open: 100, Low: 91, High: 109}, {Open: 80, Low: 75, High: 120}, {Open: 60, Low: 59, High: 62}}
	if px, hit := stopExecution(bars, 1, 90, .01); !hit || px != 79.2 {
		t.Fatal(px, hit)
	}
	if px, hit := stopExecution(bars, -1, 110, 0); !hit || px != 110 {
		t.Fatal(px, hit)
	}
	bars[1].Open = 120
	if px, hit := stopExecution(bars, -1, 110, .01); !hit || px != 121.2 {
		t.Fatal(px, hit)
	}
	if _, hit := stopExecution(bars, -1, 121, 0); hit {
		t.Fatal("unreached stop")
	}
}

func TestStopBlocksNewExposureWithoutClosingHealthyPositions(t *testing.T) {
	a := New(DefaultConfig(), nil, nil)
	arm := a.Arms[ArmAlgoOptSlow]
	v := experts.MarketView{
		AsOfMS: 1000,
		Prices: map[string]float64{"A": 8, "B": 10, "C": 10},
		ADV30:  map[string]float64{"A": 5e6, "B": 5e6, "C": 5e6},
		FuturesFilters: map[string]moe.ExchangeSymbolFilter{
			"A": {MinQty: 0.1, StepSize: 0.1, MinNotionalUSD: 5},
			"B": {MinQty: 0.1, StepSize: 0.1, MinNotionalUSD: 5},
			"C": {MinQty: 0.1, StepSize: 0.1, MinNotionalUSD: 5},
		},
	}
	arm.Positions = map[string]moe.Micro100Position{
		"A": {Symbol: "A", Qty: 1, EntryPrice: 10, LastMarkPrice: 10, NotionalUSD: 10},
		"B": {Symbol: "B", Qty: 1, EntryPrice: 10, LastMarkPrice: 10, NotionalUSD: 10},
	}
	arm.Stops = map[string]float64{"A": 9, "B": 8}
	arm.GrossPricePnLUSD = 0
	arm.ActivePositions = 2
	sigs := map[string]experts.Signal{"s": {Valid: true, TargetWeights: map[string]float64{"C": 0.5, "A": 0.5}}}
	arm.CurrentDecision = aitrader.Decision{ExpertWeights: map[string]float64{"s": 1}, TargetGross: 1, StopLossPct: 0.2}
	a.markAndProtect(
		arm, v,
		map[string]float64{"A": 10, "B": 10.5},
		map[string]float64{"A": 8, "B": 9.5},
		map[string]float64{"A": 0, "B": 0},
		"day",
		map[string][]moe.HourlyFlowBar{
			"A": {{Open: 10, Low: 8, High: 10, Close: 8}},
			"B": {{Open: 10, Low: 9.5, High: 10.5, Close: 10}},
		},
	)
	a.rebalanceArm(arm, v, sigs)
	if arm.StopOutsCount != 1 {
		t.Fatalf("expected 1 stop, got %d", arm.StopOutsCount)
	}
	if _, ok := arm.Positions["A"]; ok {
		t.Fatal("stopped position A remained open")
	}
	if _, ok := arm.Positions["C"]; ok {
		t.Fatal("new position C opened on stop cooldown bar")
	}
	if p, ok := arm.Positions["B"]; !ok || p.Qty != 1 || arm.Stops["B"] != 8 {
		t.Fatalf("healthy position B was disturbed on stop of A: %+v stop=%v", p, arm.Stops["B"])
	}
}

func testMarketView(ms int64, regime string) (experts.MarketView, map[string]float64, map[string]float64, map[string]float64) {
	syms := []string{"BTCUSDT", "ETHUSDT", "SOLUSDT", "BNBUSDT", "XRPUSDT", "DOGEUSDT", "ADAUSDT", "AVAXUSDT", "LINKUSDT", "SUIUSDT", "APTUSDT", "ARBUSDT"}
	assets := make([]moe.AssetFlowSnapshot, 0, len(syms))
	pxs, his, los, betas, vols, adv, fundL, fundD := map[string]float64{}, map[string]float64{}, map[string]float64{}, map[string]float64{}, map[string]float64{}, map[string]float64{}, map[string]float64{}, map[string]float64{}
	flts := map[string]moe.ExchangeSymbolFilter{}
	start := ms - 730*3600_000
	for idx, sym := range syms {
		dir := 1.0
		if idx%2 == 1 {
			dir = -1.0
		}
		bp := 20.0 + float64(idx)*3.0
		bars := make([]moe.HourlyFlowBar, 730)
		for i := range bars {
			px := bp * (1.0 + dir*0.10*float64(i)/730.0)
			qv := 5_000_000.0
			bars[i] = moe.HourlyFlowBar{
				OpenMS: start + int64(i)*3600_000, Open: px, High: px * 1.01, Low: px * 0.99, Close: px,
				QuoteVol: qv, TakerBuyQV: qv * (0.50 + dir*0.06), HasTakerBuy: true, FundingRate: 0.0001,
			}
		}
		lastPx := bars[len(bars)-1].Close
		assets = append(assets, moe.AssetFlowSnapshot{Symbol: sym, Bars: bars, TrailingBeta: 1.0, TrailingVol7d: 0.45})
		pxs[sym], his[sym], los[sym] = lastPx, lastPx*1.01, lastPx*0.99
		betas[sym], vols[sym], adv[sym], fundL[sym], fundD[sym] = 1.0, 0.45, 5_000_000.0, 0.0001, 0.0001
		mn := 5.0
		if sym == "BTCUSDT" {
			mn = 50.0
		} else if sym == "ETHUSDT" {
			mn = 20.0
		}
		flts[sym] = moe.ExchangeSymbolFilter{MinNotionalUSD: mn, MinQty: 0.001, StepSize: 0.001}
	}
	return experts.MarketView{
		AsOfMS: ms, BTCRegime: regime, EquityUSD: 100.0, Assets: assets,
		Prices: pxs, Betas: betas, Vols7d: vols, ADV30: adv, FundingLast: fundL, FuturesFilters: flts,
	}, his, los, fundD
}

func TestLLMBudgetUSDCapFailsClosed(t *testing.T) {
	ctx := context.Background()
	mem, err := memory.Open(ctx, filepath.Join(t.TempDir(), "budget.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer mem.Close()
	cfg := DefaultConfig()
	cfg.UseLLM = true
	cfg.EnableDeepSeek = true
	cfg.EnableMuse = false
	cfg.EnableCouncil = false
	cfg.MaxLLMWakesPerArm = 100
	cfg.MaxLLMBudgetUSDPerArm = 0.05
	ar := New(cfg, mem, &llm.Client{})
	baseMS := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	v, hi, lo, fd := testMarketView(baseMS, "range_chop")
	ar.LastAsOfMS = baseMS - 24*3600_000
	arm := ar.Arms[ArmDeepSeekAI]
	arm.LastWakeMS = ar.LastAsOfMS
	arm.NextWakeMS = baseMS
	arm.WakeEvents = 2
	arm.LLMListUSD = 0.051
	arm.OpenEpisodeID, err = mem.RecordEpisode(ctx, memory.Episode{TraderID: arm.ArmID, DecisionMS: arm.LastWakeMS, Regime: v.BTCRegime, EquityBefore: 100})
	if err != nil {
		t.Fatal(err)
	}
	if err := ar.Step(ctx, v, hi, lo, fd, nil); err != nil {
		t.Fatalf("step failed: %v", err)
	}
	if !arm.BudgetExhausted || arm.NextWakeMS != 0 || arm.WakeEvents != 2 || arm.OpenEpisodeID != 0 {
		t.Fatalf("USD budget cap did not fail closed: exhausted=%v next=%d wakes=%d openEp=%d", arm.BudgetExhausted, arm.NextWakeMS, arm.WakeEvents, arm.OpenEpisodeID)
	}
	if err := ar.ValidateCheckpoint(cfg, baseMS); err != nil {
		t.Fatalf("checkpoint rejected valid USD budget latch: %v", err)
	}
	arm.LLMListUSD = 0.01
	if err := ar.ValidateCheckpoint(cfg, baseMS); err == nil {
		t.Fatal("checkpoint accepted invalid USD budget latch below cap")
	}
}

func TestDeepSeekIsolationAndEscalation(t *testing.T) {
	t.Setenv("TEST_ARENA_KEY", "dummy-local-key")
	for _, escalate := range []bool{false, true} {
		t.Run(fmt.Sprintf("escalate=%v", escalate), func(t *testing.T) {
			var mu sync.Mutex
			var models []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req llm.Request
				_ = json.NewDecoder(r.Body).Decode(&req)
				mu.Lock()
				models = append(models, req.Model)
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": req.Model,
					"choices": []map[string]any{{
						"finish_reason": "tool_calls",
						"message": map[string]any{
							"role":    "assistant",
							"content": "cash",
							"tool_calls": []map[string]any{{
								"id":   "commit_1",
								"type": "function",
								"function": map[string]any{
									"name":      "commit_portfolio_decision",
									"arguments": `{"expert_weights":{},"cash_pct":100,"target_gross":0,"next_wake_hours":24,"thesis":"stay flat","risk_plan":"none"}`,
								},
							}},
						},
					}},
					"usage": map[string]any{
						"prompt_tokens":     100,
						"completion_tokens": 50,
						"opencode":          map[string]any{"billing_source": "go", "list_cost": 0.001, "allowance": 0.001},
					},
				})
			}))
			defer srv.Close()
			client, err := llm.New(srv.URL, "TEST_ARENA_KEY", 5*time.Second, 2)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			mem, err := memory.Open(ctx, filepath.Join(t.TempDir(), "iso.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer mem.Close()
			cfg := DefaultConfig()
			cfg.UseLLM = true
			cfg.EnableDeepSeek = true
			cfg.EnableMuse = false
			cfg.EnableCouncil = false
			cfg.DeepSeekCouncilEscalation = escalate
			ar := New(cfg, mem, client)
			baseMS := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
			v, hi, lo, fd := testMarketView(baseMS, "bull_trend")
			ar.LastAsOfMS = baseMS - 24*3600_000
			arm := ar.Arms[ArmDeepSeekAI]
			arm.LastWakeMS = ar.LastAsOfMS
			arm.NextWakeMS = baseMS + 24*3600_000
			arm.WakeEvents = 1
			arm.OpenEpisodeID, err = mem.RecordEpisode(ctx, memory.Episode{TraderID: arm.ArmID, DecisionMS: arm.LastWakeMS, Regime: "range_chop", EquityBefore: 100})
			if err != nil {
				t.Fatal(err)
			}
			if err := ar.Step(ctx, v, hi, lo, fd, nil); err != nil {
				t.Fatal(err)
			}
			sawMuse := false
			for _, m := range models {
				if strings.Contains(m, "muse") {
					sawMuse = true
				}
			}
			if sawMuse != escalate {
				t.Fatalf("escalate=%v sawMuse=%v models=%v", escalate, sawMuse, models)
			}
		})
	}
}
