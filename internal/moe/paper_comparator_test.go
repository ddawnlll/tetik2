package moe

import (
	"math"
	"testing"
	"time"
)

func buildSyntheticSnapshot(asOfMS int64, nAssets int, priceShift float64, withFunding bool) MultiSymbolSnapshot {
	const barsN = 725
	hourMS := int64(3600_000)
	startMS := asOfMS - int64(barsN-1)*hourMS

	syms := []string{
		"BTCUSDT", "ETHUSDT", "SOLUSDT", "BNBUSDT", "XRPUSDT",
		"DOGEUSDT", "ADAUSDT", "AVAXUSDT", "LINKUSDT", "SUIUSDT",
		"APTUSDT", "ARBUSDT", "OPUSDT", "NEARUSDT", "INJUSDT",
		"TIAUSDT",
	}
	if nAssets < len(syms) {
		syms = syms[:nAssets]
	}

	assets := make([]AssetFlowSnapshot, 0, len(syms))
	futF := make(map[string]ExchangeSymbolFilter, len(syms))
	spotF := make(map[string]ExchangeSymbolFilter, len(syms))

	for idx, sym := range syms {
		bars := make([]HourlyFlowBar, barsN)
		basePx := 10.0 + float64(idx)*5.0
		if sym == "BTCUSDT" {
			basePx = 60000.0
		} else if sym == "ETHUSDT" {
			basePx = 3000.0
		}
		// Give upper half persistent positive taker flow + uptrend, lower half negative flow + downtrend.
		dir := 1.0
		if idx%2 == 1 {
			dir = -1.0
		}
		if idx == 0 {
			dir = 0.2
		}
		for i := 0; i < barsN; i++ {
			tFrac := float64(i) / float64(barsN)
			px := basePx * (1.0 + dir*0.18*tFrac + priceShift*dir*0.02)
			qv := 1_500_000.0 + float64(idx)*100_000.0
			buyRatio := 0.50 + dir*0.07
			fr := 0.0
			if withFunding && i%8 == 0 {
				fr = 0.0003 // ~33% ann positive funding for carry eligibility
			}
			bars[i] = HourlyFlowBar{
				OpenMS:      startMS + int64(i)*hourMS,
				Close:       px,
				QuoteVol:    qv,
				TakerBuyQV:  qv * buyRatio,
				HasTakerBuy: true,
				SpotQV:      qv * 0.6,
				SpotTakerQV: qv * 0.6 * buyRatio,
				HasSpot:     true,
				FundingRate: fr,
				PremClose:   0.0004,
				HasPrem:     true,
			}
		}
		assets = append(assets, AssetFlowSnapshot{
			Symbol:        sym,
			Bars:          bars,
			TrailingBeta:  0.8 + 0.08*float64(idx%5),
			TrailingVol7d: 0.55 + 0.05*float64(idx%4),
		})
		minNot := 5.0
		if sym == "BTCUSDT" {
			minNot = 50.0
		} else if sym == "ETHUSDT" {
			minNot = 20.0
		}
		futF[sym] = ExchangeSymbolFilter{MinNotionalUSD: minNot, MinQty: 0.001, StepSize: 0.001}
		spotF[sym] = ExchangeSymbolFilter{MinNotionalUSD: minNot, MinQty: 0.001, StepSize: 0.001}
	}
	return MultiSymbolSnapshot{
		AsOfMS:         asOfMS,
		Assets:         assets,
		FuturesFilters: futF,
		SpotFilters:    spotF,
	}
}

func TestPaperComparatorThreeArmsSideBySide(t *testing.T) {
	cfg := DefaultPaperComparatorConfig()
	cfg.InitialCapitalUSD = 1000.0
	cfg.QuantizeOrders = true
	cfg.MaxStaleSeconds = 0 // offline deterministic test

	st, err := NewPaperComparatorState(cfg)
	if err != nil {
		t.Fatalf("NewPaperComparatorState failed: %v", err)
	}
	baseMS := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	s1 := buildSyntheticSnapshot(baseMS, 16, 0.0, true)
	rep1, err := st.Step(s1, time.Time{})
	if err != nil {
		t.Fatalf("step 1 failed: %v", err)
	}
	if rep1.ExchangeWrites != 0 || st.ExchangeWrites != 0 {
		t.Fatalf("expected zero exchange writes, got %d", rep1.ExchangeWrites)
	}
	if len(rep1.Arms) != 3 {
		t.Fatalf("expected 3 arms, got %d", len(rep1.Arms))
	}
	for _, a := range rep1.Arms {
		arm := st.Arms[a.ArmID]
		if arm.GrossLeverage <= 0.1 {
			t.Errorf("arm %s unexpectedly flat: gross=%.4f", a.ArmID, arm.GrossLeverage)
		}
		if arm.GrossLeverage > arm.HardMaxGross+0.02 {
			t.Errorf("arm %s breached HardMaxGross: %.4f > %.2f", a.ArmID, arm.GrossLeverage, arm.HardMaxGross)
		}
	}
	if st.Arms[ArmUnifiedGrowthMoE].ActiveSpotCount == 0 {
		t.Errorf("expected unified_growth_moe to open delta-neutral spot carry legs under high funding")
	}
	if st.Arms[ArmPerpOnlyMoE].ActiveSpotCount != 0 || st.Arms[ArmKyleStandalone].ActiveSpotCount != 0 {
		t.Errorf("perp-only arms must never open spot positions")
	}
	// Standalone Kyle must stay near zero BTC beta!
	if math.Abs(st.Arms[ArmKyleStandalone].NetBTCBeta) > 0.15 {
		t.Errorf("kyle_standalone beta leak: %.4f", st.Arms[ArmKyleStandalone].NetBTCBeta)
	}

	// Step 2: advance 8h with favorable drift in signal direction + funding settlement!
	s2 := buildSyntheticSnapshot(baseMS+8*3600_000, 16, 1.0, true)
	rep2, err := st.Step(s2, time.Time{})
	if err != nil {
		t.Fatalf("step 2 failed: %v", err)
	}
	if rep2.StepNumber != 2 {
		t.Fatalf("expected step 2, got %d", rep2.StepNumber)
	}
	if st.Arms[ArmKyleStandalone].EquityUSD <= 1000.0 {
		t.Errorf("expected positive PnL on step 2 aligned move, got %.2f", st.Arms[ArmKyleStandalone].EquityUSD)
	}
	if st.Arms[ArmUnifiedGrowthMoE].TotalFundingUSD <= 0 {
		t.Errorf("expected positive funding capture on unified_growth_moe, got %.4f", st.Arms[ArmUnifiedGrowthMoE].TotalFundingUSD)
	}
}

func TestPaperComparatorSmallCapitalQuantizationRejects(t *testing.T) {
	cfg := DefaultPaperComparatorConfig()
	cfg.InitialCapitalUSD = 20.0
	cfg.QuantizeOrders = true
	cfg.MaxStaleSeconds = 0

	st, err := NewPaperComparatorState(cfg)
	if err != nil {
		t.Fatalf("init failed: %v", err)
	}
	baseMS := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	s1 := buildSyntheticSnapshot(baseMS, 16, 0.0, true)
	if _, err := st.Step(s1, time.Time{}); err != nil {
		t.Fatalf("step failed: %v", err)
	}
	// At $20 capital with 16 symbols, $5-$50 MIN_NOTIONAL must reject tiny allocations!
	if st.Arms[ArmKyleStandalone].MinNotionalRejects+st.Arms[ArmKyleStandalone].LotStepRejects == 0 {
		t.Errorf("expected $20 account to record real MIN_NOTIONAL/LOT_SIZE rejections")
	}
}

func TestPaperComparatorFailClosedGuards(t *testing.T) {
	cfg := DefaultPaperComparatorConfig()
	cfg.MaxStaleSeconds = 3600
	st, err := NewPaperComparatorState(cfg)
	if err != nil {
		t.Fatalf("init failed: %v", err)
	}
	baseMS := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	snap := buildSyntheticSnapshot(baseMS, 16, 0.0, true)

	// 1. Stale snapshot must fail closed.
	if _, err := st.Step(snap, time.UnixMilli(baseMS).Add(3*time.Hour)); err == nil {
		t.Fatalf("expected stale snapshot to fail closed")
	}
	// 2. Valid step succeeds.
	if _, err := st.Step(snap, time.UnixMilli(baseMS).Add(5*time.Minute)); err != nil {
		t.Fatalf("valid step failed: %v", err)
	}
	// 3. Duplicate / non-monotonic timestamp must fail closed.
	if _, err := st.Step(snap, time.UnixMilli(baseMS).Add(10*time.Minute)); err == nil {
		t.Fatalf("expected duplicate timestamp to fail closed")
	}
	// 4. Missing BTCUSDT must fail closed.
	noBTC := buildSyntheticSnapshot(baseMS+3600_000, 16, 0.0, true)
	noBTC.Assets = noBTC.Assets[1:]
	if _, err := st.Step(noBTC, time.UnixMilli(baseMS+3600_000).Add(5*time.Minute)); err == nil {
		t.Fatalf("expected missing BTCUSDT to fail closed")
	}
	// 5. Missing taker buy volume must fail closed.
	noTaker := buildSyntheticSnapshot(baseMS+3600_000, 16, 0.0, true)
	for i := range noTaker.Assets {
		for j := range noTaker.Assets[i].Bars {
			noTaker.Assets[i].Bars[j].HasTakerBuy = false
		}
	}
	if _, err := st.Step(noTaker, time.UnixMilli(baseMS+3600_000).Add(5*time.Minute)); err == nil {
		t.Fatalf("expected missing taker buy volume to fail closed")
	}
}
