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

func order(t *testing.T, s string) Call {
	t.Helper()
	c := Call{Tool: "place_order"}
	if err := json.Unmarshal([]byte(s), &c.Args); err != nil {
		t.Fatal(err)
	}
	return c
}

type evidence struct{ b Balance }

func (e *evidence) Balance(context.Context) (Balance, error)   { return e.b, nil }
func (e *evidence) Reconstruct(context.Context) (int64, error) { return 20_000_000, nil }

func TestDailyLatchRestartAndRollover(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(2_000_000_000, 0).UTC()
	clock := func() time.Time { return now }
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	open := func() *sql.DB {
		d, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	db := open()
	_, err := db.Exec(`CREATE TABLE guard_state(day_utc INTEGER PRIMARY KEY,opening_balance_micro_usdt INTEGER NOT NULL,source TEXT NOT NULL,recorded_at_ms INTEGER NOT NULL,tripped INTEGER NOT NULL DEFAULT 0,tripped_at_ms INTEGER,reason_code TEXT); INSERT INTO guard_state VALUES (?,?, 'bootstrap',?,0,NULL,NULL)`, utcDay(now), 20_000_000, now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	src := &evidence{Balance{Wallet: 15_000_001, Observed: now}}
	g := New(db, src, clock)
	a := Account{Balance: 20_000_000}
	m := Market{Last: 700000, Mark: 700000, Bid: 699999, Ask: 700001, At: now}
	p := DefaultPolicy()
	c := order(t, `{"side":"buy","qty_lots":1,"leverage":20,"stop_price":699000}`)
	expect := func(code string) {
		t.Helper()
		if got := g.Admit(ctx, c, a, m, p).Clause; got != code {
			t.Fatalf("got %q, want %q", got, code)
		}
	}
	expect("")
	src.b.Wallet--
	expect("daily_loss_breaker")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = open()
	defer db.Close()
	g = New(db, src, clock)
	src.b.Wallet = 20_000_000
	expect("daily_loss_breaker")
	now = now.Add(24 * time.Hour)
	expect("rollover_tick_missing")
	if err := g.OnTick(ctx, src.b); err == nil {
		t.Fatal("stale rollover accepted")
	}
	src.b.Observed = now
	if err := g.OnTick(ctx, src.b); err != nil {
		t.Fatal(err)
	}
	expect("stale_price")
	m.At = now
	expect("")
	g.Halt()
	expect("halted")
	if !g.Admit(ctx, Call{Tool: "cancel"}, Account{}, Market{}, p).Allowed() {
		t.Fatal("halt blocked cancel")
	}
	a.Position = 2
	reducingOrder := order(t, `{"side":"sell","qty_lots":2,"reduce_only":true}`)
	if !g.Admit(ctx, reducingOrder, a, Market{}, p).Allowed() {
		t.Fatal("halt blocked a valid reduction")
	}
	reducingOrder.Args["qty_lots"] = json.RawMessage(`3`)
	if g.Admit(ctx, reducingOrder, a, Market{}, p).Allowed() {
		t.Fatal("halt accepted a position flip")
	}
}

func TestEntryEnvelope(t *testing.T) {
	a := Account{Balance: 20_000_000}
	m := Market{Last: 700000, Mark: 700000, Bid: 699999, Ask: 700001}
	p := DefaultPolicy()
	cases := []struct{ key, value, want string }{
		{"symbol", `"ETHUSDT"`, "symbol_not_allowed"}, {"position_mode", `"hedge"`, "position_mode_not_allowed"}, {"margin_mode", `"cross"`, "margin_mode_not_allowed"},
		{"leverage", `21`, "leverage_not_allowed"}, {"leverage", `null`, "leverage_missing"}, {"qty_lots", `1.0`, "qty_invalid"}, {"side", `true`, "side_invalid"},
		{"stop_price", `700001`, "stop_not_protective"}, {"take_profit", `699999`, "target_invalid"}, {"qty_lots", `7`, "risk_too_high"},
	}
	for _, tt := range cases {
		c := order(t, `{"side":"buy","qty_lots":1,"leverage":20,"stop_price":699000}`)
		c.Args[tt.key] = json.RawMessage(tt.value)
		if got := check(c, a, m, p).Clause; got != tt.want {
			t.Errorf("%s=%s got %q want %q", tt.key, tt.value, got, tt.want)
		}
	}
	if stop := CrashStop(1, 700000, 20); stop != 670250 {
		t.Fatalf("crash stop %d", stop)
	}
}
