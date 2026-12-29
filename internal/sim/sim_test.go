package sim

import "testing"

func makeBar(idx int, open, high, low, close int64) Bar {
	const m5 = int64(300_000)
	return Bar{
		OpenMS:  int64(idx) * m5,
		CloseMS: int64(idx+1) * m5,
		Open:    open,
		High:    high,
		Low:     low,
		Close:   close,
	}
}

func TestSharedContractPessimisticFillAndStopOrdering(t *testing.T) {
	c := DefaultContract()
	ord := Order{
		Side:            Long,
		Kind:            KindPostOnly,
		Lots:            3,
		Entry:           700_000,
		Stop:            690_000,
		Target:          720_000,
		PartialPrice:    710_000,
		PartialLots:     1,
		SignalMS:        0,
		SignalValidMS:   12 * 300_000,
		MoveBEOnPartial: true,
	}

	// 1. Touch without 1bp trade-through does NOT fill.
	touchOnly := []Bar{
		makeBar(0, 701_000, 702_000, 700_000, 701_000),
		makeBar(1, 701_000, 725_000, 700_000, 725_000),
	}
	out, err := SimulateTrade(ord, touchOnly, nil, c)
	if err != nil || out.Filled || out.ExitReason != ExitExpired {
		t.Fatalf("touch-only filled: %+v %v", out, err)
	}

	// 2. On fill bar, target CANNOT be booked even if bar high >= target.
	fillBarTarget := []Bar{
		makeBar(0, 701_000, 725_000, 699_000, 721_000), // trades through 700,000 AND spikes to 725,000
		makeBar(1, 721_000, 722_000, 689_000, 689_000), // next bar hits stop
	}
	out, err = SimulateTrade(ord, fillBarTarget, nil, c)
	if err != nil || !out.Filled || out.ExitReason != ExitStop {
		t.Fatalf("fill-bar target was wrongly credited: %+v %v", out, err)
	}

	// 3. Same bar hits both partial AND stop -> STOP MUST WIN (no phantom partial profit).
	sameBarStopAndPartial := []Bar{
		makeBar(0, 701_000, 701_000, 699_000, 700_500), // fills cleanly
		makeBar(1, 700_500, 715_000, 689_000, 695_000), // hits both partial 710,000 and stop 690,000
	}
	out, err = SimulateTrade(ord, sameBarStopAndPartial, nil, c)
	if err != nil || out.ExitReason != ExitStop || out.PartialExecuted {
		t.Fatalf("partial beat stop on same bar: %+v %v", out, err)
	}

	// 4. Funding cashflow is applied in exact integer micro-USDT (long pays positive rate).
	fundingBars := []Bar{
		makeBar(0, 701_000, 701_000, 699_000, 700_500), // fills at 700,000
		makeBar(1, 700_500, 725_000, 700_000, 720_000), // hits target at CloseMS = 600,000
	}
	fEvents := []FundingEvent{{AtMS: 400_000, RateE8: 10_000}} // 0.01% positive rate -> long pays
	out, err = SimulateTrade(ord, fundingBars, fEvents, c)
	if err != nil || out.ExitReason != ExitTarget || out.FundingMicroUSDT >= 0 {
		t.Fatalf("funding not charged to long: %+v %v", out, err)
	}
	// Notional = 700,000 * 3 * 100 = 210,000,000 micro-USDT; 0.01% = 21,000 micro-USDT paid.
	if out.FundingMicroUSDT != -21_000 {
		t.Fatalf("funding = %d, want -21000", out.FundingMicroUSDT)
	}
}

func TestPostExitPathAndExitPolicyComparison(t *testing.T) {
	c := DefaultContract()
	c.PostExitHorizonBars = 30

	// Build a strong trend series that rallies to +8R after filling, then reverses.
	var bars []Bar
	// Warmup bars (0..25) around 700,000 so ATR and EMA are warm before signal.
	for i := 0; i < 25; i++ {
		bars = append(bars, makeBar(i, 700_000, 701_000, 699_000, 700_000))
	}
	// Signal at bar 25: fills at 700,000 (stop = 695,000 -> 1R = 5,000 ticks).
	bars = append(bars, makeBar(25, 700_500, 701_000, 699_000, 700_500))
	price := int64(700_500)
	for i := 26; i < 46; i++ {
		next := price + 2_200 // steady trend up to ~744,500 (+8.9R)
		bars = append(bars, makeBar(i, price, next+500, price-200, next))
		price = next
	}
	// Reversal pulls back smoothly to stop out trailing positions.
	for i := 46; i < 56; i++ {
		next := price - 4_000
		bars = append(bars, makeBar(i, price, price+200, next-200, next))
		price = next
	}

	ord := Order{
		Side:          Long,
		Kind:          KindPostOnly,
		Lots:          3,
		Entry:         700_000,
		Stop:          695_000,
		SignalMS:      bars[25].OpenMS,
		SignalValidMS: bars[30].OpenMS,
	}

	fixed2R, err := SimulateExitPolicy(ord, bars, nil, c, TrailingConfig{Policy: ExitFixed2R})
	if err != nil || !fixed2R.Filled || fixed2R.ExitReason != ExitTarget {
		t.Fatalf("fixed2R: %+v %v", fixed2R, err)
	}
	// Post-exit path MUST reveal the +8R runner even though fixed2R exited at +2R!
	if fixed2R.PostExitMFERPPM < 7_000_000 || fixed2R.TradeMFERPPM > 3_000_000 {
		t.Fatalf("post-exit MFE missed runner: tradeMFE=%d postExitMFE=%d", fixed2R.TradeMFERPPM, fixed2R.PostExitMFERPPM)
	}

	atrTrail, err := SimulateExitPolicy(ord, bars, nil, c, TrailingConfig{Policy: ExitATRTrailing, ATRPeriod: 14, ATRMultPPM: 2_000_000})
	if err != nil || !atrTrail.Filled || atrTrail.NetRPPM <= fixed2R.NetRPPM {
		t.Fatalf("ATR trailing did not capture runner beyond fixed 2R: atr=%d fixed2R=%d (%v)", atrTrail.NetRPPM, fixed2R.NetRPPM, err)
	}

	partialEMA, err := SimulateExitPolicy(ord, bars, nil, c, TrailingConfig{Policy: ExitPartial3RThirdAndEMA, EMAPeriod: 10, PartialRPPM: 3_000_000})
	if err != nil || !partialEMA.PartialExecuted || partialEMA.PartialLotsClosed != 1 {
		t.Fatalf("partial 1/3 at 3R did not execute on 3-lot position: %+v %v", partialEMA, err)
	}

	// On a 1-lot account, 1/3 partial MUST NOT execute.
	oneLot := ord
	oneLot.Lots = 1
	oneLotRes, err := SimulateExitPolicy(oneLot, bars, nil, c, TrailingConfig{Policy: ExitPartial3RThirdAndEMA, EMAPeriod: 10, PartialRPPM: 3_000_000})
	if err != nil || oneLotRes.PartialExecuted {
		t.Fatalf("1-lot order illegally executed a 1/3 partial: %+v %v", oneLotRes, err)
	}

	rep := SummarizePolicy(ExitATRTrailing, []Outcome{atrTrail})
	if rep.TailEventsGE4R != 1 || rep.TailCapturePPM <= 500_000 {
		t.Fatalf("unexpected tail summary: %+v", rep)
	}
}

func TestFillQualityAdverseSelectionCancelPolicy(t *testing.T) {
	c := DefaultContract()
	// Two eligible signals:
	// Signal 0: heavy selling pressure before fill -> fills and stops out (-1R).
	// Signal 1: balanced/buying flow before fill -> fills and hits target (+2R).
	ord := Order{
		Side: Long, Kind: KindPostOnly, Lots: 1, Entry: 700_000, Stop: 695_000, Target: 710_000,
		SignalMS: 0, SignalValidMS: 10 * 300_000,
	}
	badBars := []Bar{
		{OpenMS: 0, CloseMS: 300_000, Open: 703_000, High: 703_000, Low: 701_000, Close: 701_000, VolumeE8: 1000, TakerBuyVolE8: 100, HasTakerBuyVol: true},
		{OpenMS: 300_000, CloseMS: 600_000, Open: 701_000, High: 701_000, Low: 699_000, Close: 699_000, VolumeE8: 1000, TakerBuyVolE8: 100, HasTakerBuyVol: true},
		{OpenMS: 600_000, CloseMS: 900_000, Open: 699_000, High: 699_000, Low: 694_000, Close: 694_000, VolumeE8: 1000, TakerBuyVolE8: 100, HasTakerBuyVol: true},
	}
	goodBars := []Bar{
		{OpenMS: 0, CloseMS: 300_000, Open: 703_000, High: 703_000, Low: 701_000, Close: 702_000, VolumeE8: 1000, TakerBuyVolE8: 700, HasTakerBuyVol: true},
		{OpenMS: 300_000, CloseMS: 600_000, Open: 702_000, High: 702_000, Low: 699_000, Close: 701_000, VolumeE8: 1000, TakerBuyVolE8: 600, HasTakerBuyVol: true},
		{OpenMS: 600_000, CloseMS: 900_000, Open: 701_000, High: 712_000, Low: 700_000, Close: 711_000, VolumeE8: 1000, TakerBuyVolE8: 800, HasTakerBuyVol: true},
	}

	rep := EvaluateFillQuality(
		[]Order{ord, ord},
		[][]Bar{badBars, goodBars},
		nil,
		c,
		CancelPolicy{MinAgeMS: 300_000, MaxAdverseFlowImbPPM: -500_000},
	)
	if rep.EligibleSignals != 2 || rep.BaselineFilled != 2 || rep.PolicyCanceled != 1 || rep.PolicyFilled != 1 {
		t.Fatalf("unexpected fill quality report: %+v", rep)
	}
	if rep.ShadowCanceledNetMicroUSDT >= 0 || rep.IncrementalNetPerSignalMicro <= 0 {
		t.Fatalf("adverse cancel policy should improve net per signal: %+v", rep)
	}
}

func TestSimPessimisticEdgeCasesAndOverflowSafety(t *testing.T) {
	c := DefaultContract()

	// 1. Passive limit on a gap-below-stop open fills at order.Entry (no free price improvement)
	// and stops out at gap open with full loss, and fill-bar high is NOT credited as TradeMFERPPM.
	ord := Order{
		Side: Long, Kind: KindPostOnly, Lots: 3, Entry: 700_000, Stop: 690_000, Target: 720_000,
		SignalMS: 0, SignalValidMS: 10 * 300_000,
	}
	gapBars := []Bar{
		makeBar(0, 685_000, 715_000, 684_000, 688_000),
	}
	out, err := SimulateTrade(ord, gapBars, nil, c)
	if err != nil || !out.Filled || out.FillPrice != 700_000 || out.ExitReason != ExitStop {
		t.Fatalf("gap passive fill wrong: %+v %v", out, err)
	}
	if out.TradeMFERPPM != 0 {
		t.Fatalf("fill-bar high credited to TradeMFERPPM: %d", out.TradeMFERPPM)
	}
	if out.NetRPPM >= -1_400_000 {
		t.Fatalf("gap-below-stop loss understated: NetRPPM=%d", out.NetRPPM)
	}

	// 2. Funding settled AFTER a partial profit exit must charge remaining lots, not original lots.
	partOrd := Order{
		Side: Long, Kind: KindPostOnly, Lots: 3, Entry: 700_000, Stop: 690_000, Target: 730_000,
		PartialPrice: 710_000, PartialLots: 1, SignalMS: 0, SignalValidMS: 10 * 300_000,
	}
	partBars := []Bar{
		makeBar(0, 701_000, 701_000, 699_000, 700_500), // fill at 700,000 (OpenMS=0, CloseMS=300k)
		makeBar(1, 700_500, 712_000, 700_000, 711_000), // partial 1 lot closes at CloseMS=600k -> 2 lots remain
		makeBar(2, 711_000, 732_000, 710_000, 731_000), // target closes remaining 2 lots at CloseMS=900k
	}
	// Funding at 750k (after partial at 600k, before exit at 900k): 0.01% on 2 lots = 14,000 micro-USDT (NOT 21,000!).
	out, err = SimulateTrade(partOrd, partBars, []FundingEvent{{AtMS: 750_000, RateE8: 10_000}}, c)
	if err != nil || !out.PartialExecuted || out.FundingMicroUSDT != -14_000 {
		t.Fatalf("post-partial funding = %d, want -14000 (out=%+v err=%v)", out.FundingMicroUSDT, out, err)
	}

	// 3. SummarizePolicy TotalNetRPPMExTop3 must NEVER drop losing trades.
	allLosers := []Outcome{
		{Filled: true, ExitReason: ExitStop, NetRPPM: -1_000_000, BarsHeld: 2},
		{Filled: true, ExitReason: ExitStop, NetRPPM: -1_100_000, BarsHeld: 2},
	}
	rep := SummarizePolicy(ExitFixed2R, allLosers)
	if rep.TotalNetRPPMExTop3 != -2_100_000 {
		t.Fatalf("ExTop3 dropped losers: got %d, want -2100000", rep.TotalNetRPPMExTop3)
	}

	// 4. Huge 1e-8 altcoin volume (1e15) must not overflow int64 in shouldCancelBeforeFill,
	// and 5m bars must not masquerade as 1m post-fill returns.
	bigVolBars := []Bar{
		{OpenMS: 0, CloseMS: 300_000, Open: 703_000, High: 703_000, Low: 701_000, Close: 701_000, VolumeE8: 1_000_000_000_000_000, TakerBuyVolE8: 100_000_000_000_000, HasTakerBuyVol: true},
		{OpenMS: 300_000, CloseMS: 600_000, Open: 701_000, High: 701_000, Low: 699_000, Close: 699_000, VolumeE8: 1_000_000_000_000_000, TakerBuyVolE8: 100_000_000_000_000, HasTakerBuyVol: true},
		{OpenMS: 600_000, CloseMS: 900_000, Open: 699_000, High: 699_000, Low: 689_000, Close: 689_000, VolumeE8: 1_000_000_000_000_000, TakerBuyVolE8: 100_000_000_000_000, HasTakerBuyVol: true},
	}
	fq := EvaluateFillQuality([]Order{ord}, [][]Bar{bigVolBars}, nil, c, CancelPolicy{MinAgeMS: 300_000, MaxAdverseFlowImbPPM: -500_000})
	if fq.PolicyCanceled != 1 || fq.MeanPost1mBPS != 0 {
		t.Fatalf("huge-volume cancel or 5m-as-1m guard failed: %+v", fq)
	}
}

func TestExitsOverflowClampingAndShortWideStopTarget(t *testing.T) {
	// bigMulDiv must clamp on int64 overflow instead of returning undefined wrapped values.
	if got := bigMulDiv(1<<62, 10, 1); got <= 0 {
		t.Fatalf("bigMulDiv wrapped on positive overflow: %d", got)
	}
	if got := bigMulDiv(-(1 << 62), 10, 1); got >= 0 {
		t.Fatalf("bigMulDiv wrapped on negative overflow: %d", got)
	}

	// Short with wide stop (3R move >= entry) must clamp target to >= 1 tick, never <= 0.
	if tgt := targetForR(100_000, 40_000, Short, 3_000_000); tgt != 1 {
		t.Fatalf("wide short 3R target = %d, want 1", tgt)
	}

	// SummarizePolicy must not wrap int64 when summing huge NetRPPM values.
	huge := []Outcome{
		{Filled: true, ExitReason: ExitTarget, NetRPPM: 1 << 61, TradeMFERPPM: 1 << 61, PostExitMFERPPM: 1 << 61, BarsHeld: 1},
		{Filled: true, ExitReason: ExitTarget, NetRPPM: 1 << 61, TradeMFERPPM: 1 << 61, PostExitMFERPPM: 1 << 61, BarsHeld: 1},
		{Filled: true, ExitReason: ExitTarget, NetRPPM: 1 << 61, TradeMFERPPM: 1 << 61, PostExitMFERPPM: 1 << 61, BarsHeld: 1},
		{Filled: true, ExitReason: ExitTarget, NetRPPM: 1 << 61, TradeMFERPPM: 1 << 61, PostExitMFERPPM: 1 << 61, BarsHeld: 1},
	}
	rep := SummarizePolicy(ExitFixed3R, huge)
	if rep.TotalNetRPPM <= 0 || rep.MeanNetRPPM != 1<<61 {
		t.Fatalf("SummarizePolicy overflowed on huge NetRPPM: %+v", rep)
	}
}
