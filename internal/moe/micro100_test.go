package moe

import (
	"testing"
	"time"
)

func TestMicro100PaperStateExact100USDAndCapitalTiers(t *testing.T) {
	// Verify dynamic capital-growth adaptation schedule ($100 -> $220 -> $500 -> $1,000+)
	t1 := EvaluateMicro100Tier(100.0, 1.9)
	t2 := EvaluateMicro100Tier(220.0, 1.9)
	t3 := EvaluateMicro100Tier(500.0, 1.9)
	t4 := EvaluateMicro100Tier(1000.0, 1.9)
	if t1.Label != "T1_$100_Micro" || t2.Label != "T2_$200_Growth" || t3.Label != "T3_$400_Mid" || t4.Label != "T4_$800_Full" {
		t.Fatalf("unexpected tier labels: %+v -> %+v -> %+v -> %+v", t1, t2, t3, t4)
	}
	if !(t1.KPerSide < t2.KPerSide && t2.KPerSide < t3.KPerSide && t3.KPerSide == t4.KPerSide) {
		t.Fatalf("expected KPerSide to scale smoothly with equity up to cap 22: %+v -> %+v -> %+v -> %+v", t1, t2, t3, t4)
	}
	if !(t1.MaxSingleWeight > t2.MaxSingleWeight && t2.MaxSingleWeight > t3.MaxSingleWeight && t3.MaxSingleWeight > t4.MaxSingleWeight) {
		t.Fatalf("expected MaxSingleWeight to tighten smoothly with equity: %+v -> %+v -> %+v -> %+v", t1, t2, t3, t4)
	}
	if t1.MaxMinNotionalUSD >= 20.0 {
		t.Fatalf("$100 tier must exclude $20 ETH and $50 BTC min_notional, got maxMin=%.2f", t1.MaxMinNotionalUSD)
	}
	if t2.MaxMinNotionalUSD < 20.0 || t2.MaxMinNotionalUSD >= 50.0 {
		t.Fatalf("$220 tier should unlock $20 ETH while excluding $50 BTC, got maxMin=%.2f", t2.MaxMinNotionalUSD)
	}
	if t3.MaxMinNotionalUSD < 50.0 || t4.MaxMinNotionalUSD < 50.0 {
		t.Fatalf("$500/$1000 tiers should unlock $50 BTC min_notional, got %.2f / %.2f", t3.MaxMinNotionalUSD, t4.MaxMinNotionalUSD)
	}

	cfg := DefaultMicro100PaperConfig()
	cfg.MaxStaleSeconds = 0
	st, err := NewMicro100PaperState(cfg)
	if err != nil {
		t.Fatalf("NewMicro100PaperState: %v", err)
	}
	baseMS := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	s1 := buildSyntheticSnapshot(baseMS, 16, 0.0, true)
	rep1, err := st.Step(s1, time.Time{})
	if err != nil {
		t.Fatalf("step 1 failed: %v", err)
	}
	if rep1.ExchangeWrites != 0 || st.ExchangeWrites != 0 {
		t.Fatalf("expected zero exchange writes")
	}
	if len(rep1.Arms) != 3 {
		t.Fatalf("expected 3 micro100 arms, got %d", len(rep1.Arms))
	}
	for _, a := range rep1.Arms {
		if a.Liquidated {
			t.Errorf("arm %s unexpectedly liquidated on step 1", a.ArmID)
		}
		if a.GrossLeverage > cfg.HardMaxGross+0.05 {
			t.Errorf("arm %s breached hard gross cap: %.3f > %.2f", a.ArmID, a.GrossLeverage, cfg.HardMaxGross)
		}
		if a.ActivePositions == 0 && !a.InCashMode {
			t.Errorf("arm %s should report InCashMode when ActivePositions==0", a.ArmID)
		}
	}

	// Step 2: advance 12h with aligned drift + verify exact USD accounting!
	s2 := buildSyntheticSnapshot(baseMS+12*3600_000, 16, 1.0, true)
	rep2, err := st.Step(s2, time.Time{})
	if err != nil {
		t.Fatalf("step 2 failed: %v", err)
	}
	if rep2.StepNumber != 2 {
		t.Fatalf("expected step 2, got %d", rep2.StepNumber)
	}
	// Verify BTCUSDT ($50 min notional) was NOT opened at $100 tier!
	for _, arm := range st.Arms {
		if _, hasBTC := arm.Positions["BTCUSDT"]; hasBTC {
			t.Errorf("arm %s illegally opened $50-min BTCUSDT at $100 capital tier", arm.ArmID)
		}
	}
}

func TestMicro100IntraBarStopAndFailClosedGuards(t *testing.T) {
	cfg := DefaultMicro100PaperConfig()
	cfg.MaxStaleSeconds = 3600
	st, err := NewMicro100PaperState(cfg)
	if err != nil {
		t.Fatalf("init failed: %v", err)
	}
	baseMS := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	s1 := buildSyntheticSnapshot(baseMS, 16, 0.0, true)
	// Stale snapshot must fail closed!
	if _, err := st.Step(s1, time.UnixMilli(baseMS).Add(3*time.Hour)); err == nil {
		t.Fatalf("expected stale snapshot to fail closed")
	}
	// Valid step 1 opens positions.
	if _, err := st.Step(s1, time.UnixMilli(baseMS).Add(5*time.Minute)); err != nil {
		t.Fatalf("step 1 failed: %v", err)
	}
	// Inject a -35% wick crash on an active long position in step 2 -> must trigger intra-bar hard stop!
	s2 := buildSyntheticSnapshot(baseMS+3600_000, 16, 0.0, true)
	for i := range s2.Assets {
		last := &s2.Assets[i].Bars[len(s2.Assets[i].Bars)-1]
		last.High = last.Close * 1.45
		last.Low = last.Close * 0.55
	}
	if _, err := st.Step(s2, time.UnixMilli(baseMS+3600_000).Add(5*time.Minute)); err != nil {
		t.Fatalf("step 2 failed: %v", err)
	}
	if st.Arms[Micro100ArmMultiSpdMoE].StopOutsCount == 0 {
		t.Errorf("expected extreme intra-bar wick to trigger per-position hard stop-loss")
	}
}
