package config_test

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"tetik/internal/config"
)

func TestLoadGuardRuntimeFromShippedConfig(t *testing.T) {
	grc, err := config.LoadGuardRuntime(filepath.Join("..", "..", "config"))
	if err != nil {
		t.Fatalf("LoadGuardRuntime(config): %v", err)
	}
	if grc.Fees != config.DefaultFees() {
		t.Fatalf("fees = %+v, want %+v", grc.Fees, config.DefaultFees())
	}
	condition := config.DefaultConditionConfig()
	condition.SleepOptional = true
	condition.LosingStreakCooldown = 24 * time.Hour
	if grc.Condition != condition {
		t.Fatalf("condition = %+v, want %+v", grc.Condition, condition)
	}
	if grc.Tilt != config.DefaultTiltConfig() {
		t.Fatalf("tilt = %+v, want %+v", grc.Tilt, config.DefaultTiltConfig())
	}
}

func TestParseGuardRuntimeCustomAndValidation(t *testing.T) {
	// Defaults when sections are omitted.
	def, err := config.ParseGuardRuntime([]byte("symbol = \"BTCUSDT\"\n"))
	if err != nil {
		t.Fatalf("ParseGuardRuntime defaults: %v", err)
	}
	if def.Condition != config.DefaultConditionConfig() || def.Tilt != config.DefaultTiltConfig() {
		t.Fatalf("defaults mismatch: %+v", def)
	}

	// Custom valid [condition] and [tilt].
	custom, err := config.ParseGuardRuntime([]byte(`
[condition]
medium_sleep_minutes = 360
bad_sleep_minutes = 180
medium_scorecard_below = 6
bad_scorecard_below = 4
bad_consecutive_losses = 2

[tilt]
cooldown_after_stops = 3
cooldown = "45m"
revenge_window = "20m"
`))
	if err != nil {
		t.Fatalf("ParseGuardRuntime custom: %v", err)
	}
	if custom.Condition.MediumSleepMinutes != 360 || custom.Condition.BadSleepMinutes != 180 ||
		custom.Condition.MediumScorecardBelow != 6 || custom.Condition.BadScorecardBelow != 4 ||
		custom.Condition.BadConsecutiveLosses != 2 {
		t.Fatalf("custom condition = %+v", custom.Condition)
	}
	if custom.Tilt.CooldownAfterStops != 3 || custom.Tilt.Cooldown != 45*time.Minute || custom.Tilt.RevengeWindow != 20*time.Minute {
		t.Fatalf("custom tilt = %+v", custom.Tilt)
	}

	// Validation errors matching Rust crates/config/src/runtime.rs.
	invalid := []struct {
		name string
		toml string
	}{
		{"bad_sleep_eq_medium", "[condition]\nmedium_sleep_minutes = 240\nbad_sleep_minutes = 240\n"},
		{"bad_sleep_gt_medium", "[condition]\nmedium_sleep_minutes = 240\nbad_sleep_minutes = 300\n"},
		{"bad_scorecard_eq_medium", "[condition]\nmedium_scorecard_below = 4\nbad_scorecard_below = 4\n"},
		{"bad_scorecard_gt_medium", "[condition]\nmedium_scorecard_below = 3\nbad_scorecard_below = 5\n"},
		{"zero_bad_consecutive_losses", "[condition]\nbad_consecutive_losses = 0\n"},
		{"negative_losing_streak_cooldown", "[condition]\nlosing_streak_cooldown = \"-1h\"\n"},
		{"bad_losing_streak_cooldown", "[condition]\nlosing_streak_cooldown = \"24\"\n"},
		{"bad_require_sleep", "[condition]\nrequire_sleep = \"no\"\n"},
		{"zero_cooldown_after_stops", "[tilt]\ncooldown_after_stops = 0\n"},
		{"zero_cooldown", "[tilt]\ncooldown = \"0s\"\n"},
		{"negative_cooldown", "[tilt]\ncooldown = \"-5m\"\n"},
		{"zero_revenge_window", "[tilt]\nrevenge_window = \"0s\"\n"},
		{"invalid_duration", "[tilt]\ncooldown = \"notaduration\"\n"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := config.ParseGuardRuntime([]byte(tc.toml)); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestParseConditionPolicyKeys(t *testing.T) {
	for _, tc := range []struct {
		name, toml    string
		sleepOptional bool
		cooldown      time.Duration
	}{
		{"absent", "[condition]\nbad_consecutive_losses = 3\n", false, 0},
		{"both_set", "[condition]\nrequire_sleep = false\nlosing_streak_cooldown = \"24h\"\n", true, 24 * time.Hour},
		{"sleep_required", "[condition]\nrequire_sleep = true\nlosing_streak_cooldown = \"0s\"\n", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := config.ParseGuardRuntime([]byte(tc.toml))
			if err != nil {
				t.Fatal(err)
			}
			if got.Condition.SleepOptional != tc.sleepOptional || got.Condition.LosingStreakCooldown != tc.cooldown {
				t.Fatalf("condition = %+v", got.Condition)
			}
		})
	}
}

func TestResilienceConfig(t *testing.T) {
	want := config.Resilience{RetryBase: 5 * time.Second, RetryMax: 5 * time.Minute, MaxBackfillCandles: 1000}
	shipped, err := config.LoadResilience(filepath.Join("..", "..", "config"))
	if err != nil || shipped != want {
		t.Fatalf("shipped = %+v, %v", shipped, err)
	}
	if absent, err := config.ParseResilience([]byte("[runtime]\n")); err != nil || absent != want {
		t.Fatalf("absent = %+v, %v", absent, err)
	}
	custom, err := config.ParseResilience([]byte("[resilience]\nretry_base = \"1s\"\nretry_max = \"1m\"\nmax_backfill_candles = 60\n"))
	if err != nil || custom != (config.Resilience{RetryBase: time.Second, RetryMax: time.Minute, MaxBackfillCandles: 60}) {
		t.Fatalf("custom = %+v, %v", custom, err)
	}
	for _, bad := range []string{`retry_base = "0s"`, `retry_base = "-5s"`, `retry_base = "999ms"`, `retry_base = "5"`, `retry_max = "1s"`, `retry_max = "soon"`, `max_backfill_candles = 0`, `max_backfill_candles = 1499`} {
		if _, err := config.ParseResilience([]byte("[resilience]\n" + bad + "\n")); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestWakeConfig(t *testing.T) {
	want := []string{"1h", "4h"}
	shipped, err := config.LoadWake(filepath.Join("..", "..", "config"))
	if err != nil || !slices.Equal(shipped, want) {
		t.Fatalf("shipped = %v, %v", shipped, err)
	}
	if absent, err := config.ParseWake([]byte("[runtime]\n")); err != nil || !slices.Equal(absent, want) {
		t.Fatalf("absent = %v, %v", absent, err)
	}
	if all, err := config.ParseWake([]byte(`wake = { on_close = ["1m", "5m", "15m", "1h", "4h"] }`)); err != nil || len(all) != 5 {
		t.Fatalf("all = %v, %v", all, err)
	}
	for _, bad := range []string{`[]`, `["2h"]`, `["1h", ""]`, `["1h", "1h"]`, `"1h"`} {
		if _, err := config.ParseWake([]byte("[wake]\non_close = " + bad + "\n")); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
