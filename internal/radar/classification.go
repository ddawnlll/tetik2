package radar

// Kind is the movement type assigned by the classifier.
type Kind string

const (
	// KindListing is a new or thinly traded listing.
	KindListing Kind = "listing"
	// KindSqueeze is a funding or open-interest driven squeeze.
	KindSqueeze Kind = "squeeze"
	// KindNews is a fast headline move.
	KindNews Kind = "news"
	// KindOrganic is a normal volume-led trend.
	KindOrganic Kind = "organic"
	// KindTrap is a move that scores as a trap.
	KindTrap Kind = "trap"
)

// Phase is where in its life the move is.
type Phase string

const (
	// PhasePre is compression before a move.
	PhasePre Phase = "pre"
	// PhaseEarly is a fresh, not-yet-extended breakout.
	PhaseEarly Phase = "early"
	// PhaseContinuation is an established trend with a pullback.
	PhaseContinuation Phase = "continuation"
	// PhaseExhausted is stretched, late or distributing.
	PhaseExhausted Phase = "exhausted"
)

// Classify assigns the movement kind and phase from a snapshot and trap axis.
func Classify(snapshot *Snapshot, side Side, trap int64) (Kind, Phase) {
	kind := KindOrganic
	switch {
	case trap >= 70:
		kind = KindTrap
	case isSqueeze(snapshot, side):
		kind = KindSqueeze
	case abs64(snapshot.Ret15mPPM) >= 150_000 && snapshot.VolRatioPPM >= 3_000_000:
		kind = KindNews
	case snapshot.HistoryBars <= BarsPerDay*2 && snapshot.QuoteVolume24h < 500_000_000_000_000:
		kind = KindListing
	}

	phase := PhaseContinuation
	switch {
	case snapshot.RangeCompPPM < 850_000 &&
		snapshot.VolRatioPPM < 1_300_000 &&
		!snapshot.AboveHigh && !snapshot.BelowLow:
		phase = PhasePre
	case (snapshot.AboveHigh || snapshot.BelowLow) &&
		abs64(snapshot.Ret4hPPM) < 120_000 &&
		snapshot.VolRatioPPM >= 1_500_000:
		phase = PhaseEarly
	case abs64(snapshot.Ret4hPPM) > 400_000 ||
		trap >= 65 ||
		(snapshot.FundingPPB != nil && abs64(*snapshot.FundingPPB) >= 75_000 && abs64(snapshot.Ret1hPPM) < 20_000):
		phase = PhaseExhausted
	}
	return kind, phase
}

func isSqueeze(snapshot *Snapshot, side Side) bool {
	if snapshot.FundingPPB == nil {
		return false
	}
	funding := *snapshot.FundingPPB
	crowded := (side == Long && funding <= -50_000) || (side == Short && funding >= 50_000)
	oiRising := snapshot.OIChangePPM != nil && *snapshot.OIChangePPM >= 20_000
	return crowded && oiRising
}

func abs64(v int64) int64 {
	if v < 0 {
		if v == -1<<63 {
			return 1<<63 - 1
		}
		return -v
	}
	return v
}
