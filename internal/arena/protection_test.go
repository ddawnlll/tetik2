package arena

import (
	"context"
	"testing"
	"tetik/internal/aitrader"
	"tetik/internal/experts"
	"tetik/internal/moe"
)

func TestPreviewProtectionAndHalt(t *testing.T) {
	a := New(DefaultConfig(), nil, nil)
	arm := a.Arms[ArmDynamicMath]
	v := experts.MarketView{AsOfMS: 1, Prices: map[string]float64{"A": 10}, FuturesFilters: map[string]moe.ExchangeSymbolFilter{"A": {MinQty: .1, StepSize: .1, MinNotionalUSD: 5}}}
	sigs := map[string]experts.Signal{"s": {Valid: true, TargetWeights: map[string]float64{"A": 1}}}
	d := aitrader.Decision{ExpertWeights: map[string]float64{"s": 1}, TargetGross: 1, StopLossPct: .1}
	preview := a.preview(arm, v, sigs, d).(map[string]any)
	if len(arm.Positions) != 0 || arm.EquityUSD != 100 {
		t.Fatal("preview mutated book")
	}
	arm.CurrentDecision = d
	a.rebalanceArm(arm, v, sigs)
	if arm.Stops["A"] != 9 || arm.GrossLeverage != preview["gross_leverage"] || arm.FeesAndSlipUSD != preview["fees"] {
		t.Fatal("preview mismatch", preview)
	}
	arm.CurrentDecision.StopLossPct = .2
	a.rebalanceArm(arm, v, sigs)
	if arm.Stops["A"] != 9 {
		t.Fatal("widened stop")
	}
	if err := a.Step(context.Background(), v, nil, nil, nil, nil); err == nil || len(arm.Positions) != 1 || a.StepsCompleted != 0 {
		t.Fatal("missing evidence changed book")
	}
	a.markAndProtect(arm, v, map[string]float64{"A": 11}, map[string]float64{"A": 8}, map[string]float64{"A": .001}, "day", map[string][]moe.HourlyFlowBar{"A": {{Open: 10, Low: 8, High: 11}}})
	a.rebalanceArm(arm, v, sigs)
	if arm.StopOutsCount != 1 || arm.FundingNetUSD >= 0 || len(arm.Positions) != 0 {
		t.Fatal("stop/funding/reentry")
	}
	arm.EquityUSD = 78
	a.checkRisk(arm)
	if !arm.DailyLossHalted || !arm.HardHalted {
		t.Fatal("loss thresholds")
	}
	arm.EquityUSD = 100
	v.AsOfMS++
	a.markAndProtect(arm, v, nil, nil, nil, "tomorrow", nil)
	a.rebalanceArm(arm, v, sigs)
	if arm.DailyLossHalted || !arm.HardHalted || len(arm.Positions) > 0 {
		t.Fatal("hard halt reset")
	}
}

func TestWakeCooldownAndDeadline(t *testing.T) {
	a := New(DefaultConfig(), nil, nil)
	const h = 3600000
	arm := &ArmState{LastWakeMS: h, NextWakeMS: 25 * h}
	if a.evaluateWakeTrigger(arm, 2*h, true) != "" || a.evaluateWakeTrigger(arm, 25*h, false) != "scheduled_review" {
		t.Fatal("wake scheduling")
	}
	arm.BlockedMS = 2 * h
	if a.evaluateWakeTrigger(arm, 13*h, false) != "stop_review" {
		t.Fatal("missed stop")
	}
}

func TestReconcileRejectsUnexplainedPositionAndCash(t *testing.T) {
	a := New(DefaultConfig(), nil, nil)
	arm := a.Arms[ArmAlgoOptSlow]
	before := *arm
	arm.Positions = map[string]moe.Micro100Position{"A": {Qty: 1, LastMarkPrice: 10}}
	arm.Stops = map[string]float64{"A": 8}
	if _, err := arm.audit(before, 1); err == nil {
		t.Fatal("unexplained position")
	}
	arm.ExecutedOrders++
	book, err := arm.audit(before, 1)
	if err != nil || len(book.Changes) != 1 || book.Changes[0].ID != ArmAlgoOptSlow+"/1/A" {
		t.Fatal(book, err)
	}
	arm.EquityUSD++
	if err := arm.reconcile(); err == nil {
		t.Fatal("unexplained equity")
	}
}

func TestFirstCrossedHourAndGapSlippage(t *testing.T) {
	bars := []moe.HourlyFlowBar{{Open: 100, Low: 91, High: 109}, {Open: 80, Low: 75, High: 120}, {Open: 60, Low: 59, High: 62}}
	if px, hit := stopExecution(bars, 1, 90, .01); !hit || px != 79.2 {
		t.Fatal(px, hit)
	}
	if px, hit := stopExecution(bars, -1, 110, 0); !hit || px != 110 {
		t.Fatal(px, hit)
	}
	bars[1].Open = 120
	if px, hit := stopExecution(bars, -1, 110, .01); !hit || px != 121.2 {
		t.Fatal(px, hit)
	}
	if _, hit := stopExecution(bars, -1, 121, 0); hit {
		t.Fatal("unreached stop")
	}
}
