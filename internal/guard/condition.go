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

// ConditionConfig holds condition-score thresholds loaded from config/tetik.toml ([condition]).
type ConditionConfig struct {
	MediumSleepMinutes   uint32
	BadSleepMinutes      uint32
	MediumScorecardBelow uint8
	BadScorecardBelow    uint8
	BadConsecutiveLosses uint32

	// Zero values keep the reference behavior (docs/adr/0013).
	SleepOptional        bool          // true: sleep is not scored at all
	LosingStreakCooldown time.Duration // 0: the losing-streak lock never expires
}

// Valid reports whether ConditionConfig satisfies the Rust runtime.rs invariants.
func (c ConditionConfig) Valid() bool {
	return c.BadSleepMinutes < c.MediumSleepMinutes &&
		c.BadScorecardBelow < c.MediumScorecardBelow &&
		c.BadConsecutiveLosses >= 1 &&
		c.LosingStreakCooldown >= 0
}

// TiltConfig holds tilt-protection thresholds loaded from config/tetik.toml ([tilt]).
type TiltConfig struct {
	CooldownAfterStops uint32
	Cooldown           time.Duration
	RevengeWindow      time.Duration
}

// Valid reports whether TiltConfig satisfies the Rust runtime.rs invariants.
func (t TiltConfig) Valid() bool {
	return t.CooldownAfterStops >= 1 && t.Cooldown > 0 && t.RevengeWindow > 0
}

// Condition is the maximum pressure implied by the independently measured inputs.
type Condition uint8

const (
	Good Condition = iota
	Medium
	Bad
)

// String returns the canonical lowercase bucket name matching Rust Condition.
func (c Condition) String() string {
	switch c {
	case Good:
		return "good"
	case Medium:
		return "medium"
	case Bad:
		return "bad"
	default:
		return "unknown"
	}
}

// ConditionInputs are measured by the ledger and harness, never reported by the agent.
type ConditionInputs struct {
	SleptMinutes      *uint32
	ScorecardPassed   *uint8
	ConsecutiveLosses uint32
	NewestLoss        time.Time // close time of the newest loss in the current streak
	Now               time.Time
}

// ScoreCondition applies the configured thresholds monotonically.
func ScoreCondition(in ConditionInputs, cfg ConditionConfig) (Condition, []string) {
	if !cfg.Valid() {
		return Bad, []string{"condition_config_invalid"}
	}
	bucket := Good
	var reasons []string
	switch {
	case cfg.SleepOptional:
		reasons = append(reasons, "sleep_not_required")
	case in.SleptMinutes == nil:
		bucket = Bad
		reasons = append(reasons, "sleep_not_measured")
	case *in.SleptMinutes < cfg.BadSleepMinutes:
		bucket = Bad
		reasons = append(reasons, "sleep_deficit")
	case *in.SleptMinutes < cfg.MediumSleepMinutes:
		bucket = max(bucket, Medium)
		reasons = append(reasons, "sleep_deficit")
	}
	switch {
	case in.ScorecardPassed == nil:
		reasons = append(reasons, "scorecard_not_measured")
	case *in.ScorecardPassed < cfg.BadScorecardBelow:
		bucket = Bad
		reasons = append(reasons, "scorecard_weak")
	case *in.ScorecardPassed < cfg.MediumScorecardBelow:
		bucket = max(bucket, Medium)
		reasons = append(reasons, "scorecard_weak")
	}
	if in.ConsecutiveLosses >= cfg.BadConsecutiveLosses {
		// A missing or impossible close time never expires the lock.
		if cfg.LosingStreakCooldown > 0 && in.NewestLoss.UnixMilli() > 0 && !in.Now.Before(in.NewestLoss.Add(cfg.LosingStreakCooldown)) {
			reasons = append(reasons, "losing_streak_expired")
		} else {
			bucket = Bad
			reasons = append(reasons, "losing_streak")
		}
	}
	return bucket, reasons
}

// Outcome is a closed episode from the ledger, ordered oldest to newest.
type Outcome struct {
	Closed       time.Time
	NetMicroUSDT int64
}

// Tilt reports whether recent losses require a warning or a cooldown.
type Tilt struct {
	Warning bool
	Until   time.Time
}

// ScoreTilt evaluates the configured losing-streak cooldown from closed outcomes.
func ScoreTilt(outcomes []Outcome, now time.Time, cfg TiltConfig) Tilt {
	if !cfg.Valid() {
		return Tilt{}
	}
	var streak uint32
	var newest time.Time
	for i := len(outcomes) - 1; i >= 0; i-- {
		if outcomes[i].NetMicroUSDT >= 0 {
			break
		}
		streak++
		if newest.IsZero() {
			newest = outcomes[i].Closed
		}
	}
	if streak == 0 {
		return Tilt{}
	}
	if streak >= cfg.CooldownAfterStops {
		if until := newest.Add(cfg.Cooldown); now.Before(until) {
			return Tilt{Until: until}
		}
		return Tilt{}
	}
	return Tilt{Warning: true}
}

// StopRecord is the last stopped-out trade for revenge-entry labeling.
type StopRecord struct {
	Direction int64
	Low, High int64
	At        time.Time
}

// IsRevenge labels repeating the stopped direction and zone during the configured revenge window.
func IsRevenge(s StopRecord, direction, price int64, now time.Time, cfg TiltConfig) bool {
	if !cfg.Valid() {
		return false
	}
	return s.Direction == direction && !now.Before(s.At) && now.Sub(s.At) <= cfg.RevengeWindow && price >= min(s.Low, s.High) && price <= max(s.Low, s.High)
}

// NextEntryWaitMinutes returns the minutes until a new entry is allowed (0 if allowed now,
// positive ceiling minutes if in tilt cooldown, or -1 if blocked by Condition::Bad) and the blocking clause.
func NextEntryWaitMinutes(cond Condition, tilt Tilt, now time.Time) (int64, string) {
	if cond == Bad {
		return -1, "condition_bad"
	}
	if !tilt.Until.IsZero() && now.Before(tilt.Until) {
		rem := tilt.Until.Sub(now)
		mins := int64((rem + time.Minute - 1) / time.Minute)
		if mins < 1 {
			mins = 1
		}
		return mins, "tilt_cooldown"
	}
	return 0, ""
}

// MeasureConditionAndTilt reads sleep sessions and closed episode outcomes from
// the SQLite ledger and evaluates Condition and Tilt using configured thresholds.
func MeasureConditionAndTilt(ctx context.Context, db *sql.DB, now time.Time, cCfg ConditionConfig, tCfg TiltConfig) (Condition, []string, Tilt, error) {
	if db == nil {
		return Bad, nil, Tilt{}, errors.New("condition ledger unavailable")
	}
	if !cCfg.Valid() || !tCfg.Valid() {
		return Bad, nil, Tilt{}, errors.New("condition/tilt config invalid")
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
		return Bad, nil, Tilt{}, err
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
		return Bad, nil, Tilt{}, err
	}
	defer rows.Close()

	var outcomes []Outcome
	for rows.Next() {
		var pnl, closedMS int64
		if err := rows.Scan(&pnl, &closedMS); err != nil {
			return Bad, nil, Tilt{}, err
		}
		outcomes = append(outcomes, Outcome{
			Closed:       time.UnixMilli(closedMS),
			NetMicroUSDT: pnl,
		})
	}
	if err := rows.Err(); err != nil {
		return Bad, nil, Tilt{}, err
	}
	for i, j := 0, len(outcomes)-1; i < j; i, j = i+1, j-1 {
		outcomes[i], outcomes[j] = outcomes[j], outcomes[i]
	}

	var losses uint32
	var newestLoss time.Time
	for i := len(outcomes) - 1; i >= 0; i-- {
		if outcomes[i].NetMicroUSDT >= 0 {
			break
		}
		losses++
		if newestLoss.IsZero() {
			newestLoss = outcomes[i].Closed
		}
	}
	bucket, reasons := ScoreCondition(ConditionInputs{
		SleptMinutes:      slept,
		ScorecardPassed:   nil,
		ConsecutiveLosses: losses,
		NewestLoss:        newestLoss,
		Now:               now,
	}, cCfg)
	tilt := ScoreTilt(outcomes, now, tCfg)
	return bucket, reasons, tilt, nil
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
