package aitrader

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tetik/internal/experts"
	"tetik/internal/llm"
	"tetik/internal/memory"
	"tetik/internal/moe"
)

func TestRunTurnMultiToolCallingRealBillingAndMemoryPersistence(t *testing.T) {
	t.Setenv("TEST_LLM_KEY", "dummy-local-test-key")
	var callNum atomic.Int32
	var sawReasoningEcho atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req llm.Request
		_ = json.NewDecoder(r.Body).Decode(&req)
		step := callNum.Add(1)
		if step == 1 {
			if len(req.Messages) < 2 || !strings.Contains(req.Messages[1].Content, `"outcome":"loss"`) || strings.Contains(req.Messages[1].Content, "never inject this free text") {
				t.Error("missing or unsafe historical feedback")
			}
		}
		if step == 2 {
			for _, m := range req.Messages {
				if m.Role == "assistant" && m.ReasoningContent == "checking leaderboard and memory first" {
					sawReasoningEcho.Store(true)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "deepseek-v4.1-flash",
				"choices": []map[string]any{{
					"finish_reason": "tool_calls",
					"message": map[string]any{
						"role":    "assistant",
						"content": "",
						"tool_calls": []map[string]any{
							{
								"id":   "call_ref",
								"type": "function",
								"function": map[string]any{
									"name":      "record_reflection",
									"arguments": `{"category":"regime_shift","experts_tags":"kyle_slow_mn","content":"Keeping slow Kyle primary with 20% cash buffer","adjustment":"re-review in 72h"}`,
								},
							},
							{
								"id":   "call_commit",
								"type": "function",
								"function": map[string]any{
									"name":      "commit_portfolio_decision",
									"arguments": `{"expert_weights":{"kyle_slow_mn":0.65,"broad_trend_60":0.15},"cash_pct":20,"target_gross":1.8,"next_wake_hours":72,"thesis":"Slow Kyle + Trend with 20% cash","risk_plan":"20% stop + DD throttle","confidence":0.78}`,
								},
							},
						},
					},
				}},
				"usage": map[string]any{
					"prompt_tokens":     1800,
					"completion_tokens": 320,
					"opencode": map[string]any{
						"billing_source": "go_subscription",
						"list_cost":      0.000462,
						"allowance":      0.000462,
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "deepseek-v4.1-flash",
			"choices": []map[string]any{{
				"finish_reason": "tool_calls",
				"message": map[string]any{
					"role":              "assistant",
					"content":           "",
					"reasoning_content": "checking leaderboard and memory first",
					"tool_calls": []map[string]any{
						{"id": "call_lb", "type": "function", "function": map[string]any{"name": "get_expert_leaderboard", "arguments": `{}`}},
						{"id": "call_sk", "type": "function", "function": map[string]any{"name": "search_knowledge", "arguments": `{"query":"kyle"}`}},
					},
				},
			}},
			"usage": map[string]any{
				"prompt_tokens":     1200,
				"completion_tokens": 180,
				"opencode": map[string]any{
					"billing_source": "go_subscription",
					"list_cost":      0.000288,
					"allowance":      0.000288,
				},
			},
		})
	}))
	defer srv.Close()

	client, err := llm.New(srv.URL, "TEST_LLM_KEY", 10*time.Second, 2)
	if err != nil {
		t.Fatalf("llm.New: %v", err)
	}
	mem, err := memory.Open(context.Background(), filepath.Join(t.TempDir(), "mem.sqlite"))
	if err != nil {
		t.Fatalf("memory.Open: %v", err)
	}
	defer mem.Close()

	reg := experts.NewDefaultRegistry()
	baseMS := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	epID, err := mem.RecordEpisode(t.Context(), memory.Episode{TraderID: "ai_deepseek", DecisionMS: baseMS - 2, Regime: "range_chop", EquityBefore: 100, Thesis: "never inject this free text"})
	if err != nil {
		t.Fatal(err)
	}
	if err := mem.ResolveEpisode(t.Context(), epID, baseMS-1, 98, "test"); err != nil {
		t.Fatal(err)
	}
	view := experts.MarketView{
		AsOfMS:    baseMS,
		BTCRegime: "range_chop",
		EquityUSD: 100.0,
		Assets:    []moe.AssetFlowSnapshot{},
		Prices:    map[string]float64{"SOLUSDT": 150},
		Betas:     map[string]float64{"SOLUSDT": 1.2},
	}
	sigs := reg.SignalMap(view)
	for _, id := range []string{experts.IDKyleSlowMN, experts.IDBroadTrend60} {
		sigs[id] = experts.Signal{ExpertID: id, Valid: true, AsOfMS: baseMS, TargetWeights: map[string]float64{"SOLUSDT": .1}}
	}
	res := RunTurn(context.Background(), client, DefaultDeepSeekSpec(), TurnInput{
		TraderID:    "ai_deepseek",
		Trigger:     "scheduled_review",
		View:        view,
		Registry:    reg,
		Signals:     sigs,
		MathWeights: map[string]float64{experts.IDKyleSlowMN: 0.8, experts.IDCashReserve: 0.2},
		Portfolio: PortfolioSummary{
			EquityUSD: 100, StartUSD: 100, PeakEquityUSD: 100, CapitalTier: "T1_$100_Micro",
			HardRiskLimits: HardRiskLimits{MaxGrossLeverage: 2.4, MaxSingleWeight: 0.28, CatastrophicStop: 0.20, DailyLossBreaker: 0.12, HardMaxDDHalt: 0.22, MaintMarginRate: 0.01},
		},
		Memory: mem,
	})
	if res.Decision.UsedFallback {
		t.Fatalf("expected committed AI decision, got fallback: %s", res.Error)
	}
	if !sawReasoningEcho.Load() {
		t.Errorf("expected reasoning_content echoed across multi-turn tool call")
	}
	if res.TotalCostUSD <= 0.0007 {
		t.Errorf("expected real summed list_cost > 0.0007, got %.6f", res.TotalCostUSD)
	}
	if res.Decision.CashPct != 20 || res.Decision.NextWakeHours != 72 {
		t.Errorf("unexpected decision: %+v", res.Decision)
	}
	refs, err := mem.RecallReflections(context.Background(), "ai_deepseek", baseMS+1000, 5)
	if err != nil || len(refs) != 1 {
		t.Fatalf("expected 1 persisted AI reflection, got %+v err=%v", refs, err)
	}
}

func TestPaperDecisionBoundsAndBilling(t *testing.T) {
	reg := experts.NewDefaultRegistry()
	in := TurnInput{Registry: reg, Signals: reg.SignalMap(experts.MarketView{}), Portfolio: PortfolioSummary{EquityUSD: 100, HardRiskLimits: HardRiskLimits{MaxGrossLeverage: 2.4}}}
	for _, id := range []string{"unknown", experts.IDRangeMeanRevert, experts.IDKyleFast72h, experts.IDKyleSlowMN} {
		if err := validateProposal(Decision{ExpertWeights: map[string]float64{id: 1}}, in); err == nil {
			t.Fatal(id)
		}
	}
	d := defaultFallbackDecision(map[string]float64{experts.IDKyleSlowMN: 1}, "bad reply")
	if !d.UsedFallback || d.CashPct != 100 || d.TargetGross != 0 {
		t.Fatal("unsafe fallback")
	}
	u := CallUsage{BillingSource: "go_subscription", ListCostUSD: .01}
	cash := .001
	if marginalCost(u, nil) != 0 || marginalCost(u, &cash) != cash {
		t.Fatal("marginal billing")
	}
}

func TestDecisionBudgetAllowsCorrectionAndCash(t *testing.T) {
	t.Setenv("TEST_LLM_KEY", "local-test")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req llm.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		n := calls.Add(1)
		name, args := "get_market_overview", "{}"
		if n > 1 {
			var tool struct{ Function struct{ Name string } }
			if len(req.Tools) != 1 || json.Unmarshal(req.Tools[0], &tool) != nil || tool.Function.Name != "commit_portfolio_decision" {
				t.Error("expected decision-only tools")
			}
			name = "commit_portfolio_decision"
			if n == 3 {
				args = `{"expert_weights":{},"cash_pct":100,"target_gross":0,"thesis":"low signal","risk_plan":"stay flat"}`
			}
		}
		tc := llm.ToolCall{ID: "call", Type: "function", Function: llm.FunctionCall{Name: name, Arguments: args}}
		_ = json.NewEncoder(w).Encode(map[string]any{"model": req.Model, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 10}, "choices": []any{map[string]any{"finish_reason": "tool_calls", "message": llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{tc}}}}})
	}))
	defer srv.Close()
	client, err := llm.New(srv.URL, "TEST_LLM_KEY", time.Second, 1)
	if err != nil {
		t.Fatal(err)
	}
	res := RunTurn(context.Background(), client, DefaultDeepSeekSpec(), TurnInput{Registry: experts.NewDefaultRegistry(), MaxTurns: 3})
	if res.Decision.UsedFallback || res.Decision.CashPct != 100 || res.Decision.TargetGross != 0 || calls.Load() != 3 {
		t.Fatal(res)
	}
}

func TestPreviewAndCommitShareAllocationBounds(t *testing.T) {
	reg := experts.NewDefaultRegistry()
	in := TurnInput{Registry: reg, Signals: map[string]experts.Signal{experts.IDKyleSlowMN: {Valid: true}}, Portfolio: PortfolioSummary{EquityUSD: 100, HardRiskLimits: HardRiskLimits{MaxGrossLeverage: 2.4}}}
	for _, commit := range []bool{false, true} {
		extra := ""
		if commit {
			extra = `,"thesis":"trend","risk_plan":"tight stop"`
		}
		const active = `"expert_weights":{"kyle_slow_mn":1},"cash_pct":0,"target_gross":1`
		for _, body := range []string{
			active + `,"target_gross":2`, active + `,"CASH_PCT":100`, active + `,"stop_loss_pct":null`, active + `,"stop_loss_pct":0`, active + `,"used_fallback":false`,
			`"expert_weights":{"kyle_slow_mn":0,"kyle_slow_mn":1},"cash_pct":0,"target_gross":1`,
			`"expert_weights":{"kyle_slow_mn":1},"cash_pct":0,"target_gross":0`,
			`"expert_weights":{"kyle_slow_mn":1},"target_gross":1`,
			`"expert_weights":{},"cash_pct":100,"target_gross":1`,
		} {
			if _, err := decodeAllocation("{"+body+extra+"}", in, commit); err == nil {
				t.Fatalf("commit=%v accepted %s", commit, body)
			}
		}
		d, err := decodeAllocation("{"+active+`,"stop_loss_pct":0.10`+extra+"}", in, commit)
		if err != nil || d.TargetGross != 1 || d.StopLossPct != .10 {
			t.Fatal(d, err)
		}
	}
}

func TestHistoricalToolsHideLaterResearch(t *testing.T) {
	in := TurnInput{Registry: experts.NewDefaultRegistry(), View: experts.MarketView{AsOfMS: memory.ResearchAvailableMS - 1}, Signals: map[string]experts.Signal{"x": {Warnings: []string{"future evidence"}, Rationale: "future evidence"}}}
	for _, tool := range []string{"get_expert_catalog", "get_expert_signal_detail"} {
		var call llm.ToolCall
		call.Function.Name = tool
		call.Function.Arguments = `{"expert_id":"x"}`
		out, err := executeTraderTool(t.Context(), call, in, new(bool), new(Decision))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(out)
		if err != nil || strings.Contains(string(raw), "future evidence") || strings.Contains(string(raw), "2026") || strings.Contains(string(raw), "Phase 1") {
			t.Fatalf("leaking research in %s", tool)
		}
	}
}
