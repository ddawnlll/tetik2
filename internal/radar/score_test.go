package radar

import "testing"

func hotSnapshot() Snapshot {
	funding := int64(-30_000)
	oi := int64(30_000)
	return Snapshot{
		Symbol:         "AAAUSDT",
		AtMS:           0,
		Close:          10_000_000_000,
		Ret5mPPM:       30_000,
		Ret15mPPM:      60_000,
		Ret1hPPM:       100_000,
		Ret4hPPM:       150_000,
		Ret24hPPM:      300_000,
		Rel1hPPM:       80_000,
		Rel4hPPM:       120_000,
		BTCRet1hPPM:    20_000,
		BTCRet4hPPM:    30_000,
		ATR:            50_000_000,
		ATRPPM:         5_000,
		RangeCompPPM:   1_200_000,
		VolRatioPPM:    3_000_000,
		Volume1h:       1_000_000,
		BreakoutHigh:   9_900_000_000,
		BreakoutLow:    9_000_000_000,
		AboveHigh:      true,
		DistHighPPM:    10_000,
		DistLowPPM:     100_000,
		CloseLocPPM:    900_000,
		UpperWickPPM:   100_000,
		LowerWickPPM:   100_000,
		TakerRatioPPM:  600_000,
		QuoteVolume24h: 6_000_000_000_000_000,
		Trades1h:       5_000,
		High4h:         10_000_000_000,
		Low4h:          9_000_000_000,
		FundingPPB:     &funding,
		OIChangePPM:    &oi,
		HistoryBars:    2_000,
	}
}

func TestHotAlignedBreakoutIsReady(t *testing.T) {
	candidate := Evaluate(ptr(hotSnapshot()))
	if candidate == nil {
		t.Fatal("no candidate")
	}
	if candidate.State != StateReady || candidate.Total < ReadyTotal || candidate.Side != Long {
		t.Fatalf("candidate = %+v", candidate)
	}
}

func TestFlatMarketHasNoSide(t *testing.T) {
	snapshot := hotSnapshot()
	snapshot.Ret15mPPM = 0
	snapshot.Ret1hPPM = 0
	snapshot.Ret4hPPM = 0
	snapshot.AboveHigh = false
	snapshot.BelowLow = false
	if Evaluate(&snapshot) != nil {
		t.Fatal("flat market should have no side")
	}
}

func TestCrowdedLongIsPenalisedByTrap(t *testing.T) {
	snapshot := hotSnapshot()
	funding := int64(120_000)
	snapshot.FundingPPB = &funding
	snapshot.UpperWickPPM = 600_000
	candidate := Evaluate(&snapshot)
	if candidate == nil {
		t.Fatal("no candidate")
	}
	if candidate.Axes.Trap < 70 || candidate.Kind != KindTrap {
		t.Fatalf("trap = %+v", candidate)
	}
}

func TestAxesWeightsAndTrapPenaltyAreBounded(t *testing.T) {
	axes := Axes{Probability: 100, Direction: 100, Entry: 100, Executability: 100, Trap: 100}
	if axes.Total() != 65 {
		t.Fatalf("total = %d", axes.Total())
	}
}

func ptr[T any](value T) *T { return &value }
