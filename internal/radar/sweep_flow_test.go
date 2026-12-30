package radar

import (
	"context"
	"testing"
)

func makeSweepFlowBars(long bool, withRealTaker bool, withDivergence bool, withAbsorption bool, withBOS bool) []Bar {
	bars := make([]Bar, 0, 24)
	t0 := int64(1_700_000_000_000)
	base := int64(10_000_000_000) // 100.00 e8
	for i := 0; i < 20; i++ {
		hi := base + 100_000_000
		lo := base - 100_000_000
		cl := base
		vol := int64(1_000)
		tb := int64(550) // slight net buying between swing and sweep
		if !long {
			tb = 450 // slight net selling between swing and sweep
		}
		if i == 5 {
			if long {
				lo = base - 250_000_000 // prior swing low at 97.50
				tb = 300                // heavy selling at first low
			} else {
				hi = base + 250_000_000 // prior swing high at 102.50
				tb = 700                // heavy buying at first high
			}
		} else if i > 5 && !withDivergence {
			// Make CVD move WITH price (no divergence).
			if long {
				tb = 350
			} else {
				tb = 650
			}
		}
		if !withRealTaker {
			tb = 0
		}
		bars = append(bars, Bar{
			OpenMS:   t0 + int64(i)*H1MS,
			Open:     base,
			High:     hi,
			Low:      lo,
			Close:    cl,
			Volume:   vol,
			TakerBuy: tb,
		})
	}

	// Bar 20: liquidity sweep bar with aggressive volume and absorption.
	sweepVol := int64(2_000) // 2x median
	if long {
		sweepTB := int64(700) // aggressive selling: delta = -600
		if !withRealTaker {
			sweepTB = 0
		}
		sweepClose := base - 100_000_000 // reclaims 97.50, closeLoc > 60%
		if !withAbsorption {
			sweepClose = base - 320_000_000 // fails to reclaim 97.50
		}
		bars = append(bars, Bar{
			OpenMS:   t0 + 20*H1MS,
			Open:     base - 150_000_000,
			High:     base + 20_000_000,
			Low:      base - 350_000_000, // sweeps below 97.50
			Close:    sweepClose,
			Volume:   sweepVol,
			TakerBuy: sweepTB,
		})
		// Bar 21: structure break above sweep bar high (100.20).
		bosClose := base + 120_000_000
		if !withBOS {
			bosClose = base - 50_000_000
		}
		bosTB := int64(700)
		if !withRealTaker {
			bosTB = 0
		}
		bars = append(bars, Bar{
			OpenMS:   t0 + 21*H1MS,
			Open:     sweepClose,
			High:     bosClose + 30_000_000,
			Low:      base - 200_000_000,
			Close:    bosClose,
			Volume:   1_200,
			TakerBuy: bosTB,
		})
	} else {
		sweepTB := int64(1_300) // aggressive buying: delta = +600
		if !withRealTaker {
			sweepTB = 0
		}
		sweepClose := base + 100_000_000 // reclaims below 102.50
		if !withAbsorption {
			sweepClose = base + 320_000_000 // fails to reclaim
		}
		bars = append(bars, Bar{
			OpenMS:   t0 + 20*H1MS,
			Open:     base + 150_000_000,
			High:     base + 350_000_000, // sweeps above 102.50
			Low:      base - 20_000_000,
			Close:    sweepClose,
			Volume:   sweepVol,
			TakerBuy: sweepTB,
		})
		bosClose := base - 120_000_000
		if !withBOS {
			bosClose = base + 50_000_000
		}
		bosTB := int64(400)
		if !withRealTaker {
			bosTB = 0
		}
		bars = append(bars, Bar{
			OpenMS:   t0 + 21*H1MS,
			Open:     sweepClose,
			High:     base + 200_000_000,
			Low:      bosClose - 30_000_000,
			Close:    bosClose,
			Volume:   1_200,
			TakerBuy: bosTB,
		})
	}
	return bars
}

func TestScanSweepFlowLongShortAndFailClosedGuards(t *testing.T) {
	cfg := DefaultSweepFlowConfig()

	// 1. Valid Long sweep + absorption + bullish CVD divergence + BOS.
	oiFlush := int64(-25_000) // -2.5% OI flush
	longCand := ScanSweepFlow("ETHUSDT", makeSweepFlowBars(true, true, true, true, true), &oiFlush, cfg)
	if longCand == nil || longCand.Side != Long || longCand.SweepTakerDelta >= 0 || longCand.CVDDivergenceDelta <= 0 {
		t.Fatalf("expected valid long sweep flow candidate, got %+v", longCand)
	}
	if longCand.Stop >= longCand.SweepExtreme || longCand.Target2R <= longCand.EntryRef || longCand.OIDeltaPPM == nil || *longCand.OIDeltaPPM != -25_000 {
		t.Fatalf("invalid long levels/OI: %+v", longCand)
	}

	// 2. Valid Short sweep + absorption + bearish CVD divergence + BOS.
	shortCand := ScanSweepFlow("ETHUSDT", makeSweepFlowBars(false, true, true, true, true), nil, cfg)
	if shortCand == nil || shortCand.Side != Short || shortCand.SweepTakerDelta <= 0 || shortCand.CVDDivergenceDelta >= 0 {
		t.Fatalf("expected valid short sweep flow candidate, got %+v", shortCand)
	}
	if shortCand.Stop <= shortCand.SweepExtreme || shortCand.Target2R >= shortCand.EntryRef {
		t.Fatalf("invalid short levels: %+v", shortCand)
	}

	// 3. Fail closed when real taker volume is absent!
	if got := ScanSweepFlow("ETHUSDT", makeSweepFlowBars(true, false, true, true, true), nil, cfg); got != nil {
		t.Fatalf("accepted sweep without real taker volume: %+v", got)
	}

	// 4. Fail closed when TakerBuy > Volume.
	corrupt := makeSweepFlowBars(true, true, true, true, true)
	corrupt[10].TakerBuy = corrupt[10].Volume + 1
	if got := ScanSweepFlow("ETHUSDT", corrupt, nil, cfg); got != nil {
		t.Fatalf("accepted corrupt TakerBuy > Volume: %+v", got)
	}

	// 5. Rejected without CVD divergence, absorption, or BOS.
	if got := ScanSweepFlow("ETHUSDT", makeSweepFlowBars(true, true, false, true, true), nil, cfg); got != nil {
		t.Fatalf("accepted sweep without CVD divergence: %+v", got)
	}
	if got := ScanSweepFlow("ETHUSDT", makeSweepFlowBars(true, true, true, false, true), nil, cfg); got != nil {
		t.Fatalf("accepted sweep without absorption: %+v", got)
	}
	if got := ScanSweepFlow("ETHUSDT", makeSweepFlowBars(true, true, true, true, false), nil, cfg); got != nil {
		t.Fatalf("accepted sweep without BOS: %+v", got)
	}

	// 6. Mandatory OI delta enforcement when configured.
	oiCfg := cfg
	oiCfg.RequireOIDelta = true
	oiCfg.MinAbsOIDeltaPPM = 10_000
	if got := ScanSweepFlow("ETHUSDT", makeSweepFlowBars(true, true, true, true, true), nil, oiCfg); got != nil {
		t.Fatalf("accepted missing OI when RequireOIDelta=true: %+v", got)
	}
	if got := ScanSweepFlow("ETHUSDT", makeSweepFlowBars(true, true, true, true, true), &oiFlush, oiCfg); got == nil {
		t.Fatal("rejected valid OI flush when RequireOIDelta=true")
	}
}

func TestRadarPlanCalibrationBookFundingAndLivePaperFillBarConservatism(t *testing.T) {
	// 1. TradePlan calibration clarity.
	plan := bookPlan(10_000_000_000, 9_500_000_000, 11_000_000_000)
	plan.RBasis = "target_scenario_uncalibrated"
	plan.Calibrated = false
	if plan.Calibrated || plan.Empirical != nil {
		t.Fatalf("fresh plan should be uncalibrated: %+v", plan)
	}
	est, err := CalibrateEmpirical([]HistoricalOutcome{
		{Filled: true, OutcomeKind: "target", NetRPPM: 2_000_000, HoldMS: H1MS},
		{Filled: true, OutcomeKind: "stop", NetRPPM: -1_000_000, HoldMS: H1MS},
	}, 1.0)
	if err != nil {
		t.Fatal(err)
	}
	plan.AttachEmpirical(est)
	if !plan.Calibrated || plan.Empirical == nil || plan.Empirical.FilledCount != 2 {
		t.Fatalf("empirical attachment failed: %+v", plan)
	}

	// 2. Book Simulate reports FundingIncluded=false; SimulateWithFunding settles exact funding.
	fundedPlan := bookPlan(10_000_000_000, 9_500_000_000, 11_000_000_000)
	fundedPlan.AtMS = 0
	alerts := []Alert{{Candidate: Candidate{Symbol: "AAAUSDT"}, Plan: fundedPlan}}
	bars := map[string][]Bar{
		"AAAUSDT": {
			bookBarRange(0, 10_000_000_000, 10_200_000_000, 9_900_000_000, 10_100_000_000),
			bookBarRange(M5MS, 10_100_000_000, 11_100_000_000, 10_050_000_000, 11_000_000_000),
		},
	}
	baseRes := Simulate(alerts, bars, DefaultBookCfg())
	if baseRes.Metrics.FundingIncluded || len(baseRes.Trades) != 1 {
		t.Fatalf("base simulate funding flag wrong: %+v", baseRes.Metrics)
	}
	// Funding at M5MS (between entryMS=0 and exitMS=2*M5MS): rate=+0.01% (10_000 e8).
	// Entry notional = 10_000_000_000 * 100_000_000 / 1e10 = 100_000_000 micro-USDT ($100).
	// Long pays 100_000_000 * 10_000 / 1e8 = -10_000 micro-USDT.
	fundedRes := SimulateWithFunding(alerts, bars, map[string][]FundingRate{
		"AAAUSDT": {{AtMS: M5MS, RateE8: 10_000}},
	}, DefaultBookCfg())
	if !fundedRes.Metrics.FundingIncluded || fundedRes.Metrics.TotalFundingMicro != -10_000 || fundedRes.Trades[0].FundingMicro != -10_000 {
		t.Fatalf("funded simulate wrong: metrics=%+v trade=%+v", fundedRes.Metrics, fundedRes.Trades[0])
	}
	if fundedRes.Trades[0].PnLMicro != baseRes.Trades[0].PnLMicro-10_000 {
		t.Fatalf("funding delta not deducted from PnL: base=%d funded=%d", baseRes.Trades[0].PnLMicro, fundedRes.Trades[0].PnLMicro)
	}

	// 3. LivePaper fill-bar conservatism: target MUST NOT fire on a passive fill bar, stop STILL fires.
	pos := livePaperPosition()
	pos.EntryMS = M5MS
	pos.LastBarMS = M5MS
	pos.PassiveFill = true
	fillBarHitsTarget := []Bar{
		bookBarRange(M5MS, 10_000_000_000, 11_500_000_000, 9_900_000_000, 10_200_000_000),
	}
	if exit, last := walkLivePosition(&pos, fillBarHitsTarget, 2*M5MS); exit != nil || last != 2*M5MS {
		t.Fatalf("optimistic fill-bar target should be suppressed: exit=%+v last=%d", exit, last)
	}
	// Stop on the entry bar MUST still fire!
	fillBarHitsBoth := []Bar{
		bookBarRange(M5MS, 10_000_000_000, 11_500_000_000, 9_400_000_000, 10_200_000_000),
	}
	if exit, _ := walkLivePosition(&pos, fillBarHitsBoth, 2*M5MS); exit == nil || exit.reason != ExitStop {
		t.Fatalf("stop on entry bar must still fire: exit=%+v", exit)
	}
	// Target on the NEXT bar (2*M5MS > EntryMS) DOES fire!
	nextBarHitsTarget := []Bar{
		bookBarRange(M5MS, 10_000_000_000, 11_500_000_000, 9_900_000_000, 10_200_000_000),
		bookBarRange(2*M5MS, 10_200_000_000, 11_100_000_000, 10_100_000_000, 11_050_000_000),
	}
	if exit, _ := walkLivePosition(&pos, nextBarHitsTarget, 3*M5MS); exit == nil || exit.reason != ExitTarget {
		t.Fatalf("target on bar after entry should fire: exit=%+v", exit)
	}
	// End-to-end LivePaper.Step passive limit fill: fill bar hits target without stop -> stays open until next bar!
	book, err := OpenMemoryLivePaper(DefaultLivePaperCfg())
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	limPlan := bookPlan(10_000_000_000, 9_500_000_000, 11_000_000_000)
	limPlan.AtMS = livePaperT0
	if err := book.insertOrder(&limPlan, 100_000_000, 70, livePaperT0); err != nil {
		t.Fatal(err)
	}
	fillStepSource := func(_ context.Context, _ string, _ int, _ int64) ([]Bar, error) {
		return []Bar{
			bookBarRange(livePaperT0+M5MS, 10_100_000_000, 11_500_000_000, 9_950_000_000, 10_200_000_000),
		}, nil
	}
	if _, err := book.Step(t.Context(), &LiveReport{AtMS: livePaperT0 + M5MS}, livePaperT0+2*M5MS, fillStepSource); err != nil {
		t.Fatal(err)
	}
	// Step again on the same bar set -> MUST NOT book fill-bar target!
	rep2, err := book.Step(t.Context(), &LiveReport{AtMS: livePaperT0 + M5MS}, livePaperT0+2*M5MS, fillStepSource)
	if err != nil {
		t.Fatal(err)
	}
	if rep2.Closed != 0 || rep2.OpenPositions != 1 {
		t.Fatalf("LivePaper.Step credited optimistic target on passive fill bar: %+v", rep2)
	}

	// 4. ScanSweepFlow must NOT re-emit a duplicate BOS signal on bars AFTER the first BOS bar.
	dupBars := makeSweepFlowBars(true, true, true, true, true)
	last := dupBars[len(dupBars)-1]
	dupBars = append(dupBars, Bar{
		OpenMS:   last.OpenMS + H1MS,
		Open:     last.Close,
		High:     last.Close + 50_000_000,
		Low:      last.Close - 20_000_000,
		Close:    last.Close + 10_000_000, // still above sweepBar.High, but BOS already happened!
		Volume:   1_100,
		TakerBuy: 600,
	})
	if dup := ScanSweepFlow("ETHUSDT", dupBars, nil, DefaultSweepFlowConfig()); dup != nil {
		t.Fatalf("ScanSweepFlow re-emitted duplicate signal after BOS bar: %+v", dup)
	}

	// 5. Historical book.go MUST suppress optimistic target/partial on passive limit fill bar.
	sameBarPlan := bookPlan(10_000_000_000, 9_500_000_000, 11_000_000_000)
	sameBarPlan.AtMS = 0
	sameBarAlerts := []Alert{{Candidate: Candidate{Symbol: "AAAUSDT"}, Plan: sameBarPlan}}
	sameBarData := map[string][]Bar{
		"AAAUSDT": {
			// Fill bar touches limit (9.95) AND hits target (11.2), without hitting stop (9.5).
			bookBarRange(0, 10_200_000_000, 11_200_000_000, 9_950_000_000, 10_100_000_000),
			// Next bar drops straight to stop (9.4)!
			bookBarRange(M5MS, 10_100_000_000, 10_150_000_000, 9_400_000_000, 9_450_000_000),
		},
	}
	res := Simulate(sameBarAlerts, sameBarData, DefaultBookCfg())
	if len(res.Trades) != 1 || res.Trades[0].Reason != ExitStop {
		t.Fatalf("book.go credited optimistic target on passive limit fill bar: %+v", res.Trades)
	}
}
