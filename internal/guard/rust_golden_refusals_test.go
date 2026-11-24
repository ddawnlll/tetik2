package guard

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"
)

type refusalsGoldenFile struct {
	TiltCases []struct {
		Name     string `json:"name"`
		Outcomes []struct {
			ClosedMS     int64 `json:"closed_ms"`
			NetMicroUSDT int64 `json:"net_micro_usdt"`
		} `json:"outcomes"`
		NowMS    int64 `json:"now_ms"`
		Expected struct {
			State       string `json:"state"`
			UntilMS     *int64 `json:"until_ms"`
			EntryClause string `json:"entry_clause"`
		} `json:"expected"`
	} `json:"tilt_cases"`
	RevengeCases []struct {
		Name        string `json:"name"`
		StopSide    string `json:"stop_side"`
		ZoneLow     int64  `json:"zone_low"`
		ZoneHigh    int64  `json:"zone_high"`
		StoppedAtMS int64  `json:"stopped_at_ms"`
		EntrySide   string `json:"entry_side"`
		PriceTicks  int64  `json:"price_ticks"`
		NowMS       int64  `json:"now_ms"`
		Expected    bool   `json:"expected"`
	} `json:"revenge_cases"`
	ConditionCases []struct {
		Name              string  `json:"name"`
		SleptMinutes      *uint32 `json:"slept_minutes"`
		ScorecardPassed   *uint8  `json:"scorecard_passed"`
		ConsecutiveLosses uint32  `json:"consecutive_losses"`
		Expected          struct {
			Bucket  string   `json:"bucket"`
			Reasons []string `json:"reasons"`
		} `json:"expected"`
	} `json:"condition_cases"`
	ConditionMediumQtyCases []struct {
		Name               string `json:"name"`
		RequestedLots      int64  `json:"requested_lots"`
		ExpectedAllowed    bool   `json:"expected_allowed"`
		ExpectedClause     string `json:"expected_clause"`
		ExpectedScaledLots int64  `json:"expected_scaled_lots"`
	} `json:"condition_medium_qty_cases"`
	FeeGateDirectCases []struct {
		Name          string `json:"name"`
		FeeMicroUSDT  int64  `json:"fee_micro_usdt"`
		RiskMicroUSDT int64  `json:"risk_micro_usdt"`
		MaxFeeToRisk  string `json:"max_fee_to_risk"`
		ExpectedOK    bool   `json:"expected_ok"`
		ExpectedCode  string `json:"expected_code"`
	} `json:"fee_gate_direct_cases"`
	FeeGateMeasureCases []struct {
		Name                  string `json:"name"`
		Kind                  string `json:"kind"`
		QtyLots               int64  `json:"qty_lots"`
		EntryTicks            int64  `json:"entry_ticks"`
		StopTicks             int64  `json:"stop_ticks"`
		EntryBPS              uint32 `json:"entry_bps"`
		ExitBPS               uint32 `json:"exit_bps"`
		Measured              bool   `json:"measured"`
		RoundTripFeeMicroUSDT int64  `json:"round_trip_fee_micro_usdt"`
		RiskMicroUSDT         int64  `json:"risk_micro_usdt"`
		ExpectedOK            bool   `json:"expected_ok"`
		ExpectedCode          string `json:"expected_code"`
	} `json:"fee_gate_measure_cases"`
}

func loadRefusalsGolden(t *testing.T) refusalsGoldenFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "rust", "refusals.json"))
	if err != nil {
		t.Fatalf("read refusals golden: %v", err)
	}
	var g refusalsGoldenFile
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatalf("unmarshal refusals golden: %v", err)
	}
	return g
}

func parseGoldenFloat(s string) float64 {
	switch s {
	case "NaN":
		return math.NaN()
	case "Inf":
		return math.Inf(1)
	case "-Inf":
		return math.Inf(-1)
	default:
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			panic(err)
		}
		return v
	}
}

func TestRustGoldenTiltAndRevenge(t *testing.T) {
	g := loadRefusalsGolden(t)
	for _, tc := range g.TiltCases {
		t.Run(tc.Name, func(t *testing.T) {
			outcomes := make([]Outcome, 0, len(tc.Outcomes))
			for _, o := range tc.Outcomes {
				outcomes = append(outcomes, Outcome{
					Closed:       time.UnixMilli(o.ClosedMS),
					NetMicroUSDT: o.NetMicroUSDT,
				})
			}
			got := ScoreTilt(outcomes, time.UnixMilli(tc.NowMS))
			var state string
			var until *int64
			switch {
			case !got.Until.IsZero():
				state = "cooldown"
				ms := got.Until.UnixMilli()
				until = &ms
			case got.Warning:
				state = "warn"
			default:
				state = "none"
			}
			if state != tc.Expected.State {
				t.Errorf("ScoreTilt state = %q, want %q", state, tc.Expected.State)
			}
			if (until == nil) != (tc.Expected.UntilMS == nil) || (until != nil && *until != *tc.Expected.UntilMS) {
				t.Errorf("ScoreTilt until_ms = %v, want %v", until, tc.Expected.UntilMS)
			}
		})
	}

	sideDir := func(s string) int64 {
		if s == "long" {
			return 1
		}
		return -1
	}
	for _, tc := range g.RevengeCases {
		t.Run(tc.Name, func(t *testing.T) {
			stop := StopRecord{
				Direction: sideDir(tc.StopSide),
				Low:       tc.ZoneLow,
				High:      tc.ZoneHigh,
				At:        time.UnixMilli(tc.StoppedAtMS),
			}
			got := IsRevenge(stop, sideDir(tc.EntrySide), tc.PriceTicks, time.UnixMilli(tc.NowMS))
			if got != tc.Expected {
				t.Errorf("IsRevenge = %v, want %v", got, tc.Expected)
			}
		})
	}
}

func TestRustGoldenCondition(t *testing.T) {
	g := loadRefusalsGolden(t)
	bucketName := func(c Condition) string {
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
	for _, tc := range g.ConditionCases {
		t.Run(tc.Name, func(t *testing.T) {
			gotBucket, gotReasons := ScoreCondition(ConditionInputs{
				SleptMinutes:      tc.SleptMinutes,
				ScorecardPassed:   tc.ScorecardPassed,
				ConsecutiveLosses: tc.ConsecutiveLosses,
			})
			if gotReasons == nil {
				gotReasons = []string{}
			}
			wantReasons := tc.Expected.Reasons
			if wantReasons == nil {
				wantReasons = []string{}
			}
			if !reflect.DeepEqual(gotReasons, wantReasons) {
				t.Errorf("ScoreCondition reasons = %v, want %v", gotReasons, wantReasons)
			}
			if tc.Name == "condition_sleep_bad_scorecard_medium" {
				// ADR 0001: Rust crates/guard/src/condition.rs:42 erroneously overwrites
				// Condition::Bad with Condition::Medium; Go preserves Bad monotonically.
				if tc.Expected.Bucket != "medium" {
					t.Fatalf("unexpected Rust golden bucket %q for ADR 0001 case", tc.Expected.Bucket)
				}
				if gotBucket != Bad {
					t.Errorf("ADR 0001: ScoreCondition bucket = %q, want %q", bucketName(gotBucket), "bad")
				}
				return
			}
			if bucketName(gotBucket) != tc.Expected.Bucket {
				t.Errorf("ScoreCondition bucket = %q, want %q", bucketName(gotBucket), tc.Expected.Bucket)
			}
		})
	}
}

func TestRustGoldenFeeGate(t *testing.T) {
	g := loadRefusalsGolden(t)
	for _, tc := range g.FeeGateDirectCases {
		t.Run(tc.Name, func(t *testing.T) {
			got := CheckFeeToRisk(tc.FeeMicroUSDT, tc.RiskMicroUSDT, parseGoldenFloat(tc.MaxFeeToRisk))
			if got.Allowed() != tc.ExpectedOK || got.Clause != tc.ExpectedCode {
				t.Errorf("CheckFeeToRisk(%d, %d, %s) = {ok:%v clause:%q}, want {ok:%v clause:%q}",
					tc.FeeMicroUSDT, tc.RiskMicroUSDT, tc.MaxFeeToRisk,
					got.Allowed(), got.Clause, tc.ExpectedOK, tc.ExpectedCode)
			}
		})
	}

	now := time.UnixMilli(1_760_000_000_000)
	for _, tc := range g.FeeGateMeasureCases {
		t.Run(tc.Name, func(t *testing.T) {
			var pf Preflight
			verdict := pf.Grant(
				Order{
					Direction: 1,
					Lots:      tc.QtyLots,
					Entry:     tc.EntryTicks,
					Stop:      tc.StopTicks,
					Leverage:  5,
					Kind:      tc.Kind,
				},
				PreflightView{
					Version:    1,
					ATR15Ticks: 1, // small ATR so stop_inside_noise does not mask fee gate
				},
				now,
			)
			if !tc.Measured {
				// Zero stop distance: Preflight.Grant rejects stop_invalid before fee measurement,
				// matching Rust preflight.rs:193-195, and CheckFeeToRisk(fee, 0, 0.20) returns fee_to_risk_unmeasurable.
				if verdict.Clause != "stop_invalid" {
					t.Errorf("Preflight.Grant(zero stop) = %q, want stop_invalid", verdict.Clause)
				}
				direct := CheckFeeToRisk(0, 0, 0.20)
				if direct.Clause != tc.ExpectedCode {
					t.Errorf("CheckFeeToRisk(0, 0, 0.20) = %q, want %q", direct.Clause, tc.ExpectedCode)
				}
				return
			}
			if verdict.Allowed() != tc.ExpectedOK || verdict.Clause != tc.ExpectedCode {
				t.Errorf("Preflight.Grant = {ok:%v clause:%q}, want {ok:%v clause:%q}",
					verdict.Allowed(), verdict.Clause, tc.ExpectedOK, tc.ExpectedCode)
			}
		})
	}
}
