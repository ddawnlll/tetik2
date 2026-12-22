package config

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/pelletier/go-toml/v2"
	"tetik/internal/guard"
)

// DefaultConditionConfig matches Rust crates/config/src/runtime.rs ConditionCfg::default.
func DefaultConditionConfig() guard.ConditionConfig {
	return guard.ConditionConfig{
		MediumSleepMinutes:   300,
		BadSleepMinutes:      240,
		MediumScorecardBelow: 5,
		BadScorecardBelow:    3,
		BadConsecutiveLosses: 3,
	}
}

// DefaultTiltConfig matches Rust crates/config/src/runtime.rs TiltCfg::default.
func DefaultTiltConfig() guard.TiltConfig {
	return guard.TiltConfig{
		CooldownAfterStops: 2,
		Cooldown:           30 * time.Minute,
		RevengeWindow:      15 * time.Minute,
	}
}

// DefaultFees matches Rust crates/config/src/runtime.rs FeesCfg::default.
func DefaultFees() guard.FeeSchedule {
	return guard.FeeSchedule{
		MakerBPS: DefaultMakerBPS,
		TakerBPS: DefaultTakerBPS,
	}
}

// GuardRuntimeConfig bundles [fees], [condition], and [tilt] settings loaded from tetik.toml.
type GuardRuntimeConfig struct {
	Fees      guard.FeeSchedule
	Condition guard.ConditionConfig
	Tilt      guard.TiltConfig
}

type rawGuardRuntimeFile struct {
	Fees *struct {
		MakerBPS *int64 `toml:"maker_bps"`
		TakerBPS *int64 `toml:"taker_bps"`
	} `toml:"fees"`
	Condition *struct {
		MediumSleepMinutes   *int64  `toml:"medium_sleep_minutes"`
		BadSleepMinutes      *int64  `toml:"bad_sleep_minutes"`
		MediumScorecardBelow *int64  `toml:"medium_scorecard_below"`
		BadScorecardBelow    *int64  `toml:"bad_scorecard_below"`
		BadConsecutiveLosses *int64  `toml:"bad_consecutive_losses"`
		RequireSleep         *bool   `toml:"require_sleep"`
		LosingStreakCooldown *string `toml:"losing_streak_cooldown"`
	} `toml:"condition"`
	Tilt *struct {
		CooldownAfterStops *int64  `toml:"cooldown_after_stops"`
		Cooldown           *string `toml:"cooldown"`
		RevengeWindow      *string `toml:"revenge_window"`
	} `toml:"tilt"`
}

// LoadGuardRuntime reads and validates [fees], [condition], and [tilt] from tetik.toml in dir.
func LoadGuardRuntime(dir string) (GuardRuntimeConfig, error) {
	data, err := os.ReadFile(filepath.Join(dir, "tetik.toml"))
	if err != nil {
		return GuardRuntimeConfig{}, err
	}
	return ParseGuardRuntime(data)
}

// ParseGuardRuntime parses and validates [fees], [condition], and [tilt] from tetik.toml bytes,
// matching Rust crates/config/src/runtime.rs defaults and range invariants.
func ParseGuardRuntime(data []byte) (GuardRuntimeConfig, error) {
	var raw rawGuardRuntimeFile
	if err := toml.Unmarshal(data, &raw); err != nil {
		return GuardRuntimeConfig{}, err
	}
	out := GuardRuntimeConfig{
		Fees:      DefaultFees(),
		Condition: DefaultConditionConfig(),
		Tilt:      DefaultTiltConfig(),
	}
	if raw.Fees != nil {
		if raw.Fees.MakerBPS != nil {
			if *raw.Fees.MakerBPS < 0 || *raw.Fees.MakerBPS > 10_000 {
				return GuardRuntimeConfig{}, errors.New("fees.maker_bps out of range")
			}
			out.Fees.MakerBPS = uint32(*raw.Fees.MakerBPS)
		}
		if raw.Fees.TakerBPS != nil {
			if *raw.Fees.TakerBPS < 0 || *raw.Fees.TakerBPS > 10_000 {
				return GuardRuntimeConfig{}, errors.New("fees.taker_bps out of range")
			}
			out.Fees.TakerBPS = uint32(*raw.Fees.TakerBPS)
		}
	}
	if raw.Condition != nil {
		if raw.Condition.MediumSleepMinutes != nil {
			if *raw.Condition.MediumSleepMinutes < 0 || *raw.Condition.MediumSleepMinutes > math.MaxUint32 {
				return GuardRuntimeConfig{}, errors.New("condition.medium_sleep_minutes out of range")
			}
			out.Condition.MediumSleepMinutes = uint32(*raw.Condition.MediumSleepMinutes)
		}
		if raw.Condition.BadSleepMinutes != nil {
			if *raw.Condition.BadSleepMinutes < 0 || *raw.Condition.BadSleepMinutes > math.MaxUint32 {
				return GuardRuntimeConfig{}, errors.New("condition.bad_sleep_minutes out of range")
			}
			out.Condition.BadSleepMinutes = uint32(*raw.Condition.BadSleepMinutes)
		}
		if raw.Condition.MediumScorecardBelow != nil {
			if *raw.Condition.MediumScorecardBelow < 0 || *raw.Condition.MediumScorecardBelow > math.MaxUint8 {
				return GuardRuntimeConfig{}, errors.New("condition.medium_scorecard_below out of range")
			}
			out.Condition.MediumScorecardBelow = uint8(*raw.Condition.MediumScorecardBelow)
		}
		if raw.Condition.BadScorecardBelow != nil {
			if *raw.Condition.BadScorecardBelow < 0 || *raw.Condition.BadScorecardBelow > math.MaxUint8 {
				return GuardRuntimeConfig{}, errors.New("condition.bad_scorecard_below out of range")
			}
			out.Condition.BadScorecardBelow = uint8(*raw.Condition.BadScorecardBelow)
		}
		if raw.Condition.BadConsecutiveLosses != nil {
			if *raw.Condition.BadConsecutiveLosses < 0 || *raw.Condition.BadConsecutiveLosses > math.MaxUint32 {
				return GuardRuntimeConfig{}, errors.New("condition.bad_consecutive_losses out of range")
			}
			out.Condition.BadConsecutiveLosses = uint32(*raw.Condition.BadConsecutiveLosses)
		}
		if raw.Condition.RequireSleep != nil {
			out.Condition.SleepOptional = !*raw.Condition.RequireSleep
		}
		if raw.Condition.LosingStreakCooldown != nil {
			d, err := time.ParseDuration(*raw.Condition.LosingStreakCooldown)
			if err != nil || d < 0 {
				return GuardRuntimeConfig{}, errors.New("condition.losing_streak_cooldown must be a duration of zero or more")
			}
			out.Condition.LosingStreakCooldown = d
		}
	}
	if out.Condition.BadSleepMinutes >= out.Condition.MediumSleepMinutes {
		return GuardRuntimeConfig{}, errors.New("condition.bad_sleep_minutes must be below medium_sleep_minutes")
	}
	if out.Condition.BadScorecardBelow >= out.Condition.MediumScorecardBelow {
		return GuardRuntimeConfig{}, errors.New("condition.bad_scorecard_below must be below medium_scorecard_below")
	}
	if out.Condition.BadConsecutiveLosses == 0 {
		return GuardRuntimeConfig{}, errors.New("condition.bad_consecutive_losses must be at least 1")
	}

	if raw.Tilt != nil {
		if raw.Tilt.CooldownAfterStops != nil {
			if *raw.Tilt.CooldownAfterStops < 0 || *raw.Tilt.CooldownAfterStops > math.MaxUint32 {
				return GuardRuntimeConfig{}, errors.New("tilt.cooldown_after_stops out of range")
			}
			out.Tilt.CooldownAfterStops = uint32(*raw.Tilt.CooldownAfterStops)
		}
		if raw.Tilt.Cooldown != nil {
			d, err := time.ParseDuration(*raw.Tilt.Cooldown)
			if err != nil {
				return GuardRuntimeConfig{}, errors.New("tilt.cooldown invalid duration")
			}
			out.Tilt.Cooldown = d
		}
		if raw.Tilt.RevengeWindow != nil {
			d, err := time.ParseDuration(*raw.Tilt.RevengeWindow)
			if err != nil {
				return GuardRuntimeConfig{}, errors.New("tilt.revenge_window invalid duration")
			}
			out.Tilt.RevengeWindow = d
		}
	}
	if out.Tilt.CooldownAfterStops == 0 {
		return GuardRuntimeConfig{}, errors.New("tilt.cooldown_after_stops must be at least 1")
	}
	if out.Tilt.Cooldown <= 0 || out.Tilt.RevengeWindow <= 0 {
		return GuardRuntimeConfig{}, errors.New("tilt.cooldown and revenge_window must be greater than 0")
	}
	return out, nil
}

// Exchange limit of one kline request, minus the open candle and one spare.
const maxBackfillCandles = 1498

// Resilience bounds how the paper loop rides out feed and model outages.
type Resilience struct {
	RetryBase, RetryMax time.Duration
	MaxBackfillCandles  int
}

// LoadResilience reads and validates [resilience] from tetik.toml in dir.
func LoadResilience(dir string) (Resilience, error) {
	data, err := os.ReadFile(filepath.Join(dir, "tetik.toml"))
	if err != nil {
		return Resilience{}, err
	}
	return ParseResilience(data)
}

// ParseResilience parses [resilience]; absent keys keep the documented defaults.
func ParseResilience(data []byte) (Resilience, error) {
	var raw struct {
		Resilience struct {
			RetryBase          *string `toml:"retry_base"`
			RetryMax           *string `toml:"retry_max"`
			MaxBackfillCandles *int64  `toml:"max_backfill_candles"`
		} `toml:"resilience"`
	}
	if err := toml.Unmarshal(data, &raw); err != nil {
		return Resilience{}, err
	}
	out := Resilience{RetryBase: 5 * time.Second, RetryMax: 5 * time.Minute, MaxBackfillCandles: 1000}
	for _, key := range []struct {
		name  string
		value *string
		dst   *time.Duration
	}{{"retry_base", raw.Resilience.RetryBase, &out.RetryBase}, {"retry_max", raw.Resilience.RetryMax, &out.RetryMax}} {
		if key.value == nil {
			continue
		}
		d, err := time.ParseDuration(*key.value)
		if err != nil {
			return Resilience{}, errors.New("resilience." + key.name + " invalid duration")
		}
		*key.dst = d
	}
	if out.RetryBase < time.Second || out.RetryMax < out.RetryBase {
		return Resilience{}, errors.New("resilience.retry_base must be at least 1s and not above retry_max")
	}
	if n := raw.Resilience.MaxBackfillCandles; n != nil {
		if *n < 1 || *n > maxBackfillCandles {
			return Resilience{}, errors.New("resilience.max_backfill_candles out of range")
		}
		out.MaxBackfillCandles = int(*n)
	}
	return out, nil
}

// LoadWake reads and validates [wake] from tetik.toml in dir.
func LoadWake(dir string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "tetik.toml"))
	if err != nil {
		return nil, err
	}
	return ParseWake(data)
}

// ParseWake returns the candle closes that wake the Trader. An absent key means
// 1h and 4h; an empty list is an error, because the Trader would never wake.
func ParseWake(data []byte) ([]string, error) {
	var raw struct {
		Wake struct {
			OnClose *[]string `toml:"on_close"`
		} `toml:"wake"`
	}
	if err := toml.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	if raw.Wake.OnClose == nil {
		return []string{"1h", "4h"}, nil
	}
	frames := *raw.Wake.OnClose
	if len(frames) == 0 {
		return nil, errors.New("wake.on_close must not be empty")
	}
	for i, frame := range frames {
		switch frame {
		case "1m", "5m", "15m", "1h", "4h":
		default:
			return nil, errors.New("wake.on_close allows only 1m, 5m, 15m, 1h and 4h")
		}
		if slices.Contains(frames[:i], frame) {
			return nil, errors.New("wake.on_close has a duplicate")
		}
	}
	return frames, nil
}
