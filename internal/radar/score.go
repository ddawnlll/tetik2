package radar

import "fmt"

// Score thresholds.
const (
	// ReadyTotal is the total score that makes a candidate ready for the desk.
	ReadyTotal int64 = 68
	// WatchTotal is the total score that keeps a candidate on the watch list.
	WatchTotal int64 = 45
	// MinExecutability is the floor under which a candidate is not actionable.
	MinExecutability int64 = 55
)

// State is the lifecycle state of one candidate.
type State string

const (
	// StateDiscovered is seen once, not yet confirmed.
	StateDiscovered State = "discovered"
	// StateWatching is confirmed and on the watch list.
	StateWatching State = "watching"
	// StateReady passed every gate and is waiting for a trigger.
	StateReady State = "ready"
	// StateTriggered means price reached the entry.
	StateTriggered State = "triggered"
	// StateActive means a paper position is live.
	StateActive State = "active"
	// StateClosed means the position closed.
	StateClosed State = "closed"
	// StateExpired means the TTL passed without a trigger.
	StateExpired State = "expired"
	// StateRejected means a deterministic gate refused it.
	StateRejected State = "rejected"
)

// IsTerminal reports whether no further scan may revive the state.
func (s State) IsTerminal() bool {
	return s == StateClosed || s == StateExpired || s == StateRejected
}

// Axes are the five heuristic candidate score axes, each 0..100.
// NOTE: Probability is a heuristic feature-point sum, NOT a calibrated win
// probability. Calibrated probabilities come from radar.CalibrateEmpirical or
// radar.LogisticCalibrator on historical out-of-sample outcomes.
type Axes struct {
	Probability   int64 `json:"probability"`
	Direction     int64 `json:"direction"`
	Entry         int64 `json:"entry"`
	Executability int64 `json:"executability"`
	Trap          int64 `json:"trap"`
}

// Total is the weighted total after subtracting the trap penalty.
func (a Axes) Total() int64 {
	weighted := (a.Probability*30 + a.Direction*30 + a.Entry*20 + a.Executability*20) / 100
	return clamp(weighted-a.Trap*35/100, 0, 100)
}

// Candidate is one scored symbol.
// ScoreKind and Calibrated make explicit that Axes.Probability is a heuristic
// point total unless replaced/augmented by an empirical calibration estimate.
type Candidate struct {
	Symbol     string   `json:"symbol"`
	AtMS       int64    `json:"at_ms"`
	Side       Side     `json:"side"`
	Kind       Kind     `json:"kind"`
	Phase      Phase    `json:"phase"`
	Axes       Axes     `json:"axes"`
	Total      int64    `json:"total"`
	ScoreKind  string   `json:"score_kind,omitempty"`
	Calibrated bool     `json:"calibrated"`
	State      State    `json:"state"`
	Reason     string   `json:"reason"`
	Snapshot   Snapshot `json:"snapshot"`
}

// Evaluate scores one snapshot. It returns nil when no side is defensible.
func Evaluate(snapshot *Snapshot) *Candidate {
	side, ok := direction(snapshot)
	if !ok {
		return nil
	}
	axes := scoreAxes(snapshot, side)
	total := axes.Total()
	if total < WatchTotal || axes.Executability < 35 {
		return nil
	}
	state := StateWatching
	if total >= ReadyTotal && axes.Direction >= 65 && axes.Executability >= MinExecutability && axes.Trap <= 45 {
		state = StateReady
	}
	kind, phase := Classify(snapshot, side, axes.Trap)
	reason := fmt.Sprintf("%s %s total=%d p=%d d=%d e=%d x=%d trap=%d vol=%dbps rel4h=%dbps atr=%dbps",
		side, kind, total, axes.Probability, axes.Direction, axes.Entry, axes.Executability, axes.Trap,
		snapshot.VolRatioPPM/10_000, snapshot.Rel4hPPM/100, snapshot.ATRPPM/100)
	return &Candidate{
		Symbol:     snapshot.Symbol,
		AtMS:       snapshot.AtMS,
		Side:       side,
		Kind:       kind,
		Phase:      phase,
		Axes:       axes,
		Total:      total,
		ScoreKind:  "heuristic_points",
		Calibrated: false,
		State:      state,
		Reason:     reason,
		Snapshot:   *snapshot,
	}
}

func direction(snapshot *Snapshot) (Side, bool) {
	if snapshot.AboveHigh {
		return Long, true
	}
	if snapshot.BelowLow {
		return Short, true
	}
	if snapshot.Ret1hPPM >= 40_000 && snapshot.Ret4hPPM >= 80_000 {
		return Long, true
	}
	if snapshot.Ret1hPPM <= -40_000 && snapshot.Ret4hPPM <= -80_000 {
		return Short, true
	}
	return "", false
}

func scoreAxes(snapshot *Snapshot, side Side) Axes {
	long := side == Long
	aligned := func(value, threshold int64) bool {
		if long {
			return value >= threshold
		}
		return value <= -threshold
	}

	var probability int64
	switch {
	case snapshot.VolRatioPPM >= 4_000_000:
		probability += 35
	case snapshot.VolRatioPPM >= 2_500_000:
		probability += 30
	case snapshot.VolRatioPPM >= 1_500_000:
		probability += 20
	}
	if snapshot.AboveHigh || snapshot.BelowLow {
		probability += 25
	}
	if aligned(snapshot.Rel4hPPM, 10_000) {
		probability += 20
	}
	if aligned(snapshot.Rel1hPPM, 5_000) {
		probability += 5
	}
	if snapshot.RangeCompPPM < 850_000 {
		probability += 15
	}
	if aligned(snapshot.BTCRet4hPPM, 0) {
		probability += 5
	}
	if snapshot.NewsFlag {
		probability += 10
	}
	if snapshot.FundingPPB != nil {
		funding := *snapshot.FundingPPB
		crowded := (long && funding <= -20_000) || (!long && funding >= 20_000)
		if crowded {
			probability += 10
		}
	}

	var directionScore int64
	for _, value := range []int64{snapshot.Ret15mPPM, snapshot.Ret1hPPM, snapshot.Ret4hPPM} {
		if (long && value > 0) || (!long && value < 0) {
			directionScore += 15
		}
	}
	takerFloor := int64(550_000)
	if !long {
		takerFloor = 450_000
	}
	if (long && snapshot.TakerRatioPPM >= takerFloor) || (!long && snapshot.TakerRatioPPM <= takerFloor) {
		directionScore += 20
	} else if (long && snapshot.TakerRatioPPM >= 500_000) || (!long && snapshot.TakerRatioPPM <= 500_000) {
		directionScore += 10
	}
	locFloor := int64(600_000)
	if !long {
		locFloor = 400_000
	}
	if (long && snapshot.CloseLocPPM >= locFloor) || (!long && snapshot.CloseLocPPM <= locFloor) {
		directionScore += 20
	} else if (long && snapshot.CloseLocPPM >= 500_000) || (!long && snapshot.CloseLocPPM <= 500_000) {
		directionScore += 10
	}
	if aligned(snapshot.Rel1hPPM, 5_000) {
		directionScore += 15
	}

	var entry int64
	breakout := snapshot.AboveHigh || snapshot.BelowLow
	if breakout {
		distance := snapshot.DistHighPPM
		if !long {
			distance = -snapshot.DistLowPPM
		}
		switch {
		case distance <= snapshot.ATRPPM:
			entry += 40
		case distance <= satMul(snapshot.ATRPPM, 2):
			entry += 25
		default:
			entry += 5
		}
	} else {
		nearLevel := absDiff(snapshot.BreakoutHigh, snapshot.Close)
		if !long {
			nearLevel = absDiff(snapshot.Close, snapshot.BreakoutLow)
		}
		if snapshot.ATR > 0 && nearLevel <= satMul(snapshot.ATR, 2) {
			entry += 20
		}
		notExtended := snapshot.CloseLocPPM < 800_000
		if !long {
			notExtended = snapshot.CloseLocPPM > 200_000
		}
		if notExtended {
			entry += 20
		}
	}
	if snapshot.ATRPPM >= 1_500 && snapshot.ATRPPM <= 30_000 {
		entry += 30
	} else if snapshot.ATRPPM >= 1_000 && snapshot.ATRPPM <= 50_000 {
		entry += 15
	}
	notExtended := snapshot.CloseLocPPM < 850_000
	if !long {
		notExtended = snapshot.CloseLocPPM > 150_000
	}
	if notExtended {
		entry += 30
	}

	var executability int64
	switch {
	case snapshot.QuoteVolume24h >= 5_000_000_000_000_000:
		executability += 40
	case snapshot.QuoteVolume24h >= 2_000_000_000_000_000:
		executability += 30
	case snapshot.QuoteVolume24h >= 500_000_000_000_000:
		executability += 15
	}
	if snapshot.Trades1h >= 3_000 {
		executability += 20
	} else if snapshot.Trades1h >= 500 {
		executability += 10
	}
	if snapshot.ATRPPM >= 1_000 && snapshot.ATRPPM <= 40_000 {
		executability += 20
	}
	if snapshot.FundingPPB != nil {
		funding := *snapshot.FundingPPB
		against := (long && funding > 50_000) || (!long && funding < -50_000)
		if !against {
			executability += 20
		}
	} else {
		executability += 10
	}

	var trap int64
	if snapshot.FundingPPB != nil {
		funding := *snapshot.FundingPPB
		extreme := (long && funding >= 100_000) || (!long && funding <= -100_000)
		moderate := (long && funding >= 50_000) || (!long && funding <= -50_000)
		if extreme {
			trap += 30
		} else if moderate {
			trap += 15
		}
	}
	oppositeWick := snapshot.UpperWickPPM
	if !long {
		oppositeWick = snapshot.LowerWickPPM
	}
	if oppositeWick >= 500_000 {
		trap += 20
	} else if oppositeWick >= 300_000 {
		trap += 10
	}
	if abs64(snapshot.Ret4hPPM) >= 150_000 {
		trap += 25
	} else if abs64(snapshot.Ret4hPPM) >= 80_000 {
		trap += 15
	}
	if snapshot.VolRatioPPM >= 4_000_000 &&
		((long && snapshot.Ret1hPPM < 0) || (!long && snapshot.Ret1hPPM > 0)) {
		trap += 15
	}
	btcOpposes := (long && snapshot.BTCRet4hPPM <= -10_000) || (!long && snapshot.BTCRet4hPPM >= 10_000)
	if btcOpposes {
		trap += 10
	}
	if abs64(snapshot.Ret24hPPM) >= 1_000_000 {
		trap += 15
	}

	return Axes{
		Probability:   clamp(probability, 0, 100),
		Direction:     clamp(directionScore, 0, 100),
		Entry:         clamp(entry, 0, 100),
		Executability: clamp(executability, 0, 100),
		Trap:          clamp(trap, 0, 100),
	}
}
