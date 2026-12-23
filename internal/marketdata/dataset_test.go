package marketdata

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
)

const klineCSV = "open_time,open,high,low,close,volume,close_time,quote_volume,count,taker_buy_volume,taker_buy_quote_volume,ignore\n" +
	"1735689600000,93548.80,93690.00,93514.20,93648.40,341.604,1735689899999,31982601.30680,8176,148.318,13885565.65110,0\n" +
	"1735689900000,93648.30,93666.70,93576.90,93585.90,166.341,1735690199999,15570568.36860,4688,82.529,7724997.75640,0\n"

func TestKlineCSVParsingIsExact(t *testing.T) {
	rows, err := parseKlineCSV(klineCSV)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].openMS != 1_735_689_600_000 {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].openE8 != 9_354_880_000_000 || rows[0].quoteVolumeE8 != 3_198_260_130_680_000 {
		t.Fatalf("exact fields = %+v", rows[0])
	}
	if rows[0].volumeE4 != 3_416_040 || rows[0].trades != 8176 {
		t.Fatalf("quantity fields = %+v", rows[0])
	}
	withoutHeader := strings.Join(strings.Split(klineCSV, "\n")[1:], "\n")
	if rows, err := parseKlineCSV(withoutHeader); err != nil || len(rows) != 2 {
		t.Fatalf("header optional = %v, %v", rows, err)
	}
	for _, test := range []struct {
		body   string
		needle string
	}{
		{"1735689600000,1,2,3\n", "expected 12 fields"},
		{"1,0,1,1,1,1,2,1,1,1,1,0\n", "price must be positive"},
		{"2,1,1,1,1,1,2,1,1,1,1,0\n1,1,1,1,1,1,2,1,1,1,1,0\n", "not increasing"},
	} {
		_, err := parseKlineCSV(test.body)
		if err == nil || !strings.Contains(err.Error(), test.needle) {
			t.Fatalf("error = %v, want %s", err, test.needle)
		}
	}
}

func TestFundingCSVParsingKeepsSign(t *testing.T) {
	text := "calc_time,funding_interval_hours,last_funding_rate\n" +
		"1735689600015,8,0.00010000\n1735718400000,8,-0.00005000\n"
	rows, err := parseFundingCSV(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ratePPB != 100_000 || rows[1].ratePPB != -50_000 {
		t.Fatalf("rows = %+v", rows)
	}
	if _, err := parseFundingCSV("1,8\n"); err == nil {
		t.Fatal("a short funding row must be rejected")
	}
}

const prefixPage = `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
<Name>data.binance.vision</Name>
<Prefix>data/futures/um/monthly/klines/</Prefix>
<NextMarker>data/futures/um/monthly/klines/1000BONKUSDT/</NextMarker>
<IsTruncated>true</IsTruncated>
<CommonPrefixes><Prefix>data/futures/um/monthly/klines/0GUSDT/</Prefix></CommonPrefixes>
<CommonPrefixes><Prefix>data/futures/um/monthly/klines/1000BONKUSDC/</Prefix></CommonPrefixes>
<CommonPrefixes><Prefix>data/futures/um/monthly/klines/1000BONKUSDT/</Prefix></CommonPrefixes>
</ListBucketResult>`

const keyPage = `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult>
<IsTruncated>false</IsTruncated>
<Contents><Key>data/futures/um/monthly/klines/BTCUSDT/5m/BTCUSDT-5m-2025-01.zip</Key><Size>412755</Size></Contents>
<Contents><Key>data/futures/um/monthly/klines/BTCUSDT/5m/BTCUSDT-5m-2025-01.zip.CHECKSUM</Key><Size>95</Size></Contents>
</ListBucketResult>`

func TestListingParsing(t *testing.T) {
	page, err := parseListing(prefixPage)
	if err != nil {
		t.Fatal(err)
	}
	if !page.truncated || page.nextMarker != "data/futures/um/monthly/klines/1000BONKUSDT/" {
		t.Fatalf("page = %+v", page)
	}
	var symbols []string
	for _, prefix := range page.prefixes {
		if symbol, ok := symbolFromPrefix(prefix); ok {
			symbols = append(symbols, symbol)
		}
	}
	if strings.Join(symbols, ",") != "0GUSDT,1000BONKUSDC,1000BONKUSDT" {
		t.Fatalf("symbols = %v", symbols)
	}
	if got := strings.Join(filterQuote(symbols, "USDT"), ","); got != "0GUSDT,1000BONKUSDT" {
		t.Fatalf("filtered = %s", got)
	}
	keys, err := parseListing(keyPage)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys.keys) != 2 || keys.keys[0].size != 412_755 {
		t.Fatalf("keys = %+v", keys)
	}
	if value, ok := monthFromKey(keys.keys[0].key); !ok || value.String() != "2025-01" {
		t.Fatalf("month = %v, %v", value, ok)
	}
	if _, ok := monthFromKey(keys.keys[1].key); ok {
		t.Fatal("a checksum key must not yield a month")
	}
	if _, err := parseListing("<Error><Code>NoSuchBucket</Code><Message>gone</Message></Error>"); err == nil || !strings.Contains(err.Error(), "NoSuchBucket") {
		t.Fatalf("error = %v", err)
	}
	for _, key := range []string{
		"data/x/BTCUSDT-5m.zip", "data/x/BTCUSDT-5m-2025-1.zip",
		"data/x/BTCUSDT-5m-2025-13.zip", "data/x/BTCUSDT-5m-2025-01.csv",
	} {
		if _, ok := monthFromKey(key); ok {
			t.Fatalf("%q must be rejected", key)
		}
	}
}

func zipOf(t *testing.T, name, body string) datasetArchive {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	entry, err := writer.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	data := buffer.Bytes()
	digest := sha256.Sum256(data)
	return datasetArchive{bytes: data, checksumHex: hex.EncodeToString(digest[:])}
}

func TestDatasetKeysChecksumsAndExtraction(t *testing.T) {
	value := mustMonth(t, "2025-01")
	if got := kindKlines.key("BTCUSDT", "5m", value); got != "data/futures/um/monthly/klines/BTCUSDT/5m/BTCUSDT-5m-2025-01.zip" {
		t.Fatalf("kline key = %s", got)
	}
	if got := kindFunding.key("BTCUSDT", "5m", value); got != "data/futures/um/monthly/fundingRate/BTCUSDT/BTCUSDT-fundingRate-2025-01.zip" {
		t.Fatalf("funding key = %s", got)
	}
	digest := "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if got, err := parseChecksum(digest + "  file.zip\n"); err != nil || got != digest {
		t.Fatalf("checksum = %q, %v", got, err)
	}
	if err := verifyChecksum([]byte("hello"), digest); err != nil {
		t.Fatal(err)
	}
	if err := verifyChecksum([]byte("other"), digest); err == nil {
		t.Fatal("a bad checksum must be rejected")
	}
	for _, bad := range []string{"", "nothex", digest[:10]} {
		if _, err := parseChecksum(bad); err == nil {
			t.Fatalf("%q must be rejected", bad)
		}
	}
	archive := zipOf(t, "BTCUSDT-5m-2025-01.csv", "open_time,open\n1,2\n")
	text, err := extractCSV(archive, 1024)
	if err != nil || !strings.HasPrefix(text, "open_time") {
		t.Fatalf("extracted = %q, %v", text, err)
	}
	if _, err := extractCSV(zipOf(t, "readme.txt", "not a csv"), 1024); err == nil {
		t.Fatal("an archive without a CSV must fail")
	}
	if _, err := extractCSV(zipOf(t, "big.csv", strings.Repeat("x", 2048)), 1024); err == nil {
		t.Fatal("an oversized member must fail")
	}
}

func testKlineRow(openMS int64) klineRow {
	return klineRow{
		openMS: openMS, closeMS: openMS + 299_999, openE8: 100, highE8: 110,
		lowE8: 90, closeE8: 105, volumeE4: 10_000, quoteVolumeE8: 100_000,
		trades: 7, takerBuyBaseE4: 4_000, takerBuyQuoteE8: 40_000,
	}
}

func TestDatasetStoreIsIdempotentAndClearsFailures(t *testing.T) {
	store, err := openDatasetStore(filepath.Join(t.TempDir(), "dataset.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	january := mustMonth(t, "2025-01")
	rows := []klineRow{testKlineRow(1_000), testKlineRow(301_000)}
	if written, err := store.writeKlines("BTCUSDT", "5m", january, rows, 10, 1); err != nil || written != 2 {
		t.Fatalf("write = %d, %v", written, err)
	}
	if written, err := store.writeKlines("BTCUSDT", "5m", january, rows, 10, 2); err != nil || written != 2 {
		t.Fatalf("rewrite = %d, %v", written, err)
	}
	if count, err := store.countCandles("BTCUSDT", "5m"); err != nil || count != 2 {
		t.Fatalf("candles = %d, %v", count, err)
	}
	if present, err := store.hasMonth(kindKlines, "BTCUSDT", "5m", january); err != nil || !present {
		t.Fatalf("has month = %v, %v", present, err)
	}
	if present, err := store.hasMonth(kindKlines, "BTCUSDT", "5m", mustMonth(t, "2025-02")); err != nil || present {
		t.Fatalf("wrong month = %v, %v", present, err)
	}

	if err := store.recordFailure(kindKlines, "BTCUSDT", "5m", january, "checksum", 1, 10); err != nil {
		t.Fatal(err)
	}
	if err := store.recordFailure(kindKlines, "BTCUSDT", "5m", january, "checksum", 2, 20); err != nil {
		t.Fatal(err)
	}
	reason, ok, err := store.recordedFailure("BTCUSDT", "2025-01")
	if err != nil || !ok || reason != "checksum" {
		t.Fatalf("failure = %q, %v, %v", reason, ok, err)
	}
	if _, err := store.writeKlines("BTCUSDT", "5m", january, []klineRow{testKlineRow(1_000)}, 10, 30); err != nil {
		t.Fatal(err)
	}
	missing, err := store.db.Query("SELECT COUNT(*) FROM failures")
	if err != nil {
		t.Fatal(err)
	}
	defer missing.Close()
	var failures int64
	missing.Next()
	missing.Scan(&failures)
	if failures != 0 {
		t.Fatalf("failures after success = %d", failures)
	}
}

func TestDatasetStoreCoverage(t *testing.T) {
	store, err := openDatasetStore(filepath.Join(t.TempDir(), "dataset.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	january := mustMonth(t, "2025-01")
	for _, symbol := range []string{"BTCUSDT", "ETHUSDT"} {
		if _, err := store.writeKlines(symbol, "5m", january, []klineRow{testKlineRow(1_000)}, 10, 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.Exec("INSERT INTO universe (symbol, month) VALUES ('SOLUSDT', '2025-01')"); err != nil {
		t.Fatal(err)
	}
	coverage, err := store.monthCoverage(kindKlines, "5m", january)
	if err != nil {
		t.Fatal(err)
	}
	if coverage.expected != 3 || coverage.present != 2 || coverage.rows != 2 ||
		len(coverage.missing) != 1 || coverage.missing[0] != "SOLUSDT" {
		t.Fatalf("coverage = %+v", coverage)
	}
	if store.diskBytes() <= 0 {
		t.Fatal("disk bytes must be positive")
	}
}

// The archive stores some base volumes as printed floats, for example XRPUSDT
// 2020-01. Only such an artifact is rounded; a real fifth decimal is refused.
func TestQuantityRoundsOnlyFloatArtifacts(t *testing.T) {
	for text, want := range map[string]int64{
		"108824285.69999999": 1_088_242_857_000,
		"0.30000001":         3_000,
		"12.5":               125_000,
		"1.23450010":         12_345,
	} {
		if got, err := parseQuantity(text, 0); err != nil || got != want {
			t.Errorf("%s = %d, %v; want %d", text, got, err, want)
		}
	}
	for _, text := range []string{"1.23455", "1.23450011", "1.2344998", "1.23455000000001", "1.2345000x000", "-0.00000001", "-1", "x"} {
		if got, err := parseQuantity(text, 0); err == nil {
			t.Errorf("%s was accepted as %d", text, got)
		}
	}
	for text, want := range map[string]int64{"10614350.699189998": 1_061_435_069_919_000, "0.000000014": 1, "1.2345678901E7": 1_234_567_890_100_000, "7": 700_000_000} {
		if got, err := parseScaledField(text, 0); err != nil || got != want {
			t.Errorf("quote volume %s = %d, %v; want %d", text, got, err, want)
		}
	}
	for _, text := range []string{"-0.000000001", "1.00000000x", "1.0000000000-1", "92233720368.547758079", "1.23E-20"} {
		if got, err := parseScaledField(text, 0); err == nil {
			t.Errorf("quote volume %s was accepted as %d", text, got)
		}
	}
	if _, err := parsePrice("1.299999999", 0); err == nil {
		t.Error("a price was rounded")
	}
}
