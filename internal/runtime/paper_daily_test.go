package runtime

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tetik/internal/guard"
	"tetik/internal/ledger"
	"tetik/internal/llm"
)

const dayMS = int64(86_400_000)

// dailyNoon is 12:00 UTC, so a test can move within one UTC day.
var dailyNoon = time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)

// dailyPreflight runs the real paper preflight for a one-lot entry at the
// clock's time. The 25% breaker is given a matching opening balance, so only
// the 12% policy rule can object to the day's result.
func dailyPreflight(t *testing.T, p *paper, now time.Time) error {
	t.Helper()
	ctx := t.Context()
	clock := func() time.Time { return now }
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fapi/v1/ticker/bookTicker":
			fmt.Fprintf(w, `{"symbol":"BTCUSDT","bidPrice":"69999.9","askPrice":"70000.0","time":%d}`, now.UnixMilli())
		case "/fapi/v1/klines":
			rows := make([][]any, 15)
			for i := range rows {
				rows[i] = []any{0, "70000.0", "70001.0", "69999.0", "70000.0", 0, now.UnixMilli() - int64(15-i)*900000}
			}
			_ = json.NewEncoder(w).Encode(rows)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fixture.Close()
	db, err := ledger.Open(ctx, filepath.Join(t.TempDir(), "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.SQL().ExecContext(ctx, `INSERT INTO guard_state(day_utc,opening_balance_micro_usdt,source,recorded_at_ms) VALUES (?,?,'recorded',?)`, now.Unix()/86400, p.Wallet, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	s := &shadow{db: db, paper: p, gate: guard.New(db.SQL(), p, clock), now: clock, checkpoint: filepath.Join(t.TempDir(), "checkpoint.json"), paperActions: true, feed: publicFeed{base: fixture.URL, http: fixture.Client()}}
	setFixtureDossier(s)
	args := fmt.Sprintf(`{"side":"buy","type":"market","qty_lots":1,"leverage":20,"price_level":"PX","stop_level":"PX","stop_offset_ticks":-4000,"thesis":"test market entry","state_version":%d}`, p.Version)
	_, err = s.paperTool(ctx, llm.ToolCall{ID: "test", Type: "function", Function: llm.FunctionCall{Name: "preflight", Arguments: args}})
	return err
}

// stopOut opens one long lot-size position on one candle and stops it on the next.
func stopOut(t *testing.T, p *paper, lots, entry, stop int64, at time.Time) {
	t.Helper()
	if err := p.enter(guard.Order{Direction: 1, Lots: lots, Stop: stop, Leverage: 20}, entry, false); err != nil {
		t.Fatal(err)
	}
	if err := p.apply(candle{At: at.UnixMilli(), Open: entry, High: entry, Low: stop, Close: stop}); err != nil {
		t.Fatal(err)
	}
	if p.Position != nil {
		t.Fatalf("position was not stopped: %+v", p.Position)
	}
}

// A fill belongs to the day on which it happens, even when the request started
// on the day before or nothing rolled the day by hand.
func TestPaperDailyFillCrossingMidnight(t *testing.T) {
	midnight := time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC)
	yesterday := midnight.UnixMilli()/dayMS - 1

	for _, tool := range []struct {
		name, args string
	}{
		{"close", `{"state_version":1}`},
		{"reduce", `{"qty_lots":6,"state_version":1}`},
	} {
		t.Run(tool.name, func(t *testing.T) {
			now := midnight.Add(-100 * time.Millisecond)
			fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				now = midnight.Add(400 * time.Millisecond) // the quote arrives after midnight
				fmt.Fprintf(w, `{"symbol":"BTCUSDT","bidPrice":"69599.9","askPrice":"69600.0","time":%d}`, now.UnixMilli())
			}))
			defer fixture.Close()
			dir := t.TempDir()
			db, err := ledger.Open(t.Context(), filepath.Join(dir, "ledger.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			clock := func() time.Time { return now }
			p := paper{Wallet: 20_000_000, ToolsMode: true, Version: 1, Fills: 1, Day: yesterday, RealizedDay: -245_000,
				Position: &position{Lots: 7, Entry: 700_000, Stop: 690_000, Leverage: 20}}
			s := &shadow{db: db, paper: &p, gate: guard.New(db.SQL(), &p, clock), now: clock, checkpoint: filepath.Join(dir, "checkpoint.json"), paperActions: true, feed: publicFeed{base: fixture.URL, http: fixture.Client()}}
			if _, err := s.paperTool(t.Context(), llm.ToolCall{ID: "x", Type: "function", Function: llm.FunctionCall{Name: tool.name, Arguments: tool.args}}); err != nil {
				t.Fatal(err)
			}
			if p.Day != yesterday+1 || p.RealizedDay != p.Wallet-20_000_000 || p.RealizedDay >= -2_400_000 {
				t.Fatalf("day=%d (want %d) realized_day=%d wallet change=%d", p.Day, yesterday+1, p.RealizedDay, p.Wallet-20_000_000)
			}
		})
	}

	t.Run("candle", func(t *testing.T) {
		p := paper{Wallet: 20_000_000, Day: yesterday, RealizedDay: -1_000_000, LastCandle: midnight.UnixMilli() - 1,
			Position: &position{Lots: 1, Entry: 700_000, Stop: 696_000, Leverage: 20}}
		if err := p.apply(candle{At: midnight.UnixMilli() + 59_999, Open: 700_000, High: 700_000, Low: 696_000, Close: 696_000}); err != nil {
			t.Fatal(err)
		}
		if p.Day != yesterday+1 || p.RealizedDay != -400_000-34_800 {
			t.Fatalf("day=%d realized_day=%d", p.Day, p.RealizedDay)
		}
	})
}

func wantDailyLoss(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "policy_daily_loss") {
		t.Fatalf("got %v, want policy_daily_loss", err)
	}
}

func TestPaperDailyLossBlocksSameDay(t *testing.T) {
	// The rule compares the day's net loss with 12% of the current balance:
	// 2_400_000 is exactly 12% of 20_000_000, one micro-USDT less is not.
	p := paper{Wallet: 20_000_000, ToolsMode: true, Version: 1, Day: dailyNoon.UnixMilli() / dayMS, RealizedDay: -2_399_999}
	if err := dailyPreflight(t, &p, dailyNoon); err != nil {
		t.Fatalf("loss below the limit was denied: %v", err)
	}
	p.RealizedDay--
	wantDailyLoss(t, dailyPreflight(t, &p, dailyNoon))

	// The same through a real stop-out: 6 lots lose 4_000 ticks (2_400_000).
	q := paper{Wallet: 20_000_000, ToolsMode: true, Version: 1}
	q.rollDay(dailyNoon.UnixMilli())
	stopOut(t, &q, 6, 700_000, 696_000, dailyNoon)
	wantDailyLoss(t, dailyPreflight(t, &q, dailyNoon.Add(time.Hour)))
}

func TestPaperDailyLossResetsAtUTCMidnight(t *testing.T) {
	p := paper{Wallet: 20_000_000, ToolsMode: true, Version: 1}
	p.rollDay(dailyNoon.UnixMilli())
	stopOut(t, &p, 6, 700_000, 696_000, dailyNoon)
	midnight := time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC)
	wantDailyLoss(t, dailyPreflight(t, &p, midnight.Add(-time.Millisecond)))
	if err := dailyPreflight(t, &p, midnight); err != nil {
		t.Fatalf("yesterday's loss still blocks after midnight: %v", err)
	}
	if p.Realized != -2_400_000 {
		t.Fatalf("lifetime PnL changed: %d", p.Realized)
	}
}

func TestPaperDailyLossIncludesFees(t *testing.T) {
	p := paper{Wallet: 20_000_000}
	p.rollDay(dailyNoon.UnixMilli())
	if err := p.enter(guard.Order{Direction: 1, Lots: 1, Stop: 696_000, Leverage: 20}, 700_000, false); err != nil {
		t.Fatal(err)
	}
	// 700_000 ticks x 1 lot x 100 = 70_000_000 notional, taker 5 bps = 35_000.
	if p.RealizedDay != -35_000 {
		t.Fatalf("entry fee not in the day: %d", p.RealizedDay)
	}
	if err := p.close(700_000, 1); err != nil {
		t.Fatal(err)
	}
	if p.Realized != 0 || p.RealizedDay != -70_000 || p.RealizedDay != p.Wallet-20_000_000 {
		t.Fatalf("realized=%d day=%d wallet=%d", p.Realized, p.RealizedDay, p.Wallet)
	}
}

func TestPaperOldProfitDoesNotHideTodaysLoss(t *testing.T) {
	p := paper{Wallet: 20_000_000, ToolsMode: true, Version: 1}
	yesterday := dailyNoon.Add(-24 * time.Hour)
	p.rollDay(yesterday.UnixMilli())
	if err := p.enter(guard.Order{Direction: 1, Lots: 1, Stop: 696_000, Target: 900_000, Leverage: 20}, 700_000, false); err != nil {
		t.Fatal(err)
	}
	if err := p.apply(candle{At: yesterday.UnixMilli(), Open: 700_000, High: 900_000, Low: 700_000, Close: 900_000}); err != nil {
		t.Fatal(err)
	}
	if p.Realized != 20_000_000 || p.RealizedDay <= 0 {
		t.Fatalf("fixture profit missing: %+v", p)
	}
	// Today loses 5_600_000 of about 40_000_000. Lifetime PnL is still positive.
	p.rollDay(dailyNoon.UnixMilli())
	stopOut(t, &p, 14, 700_000, 696_000, dailyNoon)
	if p.Realized <= 0 || p.RealizedDay >= -5_600_000 {
		t.Fatalf("realized=%d day=%d", p.Realized, p.RealizedDay)
	}
	wantDailyLoss(t, dailyPreflight(t, &p, dailyNoon))

	// A model call can cross midnight: the tool then rolls the day before the
	// last candle of yesterday is applied. That candle's profit must not count
	// for today, while its loss still does.
	late := paper{Wallet: 20_000_000, LastCandle: dailyNoon.UnixMilli()}
	midnight := time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC)
	late.rollDay(midnight.UnixMilli())
	if err := late.enter(guard.Order{Direction: 1, Lots: 1, Stop: 696_000, Target: 710_000, Leverage: 20}, 700_000, false); err != nil {
		t.Fatal(err)
	}
	loser := late
	last := candle{At: midnight.UnixMilli() - 1, Open: 700_000, High: 710_000, Low: 700_000, Close: 710_000}
	if err := late.apply(last); err != nil || late.Position != nil {
		t.Fatalf("target not applied: %+v %v", late, err)
	}
	if late.RealizedDay != -35_000 {
		t.Fatalf("yesterday's profit counted for today: %d", late.RealizedDay)
	}
	last.High, last.Low, last.Close = 700_000, 696_000, 696_000
	if err := loser.apply(last); err != nil || loser.Position != nil {
		t.Fatalf("stop not applied: %+v %v", loser, err)
	}
	if loser.RealizedDay != -35_000-400_000-34_800 {
		t.Fatalf("late loss not counted: %d", loser.RealizedDay)
	}
}

func TestPaperDailyCheckpointRoundTrip(t *testing.T) {
	p := paper{Wallet: 20_000_000, ToolsMode: true, Version: 1}
	p.rollDay(dailyNoon.UnixMilli())
	stopOut(t, &p, 6, 700_000, 696_000, dailyNoon)
	path := filepath.Join(t.TempDir(), "checkpoint.json")
	if err := atomicJSON(path, &p); err != nil {
		t.Fatal(err)
	}
	load := func(data []byte) paper {
		t.Helper()
		var out paper
		if err := json.Unmarshal(data, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	data, err := readCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	restored := load(data)
	if !restored.validCheckpoint(dailyNoon) || restored.Day != p.Day || restored.RealizedDay != p.RealizedDay || p.RealizedDay >= -2_400_000 {
		t.Fatalf("restored %+v, want %+v", restored, p)
	}
	wantDailyLoss(t, dailyPreflight(t, &restored, dailyNoon))

	old := load([]byte(`{"wallet_micro_usdt":17000000,"realized_pnl_micro_usdt":-3000000,"fees_paid_micro_usdt":0,"tools_mode":true,"state_version":1}`))
	if !old.validCheckpoint(dailyNoon) || old.Day != 0 {
		t.Fatalf("old checkpoint rejected: %+v", old)
	}
	old.rollDay(dailyNoon.UnixMilli())
	if old.Day != dailyNoon.UnixMilli()/dayMS || old.RealizedDay != 0 {
		t.Fatalf("old checkpoint did not start a clean day: %+v", old)
	}
	encoded, err := json.Marshal(paper{})
	if err != nil || strings.Contains(string(encoded), "day") {
		t.Fatalf("empty day fields were written: %s %v", encoded, err)
	}
	if (paper{RealizedDay: -1}).validCheckpoint(dailyNoon) {
		t.Fatal("accepted a day result without a day")
	}
	for _, day := range []int64{-1, dailyNoon.UnixMilli()/dayMS + 1, math.MaxInt64} {
		bad := p
		bad.Day = day
		if bad.validCheckpoint(dailyNoon) {
			t.Fatalf("accepted day %d", day)
		}
	}
}
