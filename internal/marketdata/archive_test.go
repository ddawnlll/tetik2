package marketdata

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testArchiveConfig(dbPath string) *archiveConfig {
	return &archiveConfig{
		dbPath: dbPath, cellMS: archiveCellMS, maxSymbols: 2, weightPercent: 50,
		maxDiskMiB: 256, requestTimeoutMS: 10_000, retryAttempts: 1,
		retryBaseMS: 1, retryMaxMS: 2,
	}
}

func seedUniverse(t *testing.T, store *archiveStore, cell int64, symbols ...string) {
	t.Helper()
	entries := make([]universeEntry, 0, len(symbols))
	for index, symbol := range symbols {
		entries = append(entries, universeEntry{
			symbol: symbol, rank: int64(index + 1), quoteVolumeE8: 1,
			contractType: "PERPETUAL", status: "TRADING", tickSizeE8: 1, stepSizeE8: 1,
		})
	}
	if err := store.writeUniverse(cell, entries, cell); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveStoreIsIdempotentAndClearsMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archive.sqlite")
	store, err := openArchiveStore(path)
	if err != nil {
		t.Fatal(err)
	}
	seedUniverse(t, store, 0, "BTCUSDT", "ETHUSDT")
	seedUniverse(t, store, 0, "BTCUSDT", "ETHUSDT")
	entries, err := store.lastUniverse()
	if err != nil || len(entries) != 2 || entries[0].symbol != "BTCUSDT" {
		t.Fatalf("last universe = %+v, %v", entries, err)
	}

	value := mark{markPriceE8: 100, fundingPPB: 1, nextFundingMS: 2, sourceMS: 3}
	for attempt := 0; attempt < 2; attempt++ {
		if err := store.writeMark("BTCUSDT", 0, value, 4); err != nil {
			t.Fatal(err)
		}
	}
	if count, err := store.countRows("marks"); err != nil || count != 1 {
		t.Fatalf("marks count = %d, %v", count, err)
	}

	if err := store.markMissing(datasetMarks, "BTCUSDT", 300_000, "no_premium_row", 1, 9); err != nil {
		t.Fatal(err)
	}
	if err := store.markMissing(datasetMarks, "BTCUSDT", 300_000, "no_premium_row", 2, 10); err != nil {
		t.Fatal(err)
	}
	missing, err := store.missing(0, 300_000)
	if err != nil || len(missing) != 1 || missing[0].attempts != 3 {
		t.Fatalf("missing = %+v, %v", missing, err)
	}
	if err := store.writeMark("BTCUSDT", 300_000, value, 11); err != nil {
		t.Fatal(err)
	}
	if missing, err := store.missing(0, 300_000); err != nil || len(missing) != 0 {
		t.Fatalf("a successful write must clear the marker: %+v, %v", missing, err)
	}

	finished := int64(5)
	reason := "partial"
	if err := store.writeCycle(cycleRecord{cellMS: 0, startedMS: 0, finishedMS: &finished, outcome: "ok", requests: 1, symbols: 2}); err != nil {
		t.Fatal(err)
	}
	if err := store.writeCycle(cycleRecord{cellMS: 0, startedMS: 0, finishedMS: &finished, outcome: "partial", reason: &reason, requests: 2, symbols: 2}); err != nil {
		t.Fatal(err)
	}
	var requests int64
	if err := store.db.QueryRow("SELECT requests FROM cycles WHERE cell_ms = 0").Scan(&requests); err != nil {
		t.Fatal(err)
	}
	if requests != 3 {
		t.Fatalf("cycle requests = %d, want 3", requests)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := openArchiveStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if count, err := reopened.countRows("marks"); err != nil || count != 2 {
		t.Fatalf("marks after reopen = %d, %v", count, err)
	}
	readOnly, err := openArchiveStoreReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer readOnly.Close()
	if rows, err := readOnly.present(datasetMarks, 0, 300_000); err != nil || len(rows) != 2 {
		t.Fatalf("read-only present = %+v, %v", rows, err)
	}
}

type fakeMarketSource struct {
	info          exchangeInfo
	infoErr       error
	listedTickers []ticker
	tickersErr    error
	premiums      []premium
	premiumErr    error
	oiPoints      []oiPoint
	oiErr         error
	takerPoints   []takerPoint
	takerErr      error
}

func (f *fakeMarketSource) exchangeInfo(context.Context) (exchangeInfo, error) {
	return f.info, f.infoErr
}
func (f *fakeMarketSource) tickers(context.Context) ([]ticker, error) {
	return f.listedTickers, f.tickersErr
}
func (f *fakeMarketSource) premium(context.Context) ([]premium, error) {
	return f.premiums, f.premiumErr
}
func (f *fakeMarketSource) openInterest(_ context.Context, symbol string) ([]oiPoint, error) {
	if f.oiErr != nil {
		return nil, f.oiErr
	}
	result := make([]oiPoint, 0, len(f.oiPoints))
	for _, point := range f.oiPoints {
		point.symbol = symbol
		result = append(result, point)
	}
	return result, nil
}
func (f *fakeMarketSource) takerFlow(_ context.Context, symbol string) ([]takerPoint, error) {
	if f.takerErr != nil {
		return nil, f.takerErr
	}
	result := make([]takerPoint, 0, len(f.takerPoints))
	for _, point := range f.takerPoints {
		point.symbol = symbol
		result = append(result, point)
	}
	return result, nil
}

func fakeSymbol(name string) symbolInfo {
	return symbolInfo{symbol: name, quote: "USDT", contractType: "PERPETUAL", status: "TRADING", tickSizeE8: 1, stepSizeE8: 1}
}

func fixedClock(ms int64) func() time.Time {
	return func() time.Time { return time.UnixMilli(ms) }
}

func TestArchiveCollectorWritesOneCellAndMarksMissing(t *testing.T) {
	store, err := openArchiveStore(filepath.Join(t.TempDir(), "archive.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cfg := testArchiveConfig(store.path)
	limit := 2400
	source := &fakeMarketSource{
		info: exchangeInfo{weightLimit: &limit, symbols: []symbolInfo{fakeSymbol("BTCUSDT"), fakeSymbol("ETHUSDT")}},
		listedTickers: []ticker{
			{symbol: "BTCUSDT", quoteVolumeE8: 10},
			{symbol: "ETHUSDT", quoteVolumeE8: 20},
		},
		premiums:    []premium{{symbol: "ETHUSDT", markPriceE8: 100, fundingPPB: 1, nextFundingMS: 2, sourceMS: 3}},
		oiPoints:    []oiPoint{{cellMS: 300_000, oiE8: 5, oiValueE8: 6}},
		takerPoints: []takerPoint{{cellMS: 300_000, buyE8: 7, sellE8: 8}},
	}
	collector := newCollector(source, store, cfg, fixedClock(300_000))
	outcome, err := collector.cycle(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if outcome.diskFull || outcome.report == nil {
		t.Fatalf("unexpected outcome: %+v", outcome)
	}
	report := outcome.report
	if report.outcome != "partial" || report.symbols != 2 || report.missing != 1 {
		t.Fatalf("cycle report = %+v", report)
	}
	if entries, err := store.lastUniverse(); err != nil || len(entries) != 2 {
		t.Fatalf("universe = %+v, %v", entries, err)
	}
	if rows, err := store.present(datasetMarks, 0, 600_000); err != nil || len(rows) != 1 {
		t.Fatalf("marks = %+v, %v", rows, err)
	}
	missing, err := store.missing(0, 600_000)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range missing {
		if row.dataset == datasetMarks && row.reason == "no_premium_row" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing marks reason not recorded: %+v", missing)
	}
}

func TestArchiveCollectorRestartDoesNotDuplicateRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archive.sqlite")
	cfg := testArchiveConfig(path)
	limit := 2400
	source := &fakeMarketSource{
		info: exchangeInfo{weightLimit: &limit, symbols: []symbolInfo{fakeSymbol("BTCUSDT"), fakeSymbol("ETHUSDT")}},
		listedTickers: []ticker{
			{symbol: "BTCUSDT", quoteVolumeE8: 10},
			{symbol: "ETHUSDT", quoteVolumeE8: 20},
		},
		premiums: []premium{
			{symbol: "BTCUSDT", markPriceE8: 100, fundingPPB: 1, nextFundingMS: 2, sourceMS: 3},
			{symbol: "ETHUSDT", markPriceE8: 200, fundingPPB: 2, nextFundingMS: 3, sourceMS: 4},
		},
		oiPoints:    []oiPoint{{cellMS: 300_000, oiE8: 5, oiValueE8: 6}},
		takerPoints: []takerPoint{{cellMS: 300_000, buyE8: 7, sellE8: 8}},
	}
	counts := func(store *archiveStore) [4]int64 {
		var values [4]int64
		for index, table := range []string{"marks", "open_interest", "taker_flow", "universe"} {
			value, err := store.countRows(table)
			if err != nil {
				t.Fatal(err)
			}
			values[index] = value
		}
		return values
	}

	first := func() [4]int64 {
		store, err := openArchiveStore(path)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		if _, err := newCollector(source, store, cfg, fixedClock(300_000)).cycle(context.Background()); err != nil {
			t.Fatal(err)
		}
		return counts(store)
	}()

	store, err := openArchiveStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := newCollector(source, store, cfg, fixedClock(300_000)).cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	second := counts(store)
	if first != second {
		t.Fatalf("a restart duplicated rows: first=%v second=%v", first, second)
	}
}

func TestArchiveCollectorReusesUniverseWhenListingFails(t *testing.T) {
	store, err := openArchiveStore(filepath.Join(t.TempDir(), "archive.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	seedUniverse(t, store, 0, "BTCUSDT")
	cfg := testArchiveConfig(store.path)
	source := &fakeMarketSource{
		infoErr:       &httpStatusError{status: 503, body: "unavailable"},
		listedTickers: []ticker{},
		premiums:      []premium{},
	}
	outcome, err := newCollector(source, store, cfg, fixedClock(300_000)).cycle(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if outcome.report.outcome != "universe_stale" || outcome.report.symbols != 1 {
		t.Fatalf("report = %+v", outcome.report)
	}
	missing, err := store.missing(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range missing {
		if row.dataset == datasetUniverse && strings.Contains(row.reason, "503") {
			found = true
		}
	}
	if !found {
		t.Fatalf("universe gap not recorded: %+v", missing)
	}
}

func TestArchiveCollectorStopsWhenTheWeightBudgetIsSpent(t *testing.T) {
	store, err := openArchiveStore(filepath.Join(t.TempDir(), "archive.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cfg := testArchiveConfig(store.path)
	cfg.weightPercent = 1
	source := &fakeMarketSource{
		info:          exchangeInfo{symbols: []symbolInfo{fakeSymbol("BTCUSDT")}},
		listedTickers: []ticker{{symbol: "BTCUSDT", quoteVolumeE8: 10}},
		premiums:      []premium{{symbol: "BTCUSDT", markPriceE8: 1}},
	}
	collector := newCollector(source, store, cfg, fixedClock(300_000))
	collector.setWeightLimit(10)
	outcome, err := collector.cycle(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if outcome.report.outcome != "throttled" {
		t.Fatalf("outcome = %q", outcome.report.outcome)
	}
	missing, err := store.missing(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range missing {
		if strings.Contains(row.reason, "budget_deferred") {
			found = true
		}
	}
	if !found {
		t.Fatalf("deferred work was not marked: %+v", missing)
	}
}

func TestArchiveReportSeparatesPresentMissingAndNeverAttempted(t *testing.T) {
	store, err := openArchiveStore(filepath.Join(t.TempDir(), "archive.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, cell := range []int64{0, 300_000, 600_000} {
		seedUniverse(t, store, cell, "BTCUSDT")
	}
	value := mark{markPriceE8: 1}
	for _, cell := range []int64{0, 300_000} {
		if err := store.writeMark("BTCUSDT", cell, value, cell); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.markMissing(datasetMarks, "BTCUSDT", 600_000, "no_premium_row", 2, 1); err != nil {
		t.Fatal(err)
	}
	for _, cell := range []int64{0, 300_000, 600_000} {
		if err := store.writeCycle(cycleRecord{cellMS: cell, startedMS: cell, outcome: "ok", requests: 1, symbols: 1}); err != nil {
			t.Fatal(err)
		}
	}
	report, err := buildArchiveReport(store, 0, 600_000, archiveCellMS)
	if err != nil {
		t.Fatal(err)
	}
	if report.symbols != 1 || report.cycles.recorded != 3 || report.cycles.expected != 3 {
		t.Fatalf("report header = %+v", report)
	}
	var marks datasetCoverage
	for _, entry := range report.datasets {
		if entry.dataset == datasetMarks {
			marks = entry
		}
	}
	if marks.expected != 3 || marks.present != 2 || marks.missing != 1 || marks.neverAttempted != 0 {
		t.Fatalf("marks coverage = %+v", marks)
	}
	if marks.reasons["no_premium_row"] != 1 || marks.coveragePermille() != 666 {
		t.Fatalf("marks reasons = %+v coverage=%d", marks.reasons, marks.coveragePermille())
	}
	if len(report.worstSymbols) != 1 || report.worstSymbols[0].longestGapCells != 1 ||
		report.worstSymbols[0].firstGapMS == nil || *report.worstSymbols[0].firstGapMS != 600_000 {
		t.Fatalf("worst symbols = %+v", report.worstSymbols)
	}
	document, err := json.Marshal(report.toJSON())
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Datasets []any `json:"datasets"`
	}
	if err := json.Unmarshal(document, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Datasets) != 4 {
		t.Fatalf("json datasets = %d", len(decoded.Datasets))
	}
	if from, to := windowOfHours(3_600_123, 1); from != 123 || to != 3_300_000 {
		t.Fatalf("window = %d..%d", from, to)
	}
}

func TestArchiveCollectorDiskBudget(t *testing.T) {
	store, err := openArchiveStore(filepath.Join(t.TempDir(), "archive.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cfg := testArchiveConfig(store.path)
	cfg.maxDiskMiB = 0
	outcome, err := newCollector(&fakeMarketSource{}, store, cfg, fixedClock(300_000)).cycle(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.diskFull || outcome.limitMiB != 0 {
		t.Fatalf("outcome = %+v", outcome)
	}
}

func TestUniverseSelectionIsDeterministicAndFiltered(t *testing.T) {
	info := exchangeInfo{symbols: []symbolInfo{
		fakeSymbol("BTCUSDT"),
		fakeSymbol("ETHUSDT"),
		{symbol: "SOLUSDT", quote: "USDT", contractType: "CURRENT_QUARTER", status: "TRADING"},
		fakeSymbol("XRPUSDT"),
	}}
	tickers := []ticker{
		{symbol: "BTCUSDT", quoteVolumeE8: 100},
		{symbol: "ETHUSDT", quoteVolumeE8: 300},
		{symbol: "XRPUSDT", quoteVolumeE8: 300},
	}
	selected := selectUniverse(info, tickers, 2)
	if len(selected) != 2 || selected[0].symbol != "ETHUSDT" || selected[0].rank != 1 ||
		selected[1].symbol != "XRPUSDT" || selected[1].rank != 2 {
		t.Fatalf("selected = %+v", selected)
	}
}

func TestWeightBudgetRefusesBeforeOverspending(t *testing.T) {
	budget := newWeightBudget(10, 0)
	if _, ok := budget.reserve(6, 0); !ok || budget.used() != 6 || budget.remaining() != 4 {
		t.Fatalf("budget = %+v", budget)
	}
	if _, ok := budget.reserve(5, 0); ok {
		t.Fatal("the budget must refuse an overspend")
	}
	if _, ok := budget.reserve(4, 1_000); !ok {
		t.Fatal("the remaining units must be spendable")
	}
	if _, ok := budget.reserve(10, weightWindowMS); !ok {
		t.Fatal("a new window must reset the counter")
	}
}
