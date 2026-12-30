package guard

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func setStopCall(price int64) Call {
	raw, _ := json.Marshal(price)
	return Call{Tool: "set_stop", Args: map[string]json.RawMessage{"price": raw}}
}

func TestSetStopProfitLockBreakevenAndNonWidening(t *testing.T) {
	// Long entered at 700,000; 20x crash bound is 29,750 ticks (crash = 670,250).
	longBase := Account{Position: 2, Entry: 700_000, Balance: 20_000_000, Stop: 690_000}

	cases := []struct {
		name  string
		acct  Account
		last  int64
		price int64
		want  string
	}{
		// Long cases
		{"long tighten initial stop", longBase, 710_000, 695_000, ""},
		{"long breakeven stop", longBase, 715_000, 700_000, ""},
		{"long breakeven stop far below mark", longBase, 780_000, 700_000, ""},
		{"long profit-lock far beyond entry bound", longBase, 780_000, 760_000, ""},
		{"long profit-lock beyond mark crash bound", longBase, 780_000, 740_000, "stop_beyond_crash"},
		{"long profit-lock above market rejected", longBase, 780_000, 780_000, "stop_not_protective"},
		{"long widening initial stop forbidden", longBase, 710_000, 689_999, "stop_widening_forbidden"},
		{"long widening profit-lock stop forbidden", Account{Position: 2, Entry: 700_000, Balance: 20_000_000, Stop: 760_000}, 780_000, 755_000, "stop_widening_forbidden"},
		{"long initial stop beyond crash without prior stop", Account{Position: 2, Entry: 700_000, Balance: 20_000_000}, 700_000, 670_249, "stop_beyond_crash"},

		// Short cases: entered at 700,000; crash = 729,750, bound = 29,750.
		{"short tighten initial stop", Account{Position: -2, Entry: 700_000, Balance: 20_000_000, Stop: 710_000}, 690_000, 705_000, ""},
		{"short breakeven stop", Account{Position: -2, Entry: 700_000, Balance: 20_000_000, Stop: 710_000}, 685_000, 700_000, ""},
		{"short breakeven stop far above mark", Account{Position: -2, Entry: 700_000, Balance: 20_000_000, Stop: 710_000}, 620_000, 700_000, ""},
		{"short profit-lock far beyond entry bound", Account{Position: -2, Entry: 700_000, Balance: 20_000_000, Stop: 710_000}, 620_000, 640_000, ""},
		{"short profit-lock beyond mark crash bound", Account{Position: -2, Entry: 700_000, Balance: 20_000_000, Stop: 710_000}, 620_000, 660_000, "stop_beyond_crash"},
		{"short widening profit-lock stop forbidden", Account{Position: -2, Entry: 700_000, Balance: 20_000_000, Stop: 640_000}, 620_000, 645_000, "stop_widening_forbidden"},
		{"short initial stop beyond crash", Account{Position: -2, Entry: 700_000, Balance: 20_000_000}, 700_000, 729_751, "stop_beyond_crash"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := management(setStopCall(tc.price), tc.acct, Market{Last: tc.last})
			if got.Clause != tc.want {
				t.Fatalf("got clause %q, want %q", got.Clause, tc.want)
			}
		})
	}
}

func TestCheckDailyBreakerTripsOnTickAndPersists(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(2_000_000_000, 0).UTC()
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE guard_state(day_utc INTEGER PRIMARY KEY,opening_balance_micro_usdt INTEGER NOT NULL,source TEXT NOT NULL,recorded_at_ms INTEGER NOT NULL,tripped INTEGER NOT NULL DEFAULT 0,tripped_at_ms INTEGER,reason_code TEXT); INSERT INTO guard_state VALUES (?,?, 'recorded',?,0,NULL,NULL)`, utcDay(now), 20_000_000, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	src := &evidence{Balance{Wallet: 16_000_000, Observed: now}}
	g := New(db, src, func() time.Time { return now })

	tripped, err := g.CheckDailyBreaker(ctx, Balance{Wallet: 15_000_001, Observed: now})
	if err != nil || tripped {
		t.Fatalf("above threshold tripped: %v %v", tripped, err)
	}
	// Equity hits exact -25% via unrealized drawdown while open position exists.
	tripped, err = g.CheckDailyBreaker(ctx, Balance{Wallet: 20_000_000, Unrealized: -5_000_000, Observed: now})
	if err != nil || !tripped {
		t.Fatalf("at -25%% did not trip: %v %v", tripped, err)
	}
	// Subsequent Admit for new entry must be denied even if equity later recovers.
	src.b = Balance{Wallet: 20_000_000, Observed: now}
	v := g.Admit(ctx, order(t, `{"side":"buy","qty_lots":1,"leverage":20,"stop_price":699000}`),
		Account{Balance: 20_000_000}, Market{Last: 700_000, Mark: 700_000, Bid: 699_999, Ask: 700_001, At: now}, DefaultPolicy())
	if v.Clause != "daily_loss_breaker" {
		t.Fatalf("new entry after tick breaker = %q, want daily_loss_breaker", v.Clause)
	}
	// Management of an existing position (e.g., tightening stop) stays allowed!
	mv := g.Admit(ctx, setStopCall(695_000), Account{Position: 1, Entry: 700_000, Stop: 690_000, Balance: 20_000_000}, Market{Last: 700_000}, DefaultPolicy())
	if !mv.Allowed() {
		t.Fatalf("breaker blocked stop tightening on existing position: %q", mv.Clause)
	}
}

func TestCheckDailyBreakerFailsClosedOnRestartDayStaleAndHalt(t *testing.T) {
	ctx := context.Background()
	yesterday := time.Unix(2_000_000_000, 0).UTC()
	today := yesterday.Add(24 * time.Hour)
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Prior day exists in guard_state, but today has NO row (restart on new UTC day).
	if _, err := db.Exec(`CREATE TABLE guard_state(day_utc INTEGER PRIMARY KEY,opening_balance_micro_usdt INTEGER NOT NULL,source TEXT NOT NULL,recorded_at_ms INTEGER NOT NULL,tripped INTEGER NOT NULL DEFAULT 0,tripped_at_ms INTEGER,reason_code TEXT); INSERT INTO guard_state VALUES (?,?, 'recorded',?,0,NULL,NULL)`, utcDay(yesterday), 20_000_000, yesterday.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	g := New(db, &evidence{Balance{Wallet: 20_000_000, Observed: today}}, func() time.Time { return today })
	if tripped, err := g.CheckDailyBreaker(ctx, Balance{Wallet: 20_000_000, Observed: today}); !tripped || err == nil {
		t.Fatalf("new-day restart without opening row failed open: tripped=%v err=%v", tripped, err)
	}

	// Insert today's row, then pass a stale balance -> must fail closed (tripped=true, err!=nil).
	if _, err := db.Exec(`INSERT INTO guard_state VALUES (?,?, 'recorded',?,0,NULL,NULL)`, utcDay(today), 20_000_000, today.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if tripped, err := g.CheckDailyBreaker(ctx, Balance{Wallet: 20_000_000, Observed: today.Add(-time.Hour)}); !tripped || err == nil {
		t.Fatalf("stale balance failed open: tripped=%v err=%v", tripped, err)
	}

	// Halt() must make CheckDailyBreaker report tripped=true.
	g.Halt()
	if tripped, err := g.CheckDailyBreaker(ctx, Balance{Wallet: 20_000_000, Observed: today}); !tripped || err != nil {
		t.Fatalf("halted gate did not report tripped: tripped=%v err=%v", tripped, err)
	}
}

func TestPreflightRealizableRiskAndSmallAccountFeasibility(t *testing.T) {
	// Section 3.C example: 20 USDT balance, 3% risk budget = 0.60 USDT (600,000 micro-USDT),
	// BTC at 100,000 USDT (1,000,000 ticks), 1 lot = 0.001 BTC -> notional = 100 USDT.
	// Fees: maker 2 bps + taker 5 bps = 7 bps = 70,000 micro-USDT.
	// Stop slippage: 2 bps on stop notional (~19,880 micro-USDT).
	fees := FeeSchedule{MakerBPS: 2, TakerBPS: 5}
	now := time.Unix(1_800_000_000, 0)

	// 1. 60 bps stop (6,000 ticks): price risk = 600,000; fees = 70,000; slip ~19,880 -> ~689,880 > 600,000 budget!
	var pf Preflight
	ord60bps := Order{Direction: 1, Lots: 1, Entry: 1_000_000, Stop: 994_000, Leverage: 20, Kind: "post_only"}
	view := PreflightView{
		Version:          1,
		ATR15Ticks:       1_000,
		Fees:             fees,
		BalanceMicroUSDT: 20_000_000,
		RiskPct:          DefaultPolicy().RiskPct,
		StopSlippageBPS:  2,
	}
	if v := pf.Grant(ord60bps, view, now); v.Clause != "realizable_risk_too_high" {
		t.Fatalf("60 bps stop at 20 USDT got %q, want realizable_risk_too_high", v.Clause)
	}

	// 2. 45 bps stop (4,500 ticks): price risk = 450,000; fees = 70,000 (15.5% <= 20%); slip ~19,910 -> ~539,910 <= 600,000!
	ord45bps := Order{Direction: 1, Lots: 1, Entry: 1_000_000, Stop: 995_500, Leverage: 20, Kind: "post_only"}
	if v := pf.Grant(ord45bps, view, now); !v.Allowed() {
		t.Fatalf("45 bps feasible stop denied: %q", v.Clause)
	}

	// 3. EvaluateFeasibility reports exact small-account window (35..51 bps) and CanPartialThird=false!
	rep45 := EvaluateFeasibility(FeasibilityInput{
		BalanceMicroUSDT: 20_000_000,
		RiskPct:          3_000_000,
		Leverage:         20,
		EntryTicks:       1_000_000,
		StopTicks:        995_500,
		ATR15Ticks:       2_000,
		Kind:             "post_only",
		Fees:             fees,
		StopSlippageBPS:  2,
	})
	if !rep45.Feasible || rep45.MaxLots != 1 || rep45.CanPartialThird {
		t.Fatalf("unexpected 45bps report: %+v", rep45)
	}
	if rep45.MinStopTicksForFeeRule != 3_500 || rep45.MaxStopTicksForBudget < 5_000 || rep45.MaxStopTicksForBudget > 5_200 {
		t.Fatalf("unexpected feasible stop window: minFee=%d maxBudget=%d", rep45.MinStopTicksForFeeRule, rep45.MaxStopTicksForBudget)
	}

	// 4. 0.5% risk budget (0.10 USDT) on 20 USDT is mathematically infeasible at 1 lot (never rounds up!).
	repHalfPct := EvaluateFeasibility(FeasibilityInput{
		BalanceMicroUSDT: 20_000_000,
		RiskPct:          500_000,
		Leverage:         20,
		EntryTicks:       1_000_000,
		StopTicks:        995_500,
		ATR15Ticks:       2_000,
		Kind:             "post_only",
		Fees:             fees,
		StopSlippageBPS:  2,
	})
	if repHalfPct.Feasible || repHalfPct.MaxLots != 0 || repHalfPct.Reason != "infeasible_budget_below_min_lot" {
		t.Fatalf("0.5%% budget should be infeasible: %+v", repHalfPct)
	}

	// 5. Larger account (200 USDT) supports >= 3 lots so 1/3 partial take-profit is possible.
	rep200 := EvaluateFeasibility(FeasibilityInput{
		BalanceMicroUSDT: 200_000_000,
		RiskPct:          3_000_000,
		Leverage:         20,
		EntryTicks:       1_000_000,
		StopTicks:        995_500,
		ATR15Ticks:       2_000,
		Kind:             "post_only",
		Fees:             fees,
		StopSlippageBPS:  2,
	})
	if !rep200.Feasible || rep200.MaxLots < 3 || !rep200.CanPartialThird {
		t.Fatalf("200 USDT should support 1/3 partial: %+v", rep200)
	}
}
