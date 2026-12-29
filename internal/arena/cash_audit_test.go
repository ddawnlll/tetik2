package arena

import (
	"math"
	"testing"

	"tetik/internal/aitrader"
	"tetik/internal/experts"
	"tetik/internal/moe"
)

func TestCashAuditRebuildsStopFundingAndModelCharge(t *testing.T) {
	a := New(DefaultConfig(), nil, nil)
	before := *a.Arms[ArmDeepSeekAI]
	before.Positions["X"] = moe.Micro100Position{Symbol: "X", Qty: 2, LastMarkPrice: 10, EntryPrice: 10, NotionalUSD: 20}
	before.Stops = map[string]float64{"X": 9}
	after := before
	after.Positions = map[string]moe.Micro100Position{}
	after.StopOutsCount = 1
	after.WakeEvents = 1
	after.TurnLogs = []aitrader.TurnResult{{CashCostUSD: .002}}
	after.LLMCostUSD = .002
	// An 8 USDT gap open with 15 bp slippage yields 7.988. The fee is 7 bp.
	after.FeesAndSlipUSD = .0111832
	after.GrossPricePnLUSD = -4.024
	after.FundingNetUSD = -.018
	after.EquityUSD = 95.9448168
	after.EquityGrossOfLLMUSD = 95.9468168
	view := experts.MarketView{Prices: map[string]float64{"X": 9}, ADV30: map[string]float64{"X": 30_000_000}}
	bars := map[string][]moe.HourlyFlowBar{"X": {{Open: 8, Low: 7, High: 10, Close: 9}}}
	fund := map[string]float64{"X": .001}
	settle := func() (CashAudit, error) { return a.settle(&before, &after, view, bars, fund) }
	got, err := settle()
	if err != nil || got.Closing != 95_944_816_800 || got.Fees != 11_183_200 || got.Funding != -18_000_000 || got.Model != 2_000_000 || got.PricePnL != -4_024_000_000 {
		t.Fatal(got, err)
	}
	// A matched error in cumulative fees and equity passes the old identity.
	after.FeesAndSlipUSD += .01
	after.EquityUSD -= .01
	after.EquityGrossOfLLMUSD -= .01
	if err := after.reconcile(); err != nil {
		t.Fatal(err)
	}
	if _, err := settle(); err == nil {
		t.Fatal("undetected double charge")
	}
	after.FeesAndSlipUSD -= .01
	after.EquityUSD += .01
	after.EquityGrossOfLLMUSD += .01
	after.TurnLogs = nil
	if _, err := settle(); err == nil {
		t.Fatal("missing receipt")
	}
}

func TestCashAuditRoundingAndCarry(t *testing.T) {
	for _, n := range []int64{-1, 1} {
		v := ratio(n, 2_000_000_000)
		if got, err := v.nano(); err != nil || got != n {
			t.Fatal(got, err)
		}
	}
	if _, err := ratio(math.MaxInt64, 1).nano(); err == nil {
		t.Fatal("accepted overflow")
	}
	prior := CashAudit{Closing: 1, ClosingExact: "1/2000000000"}
	v, err := prior.balance()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := v.add(v).nano(); err != nil || got != 1 {
		t.Fatal("accumulated rounding error")
	}
	prior.Closing++
	if _, err := prior.balance(); err == nil {
		t.Fatal("corrupt integer balance")
	}
}

func TestMarkedMidnightOpeningAndExactLossLatch(t *testing.T) {
	a := New(DefaultConfig(), nil, nil)
	arm := a.Arms[ArmAlgoOptSlow]
	arm.CurrentDayUTC = "2026-08-01"
	arm.Positions["X"] = moe.Micro100Position{Symbol: "X", Qty: 1, EntryPrice: 100, LastMarkPrice: 100, NotionalUSD: 100}
	arm.Stops = map[string]float64{"X": 80}
	view := experts.MarketView{Prices: map[string]float64{"X": 110}}
	a.markAndProtect(arm, view, map[string]float64{"X": 110}, map[string]float64{"X": 100}, map[string]float64{"X": .01}, "2026-08-02", map[string][]moe.HourlyFlowBar{"X": {{Open: 100, Low: 100, High: 110, Close: 110}}})
	if arm.DayOpenEquityUSD != 108.9 || len(arm.DailyReturns) != 1 || math.Abs(arm.DailyReturns[0]-.089) > 1e-12 {
		t.Fatal(arm.DayOpenEquityUSD, arm.DailyReturns)
	}
	arm.EquityUSD = 95.832
	a.checkRisk(arm)
	if !arm.DailyLossHalted || arm.HardHalted {
		t.Fatal("exact daily threshold")
	}
	arm.EquityUSD = 84.942
	a.checkRisk(arm)
	if !arm.HardHalted {
		t.Fatal("exact hard threshold")
	}
	if lossReached(100, 88.000001, .12, 12) || !lossReached(100, 88, .99, 12) || !lossReached(math.NaN(), 100, .12, 12) {
		t.Fatal("unsafe threshold")
	}
}
