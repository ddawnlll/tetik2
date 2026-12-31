package radar

import (
	"fmt"
	"math"
	"testing"
)

func TestEmpiricalCalibrationAndLogisticCalibrator(t *testing.T) {
	// 100 signals: 60 filled (25 targets at +2.5R, 30 stops at -1.0R, 5 time exits at +0.2R), 40 unfilled.
	var hist []HistoricalOutcome
	for range 40 {
		hist = append(hist, HistoricalOutcome{Filled: false})
	}
	for range 25 {
		hist = append(hist, HistoricalOutcome{Filled: true, OutcomeKind: "target", NetRPPM: 2_500_000, HoldMS: 4 * H1MS, MFERPPM: 3_000_000, MAERPPM: -300_000})
	}
	for range 30 {
		hist = append(hist, HistoricalOutcome{Filled: true, OutcomeKind: "stop", NetRPPM: -1_000_000, HoldMS: 2 * H1MS, MFERPPM: 200_000, MAERPPM: -1_000_000})
	}
	for range 5 {
		hist = append(hist, HistoricalOutcome{Filled: true, OutcomeKind: "time", NetRPPM: 200_000, HoldMS: 24 * H1MS, MFERPPM: 800_000, MAERPPM: -400_000})
	}

	est, err := CalibrateEmpirical(hist, 0)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(est.FillProb-0.60) > 1e-9 {
		t.Fatalf("fill prob = %f, want 0.60", est.FillProb)
	}
	// Conditional EV = (25*2.5 - 30*1.0 + 5*0.2) / 60 = 33.5 / 60 = 0.558333...
	wantCond := 33.5 / 60.0
	if math.Abs(est.ConditionalExpectedNetR-wantCond) > 1e-6 {
		t.Fatalf("cond EV = %f, want %f", est.ConditionalExpectedNetR, wantCond)
	}
	// Quantiles must NOT equal conditional EV (p50 is -1.0R because 30/60 are -1R stops!).
	if est.NetRP10 != -1.0 || est.NetRP50 > 0.25 || est.NetRP90 != 2.5 {
		t.Fatalf("unexpected quantiles: p10=%f p50=%f p90=%f", est.NetRP10, est.NetRP50, est.NetRP90)
	}

	// EV in micro-USDT: 0.60 * 0.558333 * 1_000_000 - 10_000 model cost = 335_000 - 10_000 = 325_000.
	if ev := est.ExpectedValueMicroUSDT(1_000_000, 10_000); ev != 325_000 {
		t.Fatalf("EV micro-USDT = %d, want 325000", ev)
	}

	// Regularized logistic calibrator separates high-feature winners from low-feature losers.
	var feats [][]float64
	var labels []bool
	for i := 0; i < 40; i++ {
		if i%2 == 0 {
			feats = append(feats, []float64{3.0, 0.8})
			labels = append(labels, true)
		} else {
			feats = append(feats, []float64{-2.0, -0.7})
			labels = append(labels, false)
		}
	}
	model, err := FitLogistic(feats, labels, 0.05, 250, 0.2)
	if err != nil {
		t.Fatal(err)
	}
	pHi, err := model.Predict([]float64{3.0, 0.8})
	if err != nil {
		t.Fatal(err)
	}
	pLo, err := model.Predict([]float64{-2.0, -0.7})
	if err != nil {
		t.Fatal(err)
	}
	if pHi <= 0.85 || pLo >= 0.15 {
		t.Fatalf("logistic calibrator poorly separated classes: pHi=%f pLo=%f", pHi, pLo)
	}
	brier, err := BrierScore([]float64{pHi, pLo}, []bool{true, false})
	if err != nil || brier >= 0.05 {
		t.Fatalf("unexpected Brier score: %f (%v)", brier, err)
	}
	// Non-finite features must fail closed on both FitLogistic and Predict.
	if _, err := FitLogistic([][]float64{{math.NaN(), 1}, {1, 2}}, []bool{true, false}, 0.05, 10, 0.1); err == nil {
		t.Fatal("FitLogistic accepted NaN feature")
	}
	if _, err := model.Predict([]float64{math.Inf(1), 0.5}); err == nil {
		t.Fatal("Predict accepted Inf feature")
	}
}

func TestHeuristicScoreExplicitlyMarkedUncalibrated(t *testing.T) {
	cand := Evaluate(ptr(hotSnapshot()))
	if cand == nil || cand.Calibrated || cand.ScoreKind != "heuristic_points" {
		t.Fatalf("heuristic candidate metadata wrong: %+v", cand)
	}
}

func TestScanRSBreakoutAblationAndUniverseMinimum(t *testing.T) {
	const totalBars = rsHoursMonth + 1
	btc := make([]Bar, totalBars)
	for i := range btc {
		// Gentle oscillation in BTC so rolling variance is non-zero.
		px := int64(5_000_000_000_000) + int64((i%12)-6)*10_000_000_000
		btc[i] = Bar{OpenMS: int64(i) * H1MS, Open: px, High: px + 5_000_000_000, Low: px - 5_000_000_000, Close: px, Volume: 1_000_000}
	}

	makeAlt := func(driftPerBar int64, compressLast6 bool, breakout bool) []Bar {
		bars := make([]Bar, totalBars)
		base := int64(10_000_000_000)
		for i := 0; i < rsHoursMonth; i++ {
			px := base + int64(i)*driftPerBar
			halfRange := int64(300_000_000) // normal 6% bar range
			if compressLast6 && i >= rsHoursMonth-6 {
				halfRange = 20_000_000 // tight compression in last 6h
				px = base + int64(rsHoursMonth-6)*driftPerBar
			}
			bars[i] = Bar{
				OpenMS: int64(i) * H1MS,
				Open:   px,
				High:   px + halfRange,
				Low:    px - halfRange,
				Close:  px,
				Volume: 1_000_000,
			}
		}
		last := bars[rsHoursMonth-1]
		brkClose := last.Close
		brkVol := int64(1_000_000)
		if breakout {
			brkClose = last.High + 600_000_000 // breaks well above prior 24h high
			brkVol = 2_000_000                 // 2x median volume (>= 1.5x)
		}
		bars[rsHoursMonth] = Bar{
			OpenMS: int64(rsHoursMonth) * H1MS,
			Open:   last.Close,
			High:   brkClose + 50_000_000,
			Low:    last.Close - 10_000_000,
			Close:  brkClose,
			Volume: brkVol,
		}
		return bars
	}

	// Fewer than 10 altcoins must return nil (skip ranking).
	small := map[string][]Bar{"ALT1USDT": makeAlt(5_000_000, true, true)}
	if got := ScanRSBreakout(small, btc, DefaultRSConfig(VariantFullRSCompression)); len(got) != 0 {
		t.Fatalf("ranked with fewer than 10 symbols: %+v", got)
	}

	// Build 10 altcoins:
	// - LEADERUSDT: strongest RS + compressed 6h range + breakout
	// - WEAKBRKUSDT: weak RS + uncompressed + breakout
	// - 8 others: flat, no breakout
	uni := map[string][]Bar{
		"LEADERUSDT":  makeAlt(12_000_000, true, true),
		"WEAKBRKUSDT": makeAlt(-2_000_000, false, true),
	}
	for i := 0; i < 8; i++ {
		uni[fmt.Sprintf("FLAT%dUSDT", i)] = makeAlt(0, false, false)
	}

	plain := ScanRSBreakout(uni, btc, DefaultRSConfig(VariantPlainBreakout))
	if len(plain) != 2 {
		t.Fatalf("plain breakout got %d candidates, want 2", len(plain))
	}
	rsOnly := ScanRSBreakout(uni, btc, DefaultRSConfig(VariantRSBreakout))
	if len(rsOnly) != 1 || rsOnly[0].Symbol != "LEADERUSDT" || rsOnly[0].RSRank != 1 {
		t.Fatalf("RS breakout got %+v, want only LEADERUSDT rank 1", rsOnly)
	}
	full := ScanRSBreakout(uni, btc, DefaultRSConfig(VariantFullRSCompression))
	if len(full) != 1 || full[0].Symbol != "LEADERUSDT" || full[0].Range6hPercentile > 0.25 {
		t.Fatalf("full RS+compression got %+v", full)
	}
	if full[0].Stop <= 0 || full[0].Stop >= full[0].EntryRef || full[0].Target2R <= full[0].EntryRef {
		t.Fatalf("invalid stop/target geometry: %+v", full[0])
	}

	// A gap in BTC hourly history must fail closed (return nil) instead of computing misaligned betas.
	gappedBTC := append([]Bar(nil), btc...)
	gappedBTC[100].OpenMS += H1MS
	if got := ScanRSBreakout(uni, gappedBTC, DefaultRSConfig(VariantFullRSCompression)); len(got) != 0 {
		t.Fatalf("gapped BTC history was not rejected: %+v", got)
	}
}
