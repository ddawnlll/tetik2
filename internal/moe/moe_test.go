package moe

import (
	"math"
	"testing"

	"tetik/internal/sim"
)

func makeTrendBars(n int, startClose, step int64, vol int64) []sim.Bar {
	bars := make([]sim.Bar, n)
	c := startClose
	for i := 0; i < n; i++ {
		o := c
		c = o + step
		hi := max(o, c) + vol
		lo := min(o, c) - vol
		if lo <= 0 {
			lo = 1
		}
		bars[i] = sim.Bar{
			OpenMS:   int64(i) * 3_600_000,
			CloseMS:  int64(i+1)*3_600_000 - 1,
			Open:     o,
			High:     hi,
			Low:      lo,
			Close:    c,
			VolumeE8: 100_000_000,
		}
	}
	return bars
}

func TestClassifyRegimeBullBearRangeShockAndCausality(t *testing.T) {
	cfg := DefaultRegimeConfig()

	// Insufficient history fails closed to unknown.
	if got := ClassifyRegime(makeTrendBars(100, 500_000, 100, 500), cfg); got.Regime != RegimeUnknown {
		t.Fatalf("short history = %s, want unknown", got.Regime)
	}

	// Steady uptrend -> bull_trend.
	bull := makeTrendBars(800, 400_000, 500, 300)
	if got := ClassifyRegime(bull, cfg); got.Regime != RegimeBullTrend {
		t.Fatalf("uptrend = %+v, want bull_trend", got)
	}

	// Steady downtrend -> bear_trend.
	bear := makeTrendBars(800, 900_000, -500, 300)
	if got := ClassifyRegime(bear, cfg); got.Regime != RegimeBearTrend {
		t.Fatalf("downtrend = %+v, want bear_trend", got)
	}

	// Oscillating sideways chop -> range_chop.
	chop := makeTrendBars(800, 500_000, 0, 500)
	for i := range chop {
		osc := int64(2000)
		if i%2 == 0 {
			osc = -2000
		}
		chop[i].Open = 500_000 - osc
		chop[i].Close = 500_000 + osc
		chop[i].High = 502_500
		chop[i].Low = 497_500
	}
	if got := ClassifyRegime(chop, cfg); got.Regime != RegimeRangeChop {
		t.Fatalf("chop = %+v, want range_chop", got)
	}

	// Sudden massive volatility spike -> high_vol_shock.
	shock := makeTrendBars(800, 500_000, 50, 200)
	for i := 775; i < 800; i++ {
		delta := int64(20_000)
		if i%2 == 0 {
			delta = -20_000
		}
		shock[i].Open = 500_000
		shock[i].Close = 500_000 + delta
		shock[i].High = 525_000
		shock[i].Low = 475_000
	}
	if got := ClassifyRegime(shock, cfg); got.Regime != RegimeHighVolShock {
		t.Fatalf("shock = %+v, want high_vol_shock", got)
	}
}

func TestRouterWeightsSumToOneAndRespectHardAllocationCaps(t *testing.T) {
	for _, r := range []Regime{RegimeBullTrend, RegimeBearTrend, RegimeRangeChop, RegimeHighVolShock, RegimeUnknown} {
		w := RouterWeights(r)
		var sum int64
		for _, e := range AllExperts {
			if w[e] < 50_000 {
				t.Fatalf("regime %s expert %s below diversity floor: %d", r, e, w[e])
			}
			sum += w[e]
		}
		if sum != 1_000_000 {
			t.Fatalf("regime %s weights sum = %d, want 1000000", r, sum)
		}
	}

	cfg := DefaultAllocationConfig()
	// Hard drawdown halt blocks new entries at >= 20% DD.
	dec, err := Allocate(ExpertSweepFlow, RegimeBearTrend, PortfolioState{
		EquityMicroUSDT:     800_000_000,
		PeakEquityMicroUSDT: 1_000_000_000,
		CurrentAnnVolPPM:    400_000,
	}, TradeEdgeStats{}, cfg)
	if err != nil || dec.Approved || dec.Reason != "dd_hard_halt" {
		t.Fatalf("expected dd_hard_halt, got %+v err=%v", dec, err)
	}

	// Negative in-sample Kelly rejects allocation fail-closed.
	negKelly := TradeEdgeStats{SampleSize: 100, WinRatePPM: 300_000, AvgWinRPPM: 1_500_000, AvgLossRPPM: 1_000_000}
	dec2, err := Allocate(ExpertTSMOM, RegimeBullTrend, PortfolioState{
		EquityMicroUSDT:     1_000_000_000,
		PeakEquityMicroUSDT: 1_000_000_000,
		CurrentAnnVolPPM:    250_000,
	}, negKelly, cfg)
	if err != nil || dec2.Approved || dec2.Reason != "negative_in_sample_kelly" {
		t.Fatalf("expected negative_in_sample_kelly, got %+v err=%v", dec2, err)
	}

	// Positive Kelly is STILL capped at HardMaxRiskPerTradePPM (never loosens risk limits).
	hugeKelly := TradeEdgeStats{SampleSize: 200, WinRatePPM: 700_000, AvgWinRPPM: 3_000_000, AvgLossRPPM: 1_000_000}
	dec3, err := Allocate(ExpertSweepFlow, RegimeBearTrend, PortfolioState{
		EquityMicroUSDT:     1_000_000_000,
		PeakEquityMicroUSDT: 1_000_000_000,
		CurrentAnnVolPPM:    50_000, // low vol would push volScale to 1.5x
	}, hugeKelly, cfg)
	if err != nil || !dec3.Approved || dec3.AllocatedRiskPPM > cfg.HardMaxRiskPerTradePPM {
		t.Fatalf("risk cap violated: %+v err=%v", dec3, err)
	}

	// Same-side cluster risk cap trims or denies excess correlated risk.
	dec4, err := Allocate(ExpertTSMOM, RegimeBullTrend, PortfolioState{
		EquityMicroUSDT:     1_000_000_000,
		PeakEquityMicroUSDT: 1_000_000_000,
		SameSidePositions:   2,
		SameSideRiskPPM:     cfg.HardMaxSameSideRiskPPM,
		CurrentAnnVolPPM:    250_000,
	}, TradeEdgeStats{}, cfg)
	if err != nil || dec4.Approved || dec4.Reason != "same_side_risk_cap" {
		t.Fatalf("expected same_side_risk_cap, got %+v err=%v", dec4, err)
	}

	// Invalid hard ceiling > 5% rejected fail-closed.
	badCfg := cfg
	badCfg.HardMaxRiskPerTradePPM = 100_000
	if _, err := Allocate(ExpertTSMOM, RegimeBullTrend, PortfolioState{EquityMicroUSDT: 1_000_000, PeakEquityMicroUSDT: 1_000_000}, TradeEdgeStats{}, badCfg); err == nil {
		t.Fatal("accepted hard max risk ceiling above 5%")
	}
}

func TestValidateExpertActionAndMechanicalFallback(t *testing.T) {
	ctx := PositionGuardContext{
		NowMS:        1_000_000,
		HasPosition:  true,
		Side:         1, // Long
		EntryTicks:   500_000,
		CurrentStop:  490_000,
		MarkTicks:    530_000,
		Lots:         3,
		AllowedSyms:  map[string]bool{"BTCUSDT": true, "ETHUSDT": true},
		AllowedField: map[string]bool{"regime": true, "order_flow": true},
	}

	// Valid tighten_stop_trail (locks +20k ticks profit).
	good := []byte(`{"action":"tighten_stop_trail","expert":"sweep_flow","symbol":"BTCUSDT","side":"long","bracket_policy":"atr_trail_3.0","risk_scale_pct":100,"proposed_stop_ticks":520000,"thesis":"trail profit below swing low","counter_evidence":"volatility spike","invalidation_condition":"close below 520000","evidence_field_ids":["regime","order_flow"],"expires_at_ms":2000000,"hypothesis":null}`)
	if a, err := ValidateExpertAction(good, ctx); err != nil || a.Action != ActionTightenStopTrail {
		t.Fatalf("valid tighten rejected: %+v err=%v", a, err)
	}

	// Widening stop MUST fail closed.
	widen := []byte(`{"action":"tighten_stop_trail","expert":"sweep_flow","symbol":"BTCUSDT","side":"long","bracket_policy":"atr_trail_3.0","risk_scale_pct":100,"proposed_stop_ticks":480000,"thesis":"give room","counter_evidence":"none","invalidation_condition":"break low","evidence_field_ids":["regime"],"expires_at_ms":2000000,"hypothesis":null}`)
	if _, err := ValidateExpertAction(widen, ctx); err == nil {
		t.Fatal("stop widening was accepted")
	}

	// Risk amplification > 100% MUST fail closed.
	amp := []byte(`{"action":"hold","expert":"sweep_flow","symbol":"BTCUSDT","side":"long","bracket_policy":"fixed_3r","risk_scale_pct":150,"proposed_stop_ticks":null,"thesis":"high conviction","counter_evidence":"none","invalidation_condition":"break","evidence_field_ids":["regime"],"expires_at_ms":2000000,"hypothesis":null}`)
	if _, err := ValidateExpertAction(amp, ctx); err == nil {
		t.Fatal("risk_scale_pct > 100 was accepted")
	}

	// Scale-out partial with < 3 lots MUST fail closed.
	smallCtx := ctx
	smallCtx.Lots = 1
	part := []byte(`{"action":"scale_out_partial","expert":"sweep_flow","symbol":"BTCUSDT","side":"long","bracket_policy":"partial_3r_ema","risk_scale_pct":100,"proposed_stop_ticks":null,"thesis":"bank third","counter_evidence":"trend strong","invalidation_condition":"stop","evidence_field_ids":["order_flow"],"expires_at_ms":2000000,"hypothesis":null}`)
	if _, err := ValidateExpertAction(part, smallCtx); err == nil {
		t.Fatal("scale_out_partial with 1 lot was accepted")
	}

	// Unknown field (attempting to smuggle leverage) MUST fail closed.
	smuggle := []byte(`{"action":"hold","expert":"sweep_flow","symbol":"BTCUSDT","side":"long","bracket_policy":"fixed_3r","risk_scale_pct":100,"proposed_stop_ticks":null,"thesis":"t","counter_evidence":"c","invalidation_condition":"i","evidence_field_ids":["regime"],"expires_at_ms":2000000,"hypothesis":null,"leverage":20}`)
	if _, err := ValidateExpertAction(smuggle, ctx); err == nil {
		t.Fatal("unknown leverage field was accepted")
	}

	// Invalid output falls back safely to mechanical bracket (`hold` when in position, `wait` when flat).
	fb, used := ResolveOrFallback([]byte(`{broken`), nil, ctx)
	if !used || fb.Action != ActionHold || fb.ExpiresAtMS != math.MaxInt64 {
		t.Fatalf("unexpected open-position fallback: %+v used=%v", fb, used)
	}
	flatCtx := ctx
	flatCtx.HasPosition = false
	fbFlat, usedFlat := ResolveOrFallback(nil, nil, flatCtx)
	if !usedFlat || fbFlat.Action != ActionWait {
		t.Fatalf("unexpected flat fallback: %+v used=%v", fbFlat, usedFlat)
	}
}

func TestSimulatePortfolioMoECompoundingAndCaps(t *testing.T) {
	cfg := DefaultAllocationConfig()
	sigs := []CandidateSignal{
		{ID: "1", Symbol: "BTCUSDT", Expert: ExpertSweepFlow, Regime: RegimeBearTrend, Side: -1, EntryMS: 1000, ExitMS: 2000, AnnVolPPM: 400_000, NetRPPM: 2_000_000, MonthKey: "2026-01"},
		{ID: "2", Symbol: "ETHUSDT", Expert: ExpertTSMOM, Regime: RegimeBullTrend, Side: 1, EntryMS: 3000, ExitMS: 4000, AnnVolPPM: 250_000, NetRPPM: -1_000_000, MonthKey: "2026-01"},
		{ID: "3", Symbol: "SOLUSDT", Expert: ExpertVolExpansion, Regime: RegimeBullTrend, Side: 1, EntryMS: 5000, ExitMS: 6000, AnnVolPPM: 250_000, NetRPPM: 3_000_000, MonthKey: "2026-02"},
	}
	rep, err := SimulatePortfolio(sigs, 1_000_000_000, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if rep.TradesTaken != 3 || rep.Months != 2 || rep.FinalEquityMicro <= rep.InitialEquityMicro {
		t.Fatalf("unexpected MoE portfolio report: %+v", rep)
	}
	if rep.WinRatePPM != 666_666 || rep.MaxDrawdownPPM <= 0 {
		t.Fatalf("unexpected winrate/dd: %+v", rep)
	}
}
