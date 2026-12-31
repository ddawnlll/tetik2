package experts

import (
	"testing"
	"time"

	"tetik/internal/moe"
)

func buildTestMarketView(asOfMS int64, regime string, equity float64, driftSign float64) MarketView {
	syms := []string{
		"BTCUSDT", "ETHUSDT", "SOLUSDT", "BNBUSDT", "XRPUSDT",
		"DOGEUSDT", "ADAUSDT", "AVAXUSDT", "LINKUSDT", "SUIUSDT",
		"APTUSDT", "ARBUSDT", "OPUSDT", "NEARUSDT",
	}
	assets := make([]moe.AssetFlowSnapshot, 0, len(syms))
	prices := make(map[string]float64, len(syms))
	betas := make(map[string]float64, len(syms))
	vols := make(map[string]float64, len(syms))
	adv := make(map[string]float64, len(syms))
	fund := make(map[string]float64, len(syms))
	flts := make(map[string]moe.ExchangeSymbolFilter, len(syms))

	start := asOfMS - 730*3600_000
	for idx, sym := range syms {
		dir := 1.0
		if idx%2 == 1 {
			dir = -1.0
		}
		dir *= driftSign
		basePx := 20.0 + float64(idx)*3.0
		if sym == "BTCUSDT" {
			basePx = 65000
		} else if sym == "ETHUSDT" {
			basePx = 3200
		}
		bars := make([]moe.HourlyFlowBar, 730)
		for i := 0; i < 730; i++ {
			px := basePx * (1.0 + dir*0.18*float64(i)/730.0)
			qv := 5_000_000.0 + float64(idx)*100_000.0
			tbqv := qv * (0.50 + dir*0.08)
			fr := 0.0001
			if i%8 == 0 && idx%2 == 0 {
				fr = 0.0005
			}
			bars[i] = moe.HourlyFlowBar{
				OpenMS:      start + int64(i)*3600_000,
				Open:        px,
				High:        px * 1.005,
				Low:         px * 0.995,
				Close:       px,
				QuoteVol:    qv,
				TakerBuyQV:  tbqv,
				HasTakerBuy: true,
				FundingRate: fr,
				SpotQV:      qv * 0.5,
				SpotTakerQV: tbqv * 0.5,
				HasSpot:     true,
			}
		}
		lastPx := bars[len(bars)-1].Close
		assets = append(assets, moe.AssetFlowSnapshot{
			Symbol:        sym,
			Bars:          bars,
			TrailingBeta:  1.0 + 0.05*float64(idx%4),
			TrailingVol7d: 0.45 + 0.05*float64(idx%5),
		})
		prices[sym] = lastPx
		betas[sym] = 1.0 + 0.05*float64(idx%4)
		vols[sym] = 0.45 + 0.05*float64(idx%5)
		adv[sym] = 5_000_000.0 + float64(idx)*100_000.0
		fund[sym] = 0.0003
		mn := 5.0
		if sym == "BTCUSDT" {
			mn = 50.0
		} else if sym == "ETHUSDT" {
			mn = 20.0
		}
		flts[sym] = moe.ExchangeSymbolFilter{MinNotionalUSD: mn, MinQty: 0.001, StepSize: 0.001}
	}
	return MarketView{
		AsOfMS:         asOfMS,
		BTCRegime:      regime,
		EquityUSD:      equity,
		Assets:         assets,
		Prices:         prices,
		Betas:          betas,
		Vols7d:         vols,
		ADV30:          adv,
		FundingLast:    fund,
		FuturesFilters: flts,
	}
}

func TestRegistryDefaultExpertsAndDynamicMathMoE(t *testing.T) {
	reg := NewDefaultRegistry()
	cat := reg.Catalog()
	if len(cat) != 9 {
		t.Fatalf("expected 9 registered experts, got %d", len(cat))
	}
	baseMS := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	v1 := buildTestMarketView(baseMS, "range_chop", 100.0, 1.0)
	sigs := reg.UpdateShadowAndSignals(v1, nil, 0.0010, 365.0)
	if len(sigs) != 9 {
		t.Fatalf("expected 9 signals, got %d", len(sigs))
	}
	// Verify falsified control and sub-capital experts are excluded from DynamicMathMoE at $100!
	mw := reg.DynamicMathMoEWeights(100.0, "range_chop", sigs)
	if mw[IDRangeMeanRevert] != 0 {
		t.Errorf("falsified expert must receive 0 auto weight, got %f", mw[IDRangeMeanRevert])
	}
	if mw[IDKyleFast72h] != 0 {
		t.Errorf("fast 72h expert must not auto-allocate below $400, got %f", mw[IDKyleFast72h])
	}
	if mw[IDCashCarry2T] != 0 {
		t.Errorf("cash_carry_2t must not auto-allocate below $500, got %f", mw[IDCashCarry2T])
	}
	if mw[IDKyleSlowMN] <= 0 {
		t.Errorf("kyle_slow_mn must receive positive dynamic weight, got %f", mw[IDKyleSlowMN])
	}
	// Advance prices in step 2 aligned with step 1 drift -> kyle_slow_mn shadow equity should rise!
	v2 := buildTestMarketView(baseMS+24*3600_000, "bull_trend", 100.0, 1.0)
	for sym, px := range v2.Prices {
		v2.Prices[sym] = px * 1.00
	}
	// Bump even-index longs +3%, cut odd-index shorts -3%.
	for i, a := range v2.Assets {
		if i%2 == 0 {
			v2.Prices[a.Symbol] *= 1.03
		} else {
			v2.Prices[a.Symbol] *= 0.97
		}
	}
	_ = reg.UpdateShadowAndSignals(v2, nil, 0.0010, 365.0)
	st := reg.Stats()
	if st[IDKyleSlowMN].ShadowEquity <= 100.0 {
		t.Errorf("expected kyle_slow_mn shadow equity > 100 after favorable move, got %.2f", st[IDKyleSlowMN].ShadowEquity)
	}
	// At $1000+, cash_carry_2t and kyle_fast_72h unlock!
	mw1k := reg.DynamicMathMoEWeights(1000.0, "bull_trend", sigs)
	if mw1k[IDKyleFast72h] <= 0 {
		t.Errorf("expected kyle_fast_72h unlocked at $1000, got %f", mw1k[IDKyleFast72h])
	}
	// Verify snapshot + restore round-trip.
	snap := reg.Snapshot()
	reg2 := NewDefaultRegistry()
	reg2.Restore(snap, v2.Prices)
	if reg2.Stats()[IDKyleSlowMN].ShadowEquity != st[IDKyleSlowMN].ShadowEquity {
		t.Errorf("snapshot/restore mismatch on shadow equity")
	}
}
