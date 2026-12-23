package edge

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

const marketDDL = `
CREATE TABLE candles (symbol TEXT NOT NULL, interval TEXT NOT NULL, open_ms INTEGER NOT NULL, close_ms INTEGER NOT NULL,
  open_e8 INTEGER NOT NULL, high_e8 INTEGER NOT NULL, low_e8 INTEGER NOT NULL, close_e8 INTEGER NOT NULL, volume_e4 INTEGER NOT NULL,
  quote_volume_e8 INTEGER NOT NULL, trades INTEGER NOT NULL, taker_buy_base_e4 INTEGER NOT NULL, taker_buy_quote_e8 INTEGER NOT NULL,
  PRIMARY KEY (symbol, interval, open_ms)) WITHOUT ROWID;
CREATE TABLE funding (symbol TEXT NOT NULL, funding_ms INTEGER NOT NULL, rate_ppb INTEGER NOT NULL, PRIMARY KEY (symbol, funding_ms)) WITHOUT ROWID;
CREATE TABLE failures (symbol TEXT NOT NULL, dataset TEXT NOT NULL, interval TEXT NOT NULL, month TEXT NOT NULL, reason TEXT NOT NULL,
  attempts INTEGER NOT NULL, at_ms INTEGER NOT NULL, PRIMARY KEY (symbol, dataset, interval, month)) WITHOUT ROWID;`

// planMarket returns a private copy of a small market: BTC and two altcoins,
// ending 2025-07-25. The altcoins have exactly the 180 days that the
// July quarter needs, and 5m bars from its warm-up on. BBBUSDT stops trading on
// 2025-07-20.
func planMarket(t *testing.T) string {
	t.Helper()
	marketOnce.Do(func() { marketFile, marketErr = buildMarket() })
	if marketErr != nil {
		t.Fatal(marketErr)
	}
	path := filepath.Join(t.TempDir(), "market.sqlite")
	if err := os.WriteFile(path, marketFile, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

var (
	marketOnce sync.Once
	marketFile []byte
	marketErr  error
)

func buildMarket() ([]byte, error) {
	dir, err := os.MkdirTemp("", "edge-market")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "market.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(marketDDL); err != nil {
		return nil, err
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	insert, err := tx.Prepare(`INSERT INTO candles VALUES (?,?,?,?,?,?,?,?,0,?,0,0,0)`)
	if err != nil {
		return nil, err
	}
	put := func(symbol, interval string, b Bar) error {
		_, err := insert.Exec(symbol, interval, b.OpenMS, b.CloseMS-1, b.Open, b.High, b.Low, b.Close, b.QuoteVolume)
		return err
	}
	from := utc(2025, 1, 2)
	for i, symbol := range []string{btcSymbol, "AAAUSDT", "BBBUSDT"} {
		begin, end, fine := from, utc(2025, 7, 25), utc(2025, 3, 3)
		if symbol == btcSymbol {
			begin = fine // BTC needs no 180 days, and also has the April quarter
		}
		if symbol == "BBBUSDT" {
			end = utc(2025, 7, 20)
		}
		day := bucket{step: dayMS}
		for _, b := range synthetic(uint64(i+1), int((end-begin)/m5MS), begin) {
			b.QuoteVolume = int64(1000 * (i + 1))
			if b.OpenMS >= fine {
				if err := put(symbol, "5m", b); err != nil {
					return nil, err
				}
			}
			if d, ok := day.add(b); ok {
				if err := put(symbol, "1d", d); err != nil {
					return nil, err
				}
			}
		}
		for at := begin; at < end; at += 8 * hourMS {
			if _, err := tx.Exec(`INSERT INTO funding VALUES (?,?,?)`, symbol, at, 100_000+at/hourMS%977); err != nil {
				return nil, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if err := db.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func planConfig(market, db string) PlanConfig {
	return PlanConfig{Market: market, DB: db, Fees: Fees{MakerBPS: 2, TakerBPS: 5}, PlanSHA256: strings.Repeat("a", 64), Commit: strings.Repeat("b", 40), Now: time.UnixMilli(1)}
}

func TestPlanIsDeterministic(t *testing.T) {
	t.Parallel()
	market, dir := planMarket(t), t.TempDir()
	var digests []string
	for i := range 2 {
		cfg := planConfig(market, filepath.Join(dir, fmt.Sprintf("e%d.sqlite", i)))
		cfg.Now = time.UnixMilli(int64(1000 + i))
		if err := Plan(t.Context(), cfg); err != nil {
			t.Fatal(err)
		}
		d, err := Digest(t.Context(), cfg.DB)
		if err != nil {
			t.Fatal(err)
		}
		digests = append(digests, d)
	}
	if digests[0] != digests[1] || len(digests[0]) != 64 {
		t.Fatalf("digests differ: %v", digests)
	}

	path := filepath.Join(dir, "e0.sqlite")
	if err := Plan(t.Context(), planConfig(market, path)); err == nil || !strings.Contains(err.Error(), "already") {
		t.Fatalf("a second plan into the same database: %v", err)
	}
	db, err := openReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	count := func(query string) (n int) {
		t.Helper()
		if err := db.QueryRow(query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT COUNT(*) FROM signals`); n < 20 {
		t.Fatalf("only %d signals, the test proves little", n)
	}
	for name, query := range map[string]string{
		"outside the universe interval":               `SELECT COUNT(*) FROM signals s WHERE NOT EXISTS (SELECT 1 FROM universe u WHERE u.symbol = s.symbol AND s.decision_ms >= u.from_ms AND s.decision_ms < u.to_ms)`,
		"without nine conditions":                     `SELECT COUNT(*) FROM signals s WHERE (SELECT COUNT(*) FROM conditions c WHERE c.signal_id = s.signal_id) <> 9`,
		"after the delisting":                         fmt.Sprintf(`SELECT COUNT(*) FROM signals WHERE symbol = 'BBBUSDT' AND decision_ms > %d`, utc(2025, 7, 20)),
		"conditions without any BTC or funding input": `SELECT COUNT(*) FROM (SELECT condition_id FROM conditions JOIN signals USING (signal_id) WHERE symbol = 'AAAUSDT' AND condition_id IN ('btc_aligned', 'funding_extreme') GROUP BY 1 HAVING COUNT(value) = 0)`,
		"outside the splits":                          fmt.Sprintf(`SELECT COUNT(*) FROM signals WHERE decision_ms < %d`, utc(2020, 4, 1)),
	} {
		if n := count(query); n != 0 {
			t.Errorf("%d signals %s", n, name)
		}
	}
	for _, symbol := range []string{btcSymbol, "AAAUSDT", "BBBUSDT"} {
		if count(`SELECT COUNT(*) FROM signals WHERE symbol = '`+symbol+`'`) == 0 {
			t.Errorf("no signal for %s", symbol)
		}
	}

	var report strings.Builder
	if err := WriteCounts(t.Context(), path, &report); err != nil {
		t.Fatal(err)
	}
	text := report.String()
	if strings.Count(text, "\n| `") != 72 || !strings.Contains(text, "UNDERPOWERED (upper bound)") || !strings.Contains(text, "BBBUSDT") {
		t.Fatalf("report:\n%s", text)
	}
	again := strings.Builder{}
	if err := WriteCounts(t.Context(), path, &again); err != nil || again.String() != text {
		t.Fatalf("the report is not deterministic: %v", err)
	}
}

// noOutcomes checks that a planned database holds no result.
func noOutcomes(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, table := range []string{"outcomes", "holdout_opens"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s has %d rows, %v", table, n, err)
		}
	}
}

func TestPlanWritesNoOutcomes(t *testing.T) {
	t.Parallel()
	cfg := planConfig(planMarket(t), filepath.Join(t.TempDir(), "e.sqlite"))
	if err := Plan(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	db, err := openReadOnly(cfg.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	noOutcomes(t, db)
	source, err := os.ReadFile("plan.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(source)), "outcome") {
		t.Fatal("plan.go refers to outcomes")
	}
}

func TestPlanRefusesMissingData(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ damage, want string }{
		"5m month":       {fmt.Sprintf(`DELETE FROM candles WHERE symbol = 'AAAUSDT' AND interval = '5m' AND open_ms >= %d AND open_ms < %d`, utc(2025, 6, 1), utc(2025, 7, 1)), "AAAUSDT 2025-06"},
		"last 5m month":  {fmt.Sprintf(`DELETE FROM candles WHERE symbol = 'BBBUSDT' AND interval = '5m' AND open_ms >= %d`, utc(2025, 7, 1)), "BBBUSDT 2025-07"},
		"btc day":        {fmt.Sprintf(`DELETE FROM candles WHERE symbol = 'BTCUSDT' AND interval = '1d' AND open_ms = %d`, utc(2025, 5, 5)), "2025-05"},
		"failed sync":    {`INSERT INTO failures VALUES ('ZZZUSDT', 'klines', '1d', '2025-03', 'x', 3, 1)`, "ZZZUSDT 2025-03"},
		"failed 5m":      {`INSERT INTO failures VALUES ('AAAUSDT', 'klines', '5m', '2025-08', 'x', 3, 1)`, "AAAUSDT 2025-08"},
		"failed funding": {`INSERT INTO failures VALUES ('AAAUSDT', 'funding', '', '2025-07', 'x', 3, 1)`, "AAAUSDT 2025-07"},
	} {
		t.Run(name, func(t *testing.T) {
			market := planMarket(t)
			db, err := sql.Open("sqlite", market)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(tc.damage); err != nil {
				t.Fatal(err)
			}
			db.Close()
			cfg := planConfig(market, filepath.Join(t.TempDir(), "e.sqlite"))
			if err := Plan(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if _, err := os.Stat(cfg.DB); !os.IsNotExist(err) {
				t.Fatalf("a failed plan left a database: %v", err)
			}
		})
	}
}

func TestPlanRecordsGaps(t *testing.T) {
	t.Parallel()
	market := planMarket(t)
	db, err := sql.Open("sqlite", market)
	if err != nil {
		t.Fatal(err)
	}
	hole := utc(2025, 7, 8)
	if _, err := db.Exec(`DELETE FROM candles WHERE symbol = 'AAAUSDT' AND interval = '5m' AND open_ms >= ? AND open_ms < ?`, hole, hole+3*m5MS); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM candles WHERE symbol = 'BBBUSDT' AND interval = '1d' AND open_ms >= ? AND open_ms < ?`, utc(2025, 4, 4), utc(2025, 4, 10)); err != nil {
		t.Fatal(err)
	}
	db.Close()
	cfg := planConfig(market, filepath.Join(t.TempDir(), "e.sqlite"))
	if err := Plan(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	var report strings.Builder
	if err := WriteCounts(t.Context(), cfg.DB, &report); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report.String(), "| AAAUSDT | 2025-07-08 00:00 | 2025-07-08 00:15 | 3 |") {
		t.Fatalf("the gap is not listed:\n%s", report.String())
	}
	if !strings.Contains(report.String(), "| 2025-07-01 | BBBUSDT | 2 | 6 |") {
		t.Fatalf("the excluded symbol is not listed:\n%s", report.String())
	}
}

func TestSplitBoundaries(t *testing.T) {
	for _, tc := range []struct {
		at            int64
		before, after string
	}{
		{utc(2020, 4, 1), "", "discovery"},
		{utc(2025, 11, 27), "discovery", "embargo"},
		{utc(2025, 12, 1), "embargo", "holdout"},
		{utc(2026, 12, 1), "holdout", ""},
	} {
		if got := splitOf(tc.at - 1); got != tc.before {
			t.Errorf("1 ms before %d: %q, want %q", tc.at, got, tc.before)
		}
		if got := splitOf(tc.at); got != tc.after {
			t.Errorf("at %d: %q, want %q", tc.at, got, tc.after)
		}
	}
	for _, tc := range []struct {
		at             time.Time
		frame, cluster string
	}{
		{time.Date(2024, 3, 9, 23, 0, 0, 0, time.UTC), "1h", "2024-03-09"},
		{time.Date(2024, 3, 10, 0, 0, 0, 0, time.UTC), "1h", "2024-03-10"},
		{time.Date(2024, 3, 9, 0, 0, 0, 0, time.UTC), "4h", "2024-W10"},
		{time.Date(2024, 12, 30, 0, 0, 0, 0, time.UTC), "4h", "2025-W01"},
		{time.Date(2021, 1, 3, 20, 0, 0, 0, time.UTC), "4h", "2020-W53"},
	} {
		if got := clusterKey(tc.at.UnixMilli(), tc.frame); got != tc.cluster {
			t.Errorf("%v %s: %q, want %q", tc.at, tc.frame, got, tc.cluster)
		}
	}
}

func TestCandidateFamilyIsExactly72(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range Candidates() {
		seen[c.ID] = true
		word := map[int]string{1: "take", -1: "skip"}[c.Direction]
		if c.ID != strings.Join([]string{c.Setup, c.Timeframe, c.Condition, word}, "|") {
			t.Errorf("id %q does not match %+v", c.ID, c)
		}
	}
	if len(Candidates()) != 72 || len(seen) != 72 || !seen["sweep_reversal|1h|htf_aligned|take"] || !seen["target_first_fvg|4h|rr_ge_2|skip"] {
		t.Fatalf("%d candidates, %d distinct", len(Candidates()), len(seen))
	}
	// Every condition that Detect returns is in the family, and no other.
	conditions := map[string]bool{}
	for _, c := range Candidates() {
		conditions[c.Condition] = true
	}
	signals, _, err := Detect(Input{Symbol: "AAAUSDT", M5: synthetic(3, 40_000, utc(2024, 1, 1))}, "1h", Fees{2, 5})
	if err != nil || len(signals) == 0 {
		t.Fatalf("%d signals, %v", len(signals), err)
	}
	for _, c := range signals[0].Conditions {
		if !conditions[c.ID] {
			t.Errorf("%s is not in the family", c.ID)
		}
		delete(conditions, c.ID)
	}
	if len(conditions) != 0 {
		t.Errorf("Detect never returns %v", conditions)
	}
}

// TestPlanHashesEveryRow recomputes dataset_sha256 from its definition: every
// candle and funding row that was read, in primary-key order.
func TestPlanHashesEveryRow(t *testing.T) {
	t.Parallel()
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
	var candles, funding strings.Builder
	from := utc(2025, 3, 20)
	add := func(symbol, interval string, b Bar) {
		if _, err := tx.Exec(`INSERT INTO candles VALUES (?,?,?,?,?,?,?,?,0,?,0,0,0)`, symbol, interval, b.OpenMS, b.CloseMS-1, b.Open, b.High, b.Low, b.Close, b.QuoteVolume); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&candles, "candle|%s|%s|%d|%d|%d|%d|%d|%d\n", symbol, interval, b.OpenMS, b.Open, b.High, b.Low, b.Close, b.QuoteVolume)
	}
	bars := synthetic(1, 30*288, from)
	day := bucket{step: dayMS}
	days := []Bar{}
	for _, b := range bars {
		if d, ok := day.add(b); ok {
			days = append(days, d)
		}
	}
	for _, d := range days { // too young for the universe, but read by the ranking
		add("AAAUSDT", "1d", d)
	}
	for _, d := range days {
		add(btcSymbol, "1d", d)
	}
	for _, b := range bars {
		add(btcSymbol, "5m", b)
	}
	for i := range int64(90) {
		if _, err := tx.Exec(`INSERT INTO funding VALUES (?,?,?)`, btcSymbol, from+i*8*hourMS, i); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&funding, "funding|%s|%d|%d\n", btcSymbol, from+i*8*hourMS, i)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	cfg := planConfig(path, filepath.Join(t.TempDir(), "e.sqlite"))
	if err := Plan(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	episodes, err := openReadOnly(cfg.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer episodes.Close()
	var got string
	if err := episodes.QueryRow(`SELECT dataset_sha256 FROM runs`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("%x", sha256.Sum256([]byte(candles.String()+funding.String()))); got != want {
		t.Fatalf("hash %s, want %s", got, want)
	}
}

func TestPlanSpansAndGaps(t *testing.T) {
	day := func(n int64) int64 { return n * dayMS }
	members := []Member{{Symbol: "X", FromMS: day(1000), ToMS: day(1090)}, {Symbol: "X", FromMS: day(1090), ToMS: day(1180)},
		{Symbol: "X", FromMS: day(1270), ToMS: day(1360)}, {Symbol: "X", FromMS: day(1540), ToMS: day(1630)}}
	spans := memberSpans(members)["X"]
	if fmt.Sprint(spans) != fmt.Sprint([]span{{day(1000), day(1180)}, {day(1270), day(1360)}, {day(1540), day(1630)}}) {
		t.Fatalf("spans %v", spans)
	}
	// One quarter outside is bridged by the warm-up, two are not.
	wide := withWarmup(spans)
	if fmt.Sprint(wide) != fmt.Sprint([]span{{day(880), day(1360)}, {day(1420), day(1630)}}) {
		t.Fatalf("with warm-up %v", wide)
	}

	var daily, bars []Bar
	for d := int64(800); d < 1600; d++ { // trading ends inside the last span
		daily = append(daily, Bar{OpenMS: day(d), CloseMS: day(d + 1)})
	}
	for _, s := range wide {
		for at := s.from; at < min(s.to, day(1600)); at += m5MS {
			bars = append(bars, Bar{OpenMS: at, CloseMS: at + m5MS})
		}
	}
	without := func(from, to int64) []Bar {
		return slices.DeleteFunc(slices.Clone(bars), func(b Bar) bool { return b.OpenMS >= from && b.OpenMS < to })
	}
	if got := findGaps("X", daily, bars, wide); len(got) != 0 {
		t.Fatalf("complete data has gaps %v", got)
	}
	for name, hole := range map[string]span{
		"inside":                {day(1000), day(1000) + m5MS},
		"head of the first":     {day(880), day(881)},
		"tail of the first":     {day(1359), day(1360)},
		"head of the second":    {day(1420), day(1421)},
		"tail, trading stopped": {day(1599), day(1600)},
	} {
		if got := findGaps("X", daily, without(hole.from, hole.to), wide); fmt.Sprint(got) != fmt.Sprint([]dataGap{{"X", hole.from, hole.to}}) {
			t.Errorf("%s: %v", name, got)
		}
	}
}
