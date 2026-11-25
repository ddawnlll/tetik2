package guard

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"
)

const (
	sleepWindowMS   = 24 * 60 * 60 * 1000
	outcomeRowLimit = 20
)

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

// MeasureConditionAndTilt reads sleep sessions and closed episode outcomes from
// the SQLite ledger and evaluates Condition and Tilt, matching Rust agent::condition.
func MeasureConditionAndTilt(ctx context.Context, db *sql.DB, now time.Time) (Condition, Tilt, error) {
	if db == nil {
		return Bad, Tilt{}, errors.New("condition ledger unavailable")
	}
	endMS := now.UnixMilli()
	startMS := endMS - sleepWindowMS

	var sleepCount, overlapMS int64
	if err := db.QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(SUM(MIN(ended_ms, ?) - MAX(started_ms, ?)), 0)
		FROM sessions
		WHERE reason = 'sleep' AND ended_ms IS NOT NULL
		  AND ended_ms > ? AND started_ms < ?`,
		endMS, startMS, startMS, endMS,
	).Scan(&sleepCount, &overlapMS); err != nil {
		return Bad, Tilt{}, err
	}
	var slept *uint32
	if sleepCount > 0 {
		if overlapMS < 0 {
			overlapMS = 0
		}
		mins := overlapMS / 60_000
		if mins > math.MaxUint32 {
			mins = math.MaxUint32
		}
		v := uint32(mins)
		slept = &v
	}

	rows, err := db.QueryContext(ctx, `
		SELECT pnl_micro_usd, closed_ms
		FROM episodes
		WHERE closed_ms IS NOT NULL AND pnl_micro_usd IS NOT NULL
		ORDER BY closed_ms DESC, id DESC
		LIMIT ?`, outcomeRowLimit)
	if err != nil {
		return Bad, Tilt{}, err
	}
	defer rows.Close()

	var outcomes []Outcome
	for rows.Next() {
		var pnl, closedMS int64
		if err := rows.Scan(&pnl, &closedMS); err != nil {
			return Bad, Tilt{}, err
		}
		outcomes = append(outcomes, Outcome{
			Closed:       time.UnixMilli(closedMS),
			NetMicroUSDT: pnl,
		})
	}
	if err := rows.Err(); err != nil {
		return Bad, Tilt{}, err
	}
	for i, j := 0, len(outcomes)-1; i < j; i, j = i+1, j-1 {
		outcomes[i], outcomes[j] = outcomes[j], outcomes[i]
	}

	var losses uint32
	for i := len(outcomes) - 1; i >= 0; i-- {
		if outcomes[i].NetMicroUSDT >= 0 {
			break
		}
		losses++
	}
	bucket, _ := ScoreCondition(ConditionInputs{
		SleptMinutes:      slept,
		ScorecardPassed:   nil,
		ConsecutiveLosses: losses,
	})
	tilt := ScoreTilt(outcomes, now)
	return bucket, tilt, nil
}

func isNewRiskEntry(c Call, position int64) bool {
	if c.Tool != "place_order" || reducing(c) {
		return false
	}
	s := side(c.Args["side"])
	if s == 0 {
		return true
	}
	if position > 0 && s < 0 || position < 0 && s > 0 {
		return false
	}
	return true
}
