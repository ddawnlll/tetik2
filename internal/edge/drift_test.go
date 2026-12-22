package edge

import (
	"database/sql"
	"math"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// driftMarket stores 5m bars and funding every eight hours for one symbol.
func driftMarket(t *testing.T, symbol string, bars []Bar, funding []Funding) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "market.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(marketDDL); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, b := range bars {
		if _, err := tx.Exec(`INSERT INTO candles VALUES (?,'5m',?,?,?,?,?,?,0,?,0,0,0)`, symbol, b.OpenMS, b.CloseMS-1, b.Open, b.High, b.Low, b.Close, b.QuoteVolume); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range funding {
		if _, err := tx.Exec(`INSERT INTO funding VALUES (?,?,?)`, symbol, f.AtMS, f.RatePPB); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return path
}

func flatBars(from, to, price int64) (out []Bar) {
	for at := from; at < to; at += m5MS {
		out = append(out, Bar{OpenMS: at, CloseMS: at + m5MS, Open: price, High: price, Low: price, Close: price})
	}
	return out
}

func zeroFunding(from, to int64) (out []Funding) {
	for at := from; at < to; at += fundingStepMS {
		out = append(out, Funding{AtMS: at})
	}
	return out
}

func TestDriftRandomEntryFixtures(t *testing.T) {
	// The trade risks 2% and aims for 4%. At an open of 50 the stop is 49 and
	// the target 52, so the risk is 1.
	at := ms(t, "2024-03-01T00:00:00Z")
	bar := func(i int, o, h, l, c float64) Bar {
		return Bar{OpenMS: at + int64(i)*m5MS, CloseMS: at + int64(i+1)*m5MS, Open: e8(o), High: e8(h), Low: e8(l), Close: e8(c)}
	}
	long := ControlTrade{ID: 1, Symbol: "XUSDT", Timeframe: "1h", Side: "long", Entry: e8(100), Stop: e8(98), Target: e8(104)}
	short := ControlTrade{ID: 1, Symbol: "XUSDT", Timeframe: "1h", Side: "short", Entry: e8(100), Stop: e8(102), Target: e8(96)}
	flat := flatBars(at, at+30*hourMS, e8(50))
	timed := append([]Bar{}, flat...)
	timed[288] = bar(288, 50.5, 60, 40, 50) // only its open counts
	for _, c := range []struct {
		name       string
		trade      ControlTrade
		bars       []Bar
		reason     string
		exit       float64
		closed     int64
		gross, fee int64
	}{
		// fee = (2 bps x 50 + 2 bps x 52) / 1 and (2 bps x 50 + 5 bps x 49) / 1
		{"target in the first bar", long, []Bar{bar(0, 50, 52, 49.5, 51)}, "target", 52, 0, 2_000_000, 20_400},
		{"stop wins in the first bar", long, []Bar{bar(0, 50, 53, 49, 51)}, "stop", 49, 0, -1_000_000, 34_500},
		{"gap through the stop", long, []Bar{bar(0, 50, 50, 50, 50), bar(1, 48, 49, 47, 48)}, "stop", 48, 1, -2_000_000, 34_000},
		{"short target", short, []Bar{bar(0, 50, 50.5, 48, 49)}, "target", 48, 0, 2_000_000, 19_600},
		{"short stop", short, []Bar{bar(0, 50, 51, 47, 50)}, "stop", 51, 0, -1_000_000, 35_500},
		{"time exit after 24 setup bars", long, timed, "time", 50.5, 288, 500_000, 35_250},
	} {
		got, err := randomEntry(c.trade, c.bars, nil, testCosts)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got.ExitReason != c.reason || got.Exit != e8(c.exit) || got.OpenedMS != at || got.ClosedMS != at+c.closed*m5MS || got.GrossPPM != c.gross || got.FeePPM != c.fee {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	if _, err := randomEntry(long, flat[:100], nil, testCosts); err == nil {
		t.Error("a draw without an exit was accepted")
	}
}

func TestDriftDrawsStayInMonthAndCompleteData(t *testing.T) {
	from, to := ms(t, "2024-02-20T00:00:00Z"), ms(t, "2024-04-10T00:00:00Z")
	bars := flatBars(from, to, e8(100))
	// A hole of one bar on 10 March: the 24 hours before it cannot be drawn.
	hole := ms(t, "2024-03-10T12:00:00Z")
	kept := bars[:0:0]
	for _, b := range bars {
		if b.OpenMS != hole {
			kept = append(kept, b)
		}
	}
	// One missing funding rate on 20 March.
	missing := ms(t, "2024-03-20T08:00:00Z")
	var funding []Funding
	for _, f := range zeroFunding(from, to) {
		if f.AtMS != missing {
			funding = append(funding, f)
		}
	}
	unbroken := make([]int, len(kept))
	for i := len(kept) - 1; i >= 0; i-- {
		unbroken[i] = 1
		if i+1 < len(kept) && kept[i+1].OpenMS == kept[i].CloseMS {
			unbroken[i] += unbroken[i+1]
		}
	}
	trade := ControlTrade{ID: 7, Symbol: "XUSDT", Timeframe: "1h", Side: "long", OpenedMS: ms(t, "2024-03-31T23:55:00Z"), Entry: e8(100), Stop: e8(98), Target: e8(104)}
	first, last := int64(1<<62), int64(0)
	rng := rand.New(rand.NewPCG(1, 2))
	for range 20_000 {
		i, err := drawBar(trade, kept, unbroken, funding, rng)
		if err != nil {
			t.Fatal(err)
		}
		at := kept[i].OpenMS
		first, last = min(first, at), max(last, at)
		if at <= hole && at+24*hourMS >= hole {
			t.Fatalf("drew %s, which runs into the hole", minuteOf(at))
		}
		if at < missing && at+24*hourMS >= missing {
			t.Fatalf("drew %s, whose funding is unknown", minuteOf(at))
		}
	}
	if monthOf(first) != "2024-03" || monthOf(last) != "2024-03" || first > ms(t, "2024-03-01T06:00:00Z") || last < ms(t, "2024-03-31T18:00:00Z") {
		t.Fatalf("draws from %s to %s", minuteOf(first), minuteOf(last))
	}
	trade.OpenedMS = ms(t, "2024-05-02T00:00:00Z")
	if _, err := drawBar(trade, kept, unbroken, funding, rng); err == nil {
		t.Fatal("a month without data was accepted")
	}
}

func TestDriftReadsNoHoldoutPrice(t *testing.T) {
	// Inside the holdout every price is 1, so any draw that reads it is a
	// disaster for the control. Before it nothing moves.
	from, to := holdoutStartMS-40*dayMS, holdoutStartMS+20*dayMS
	bars := append(flatBars(from, holdoutStartMS, e8(100)), flatBars(holdoutStartMS, to, e8(1))...)
	path := driftMarket(t, "XUSDT", bars, zeroFunding(from-dayMS, to))
	trade := ControlTrade{ID: 7, Symbol: "XUSDT", Timeframe: "4h", Side: "long", OpenedMS: holdoutStartMS - 5*dayMS, Entry: e8(100), Stop: e8(98), Target: e8(104)}
	stream := func(id int64, draw int) *rand.Rand { return rand.New(rand.NewPCG(uint64(id), uint64(draw))) }
	got, err := DriftControls(t.Context(), path, []ControlTrade{trade}, testCosts, 500, stream)
	if err != nil {
		t.Fatal(err)
	}
	// Every draw ends by time at the entry price: fee 7 bps and slippage 5 bps
	// of 100, with a risk of 2.
	if want := -0.06; got[7] < want-1e-9 || got[7] > want+1e-9 {
		t.Fatalf("mean %v, want %v", got[7], want)
	}
	if _, err := DriftControls(t.Context(), path, []ControlTrade{{ID: 1, Symbol: "YUSDT", Timeframe: "1h", Side: "long", OpenedMS: from, Entry: 2, Stop: 1, Target: 3}}, testCosts, 1, stream); err == nil || !strings.Contains(err.Error(), "no complete random entry") {
		t.Fatalf("unknown symbol: %v", err)
	}
}

func TestDriftControlsDoNotDependOnOtherTrades(t *testing.T) {
	from := ms(t, "2024-03-01T00:00:00Z")
	path := driftMarket(t, "XUSDT", split(synthetic(3, 800, from)), zeroFunding(from-dayMS, from+40*dayMS))
	stream := func(id int64, draw int) *rand.Rand { return rand.New(rand.NewPCG(uint64(id), uint64(draw))) }
	a := ControlTrade{ID: 1, Symbol: "XUSDT", Timeframe: "1h", Side: "long", OpenedMS: from + dayMS, Entry: e8(100), Stop: e8(99), Target: e8(102)}
	b := a
	b.ID, b.Side, b.Stop, b.Target = 2, "short", e8(101), e8(98)
	both, err := DriftControls(t.Context(), path, []ControlTrade{b, a}, testCosts, 20, stream)
	if err != nil {
		t.Fatal(err)
	}
	alone, err := DriftControls(t.Context(), path, []ControlTrade{a}, testCosts, 20, stream)
	if err != nil {
		t.Fatal(err)
	}
	if both[1] != alone[1] || both[1] == both[2] || len(both) != 2 {
		t.Fatalf("%v and %v", both, alone)
	}
}

func TestHoldoutRefusesWithoutApproval(t *testing.T) {
	t.Parallel()
	settle := settleConfig(t)
	cfg := HoldoutConfig{Market: settle.Market, DB: settle.DB, PlanSHA256: settle.PlanSHA256, Commit: settle.Commit, Survivors: []string{"x"}, ApprovedBy: "test", Now: time.UnixMilli(9)}
	try := func(name string, c HoldoutConfig) {
		t.Helper()
		if err := OpenHoldout(t.Context(), c); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	try("a database without discovery outcomes", cfg)
	if err := SettleAll(t.Context(), settle); err != nil {
		t.Fatal(err)
	}
	bad := cfg
	bad.Survivors = nil
	try("no survivors", bad)
	bad = cfg
	bad.ApprovedBy = " "
	try("no name", bad)
	bad = cfg
	bad.PlanSHA256 = strings.Repeat("c", 64)
	try("another plan", bad)
	try("a database without holdout signals", cfg)
	db, err := openReadOnly(cfg.DB)
	if err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM holdout_opens`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("a refused opening left %d rows, %v", rows, err)
	}
	db.Close()
}

func TestDriftPaysFunding(t *testing.T) {
	from := ms(t, "2024-03-01T00:00:00Z")
	rates := zeroFunding(from-dayMS, from+40*dayMS)
	for i := range rates {
		rates[i].RatePPB = 1_000_000 // 10 bps
	}
	path := driftMarket(t, "XUSDT", flatBars(from, from+35*dayMS, e8(100)), rates)
	stream := func(id int64, draw int) *rand.Rand { return rand.New(rand.NewPCG(uint64(id), uint64(draw))) }
	long := ControlTrade{ID: 1, Symbol: "XUSDT", Timeframe: "1h", Side: "long", OpenedMS: from, Entry: e8(100), Stop: e8(98), Target: e8(104)}
	short := ControlTrade{ID: 2, Symbol: "XUSDT", Timeframe: "1h", Side: "short", OpenedMS: from, Entry: e8(100), Stop: e8(102), Target: e8(96)}
	got, err := DriftControls(t.Context(), path, []ControlTrade{long, short}, testCosts, 50, stream)
	if err != nil {
		t.Fatal(err)
	}
	// 24 hours hold three settlements of 0.1 with a risk of 2, after 0.06 of
	// fee and slippage.
	for id, want := range map[int64]float64{1: -0.21, 2: 0.09} {
		if math.Abs(got[id]-want) > 1e-9 {
			t.Errorf("trade %d: %v, want %v", id, got[id], want)
		}
	}
}
