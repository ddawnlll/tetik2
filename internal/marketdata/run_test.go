package marketdata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunDispatchesAndPrintsUsage(t *testing.T) {
	var out bytes.Buffer
	if err := Run(context.Background(), "nope", nil, &out); err == nil {
		t.Fatal("an unknown family must fail")
	}
	for _, family := range []string{"archive", "dataset"} {
		out.Reset()
		if err := Run(context.Background(), family, nil, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "usage:") {
			t.Fatalf("%s usage = %q", family, out.String())
		}
		out.Reset()
		if err := Run(context.Background(), family, []string{"--help"}, &out); err != nil || !strings.Contains(out.String(), "usage:") {
			t.Fatalf("%s help = %q, %v", family, out.String(), err)
		}
	}
	if err := Run(context.Background(), "archive", []string{"bogus"}, &out); err == nil {
		t.Fatal("an unknown subcommand must fail")
	}
}

func TestRunArchiveCollectOnce(t *testing.T) {
	dir := writeTempConfig(t, "archive.toml", validArchiveTOML)
	dbPath := filepath.Join(t.TempDir(), "archive.sqlite")
	oldNow, oldFactory := nowFunc, archiveSourceFactory
	nowFunc = fixedClock(300_000)
	limit := 2400
	archiveSourceFactory = func(*archiveConfig) marketSource {
		return &fakeMarketSource{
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
	}
	t.Cleanup(func() { nowFunc, archiveSourceFactory = oldNow, oldFactory })

	var out bytes.Buffer
	err := Run(context.Background(), "archive", []string{"collect", "--once", "--config", dir, "--db", dbPath}, &out)
	if err != nil {
		t.Fatalf("collect: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "outcome=ok") {
		t.Fatalf("output = %q", out.String())
	}
	store, err := openArchiveStoreReadOnly(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if entries, err := store.lastUniverse(); err != nil || len(entries) != 2 {
		t.Fatalf("universe = %+v, %v", entries, err)
	}
	if count, err := store.countRows("marks"); err != nil || count != 2 {
		t.Fatalf("marks = %d, %v", count, err)
	}
}

func TestRunArchiveReportJSON(t *testing.T) {
	dir := writeTempConfig(t, "archive.toml", validArchiveTOML)
	dbPath := filepath.Join(t.TempDir(), "archive.sqlite")
	store, err := openArchiveStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, cell := range []int64{300_000, 600_000, 900_000} {
		seedUniverse(t, store, cell, "BTCUSDT")
	}
	if err := store.writeMark("BTCUSDT", 300_000, mark{markPriceE8: 1}, 1); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	oldNow := nowFunc
	nowFunc = fixedClock(3_600_123)
	t.Cleanup(func() { nowFunc = oldNow })

	var out bytes.Buffer
	if err := Run(context.Background(), "archive", []string{"report", "--json", "--hours", "1", "--config", dir, "--db", dbPath}, &out); err != nil {
		t.Fatalf("report: %v\n%s", err, out.String())
	}
	var document struct {
		Symbols  int   `json:"symbols"`
		Datasets []any `json:"datasets"`
	}
	if err := json.Unmarshal(out.Bytes(), &document); err != nil {
		t.Fatalf("json: %v\n%s", err, out.String())
	}
	if document.Symbols != 1 || len(document.Datasets) != 4 {
		t.Fatalf("document = %+v", document)
	}
}

func TestRunDatasetSyncReportAggregateAndBaseRate(t *testing.T) {
	dir := writeTempConfig(t, "dataset.toml", validDatasetTOML)
	dbPath := filepath.Join(t.TempDir(), "dataset.sqlite")
	bucket := fakeDatasetBucket(t, "2025-01")
	oldFactory := datasetBucketFactory
	datasetBucketFactory = func(*datasetConfig) bucketAPI { return bucket }
	t.Cleanup(func() { datasetBucketFactory = oldFactory })

	var out bytes.Buffer
	args := []string{"sync", "--from", "2025-01", "--to", "2025-01", "--no-funding",
		"--config", dir, "--db", dbPath}
	if err := Run(context.Background(), "dataset", args, &out); err != nil {
		t.Fatalf("sync: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "fetched: klines BTCUSDT 2025-01") ||
		!strings.Contains(out.String(), "sync: planned=2 skipped=0 fetched=2") {
		t.Fatalf("sync output = %q", out.String())
	}

	out.Reset()
	args = []string{"report", "--from", "2025-01", "--to", "2025-01", "--json",
		"--config", dir, "--db", dbPath}
	if err := Run(context.Background(), "dataset", args, &out); err != nil {
		t.Fatalf("report: %v\n%s", err, out.String())
	}
	var coverage datasetCoverageReport
	if err := json.Unmarshal(out.Bytes(), &coverage); err != nil {
		t.Fatalf("report json: %v\n%s", err, out.String())
	}
	if coverage.Dataset != "klines" || coverage.Interval != "5m" || len(coverage.Months) != 1 {
		t.Fatalf("coverage = %+v", coverage)
	}
	if coverage.Months[0].Present != 2 || coverage.Months[0].Rows != 4 {
		t.Fatalf("month = %+v", coverage.Months[0])
	}

	out.Reset()
	args = []string{"aggregate", "--interval", "5m", "--config", dir, "--db", dbPath}
	if err := Run(context.Background(), "dataset", args, &out); err != nil {
		t.Fatalf("aggregate: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "days=2") {
		t.Fatalf("aggregate output = %q", out.String())
	}

	out.Reset()
	args = []string{"label", "--interval", "5m", "--config", dir, "--db", dbPath}
	if err := Run(context.Background(), "dataset", args, &out); err != nil {
		t.Fatalf("label: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "labels=0") {
		t.Fatalf("label output = %q", out.String())
	}

	out.Reset()
	args = []string{"baserate", "--interval", "5m", "--json", "--config", dir, "--db", dbPath}
	if err := Run(context.Background(), "dataset", args, &out); err != nil {
		t.Fatalf("baserate: %v\n%s", err, out.String())
	}
	var rate baseRateReport
	if err := json.Unmarshal(out.Bytes(), &rate); err != nil {
		t.Fatalf("baserate json: %v\n%s", err, out.String())
	}
	if rate.Days != 0 || rate.Months == nil {
		t.Fatalf("rate = %+v", rate)
	}
}

func TestRunDatasetSyncReturnsAFailureExitCode(t *testing.T) {
	dir := writeTempConfig(t, "dataset.toml", validDatasetTOML)
	dbPath := filepath.Join(t.TempDir(), "dataset.sqlite")
	bucket := fakeDatasetBucket(t, "2025-01")
	key := "klines|BTCUSDT|2025-01"
	broken := bucket.archives[key]
	broken.checksumHex = strings.Repeat("0", 64)
	bucket.archives[key] = broken
	oldFactory := datasetBucketFactory
	datasetBucketFactory = func(*datasetConfig) bucketAPI { return bucket }
	t.Cleanup(func() { datasetBucketFactory = oldFactory })

	var out bytes.Buffer
	err := Run(context.Background(), "dataset", []string{"sync", "--from", "2025-01", "--to", "2025-01",
		"--no-funding", "--config", dir, "--db", dbPath}, &out)
	if err == nil || ExitCode(err) != 1 {
		t.Fatalf("err = %v code = %d", err, ExitCode(err))
	}
	if !strings.Contains(out.String(), "failed: klines BTCUSDT 2025-01") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestExitCodeMapping(t *testing.T) {
	if ExitCode(nil) != 0 {
		t.Fatal("nil must be zero")
	}
	if ExitCode(errors.New("boom")) != 1 {
		t.Fatal("plain errors are status 1")
	}
	for _, code := range []int{1, 2, 3} {
		if got := ExitCode(exitError(code, "x")); got != code {
			t.Fatalf("exit code = %d, want %d", got, code)
		}
	}
	var exit *ExitError
	if !errors.As(exitError(2, "disk"), &exit) || exit.Code != 2 {
		t.Fatal("ExitError must unwrap")
	}
}
