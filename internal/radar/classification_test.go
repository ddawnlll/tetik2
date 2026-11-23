package radar

import "testing"

func classificationSample() Snapshot {
	return Snapshot{
		Symbol:         "AAAUSDT",
		Close:          100,
		ATR:            1,
		ATRPPM:         10_000,
		RangeCompPPM:   1_000_000,
		VolRatioPPM:    1_000_000,
		BreakoutHigh:   101,
		BreakoutLow:    99,
		CloseLocPPM:    500_000,
		TakerRatioPPM:  500_000,
		QuoteVolume24h: 1_000_000_000_000,
		Trades1h:       1_000,
		High4h:         101,
		Low4h:          99,
		HistoryBars:    1_000,
	}
}

func TestExtremeTrapWinsOverEverything(t *testing.T) {
	snapshot := classificationSample()
	snapshot.Ret15mPPM = 300_000
	snapshot.VolRatioPPM = 5_000_000
	kind, _ := Classify(&snapshot, Long, 75)
	if kind != KindTrap {
		t.Fatalf("kind = %s", kind)
	}
}

func TestCompressionIsPreMove(t *testing.T) {
	snapshot := classificationSample()
	snapshot.RangeCompPPM = 600_000
	snapshot.VolRatioPPM = 900_000
	_, phase := Classify(&snapshot, Long, 10)
	if phase != PhasePre {
		t.Fatalf("phase = %s", phase)
	}
}

func TestFreshBreakoutIsEarly(t *testing.T) {
	snapshot := classificationSample()
	snapshot.AboveHigh = true
	snapshot.Ret4hPPM = 80_000
	snapshot.VolRatioPPM = 2_000_000
	_, phase := Classify(&snapshot, Long, 10)
	if phase != PhaseEarly {
		t.Fatalf("phase = %s", phase)
	}
}

func TestCrowdedFundingWithRisingOIIsSqueeze(t *testing.T) {
	snapshot := classificationSample()
	funding := int64(-80_000)
	oi := int64(50_000)
	snapshot.FundingPPB = &funding
	snapshot.OIChangePPM = &oi
	kind, _ := Classify(&snapshot, Long, 10)
	if kind != KindSqueeze {
		t.Fatalf("kind = %s", kind)
	}
}
