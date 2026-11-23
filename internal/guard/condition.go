package guard

import "time"

// Condition is the maximum pressure implied by the independently measured inputs.
type Condition uint8

const (
	Good Condition = iota
	Medium
	Bad
)

// ConditionInputs leaves missing measurements nil rather than inventing a score.
type ConditionInputs struct {
	SleptMinutes      *uint32
	ScorecardPassed   *uint8
	ConsecutiveLosses uint32
}

// ScoreCondition evaluates the reference condition thresholds and explains missing inputs.
func ScoreCondition(in ConditionInputs) (Condition, []string) {
	bucket := Good
	var reasons []string
	switch {
	case in.SleptMinutes == nil:
		bucket = Bad
		reasons = append(reasons, "sleep_not_measured")
	case *in.SleptMinutes < 240:
		bucket = Bad
		reasons = append(reasons, "sleep_deficit")
	case *in.SleptMinutes < 300:
		bucket = Medium
		reasons = append(reasons, "sleep_deficit")
	}
	switch {
	case in.ScorecardPassed == nil:
		reasons = append(reasons, "scorecard_not_measured")
	case *in.ScorecardPassed < 3:
		bucket = Bad
		reasons = append(reasons, "scorecard_weak")
	case *in.ScorecardPassed < 5:
		bucket = max(bucket, Medium)
		reasons = append(reasons, "scorecard_weak")
	}
	if in.ConsecutiveLosses >= 3 {
		bucket = Bad
		reasons = append(reasons, "losing_streak")
	}
	return bucket, reasons
}

// Outcome is a closed episode, fees included.
type Outcome struct {
	Closed       time.Time
	NetMicroUSDT int64
}

// Tilt describes the warning or cooldown from consecutive losing episodes.
type Tilt struct {
	Warning bool
	Until   time.Time
}

// ScoreTilt evaluates outcomes supplied oldest to newest.
func ScoreTilt(outcomes []Outcome, now time.Time) Tilt {
	if len(outcomes) == 0 || outcomes[len(outcomes)-1].NetMicroUSDT >= 0 {
		return Tilt{}
	}
	if len(outcomes) == 1 || outcomes[len(outcomes)-2].NetMicroUSDT >= 0 {
		return Tilt{Warning: true}
	}
	until := outcomes[len(outcomes)-1].Closed.Add(30 * time.Minute)
	if now.Before(until) {
		return Tilt{Until: until}
	}
	return Tilt{}
}

// StopRecord describes the zone of a stopped-out episode.
type StopRecord struct {
	Direction, Low, High int64
	At                   time.Time
}

// IsRevenge labels repeating the stopped direction and zone during the next 15 minutes.
func IsRevenge(s StopRecord, direction, price int64, now time.Time) bool {
	return s.Direction == direction && !now.Before(s.At) && now.Sub(s.At) <= 15*time.Minute && price >= min(s.Low, s.High) && price <= max(s.Low, s.High)
}
