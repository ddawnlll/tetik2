package radar

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const liveFixtureNowMS int64 = 1_700_000_000_000

func liveFixtureBars(nowMS int64, symbol string) []Bar {
	decision := nowMS - positiveMod(nowMS, M5MS)
	lastOpen := decision - M5MS
	const count = 1000
	bars := make([]Bar, 0, count)
	for index := 0; index < count; index++ {
		openMS := lastOpen - int64(count-1-index)*M5MS
		price := int64(10_000_000_000)
		if symbol == "AAAUSDT" && index >= count-60 {
			price += int64(index-(count-60)+1) * 20_000_000
			if index == count-1 {
				price += 50_000_000
			}
		}
		volume := int64(1_000_000)
		if index >= count-BarsPerHour {
			volume = 5_000_000
		}
		bars = append(bars, Bar{
			OpenMS: openMS, Open: price, High: price + 20_000_000,
			Low: price - 20_000_000, Close: price, Volume: volume,
			QuoteVolume: 2_000_000_000_000, TakerBuy: volume * 60 / 100, Trades: 1_000,
		})
	}
	return bars
}

func klineRow(bar Bar) []any {
	return []any{
		bar.OpenMS, e8(bar.Open), e8(bar.High), e8(bar.Low), e8(bar.Close),
		e8(bar.Volume), bar.OpenMS + M5MS - 1, e8(bar.QuoteVolume), bar.Trades,
		e8(bar.TakerBuy), e8(bar.TakerBuy), "0",
	}
}

func liveFixtureServer(t *testing.T) *httptest.Server {
	return liveFixtureServerAt(t, liveFixtureNowMS)
}

func liveFixtureServerAt(t *testing.T, nowMS int64) *httptest.Server {
	t.Helper()
	barsBySymbol := map[string][]Bar{
		"BTCUSDT": liveFixtureBars(nowMS, "BTCUSDT"),
		"AAAUSDT": liveFixtureBars(nowMS, "AAAUSDT"),
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fapi/v1/ticker/24hr":
			_ = json.NewEncoder(w).Encode([]map[string]string{
				{"symbol": "AAAUSDT", "lastPrice": "112.50000000", "quoteVolume": "6000000.00000000"},
				{"symbol": "BTCUSDT", "lastPrice": "100.00000000", "quoteVolume": "9000000.00000000"},
				{"symbol": "USDCUSDT", "lastPrice": "1.00000000", "quoteVolume": "90000000.00000000"},
				{"symbol": "TINYUSDT", "lastPrice": "1.00000000", "quoteVolume": "1.00000000"},
			})
		case "/fapi/v1/premiumIndex":
			_ = json.NewEncoder(w).Encode([]map[string]string{
				{"symbol": "AAAUSDT", "lastFundingRate": "-0.00003000"},
				{"symbol": "BTCUSDT", "lastFundingRate": "0.00001000"},
			})
		case "/fapi/v1/klines":
			symbol := r.URL.Query().Get("symbol")
			bars, ok := barsBySymbol[symbol]
			if !ok {
				http.NotFound(w, r)
				return
			}
			rows := make([][]any, 0, len(bars))
			for _, bar := range bars {
				rows = append(rows, klineRow(bar))
			}
			_ = json.NewEncoder(w).Encode(rows)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestParseE8Exactly(t *testing.T) {
	cases := map[string]int64{
		"0.00000001":  1,
		"100000.1":    10_000_010_000_000,
		"0.5":         50_000_000,
		"12":          1_200_000_000,
		"1.000000000": 100_000_000,
		"-0.00003000": -3_000,
	}
	for text, want := range cases {
		got, ok := ParseE8(text)
		if !ok || got != want {
			t.Fatalf("ParseE8(%q) = %d,%t want %d", text, got, ok, want)
		}
	}
	for _, text := range []string{"1.000000001", "not-a-number", "", "-"} {
		if _, ok := ParseE8(text); ok {
			t.Fatalf("ParseE8(%q) should fail", text)
		}
	}
}

func TestScanLiveWithFixtureServer(t *testing.T) {
	server := liveFixtureServer(t)
	defer server.Close()
	cfg := DefaultLiveCfg()
	cfg.BaseURL = server.URL
	cfg.Top = 10
	report, err := ScanLive(context.Background(), cfg, DefaultPlanCfg(), liveFixtureNowMS, "")
	if err != nil {
		t.Fatal(err)
	}
	if report.Tickers != 2 {
		t.Fatalf("tickers = %d prices=%v", report.Tickers, report.Prices)
	}
	if _, ok := report.Prices["USDCUSDT"]; ok {
		t.Fatal("stable ticker was not filtered")
	}
	if _, ok := report.Prices["TINYUSDT"]; ok {
		t.Fatal("low-volume ticker was not filtered")
	}
	if report.Scanned == 0 || len(report.Candidates) == 0 {
		t.Fatalf("report = %+v", report)
	}
	top := report.Candidates[0]
	if top.Candidate.Symbol != "AAAUSDT" || top.Plan == nil {
		t.Fatalf("top = %+v", top)
	}
	if top.Candidate.State != StateReady {
		t.Fatalf("state = %s axes=%+v", top.Candidate.State, top.Candidate.Axes)
	}
}

func TestLiveNewsFlagsOnlyFreshExactMentions(t *testing.T) {
	dir := t.TempDir()
	text := strings.Join([]string{
		`{"source":"x:MrTradeer","msg_id":"1","posted_ms":99999000,"text":"$AVAX breakout"}`,
		`{"source":"x:MrTradeer","msg_id":"2","posted_ms":0,"text":"BTC is old news"}`,
		`{"source":"elsewhere","posted_ms":99999000,"text":"SOL mention"}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, "x.ndjson"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	tickers := []Ticker{
		{Symbol: "AVAXUSDT"},
		{Symbol: "BTCUSDT"},
		{Symbol: "SOLUSDT"},
	}
	flags := loadNewsFlags(dir, 100_000_000, tickers)
	if !flags.contains("AVAXUSDT") {
		t.Fatal("AVAX not flagged")
	}
	if flags.contains("BTCUSDT") || flags.contains("SOLUSDT") {
		t.Fatal("stale, non-X or unrelated mention was flagged")
	}
}

func TestRadarLiveOnceCommandPersistsCandidates(t *testing.T) {
	server := liveFixtureServerAt(t, NowMS())
	defer server.Close()
	storePath := filepath.Join(t.TempDir(), "radar.sqlite")
	reportPath := filepath.Join(t.TempDir(), "live-latest.json")
	logPath := filepath.Join(t.TempDir(), "live.jsonl")
	var out strings.Builder
	err := Run(context.Background(), "radar", []string{
		"live", "--once",
		"--base-url", server.URL,
		"--store", storePath,
		"--report", reportPath,
		"--log", logPath,
		"--archive", "",
		"--top", "10",
		"--json",
	}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"AAAUSDT"`) || !strings.Contains(out.String(), `"candidates"`) {
		t.Fatalf("out = %q", out.String())
	}
	if _, err := os.Stat(reportPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(logPath); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	count, err := store.TableCount(context.Background(), "candidates")
	if err != nil || count == 0 {
		t.Fatalf("candidates = %d err=%v", count, err)
	}
}

func TestRadarLiveRejectsUnsupportedFlags(t *testing.T) {
	for _, args := range [][]string{
		{"live", "--once", "--desk"},
		{"live", "--once", "--desk=false"},
	} {
		var out strings.Builder
		err := Run(context.Background(), "radar", args, &out)
		if err == nil || !strings.Contains(err.Error(), "does not implement") {
			t.Fatalf("%v: err = %v", args, err)
		}
	}
}

func TestRadarLivePaperOncePersistsState(t *testing.T) {
	server := liveFixtureServerAt(t, NowMS())
	defer server.Close()
	dir := t.TempDir()
	storePath := filepath.Join(dir, "radar.sqlite")
	reportPath := filepath.Join(dir, "live-latest.json")
	logPath := filepath.Join(dir, "live.jsonl")
	paperPath := filepath.Join(dir, "paper.sqlite")
	var out strings.Builder
	err := Run(context.Background(), "radar", []string{
		"live", "--once",
		"--base-url", server.URL,
		"--store", storePath,
		"--report", reportPath,
		"--log", logPath,
		"--archive", "",
		"--top", "10",
		"--paper",
		"--paper-db", paperPath,
		"--json",
	}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"paper": {`) ||
		!strings.Contains(out.String(), `"equity_micro_usdt"`) ||
		!strings.Contains(out.String(), "Shadow paper book only") {
		t.Fatalf("out = %q", out.String())
	}
	if _, err := os.Stat(paperPath); err != nil {
		t.Fatal(err)
	}
	book, err := OpenLivePaper(paperPath, DefaultLivePaperCfg())
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	state, err := book.State()
	if err != nil {
		t.Fatal(err)
	}
	if state.LastScanMS == 0 {
		t.Fatalf("paper state was not persisted: %+v", state)
	}
}

func TestRadarLivePaperOncePropagatesCycleFailure(t *testing.T) {
	server := liveFixtureServerAt(t, NowMS())
	defer server.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "paper.sqlite")
	book, err := OpenLivePaper(path, DefaultLivePaperCfg())
	if err != nil {
		t.Fatal(err)
	}
	_, setupErr := book.db.Exec(`CREATE TRIGGER reject_cycle BEFORE UPDATE ON paper_state
		WHEN json_extract(NEW.value, '$.last_scan_ms') > 0
		BEGIN SELECT RAISE(ABORT, 'fixture paper cycle failure'); END`)
	if err := errors.Join(setupErr, book.Close()); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	err = Run(t.Context(), "radar", []string{"live", "--once", "--json", "--paper", "--paper-db", path,
		"--base-url", server.URL, "--store", filepath.Join(dir, "radar.sqlite"), "--archive", "", "--report", "", "--log", ""}, &out)
	if err == nil || !strings.Contains(err.Error(), "fixture paper cycle failure") || out.Len() != 0 {
		t.Fatalf("paper error = %v, stdout = %q", err, out.String())
	}
}

func TestRadarLiveLoopHonoursCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	storePath := filepath.Join(t.TempDir(), "radar.sqlite")
	var out strings.Builder
	err := Run(ctx, "radar", []string{
		"live", "--loop-secs", "60",
		"--store", storePath,
	}, &out)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}
