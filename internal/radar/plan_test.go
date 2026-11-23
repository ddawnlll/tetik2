package radar

import "testing"

func planBars(count int, close int64) []Bar {
	bars := make([]Bar, count)
	for index := range bars {
		bars[index] = Bar{
			OpenMS:      int64(index) * M5MS,
			Open:        close,
			High:        close + 50_000_000,
			Low:         close - 50_000_000,
			Close:       close,
			Volume:      1_000_000,
			QuoteVolume: 1_000_000,
			TakerBuy:    600_000,
			Trades:      100,
		}
	}
	return bars
}

func TestReadyEarlyMoveHasPositiveNetR(t *testing.T) {
	snapshot := hotSnapshot()
	snapshot.AboveHigh = true
	snapshot.Ret4hPPM = 80_000
	snapshot.RangeCompPPM = 1_200_000
	snapshot.VolRatioPPM = 2_000_000
	candidate := Evaluate(&snapshot)
	if candidate == nil || candidate.State != StateReady {
		t.Fatalf("candidate = %+v", candidate)
	}
	plan := BuildPlan(planBars(40, snapshot.Close), candidate, DefaultPlanCfg())
	if plan == nil {
		t.Fatal("no plan")
	}
	if plan.Strategy != StrategyEarlyMove || plan.NetRPPM < 1_000_000 {
		t.Fatalf("plan = %+v", plan)
	}
	if plan.QtyE8 < DefaultPlanCfg().StepE8 || plan.NotionalMicro < DefaultPlanCfg().MinNotionalMicroUSD {
		t.Fatalf("sizing = %+v", plan)
	}
}

func TestPlanNeverRisksMoreThanBudget(t *testing.T) {
	snapshot := hotSnapshot()
	snapshot.CloseLocPPM = 600_000
	snapshot.Ret4hPPM = 50_000
	candidate := Evaluate(&snapshot)
	if candidate == nil {
		t.Fatal("no candidate")
	}
	plan := BuildPlan(planBars(40, candidate.Snapshot.Close), candidate, DefaultPlanCfg())
	if plan == nil {
		t.Fatal("no plan")
	}
	budget := mulDiv(DefaultPlanCfg().EquityMicroUSDT, DefaultPlanCfg().RiskPPM, 1_000_000)
	if plan.RiskMicro > budget {
		t.Fatalf("risk = %d > %d", plan.RiskMicro, budget)
	}
	if plan.NotionalMicro > DefaultPlanCfg().EquityMicroUSDT*DefaultPlanCfg().MaxLeverage {
		t.Fatalf("notional = %d", plan.NotionalMicro)
	}
}

func TestTrapCandidateHasNoPlan(t *testing.T) {
	snapshot := hotSnapshot()
	funding := int64(120_000)
	snapshot.FundingPPB = &funding
	snapshot.UpperWickPPM = 600_000
	candidate := Evaluate(&snapshot)
	if candidate == nil || candidate.Kind != KindTrap {
		t.Fatalf("candidate = %+v", candidate)
	}
	if BuildPlan(planBars(40, snapshot.Close), candidate, DefaultPlanCfg()) != nil {
		t.Fatal("trap should not have a plan")
	}
}
