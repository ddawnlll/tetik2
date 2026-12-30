package moe

import (
	"math"
	"testing"
)

func makeFlowHistory(n int, dailyQV, takerShare float64, withSpot bool) []HourlyFlowBar {
	bars := make([]HourlyFlowBar, n)
	hqv := dailyQV / 24.0
	for i := 0; i < n; i++ {
		b := HourlyFlowBar{
			OpenMS:      int64(i+1) * 3_600_000,
			Close:       100.0 + float64(i)*0.01,
			QuoteVol:    hqv,
			TakerBuyQV:  hqv * takerShare,
			HasTakerBuy: true,
		}
		if withSpot {
			b.HasSpot = true
			b.SpotQV = hqv * 0.4
			b.SpotTakerQV = b.SpotQV * takerShare
		}
		bars[i] = b
	}
	return bars
}

func TestComputeKyleFlowWeightsNeutralityCapsAndFailClosed(t *testing.T) {
	// Construct 14 liquid crypto assets with varied taker-buy shares & heterogeneous BTC betas,
	// plus 2 non-crypto ADR-0016 contracts that MUST be excluded.
	assets := make([]AssetFlowSnapshot, 0, 16)
	for i := 0; i < 14; i++ {
		share := 0.40 + float64(i)*0.015 // 0.40 .. 0.595
		beta := 0.70 + float64(i%5)*0.35 // 0.70 .. 2.10
		assets = append(assets, AssetFlowSnapshot{
			Symbol:        string(rune('A'+i)) + "USDT",
			Bars:          makeFlowHistory(730, 15_000_000+float64(i)*1_000_000, share, true),
			TrailingBeta:  beta,
			TrailingVol7d: 0.60 + float64(i%3)*0.20,
		})
	}
	// Non-crypto contracts MUST be filtered out cleanly per ADR 0016.
	assets = append(assets,
		AssetFlowSnapshot{Symbol: "SOXLUSDT", Bars: makeFlowHistory(730, 500_000_000, 0.90, false), TrailingBeta: 1.0, TrailingVol7d: 0.50},
		AssetFlowSnapshot{Symbol: "KORUUSDT", Bars: makeFlowHistory(730, 500_000_000, 0.10, false), TrailingBeta: 1.0, TrailingVol7d: 0.50},
	)

	cfg := DefaultKyleFlowConfig()
	res, err := ComputeKyleFlowWeights(assets, nil, cfg)
	if err != nil {
		t.Fatalf("ComputeKyleFlowWeights failed: %v", err)
	}
	if res.ActiveSymbols != 14 {
		t.Fatalf("ActiveSymbols = %d, want 14 (non-crypto excluded)", res.ActiveSymbols)
	}
	if _, hasNonCrypto := res.WeightsPPM["SOXLUSDT"]; hasNonCrypto {
		t.Fatal("non-crypto SOXLUSDT leaked into weights")
	}
	if res.GrossPPM <= 0 || res.GrossPPM > cfg.HardMaxGrossPPM {
		t.Fatalf("GrossPPM = %d out of bounds (0, %d]", res.GrossPPM, cfg.HardMaxGrossPPM)
	}
	// Iterative Gram-Schmidt projection must keep net dollar & net BTC beta near zero.
	if math.Abs(float64(res.NetDollarPPM)) > 50_000 {
		t.Fatalf("NetDollarPPM = %d, expected near dollar-neutral", res.NetDollarPPM)
	}
	if math.Abs(float64(res.NetBetaPPM)) > 80_000 {
		t.Fatalf("NetBetaPPM = %d, expected near beta-neutral", res.NetBetaPPM)
	}
	for sym, w := range res.WeightsPPM {
		if abs64(w) > cfg.MaxSingleWeightPPM+5 {
			t.Fatalf("symbol %s weight %d exceeds single-name cap %d", sym, w, cfg.MaxSingleWeightPPM)
		}
	}

	// Fail closed when real taker buy volume is missing across assets.
	noTaker := make([]AssetFlowSnapshot, len(assets))
	copy(noTaker, assets)
	for i := range noTaker {
		cp := make([]HourlyFlowBar, len(noTaker[i].Bars))
		copy(cp, noTaker[i].Bars)
		cp[len(cp)-1].HasTakerBuy = false
		noTaker[i].Bars = cp
	}
	if _, err := ComputeKyleFlowWeights(noTaker, nil, cfg); err == nil {
		t.Fatal("expected fail-closed error when real taker buy volume is missing")
	}

	// Fail closed when hard gross ceiling > 3.0x is requested.
	badCfg := cfg
	badCfg.HardMaxGrossPPM = 4_000_000
	if _, err := ComputeKyleFlowWeights(assets, nil, badCfg); err == nil {
		t.Fatal("expected error for HardMaxGrossPPM > 3.0x")
	}
}

func TestAllocateRiskParityMoECapsAndDDThrottle(t *testing.T) {
	sleeves := []RiskParitySleeve{
		{ID: "carry_2tier", RealizedVolPPM: 25_000, BaseGrossPPM: 3_000_000, FixedBudgetPPM: 300_000},
		{ID: "kyle_flow_mn", RealizedVolPPM: 180_000, BaseGrossPPM: 2_000_000, FixedBudgetPPM: 500_000},
		{ID: "broad_trend", RealizedVolPPM: 220_000, BaseGrossPPM: 2_000_000, FixedBudgetPPM: 200_000},
	}

	// 1. Inverse-vol causal ERC mode strictly obeys HardMaxTotalGrossPPM <= 2.5x.
	cfgPerp := DefaultPerpOnlyMoEConfig()
	alloc, err := AllocateRiskParityMoE(sleeves[1:], 100_000, 1_000_000_000, 1_000_000_000, cfgPerp)
	if err != nil || !alloc.Approved {
		t.Fatalf("unexpected ERC rejection: %+v err=%v", alloc, err)
	}
	if alloc.ExpectedGrossPPM > cfgPerp.HardMaxTotalGrossPPM {
		t.Fatalf("ExpectedGrossPPM=%d exceeded hard cap %d", alloc.ExpectedGrossPPM, cfgPerp.HardMaxTotalGrossPPM)
	}

	// 2. Unified fixed-budget mode strictly obeys 3.0x cap & throttles at 12% drawdown.
	cfgUni := DefaultUnifiedGrowthMoEConfig()
	allocDD, err := AllocateRiskParityMoE(sleeves, 150_000, 870_000_000, 1_000_000_000, cfgUni)
	if err != nil || !allocDD.Approved || allocDD.DDThrottlePPM != 550_000 {
		t.Fatalf("expected 0.55x DD throttle at 13%% DD, got %+v err=%v", allocDD, err)
	}
	if allocDD.ExpectedGrossPPM > cfgUni.HardMaxTotalGrossPPM {
		t.Fatalf("ExpectedGrossPPM=%d exceeded hard cap %d", allocDD.ExpectedGrossPPM, cfgUni.HardMaxTotalGrossPPM)
	}

	// 3. Hard drawdown halt at >= 20% DD fails closed.
	halted, err := AllocateRiskParityMoE(sleeves, 150_000, 790_000_000, 1_000_000_000, cfgUni)
	if err != nil || halted.Approved || halted.Reason != "dd_hard_halt" {
		t.Fatalf("expected dd_hard_halt at 21%% DD, got %+v err=%v", halted, err)
	}

	// 4. Rejects leverage ceiling above 3.0x fail-closed.
	badCfg := cfgUni
	badCfg.HardMaxTotalGrossPPM = 5_000_000
	if _, err := AllocateRiskParityMoE(sleeves, 150_000, 1_000_000_000, 1_000_000_000, badCfg); err == nil {
		t.Fatal("accepted HardMaxTotalGrossPPM > 3.0x")
	}
}

func TestSelectCashCarryLegsHysteresisAndBounds(t *testing.T) {
	cands := []CarryCandidate{
		{Symbol: "SOLUSDT", AnnFunding7d: 0.35, AnnFunding3d: 0.30, Prem24h: 0.0005, HasSpot: true, SpotDailyQV: 50_000_000, IsMajor: true},
		{Symbol: "BTCUSDT", AnnFunding7d: 0.12, AnnFunding3d: 0.10, Prem24h: 0.0002, HasSpot: true, SpotDailyQV: 500_000_000, IsMajor: true},
		// Already held with modest 5% funding -> retained by hysteresis!
		{Symbol: "ETHUSDT", AnnFunding7d: 0.06, AnnFunding3d: 0.04, Prem24h: 0.0001, HasSpot: true, SpotDailyQV: 300_000_000, IsMajor: true, CurrentlyHeld: true},
		// Missing spot market -> MUST be excluded fail-closed!
		{Symbol: "PERPONLYUSDT", AnnFunding7d: 0.80, AnnFunding3d: 0.80, Prem24h: 0.001, HasSpot: false, SpotDailyQV: 0},
		// Non-crypto -> MUST be excluded!
		{Symbol: "XAUUSDT", AnnFunding7d: 0.50, AnnFunding3d: 0.50, Prem24h: 0.001, HasSpot: true, SpotDailyQV: 50_000_000},
	}
	legs, err := SelectCashCarryLegs(cands, 2_000_000)
	if err != nil {
		t.Fatalf("SelectCashCarryLegs failed: %v", err)
	}
	if legs["SOLUSDT"] <= 0 || legs["ETHUSDT"] <= 0 {
		t.Fatalf("expected SOLUSDT (Tier1) and ETHUSDT (hysteresis) selected, got %+v", legs)
	}
	if _, ok := legs["PERPONLYUSDT"]; ok {
		t.Fatal("selected contract without spot market")
	}
	if _, ok := legs["XAUUSDT"]; ok {
		t.Fatal("selected excluded commodity contract")
	}
	var sumLegs int64
	for _, w := range legs {
		sumLegs += w
	}
	if sumLegs*2 > 2_000_000 {
		t.Fatalf("total dual-leg gross %d exceeded 2_000_000", sumLegs*2)
	}
}
