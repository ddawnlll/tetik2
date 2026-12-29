package arena

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"tetik/internal/experts"
	"tetik/internal/llm"
	"tetik/internal/memory"
	"tetik/internal/moe"
)

func TestArenaDeterministicAndDualLLMAccounting(t *testing.T) {
	ctx := context.Background()
	mem, err := memory.Open(ctx, filepath.Join(t.TempDir(), "mem.sqlite"))
	if err != nil {
		t.Fatalf("memory.Open: %v", err)
	}
	defer mem.Close()

	cfg := DefaultConfig()
	cfg.UseLLM = false
	ar := New(cfg, mem, nil)
	if ar.ExchangeWrites != 0 || len(ar.ArmOrder()) != 5 {
		t.Fatalf("unexpected arena init: writes=%d arms=%v", ar.ExchangeWrites, ar.ArmOrder())
	}

	syms := []string{
		"BTCUSDT", "ETHUSDT", "SOLUSDT", "BNBUSDT", "XRPUSDT",
		"DOGEUSDT", "ADAUSDT", "AVAXUSDT", "LINKUSDT", "SUIUSDT",
		"APTUSDT", "ARBUSDT", "OPUSDT", "NEARUSDT",
	}
	baseMS := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	buildView := func(ms int64, regime string, bump float64) (experts.MarketView, map[string]float64, map[string]float64, map[string]float64) {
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
			if sym == "BTCUSDT" {
				bp = 65000
			} else if sym == "ETHUSDT" {
				bp = 3200
			}
			bars := make([]moe.HourlyFlowBar, 730)
			for i := 0; i < 730; i++ {
				px := bp * (1.0 + dir*0.15*float64(i)/730.0) * (1.0 + dir*bump)
				qv := 5_000_000.0
				tb := qv * (0.50 + dir*0.07)
				bars[i] = moe.HourlyFlowBar{
					OpenMS: start + int64(i)*3600_000, Open: px, High: px * 1.01, Low: px * 0.99, Close: px,
					QuoteVol: qv, TakerBuyQV: tb, HasTakerBuy: true, FundingRate: 0.0001,
				}
			}
			lastPx := bars[len(bars)-1].Close
			assets = append(assets, moe.AssetFlowSnapshot{Symbol: sym, Bars: bars, TrailingBeta: 1.0, TrailingVol7d: 0.45})
			pxs[sym] = lastPx
			his[sym] = lastPx * 1.01
			los[sym] = lastPx * 0.99
			for _, b := range bars[len(bars)-cfg.StepHours:] {
				his[sym] = max(his[sym], b.High)
				los[sym] = min(los[sym], b.Low)
			}
			betas[sym] = 1.0
			vols[sym] = 0.45
			adv[sym] = 5_000_000.0
			fundL[sym] = 0.0001
			fundD[sym] = 0.0002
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

	v1, h1, l1, f1 := buildView(baseMS, "range_chop", 0.0)
	t.Run("paper intent failure prevents the first model call", func(t *testing.T) {
		liveCfg := cfg
		liveCfg.UseLLM = true
		liveCfg.EnableDeepSeek = true
		model := New(liveCfg, mem, &llm.Client{})
		failure := errors.New("intent write failed")
		err := model.Advance(ctx, v1, h1, l1, f1, false, func() error { return failure })
		if !errors.Is(err, failure) || model.Arms[ArmDeepSeekAI].WakeEvents != 0 {
			t.Fatalf("expected failed intent, got %v", err)
		}
	})
	t.Run("wake cap closes the last episode and remains flat", func(t *testing.T) {
		limited := cfg
		limited.UseLLM = true
		limited.EnableDeepSeek = true
		limited.EnableMuse = false
		limited.EnableCouncil = false
		limited.MaxLLMWakesPerArm = 1
		model := New(limited, mem, &llm.Client{})
		arm := model.Arms[ArmDeepSeekAI]
		model.LastAsOfMS = baseMS - 24*3600000
		arm.LastWakeMS = model.LastAsOfMS
		arm.NextWakeMS = baseMS
		arm.WakeEvents = 1
		arm.OpenEpisodeID, err = mem.RecordEpisode(ctx, memory.Episode{TraderID: arm.ArmID, DecisionMS: arm.LastWakeMS, Regime: v1.BTCRegime, EquityBefore: 100})
		if err != nil {
			t.Fatal(err)
		}
		if err := model.Step(ctx, v1, h1, l1, f1, nil); err != nil {
			t.Fatal(err)
		}
		if !arm.BudgetExhausted || arm.NextWakeMS != 0 || arm.OpenEpisodeID != 0 || len(arm.Positions) != 0 || arm.LLMFallbacks != 0 || arm.decisionState() != "wake_budget_exhausted" {
			t.Fatal("incorrect budget status")
		}
		if _, err := model.ReviewRegimes(ctx, mem); err != nil {
			t.Fatal(err)
		}
		if err := model.ValidateCheckpoint(limited, baseMS); err != nil {
			t.Fatal(err)
		}
		outcomes, err := mem.RecentOutcomes(ctx, arm.ArmID, baseMS, v1.BTCRegime)
		if err != nil || len(outcomes) != 1 {
			t.Fatal("missing terminal outcome", err)
		}
	})
	if err := ar.Step(ctx, v1, h1, l1, f1, nil); err != nil {
		t.Fatalf("step 1: %v", err)
	}
	v2, h2, l2, f2 := buildView(baseMS+24*3600_000, "bull_trend", 0.02)
	if err := ar.Step(ctx, v2, h2, l2, f2, nil); err != nil {
		t.Fatalf("step 2: %v", err)
	}
	if err := ar.ValidateCheckpoint(cfg, v2.AsOfMS); err != nil {
		t.Fatal(err)
	}
	snap := ar.Audit[ArmDynamicMath]
	modified := snap
	modified.Cash.Closing++
	ar.Audit[ArmDynamicMath] = modified
	if err := ar.ValidateCheckpoint(cfg, v2.AsOfMS); err == nil {
		t.Fatal("invalid settlement recovered")
	}
	ar.Audit[ArmDynamicMath] = snap
	arm := ar.Arms[ArmDynamicMath]
	saved := arm.DayOpenEquityUSD
	arm.DayOpenEquityUSD = arm.EquityUSD * 2
	if err := ar.ValidateCheckpoint(cfg, v2.AsOfMS); err == nil {
		t.Fatal("unlatched daily loss recovered")
	}
	arm.DayOpenEquityUSD = saved
	sums := ar.Summaries()
	if len(sums) != 5 {
		t.Fatalf("expected 5 summaries, got %d", len(sums))
	}
	for _, s := range sums {
		if s.RealLLMUsed {
			t.Errorf("deterministic run must report RealLLMUsed=false for %s", s.ArmID)
		}
		if s.EndNetUSD <= 0 {
			t.Errorf("invalid end equity for %s: %f", s.ArmID, s.EndNetUSD)
		}
	}
}

func TestRegimeShiftSurvivesCooldownAndRestart(t *testing.T) {
	ctx := t.Context()
	db, err := memory.Open(ctx, filepath.Join(t.TempDir(), "episodes.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg := DefaultConfig()
	cfg.UseLLM = true
	ar := New(cfg, db, nil)
	arm := ar.Arms[ArmDeepSeekAI]
	const h = 3600000
	arm.LastWakeMS, arm.NextWakeMS, arm.WakeEvents = h, 25*h, 1
	arm.OpenEpisodeID, err = db.RecordEpisode(ctx, memory.Episode{TraderID: arm.ArmID, Regime: "range_chop", DecisionMS: h, EquityBefore: 100})
	if err != nil {
		t.Fatal(err)
	}
	ar.LastAsOfMS = 12 * h
	ar.LastRegime = "bull_trend"
	arm.LastRegime = "bull_trend"
	raw, err := json.Marshal(ar)
	if err != nil {
		t.Fatal(err)
	}
	var recovered Arena
	if err := json.Unmarshal(raw, &recovered); err != nil {
		t.Fatal(err)
	}
	reviewed, err := recovered.ReviewRegimes(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	arm = recovered.Arms[ArmDeepSeekAI]
	changed := reviewed[arm.ArmID] != "bull_trend"
	if recovered.evaluateWakeTrigger(arm, 12*h, changed) != "" || recovered.evaluateWakeTrigger(arm, 13*h, changed) != "regime_shift" {
		t.Fatal("lost delayed review", reviewed)
	}
	arm.OpenEpisodeID++
	if _, err := recovered.ReviewRegimes(ctx, db); err == nil {
		t.Fatal("accepted invalid episode link")
	}
}
