package guard_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"tetik/internal/config"
	"tetik/internal/guard"
	"tetik/internal/ledger"
)

const policyDay = 24 * time.Hour

var policyNow = time.UnixMilli(1_800_000_000_000)

// legacyCondition is the reference configuration with both new fields at zero.
func legacyCondition() guard.ConditionConfig { return config.DefaultConditionConfig() }

func paperCondition() guard.ConditionConfig {
	c := legacyCondition()
	c.SleepOptional = true
	c.LosingStreakCooldown = policyDay
	return c
}

func policyLedger(t *testing.T) *sql.DB {
	t.Helper()
	db, err := ledger.Open(t.Context(), filepath.Join(t.TempDir(), "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db.SQL()
}

func seedOutcome(t *testing.T, db *sql.DB, closed time.Time, pnl int64) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO episodes (closed_ms, pnl_micro_usd) VALUES (?, ?)`, closed.UnixMilli(), pnl); err != nil {
		t.Fatal(err)
	}
}

type policyEvidence struct{ at time.Time }

func (e policyEvidence) Balance(context.Context) (guard.Balance, error) {
	return guard.Balance{Wallet: 100_000_000, Observed: e.at}, nil
}
func (e policyEvidence) Reconstruct(context.Context) (int64, error) { return 100_000_000, nil }

func admit(t *testing.T, db *sql.DB, now time.Time, cond guard.ConditionConfig, c guard.Call, position int64) guard.Verdict {
	t.Helper()
	gate := guard.New(db, policyEvidence{now}, func() time.Time { return now }).EnableConditionGate(cond, config.DefaultTiltConfig())
	account := guard.Account{Balance: 100_000_000, Position: position}
	if position != 0 {
		account.Entry = 700_000
	}
	return gate.Admit(t.Context(), c, account, guard.Market{Last: 700_000, Mark: 700_000, Bid: 699_999, Ask: 700_001, At: now}, guard.DefaultPolicy())
}

func policyEntry() guard.Call {
	return guard.Call{Tool: "place_order", Args: map[string]json.RawMessage{
		"side": json.RawMessage(`"buy"`), "qty_lots": json.RawMessage(`1`), "price": json.RawMessage(`700000`),
		"stop": json.RawMessage(`699000`), "leverage": json.RawMessage(`20`),
	}}
}

func TestConditionSleepOptional(t *testing.T) {
	got, reasons := guard.ScoreCondition(guard.ConditionInputs{}, paperCondition())
	if got != guard.Good || !slices.Contains(reasons, "sleep_not_required") || slices.Contains(reasons, "sleep_not_measured") {
		t.Fatalf("optional sleep: %v %v", got, reasons)
	}
	got, reasons = guard.ScoreCondition(guard.ConditionInputs{}, legacyCondition())
	if got != guard.Bad || !slices.Contains(reasons, "sleep_not_measured") {
		t.Fatalf("legacy sleep: %v %v", got, reasons)
	}

	// Recorded sleep, however short, does not move the score either.
	for _, minutes := range []uint32{0, 200, 270, 480} {
		got, reasons := guard.ScoreCondition(guard.ConditionInputs{SleptMinutes: &minutes}, paperCondition())
		if got != guard.Good || slices.Contains(reasons, "sleep_deficit") {
			t.Fatalf("%d minutes changed the score: %v %v", minutes, got, reasons)
		}
	}

	// Sleep being optional must not hide the other inputs.
	weak := uint8(0)
	if got, _ := guard.ScoreCondition(guard.ConditionInputs{ScorecardPassed: &weak}, paperCondition()); got != guard.Bad {
		t.Fatalf("weak scorecard scored %v", got)
	}
}

func TestLosingStreakExpires(t *testing.T) {
	db := policyLedger(t)
	newest := policyNow
	for i := range 3 {
		seedOutcome(t, db, newest.Add(-time.Duration(2-i)*time.Hour), -1_000)
	}
	check := func(at time.Time, clause string) []string {
		t.Helper()
		_, reasons, _, err := guard.MeasureConditionAndTilt(t.Context(), db, at, paperCondition(), config.DefaultTiltConfig())
		if err != nil {
			t.Fatal(err)
		}
		if v := admit(t, db, at, paperCondition(), policyEntry(), 0); v.Clause != clause {
			t.Fatalf("at +%v got %q, want %q (%v)", at.Sub(newest), v.Clause, clause, reasons)
		}
		return reasons
	}
	if r := check(newest.Add(policyDay-time.Millisecond), "condition_bad"); !slices.Contains(r, "losing_streak") {
		t.Fatalf("reasons %v", r)
	}
	if r := check(newest.Add(policyDay), ""); !slices.Contains(r, "losing_streak_expired") || slices.Contains(r, "losing_streak") {
		t.Fatalf("reasons %v", r)
	}

	// A fourth loss restarts the lock from its own close time.
	fourth := newest.Add(policyDay + time.Hour)
	seedOutcome(t, db, fourth, -1_000)
	check(fourth.Add(time.Minute), "condition_bad")
	check(fourth.Add(policyDay-time.Millisecond), "condition_bad")
	check(fourth.Add(policyDay), "")
}

func TestLosingStreakLegacyNeverExpires(t *testing.T) {
	db := policyLedger(t)
	for i := range 3 {
		seedOutcome(t, db, policyNow.Add(time.Duration(i)*time.Minute), -1_000)
	}
	cond := paperCondition()
	cond.LosingStreakCooldown = 0
	if v := admit(t, db, policyNow.Add(365*policyDay), cond, policyEntry(), 0); v.Clause != "condition_bad" {
		t.Fatalf("zero cooldown expired: %+v", v)
	}

	// An unknown newest loss, a loss from the future and a negative cooldown
	// must all keep the lock closed.
	cond.LosingStreakCooldown = policyDay
	for name, in := range map[string]guard.ConditionInputs{
		"unknown newest loss": {ConsecutiveLosses: 3, Now: policyNow},
		"future loss":         {ConsecutiveLosses: 3, Now: policyNow, NewestLoss: policyNow.Add(time.Hour)},
	} {
		if got, reasons := guard.ScoreCondition(in, cond); got != guard.Bad {
			t.Errorf("%s: %v %v", name, got, reasons)
		}
	}
	// The same through the ledger: a close time that is not a real date must
	// not open the gate.
	for _, closed := range []int64{0, -1, math.MinInt64} {
		db := policyLedger(t)
		for range 3 {
			seedOutcome(t, db, time.UnixMilli(closed), -1_000)
		}
		if v := admit(t, db, policyNow, cond, policyEntry(), 0); v.Clause != "condition_bad" {
			t.Errorf("closed_ms=%d opened the lock: %+v", closed, v)
		}
	}
	cond.LosingStreakCooldown = -time.Second
	if got, reasons := guard.ScoreCondition(guard.ConditionInputs{}, cond); got != guard.Bad || cond.Valid() {
		t.Errorf("negative cooldown: %v %v", got, reasons)
	}
}

func TestGateAdmitsPaperEntryWithoutSleepRows(t *testing.T) {
	shipped, err := config.LoadGuardRuntime(filepath.Join("..", "..", "config"))
	if err != nil {
		t.Fatal(err)
	}
	db := policyLedger(t)
	var sessions int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("sessions=%d %v", sessions, err)
	}
	if v := admit(t, db, policyNow, shipped.Condition, policyEntry(), 0); !v.Allowed() || v.Qty != 0 {
		t.Fatalf("paper entry without sleep rows: %+v", v)
	}
	if v := admit(t, db, policyNow, legacyCondition(), policyEntry(), 0); v.Clause != "condition_bad" {
		t.Fatalf("legacy config: %+v", v)
	}
	// The tilt cooldown still applies: two fresh losses deny under the shipped config.
	seedOutcome(t, db, policyNow.Add(-2*time.Minute), -1_000)
	seedOutcome(t, db, policyNow.Add(-time.Minute), -1_000)
	if v := admit(t, db, policyNow, shipped.Condition, policyEntry(), 0); v.Clause != "tilt_cooldown" {
		t.Fatalf("tilt after two losses: %+v", v)
	}
}

func TestReductionNeverBlockedByCondition(t *testing.T) {
	db := policyLedger(t)
	for i := range 3 {
		seedOutcome(t, db, policyNow.Add(time.Duration(i-3)*time.Minute), -1_000)
	}
	if v := admit(t, db, policyNow, paperCondition(), policyEntry(), 0); v.Clause != "condition_bad" {
		t.Fatalf("score is not Bad: %+v", v)
	}
	for _, c := range []guard.Call{
		{Tool: "close"},
		{Tool: "reduce", Args: map[string]json.RawMessage{"qty_lots": json.RawMessage(`1`)}},
	} {
		if v := admit(t, db, policyNow, paperCondition(), c, 2); !v.Allowed() {
			t.Errorf("%s blocked: %+v", c.Tool, v)
		}
	}
}
