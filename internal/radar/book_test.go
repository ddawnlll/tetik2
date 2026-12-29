package radar

import "testing"

func bookBar(openMS, price int64) Bar {
	return Bar{
		OpenMS:      openMS,
		Open:        price,
		High:        price + 1_000_000,
		Low:         price - 1_000_000,
		Close:       price,
		Volume:      1_000_000,
		QuoteVolume: 1_000_000,
		TakerBuy:    600_000,
		Trades:      100,
	}
}

func bookBarRange(openMS, open, high, low, closePrice int64) Bar {
	return Bar{
		OpenMS: openMS, Open: open, High: high, Low: low, Close: closePrice,
		Volume: 1_000_000, QuoteVolume: 1_000_000, TakerBuy: 600_000, Trades: 100,
	}
}

func bookPlan(entry, stop, target int64) TradePlan {
	return TradePlan{
		Symbol: "AAAUSDT", Side: Long, Strategy: StrategyEarlyMove, AtMS: M5MS,
		Entry: entry, EntryKind: EntryLimit, EntryValidMS: H1MS,
		Stop: stop, Target: target, QtyE8: 100_000_000, NotionalMicro: 100_000_000,
		RiskMicro: 5_000_000, GrossRPPM: 2_000_000, CostPPM: 900, FeeRPPM: 10_000,
		NetRPPM: 1_990_000, HoldMS: 8 * H1MS,
	}
}

func bookAlert(plan TradePlan) Alert {
	return Alert{Candidate: *Evaluate(ptr(hotSnapshot())), Plan: plan}
}

func TestTargetIsBookedWithNetR(t *testing.T) {
	bars := []Bar{bookBar(0, 10_000_000_000), bookBar(M5MS, 10_000_000_000)}
	for index := 2; index < 20; index++ {
		bars = append(bars, bookBar(int64(index)*M5MS, 10_000_000_000+int64(index)*100_000_000))
	}
	data := map[string][]Bar{"AAAUSDT": bars}
	result := Simulate([]Alert{bookAlert(bookPlan(10_000_000_000, 9_500_000_000, 11_000_000_000))}, data, DefaultBookCfg())
	if result.Metrics.Trades != 1 {
		t.Fatalf("trades = %d", result.Metrics.Trades)
	}
	if result.Trades[0].Reason != ExitTarget || result.Trades[0].PnLMicro <= 0 || result.Trades[0].RPPM <= 0 {
		t.Fatalf("trade = %+v", result.Trades[0])
	}
}

func TestStopLossesAboutOneR(t *testing.T) {
	bars := []Bar{bookBar(0, 10_000_000_000), bookBar(M5MS, 10_000_000_000)}
	for index := 2; index < 20; index++ {
		bars = append(bars, bookBar(int64(index)*M5MS, 10_000_000_000-int64(index)*100_000_000))
	}
	data := map[string][]Bar{"AAAUSDT": bars}
	result := Simulate([]Alert{bookAlert(bookPlan(10_000_000_000, 9_500_000_000, 11_000_000_000))}, data, DefaultBookCfg())
	trade := result.Trades[0]
	if trade.Reason != ExitStop {
		t.Fatalf("reason = %s", trade.Reason)
	}
	if trade.RPPM > -900_000 || trade.RPPM < -1_100_000 {
		t.Fatalf("r = %d", trade.RPPM)
	}
}

func TestBreakevenStopTurnsGivebackIntoScratch(t *testing.T) {
	entry := int64(10_000_000_000)
	bars := []Bar{
		bookBar(0, entry),
		bookBar(M5MS, entry),
		bookBarRange(2*M5MS, entry, 10_260_000_000, 10_050_000_000, 10_200_000_000),
		bookBarRange(3*M5MS, 10_200_000_000, 10_200_000_000, 9_990_000_000, entry),
	}
	for index := 4; index < 12; index++ {
		bars = append(bars, bookBar(int64(index)*M5MS, entry))
	}
	data := map[string][]Bar{"AAAUSDT": bars}
	cfg := DefaultBookCfg()
	cfg.BreakevenAfterRPPM = 500_000
	result := Simulate([]Alert{bookAlert(bookPlan(entry, 9_500_000_000, 11_000_000_000))}, data, cfg)
	trade := result.Trades[0]
	if trade.Reason != ExitStop || trade.Exit != entry {
		t.Fatalf("trade = %+v", trade)
	}
	if trade.RPPM <= -100_000 {
		t.Fatalf("r = %d", trade.RPPM)
	}
}

func TestStopBeatsPartialProfitInsideSameBar(t *testing.T) {
	entry := int64(10_000_000_000)
	stop := int64(9_500_000_000)
	target := int64(11_250_000_000)
	partial := int64(10_750_000_000)
	share := int64(500_000)

	plan := bookPlan(entry, stop, target)
	plan.Strategy = StrategyTrendRider
	plan.PartialPrice = &partial
	plan.PartialSharePPM = &share

	bars := []Bar{
		bookBar(0, entry),
		bookBar(M5MS, entry),
		// Fill bar opens at entry and stays clean.
		bookBarRange(2*M5MS, entry, entry+100_000_000, entry-100_000_000, entry),
		// Next bar sweeps BOTH partial (+1.5R) AND stop (-1R) inside one 5m bar.
		bookBarRange(3*M5MS, entry, partial+100_000_000, stop-100_000_000, entry),
	}
	data := map[string][]Bar{"AAAUSDT": bars}
	result := Simulate([]Alert{bookAlert(plan)}, data, DefaultBookCfg())
	if len(result.Trades) != 1 {
		t.Fatalf("trades = %d", len(result.Trades))
	}
	trade := result.Trades[0]
	// Pessimistic rule: full stop loss (-1R minus costs), NOT partial profit + breakeven!
	if trade.Reason != ExitStop || trade.RPPM > -900_000 {
		t.Fatalf("same-bar partial wrongly beat stop: %+v", trade)
	}
}
