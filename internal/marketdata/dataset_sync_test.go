package marketdata

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

type fakeBucket struct {
	symbolList    []string
	symbolErr     error
	klineMonths   map[string][]month
	fundingMonths map[string][]month
	archives      map[string]datasetArchive
}

func (b *fakeBucket) symbols(context.Context) ([]string, error) {
	if b.symbolErr != nil {
		return nil, b.symbolErr
	}
	return b.symbolList, nil
}

func (b *fakeBucket) months(_ context.Context, kind datasetKind, symbol, _ string) ([]month, error) {
	if kind == kindFunding {
		return b.fundingMonths[symbol], nil
	}
	return b.klineMonths[symbol], nil
}

func (b *fakeBucket) archive(_ context.Context, kind datasetKind, symbol, _ string, value month) (datasetArchive, error) {
	key := fmt.Sprintf("%s|%s|%s", kind, symbol, value)
	archive, ok := b.archives[key]
	if !ok {
		return datasetArchive{}, fmt.Errorf("decode: absent")
	}
	return archive, nil
}

func testDatasetConfig(root string) *datasetConfig {
	return &datasetConfig{
		dbPath: filepath.Join(root, "dataset.sqlite"), rawDir: filepath.Join(root, "raw"),
		baseURL: "https://bucket.invalid", quote: "USDT", maxDiskMiB: 20_480,
		maxUncompressedMiB: 64, requestTimeoutMS: 1_000, retryAttempts: 1,
		retryBaseMS: 0, retryMaxMS: 0, label: labelConfig{upBP: 2000, bigBP: 4000},
	}
}

func syncOptionsFor(t *testing.T, from, to string) *syncOptions {
	t.Helper()
	return &syncOptions{
		interval: "5m", from: mustMonth(t, from), to: mustMonth(t, to), funding: false,
	}
}

func fakeDatasetBucket(t *testing.T, months ...string) *fakeBucket {
	t.Helper()
	listed := make([]month, 0, len(months))
	for _, text := range months {
		listed = append(listed, mustMonth(t, text))
	}
	bucket := &fakeBucket{
		symbolList:    []string{"BTCUSDT", "ETHUSDT", "ETHUSDC"},
		klineMonths:   map[string][]month{},
		fundingMonths: map[string][]month{},
		archives:      map[string]datasetArchive{},
	}
	klineBody := "open_time,open,high,low,close,volume,close_time,quote_volume,count,taker_buy_volume,taker_buy_quote_volume,ignore\n" +
		"1735689600000,1.0,1.0,1.0,1.0,1.0,1735689899999,1.0,1,1.0,1.0,0\n" +
		"1735689900000,1.0,1.0,1.0,1.0,1.0,1735690199999,1.0,1,1.0,1.0,0\n"
	fundingBody := "calc_time,funding_interval_hours,last_funding_rate\n1735689600015,8,0.00010000\n"
	for _, symbol := range []string{"BTCUSDT", "ETHUSDT"} {
		bucket.klineMonths[symbol] = listed
		for _, value := range listed {
			bucket.archives[fmt.Sprintf("%s|%s|%s", kindKlines, symbol, value)] =
				zipOf(t, fmt.Sprintf("%s-5m-%s.csv", symbol, value), klineBody)
		}
	}
	bucket.fundingMonths["BTCUSDT"] = listed[:1]
	for _, value := range listed[:1] {
		bucket.archives[fmt.Sprintf("%s|%s|%s", kindFunding, "BTCUSDT", value)] =
			zipOf(t, fmt.Sprintf("BTCUSDT-fundingRate-%s.csv", value), fundingBody)
	}
	return bucket
}

func TestSyncIngestsOnceAndResumes(t *testing.T) {
	cfg := testDatasetConfig(t.TempDir())
	store, err := openDatasetStore(cfg.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	bucket := fakeDatasetBucket(t, "2025-01")
	var events []syncEvent
	report, err := runSync(context.Background(), cfg, store, bucket, syncOptionsFor(t, "2025-01", "2025-01"), 1, func(event syncEvent) {
		events = append(events, event)
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.fetched != 2 || report.failed != 0 || report.rows != 4 || len(events) != 2 {
		t.Fatalf("report = %+v events=%d", report, len(events))
	}
	if count, err := store.countCandles("BTCUSDT", "5m"); err != nil || count != 2 {
		t.Fatalf("BTC candles = %d, %v", count, err)
	}
	if count, err := store.countCandles("ETHUSDT", "5m"); err != nil || count != 2 {
		t.Fatalf("ETH candles = %d, %v", count, err)
	}
	again, err := runSync(context.Background(), cfg, store, bucket, syncOptionsFor(t, "2025-01", "2025-01"), 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again.fetched != 0 || again.skipped != 2 {
		t.Fatalf("rerun = %+v", again)
	}
	if count, err := store.countCandles("BTCUSDT", "5m"); err != nil || count != 2 {
		t.Fatalf("BTC candles after rerun = %d, %v", count, err)
	}
}

func TestSyncRecordsABadChecksumAndContinues(t *testing.T) {
	cfg := testDatasetConfig(t.TempDir())
	store, err := openDatasetStore(cfg.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	bucket := fakeDatasetBucket(t, "2025-01")
	key := fmt.Sprintf("%s|%s|%s", kindKlines, "BTCUSDT", "2025-01")
	broken := bucket.archives[key]
	broken.checksumHex = strings.Repeat("0", 64)
	bucket.archives[key] = broken
	report, err := runSync(context.Background(), cfg, store, bucket, syncOptionsFor(t, "2025-01", "2025-01"), 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.failed != 1 || report.fetched != 1 {
		t.Fatalf("report = %+v", report)
	}
	reason, ok, err := store.recordedFailure("BTCUSDT", "2025-01")
	if err != nil || !ok || !strings.Contains(reason, "checksum") {
		t.Fatalf("failure = %q, %v, %v", reason, ok, err)
	}
	if present, err := store.hasMonth(kindKlines, "BTCUSDT", "5m", mustMonth(t, "2025-01")); err != nil || present {
		t.Fatalf("a failed month must remain absent: %v, %v", present, err)
	}
}

func TestSyncDryRunWritesNothing(t *testing.T) {
	cfg := testDatasetConfig(t.TempDir())
	store, err := openDatasetStore(cfg.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	bucket := fakeDatasetBucket(t, "2025-01")
	options := syncOptionsFor(t, "2025-01", "2025-01")
	options.dryRun = true
	report, err := runSync(context.Background(), cfg, store, bucket, options, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.plan) != 2 || report.fetched != 0 {
		t.Fatalf("report = %+v", report)
	}
	if count, err := store.countCandles("BTCUSDT", "5m"); err != nil || count != 0 {
		t.Fatalf("dry run wrote candles: %d, %v", count, err)
	}
}

func TestSyncLimitDefersAndFundingIsOptional(t *testing.T) {
	cfg := testDatasetConfig(t.TempDir())
	store, err := openDatasetStore(cfg.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	bucket := fakeDatasetBucket(t, "2025-01", "2025-02")
	options := syncOptionsFor(t, "2025-01", "2025-02")
	limit := 1
	options.limit = &limit
	options.funding = true
	report, err := runSync(context.Background(), cfg, store, bucket, options, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.plan) != 5 || report.fetched != 1 || report.deferred != 4 {
		t.Fatalf("report = %+v", report)
	}
}

func TestSyncStopsOnTheDiskBudget(t *testing.T) {
	cfg := testDatasetConfig(t.TempDir())
	cfg.maxDiskMiB = 0
	store, err := openDatasetStore(cfg.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	bucket := fakeDatasetBucket(t, "2025-01")
	var event syncEvent
	report, err := runSync(context.Background(), cfg, store, bucket, syncOptionsFor(t, "2025-01", "2025-01"), 1, func(value syncEvent) {
		event = value
	})
	if err != nil {
		t.Fatal(err)
	}
	if !report.stoppedOnBudget || report.fetched != 0 || event.event != "budget" {
		t.Fatalf("report = %+v event=%+v", report, event)
	}
}

func TestSyncStopsWhenTheBucketListingFails(t *testing.T) {
	cfg := testDatasetConfig(t.TempDir())
	store, err := openDatasetStore(cfg.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	bucket := fakeDatasetBucket(t, "2025-01")
	bucket.symbolErr = fmt.Errorf("network: down")
	if _, err := runSync(context.Background(), cfg, store, bucket, syncOptionsFor(t, "2025-01", "2025-01"), 1, nil); err == nil {
		t.Fatal("a failed universe listing must stop the run")
	}
}

func TestExplicitSymbolsMustMatchTheQuote(t *testing.T) {
	got, err := explicitSymbols([]string{"BTCUSDT", "BTCUSDT"}, "USDT")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "BTCUSDT" {
		t.Fatalf("symbols = %v", got)
	}
	for _, bad := range [][]string{{""}, {"btcusdt"}, {"BTCUSDC"}, {"ETHUSDC"}} {
		if _, err := explicitSymbols(bad, "USDT"); err == nil {
			t.Fatalf("%v must be rejected", bad)
		}
	}
}

func TestSyncValidatesOptions(t *testing.T) {
	for _, options := range []*syncOptions{
		{interval: "", from: mustMonth(t, "2025-01"), to: mustMonth(t, "2025-01")},
		{interval: "5-m", from: mustMonth(t, "2025-01"), to: mustMonth(t, "2025-01")},
		{interval: "5m", from: mustMonth(t, "2025-02"), to: mustMonth(t, "2025-01")},
		{interval: "5m", from: mustMonth(t, "2025-01"), to: mustMonth(t, "2025-01"), limit: intPtr(0)},
	} {
		if err := validateSync(options); err == nil {
			t.Fatalf("options must be rejected: %+v", options)
		}
	}
}

func intPtr(value int) *int { return &value }
