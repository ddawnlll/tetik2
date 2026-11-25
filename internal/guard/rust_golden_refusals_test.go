package guard

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	_ "modernc.org/sqlite"
	"tetik/internal/ledger"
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
	CustomThresholds struct {
		ConditionConfig struct {
			MediumSleepMinutes   uint32 `json:"medium_sleep_minutes"`
			BadSleepMinutes      uint32 `json:"bad_sleep_minutes"`
			MediumScorecardBelow uint8  `json:"medium_scorecard_below"`
			BadScorecardBelow    uint8  `json:"bad_scorecard_below"`
			BadConsecutiveLosses uint32 `json:"bad_consecutive_losses"`
		} `json:"condition_config"`
		TiltConfig struct {
			CooldownAfterStops uint32 `json:"cooldown_after_stops"`
			CooldownMS         int64  `json:"cooldown_ms"`
			RevengeWindowMS    int64  `json:"revenge_window_ms"`
		} `json:"tilt_config"`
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
		RevengeCase struct {
			Name        string `json:"name"`
			StopSide    string `json:"stop_side"`
			ZoneLow     int64  `json:"zone_low"`
			ZoneHigh    int64  `json:"zone_high"`
			StoppedAtMS int64  `json:"stopped_at_ms"`
			EntrySide   string `json:"entry_side"`
			PriceTicks  int64  `json:"price_ticks"`
			NowMS       int64  `json:"now_ms"`
			Expected    bool   `json:"expected"`
		} `json:"revenge_case"`
	} `json:"custom_thresholds"`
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

func testDefaultConditionConfig() ConditionConfig {
	return ConditionConfig{
		MediumSleepMinutes:   300,
		BadSleepMinutes:      240,
		MediumScorecardBelow: 5,
		BadScorecardBelow:    3,
		BadConsecutiveLosses: 3,
	}
}

func testDefaultTiltConfig() TiltConfig {
	return TiltConfig{
		CooldownAfterStops: 2,
		Cooldown:           30 * time.Minute,
		RevengeWindow:      15 * time.Minute,
	}
}

func TestRustGoldenTiltAndRevenge(t *testing.T) {
	g := loadRefusalsGolden(t)
	tCfg := testDefaultTiltConfig()
	for _, tc := range g.TiltCases {
		t.Run(tc.Name, func(t *testing.T) {
			outcomes := make([]Outcome, 0, len(tc.Outcomes))
			for _, o := range tc.Outcomes {
				outcomes = append(outcomes, Outcome{
					Closed:       time.UnixMilli(o.ClosedMS),
					NetMicroUSDT: o.NetMicroUSDT,
				})
			}
			got := ScoreTilt(outcomes, time.UnixMilli(tc.NowMS), tCfg)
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
			got := IsRevenge(stop, sideDir(tc.EntrySide), tc.PriceTicks, time.UnixMilli(tc.NowMS), tCfg)
			if got != tc.Expected {
				t.Errorf("IsRevenge = %v, want %v", got, tc.Expected)
			}
		})
	}
}

func TestRustGoldenCondition(t *testing.T) {
	g := loadRefusalsGolden(t)
	cCfg := testDefaultConditionConfig()
	for _, tc := range g.ConditionCases {
		t.Run(tc.Name, func(t *testing.T) {
			gotBucket, gotReasons := ScoreCondition(ConditionInputs{
				SleptMinutes:      tc.SleptMinutes,
				ScorecardPassed:   tc.ScorecardPassed,
				ConsecutiveLosses: tc.ConsecutiveLosses,
			}, cCfg)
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
			if gotBucket.String() != tc.Expected.Bucket {
				t.Errorf("ScoreCondition bucket = %q, want %q", gotBucket.String(), tc.Expected.Bucket)
			}
		})
	}
}

func TestRustGoldenCustomThresholds(t *testing.T) {
	g := loadRefusalsGolden(t)
	ct := g.CustomThresholds
	cCfg := ConditionConfig{
		MediumSleepMinutes:   ct.ConditionConfig.MediumSleepMinutes,
		BadSleepMinutes:      ct.ConditionConfig.BadSleepMinutes,
		MediumScorecardBelow: ct.ConditionConfig.MediumScorecardBelow,
		BadScorecardBelow:    ct.ConditionConfig.BadScorecardBelow,
		BadConsecutiveLosses: ct.ConditionConfig.BadConsecutiveLosses,
	}
	tCfg := TiltConfig{
		CooldownAfterStops: ct.TiltConfig.CooldownAfterStops,
		Cooldown:           time.Duration(ct.TiltConfig.CooldownMS) * time.Millisecond,
		RevengeWindow:      time.Duration(ct.TiltConfig.RevengeWindowMS) * time.Millisecond,
	}
	for _, tc := range ct.ConditionCases {
		t.Run(tc.Name, func(t *testing.T) {
			gotBucket, gotReasons := ScoreCondition(ConditionInputs{
				SleptMinutes:      tc.SleptMinutes,
				ScorecardPassed:   tc.ScorecardPassed,
				ConsecutiveLosses: tc.ConsecutiveLosses,
			}, cCfg)
			if gotReasons == nil {
				gotReasons = []string{}
			}
			wantReasons := tc.Expected.Reasons
			if wantReasons == nil {
				wantReasons = []string{}
			}
			if gotBucket.String() != tc.Expected.Bucket {
				t.Errorf("bucket = %q, want %q", gotBucket.String(), tc.Expected.Bucket)
			}
			if !reflect.DeepEqual(gotReasons, wantReasons) {
				t.Errorf("reasons = %v, want %v", gotReasons, wantReasons)
			}
		})
	}
	for _, tc := range ct.TiltCases {
		t.Run(tc.Name, func(t *testing.T) {
			outcomes := make([]Outcome, 0, len(tc.Outcomes))
			for _, o := range tc.Outcomes {
				outcomes = append(outcomes, Outcome{
					Closed:       time.UnixMilli(o.ClosedMS),
					NetMicroUSDT: o.NetMicroUSDT,
				})
			}
			got := ScoreTilt(outcomes, time.UnixMilli(tc.NowMS), tCfg)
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
				t.Errorf("state = %q, want %q", state, tc.Expected.State)
			}
			if (until == nil) != (tc.Expected.UntilMS == nil) || (until != nil && *until != *tc.Expected.UntilMS) {
				t.Errorf("until_ms = %v, want %v", until, tc.Expected.UntilMS)
			}
		})
	}
	rc := ct.RevengeCase
	t.Run(rc.Name, func(t *testing.T) {
		stop := StopRecord{Direction: 1, Low: rc.ZoneLow, High: rc.ZoneHigh, At: time.UnixMilli(rc.StoppedAtMS)}
		if got := IsRevenge(stop, 1, rc.PriceTicks, time.UnixMilli(rc.NowMS), tCfg); got != rc.Expected {
			t.Errorf("IsRevenge = %v, want %v", got, rc.Expected)
		}
	})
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
					Fees:       FeeSchedule{MakerBPS: tc.EntryBPS, TakerBPS: tc.ExitBPS},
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
			notional := tc.QtyLots * tc.EntryTicks * 100
			gotFee := RoundTripFeeMicroUSDT(notional, tc.EntryBPS, tc.ExitBPS)
			if gotFee != tc.RoundTripFeeMicroUSDT {
				t.Errorf("RoundTripFeeMicroUSDT = %d, want %d", gotFee, tc.RoundTripFeeMicroUSDT)
			}
			if verdict.Allowed() != tc.ExpectedOK || verdict.Clause != tc.ExpectedCode {
				t.Errorf("Preflight.Grant = {ok:%v clause:%q}, want {ok:%v clause:%q}",
					verdict.Allowed(), verdict.Clause, tc.ExpectedOK, tc.ExpectedCode)
			}
		})
	}

	t.Run("fees_unavailable_when_unconfigured", func(t *testing.T) {
		var pf Preflight
		v := pf.Grant(
			Order{Direction: 1, Lots: 1, Entry: 700_000, Stop: 697_000, Leverage: 5, Kind: "limit"},
			PreflightView{Version: 1, ATR15Ticks: 1},
			now,
		)
		if v.Clause != "fees_unavailable" {
			t.Fatalf("Preflight.Grant without fees = %+v, want fees_unavailable", v)
		}
	})
}

func openConditionGateDB(t *testing.T) *sql.DB {
	t.Helper()
	l, err := ledger.Open(context.Background(), filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatalf("ledger.Open: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l.SQL()
}

func seedSleepMinutes(t *testing.T, db *sql.DB, nowMS int64, mins int64) {
	t.Helper()
	ended := nowMS - 60_000
	started := ended - mins*60_000
	if _, err := db.Exec(`INSERT INTO sessions (started_ms, ended_ms, reason) VALUES (?, ?, 'sleep')`, started, ended); err != nil {
		t.Fatalf("seed sleep: %v", err)
	}
}

type staticEvidence struct {
	wallet int64
	at     time.Time
}

func (e staticEvidence) Balance(context.Context) (Balance, error) {
	return Balance{Wallet: e.wallet, Observed: e.at}, nil
}
func (e staticEvidence) Reconstruct(context.Context) (int64, error) { return e.wallet, nil }

func validEntryCall(qtyLots int64) Call {
	return Call{
		Tool: "place_order",
		Args: map[string]json.RawMessage{
			"symbol":   json.RawMessage(`"BTCUSDT"`),
			"side":     json.RawMessage(`"buy"`),
			"qty_lots": json.RawMessage(strconv.FormatInt(qtyLots, 10)),
			"price":    json.RawMessage(`700000`),
			"stop":     json.RawMessage(`697000`),
			"leverage": json.RawMessage(`5`),
		},
	}
}

func TestRustGoldenEntryGateConditionAndTilt(t *testing.T) {
	g := loadRefusalsGolden(t)
	ctx := context.Background()
	policy := DefaultPolicy()

	cCfg := testDefaultConditionConfig()
	tCfg := testDefaultTiltConfig()
	makeGate := func(db *sql.DB, now time.Time) *Gate {
		return New(db, staticEvidence{wallet: 100_000_000, at: now}, func() time.Time { return now }).EnableConditionGate(cCfg, tCfg)
	}
	mktAt := func(now time.Time) Market {
		return Market{Last: 700_000, Mark: 700_000, Bid: 699_999, Ask: 700_001, At: now}
	}
	acctFlat := Account{Balance: 100_000_000}

	// 1. condition_unavailable: nil DB or missing ledger tables fail closed.
	t.Run("condition_unavailable/nil_db", func(t *testing.T) {
		now := time.UnixMilli(1_760_000_000_000)
		gate := makeGate(nil, now)
		v := gate.Admit(ctx, validEntryCall(1), acctFlat, mktAt(now), policy)
		if v.Clause != "condition_unavailable" {
			t.Fatalf("verdict = %+v, want condition_unavailable", v)
		}
	})
	t.Run("condition_unavailable/missing_tables", func(t *testing.T) {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		defer db.Close()
		now := time.UnixMilli(1_760_000_000_000)
		gate := makeGate(db, now)
		v := gate.Admit(ctx, validEntryCall(1), acctFlat, mktAt(now), policy)
		if v.Clause != "condition_unavailable" {
			t.Fatalf("verdict = %+v, want condition_unavailable", v)
		}
	})

	// 2. condition_bad: unmeasured sleep (no sleep rows) and short sleep (<240m) deny entries.
	t.Run("condition_bad/unmeasured_sleep", func(t *testing.T) {
		db := openConditionGateDB(t)
		now := time.UnixMilli(1_760_000_000_000)
		gate := makeGate(db, now)
		v := gate.Admit(ctx, validEntryCall(1), acctFlat, mktAt(now), policy)
		if v.Clause != "condition_bad" {
			t.Fatalf("verdict = %+v, want condition_bad", v)
		}
	})
	t.Run("condition_bad/short_sleep", func(t *testing.T) {
		db := openConditionGateDB(t)
		now := time.UnixMilli(1_760_000_000_000)
		seedSleepMinutes(t, db, now.UnixMilli(), 200)
		gate := makeGate(db, now)
		v := gate.Admit(ctx, validEntryCall(1), acctFlat, mktAt(now), policy)
		if v.Clause != "condition_bad" {
			t.Fatalf("verdict = %+v, want condition_bad", v)
		}
	})

	// 3. Ledger-backed tilt & consecutive-loss entry gating across all tilt golden cases.
	for _, tc := range g.TiltCases {
		t.Run("tilt/"+tc.Name, func(t *testing.T) {
			db := openConditionGateDB(t)
			now := time.UnixMilli(tc.NowMS)
			seedSleepMinutes(t, db, tc.NowMS, 360)
			for _, o := range tc.Outcomes {
				if _, err := db.Exec(`INSERT INTO episodes (closed_ms, pnl_micro_usd) VALUES (?, ?)`, o.ClosedMS, o.NetMicroUSDT); err != nil {
					t.Fatalf("seed episode: %v", err)
				}
			}
			cond, _, tilt, err := MeasureConditionAndTilt(ctx, db, now, cCfg, tCfg)
			if err != nil {
				t.Fatalf("MeasureConditionAndTilt: %v", err)
			}
			if (tc.Expected.EntryClause == "tilt_cooldown") != (!tilt.Until.IsZero()) {
				t.Fatalf("ledger tilt cooldown = %v, want %v", !tilt.Until.IsZero(), tc.Expected.EntryClause == "tilt_cooldown")
			}
			gate := makeGate(db, now)
			v := gate.Admit(ctx, validEntryCall(2), acctFlat, mktAt(now), policy)
			switch {
			case cond == Bad:
				if v.Clause != "condition_bad" {
					t.Fatalf("verdict = %+v, want condition_bad", v)
				}
			case !tilt.Until.IsZero():
				if v.Clause != "tilt_cooldown" {
					t.Fatalf("verdict = %+v, want tilt_cooldown", v)
				}
			default:
				if !v.Allowed() {
					t.Fatalf("verdict = %+v, want allow", v)
				}
			}
		})
	}

	// 4. condition_medium_qty_too_small and qty halving (270m sleep -> Condition::Medium).
	for _, tc := range g.ConditionMediumQtyCases {
		t.Run("medium_qty/"+tc.Name, func(t *testing.T) {
			db := openConditionGateDB(t)
			now := time.UnixMilli(1_760_000_000_000)
			seedSleepMinutes(t, db, now.UnixMilli(), 270)
			gate := makeGate(db, now)
			v := gate.Admit(ctx, validEntryCall(tc.RequestedLots), acctFlat, mktAt(now), policy)
			if v.Allowed() != tc.ExpectedAllowed || v.Clause != tc.ExpectedClause {
				t.Fatalf("verdict = %+v, want {allowed:%v clause:%q}", v, tc.ExpectedAllowed, tc.ExpectedClause)
			}
			if tc.ExpectedAllowed && v.Qty != tc.ExpectedScaledLots {
				t.Fatalf("scaled qty = %d, want %d", v.Qty, tc.ExpectedScaledLots)
			}
		})
	}

	// 5. Exits, cancels, stop/target moves, and reducing orders are NEVER blocked
	// even when Condition::Bad and Tilt::Cooldown are both active.
	t.Run("exits_and_management_never_blocked", func(t *testing.T) {
		db := openConditionGateDB(t)
		now := time.UnixMilli(1_760_000_000_000)
		// No sleep (Condition::Bad) + 3 recent losses (Tilt::Cooldown).
		for i := int64(3); i >= 1; i-- {
			if _, err := db.Exec(`INSERT INTO episodes (closed_ms, pnl_micro_usd) VALUES (?, ?)`, now.UnixMilli()-i*60_000, -100_000); err != nil {
				t.Fatalf("seed loss: %v", err)
			}
		}
		gate := makeGate(db, now)
		acct := Account{Balance: 100_000_000, Position: 2, Entry: 700_000}
		mkt := mktAt(now)

		calls := []Call{
			{Tool: "close"},
			{Tool: "cancel"},
			{Tool: "set_stop", Args: map[string]json.RawMessage{"price": json.RawMessage(`699000`)}},
			{Tool: "set_target", Args: map[string]json.RawMessage{"price": json.RawMessage(`705000`)}},
			{Tool: "reduce", Args: map[string]json.RawMessage{"qty_lots": json.RawMessage(`1`)}},
			{Tool: "place_order", Args: map[string]json.RawMessage{
				"symbol":      json.RawMessage(`"BTCUSDT"`),
				"side":        json.RawMessage(`"sell"`),
				"qty_lots":    json.RawMessage(`1`),
				"price":       json.RawMessage(`700000`),
				"reduce_only": json.RawMessage(`true`),
			}},
		}
		for _, c := range calls {
			if v := gate.Admit(ctx, c, acct, mkt, policy); !v.Allowed() {
				t.Errorf("management/exit call %q was blocked under Bad+Tilt: %+v", c.Tool, v)
			}
		}
	})
}

func TestNormalDayEntryAdmittedAndNoSleepDenied(t *testing.T) {
	ctx := context.Background()
	policy := DefaultPolicy()
	cCfg := testDefaultConditionConfig()
	tCfg := testDefaultTiltConfig()
	now := time.UnixMilli(1_760_000_000_000)
	acct := Account{Balance: 100_000_000}
	mkt := Market{Last: 700_000, Mark: 700_000, Bid: 699_999, Ask: 700_001, At: now}

	t.Run("normal_day_300m_sleep_no_losses_admitted", func(t *testing.T) {
		db := openConditionGateDB(t)
		seedSleepMinutes(t, db, now.UnixMilli(), 300)
		cond, _, tilt, err := MeasureConditionAndTilt(ctx, db, now, cCfg, tCfg)
		if err != nil {
			t.Fatalf("MeasureConditionAndTilt: %v", err)
		}
		if cond != Good || !tilt.Until.IsZero() {
			t.Fatalf("got cond=%v tilt=%+v, want Good and no cooldown", cond, tilt)
		}
		gate := New(db, staticEvidence{wallet: 100_000_000, at: now}, func() time.Time { return now }).EnableConditionGate(cCfg, tCfg)
		v := gate.Admit(ctx, validEntryCall(1), acct, mkt, policy)
		if !v.Allowed() || v.Qty != 0 {
			t.Fatalf("normal day verdict = %+v, want allowed without qty halving", v)
		}
	})

	t.Run("no_sleep_session_denied_condition_bad", func(t *testing.T) {
		db := openConditionGateDB(t)
		cond, reasons, _, err := MeasureConditionAndTilt(ctx, db, now, cCfg, tCfg)
		if err != nil {
			t.Fatalf("MeasureConditionAndTilt: %v", err)
		}
		if cond != Bad {
			t.Fatalf("got cond=%v reasons=%v, want Bad", cond, reasons)
		}
		gate := New(db, staticEvidence{wallet: 100_000_000, at: now}, func() time.Time { return now }).EnableConditionGate(cCfg, tCfg)
		v := gate.Admit(ctx, validEntryCall(1), acct, mkt, policy)
		if v.Clause != "condition_bad" {
			t.Fatalf("no-sleep verdict = %+v, want condition_bad (matching Rust ActionHost::entry_gate)", v)
		}
	})
}
