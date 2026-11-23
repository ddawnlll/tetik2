package marketdata

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validArchiveTOML = `db_path = "var/archive/market.sqlite"
cell_ms = 300000
max_symbols = 150
weight_percent = 50
max_disk_mib = 512
request_timeout_ms = 10000
retry_attempts = 3
retry_base_ms = 250
retry_max_ms = 4000
`

const validDatasetTOML = `base_url = "https://data.binance.vision"
db_path = "var/dataset/market.sqlite"
raw_dir = "var/dataset/raw"
quote = "USDT"
max_disk_mib = 20480
max_uncompressed_mib = 64
request_timeout_ms = 60000
retry_attempts = 3
retry_base_ms = 500
retry_max_ms = 8000

[label]
up_bp = 2000
big_bp = 4000
`

func writeTempConfig(t *testing.T, name, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestArchiveConfigParsesAndValidates(t *testing.T) {
	cfg, err := loadArchiveConfig(writeTempConfig(t, "archive.toml", validArchiveTOML))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.cellMS != archiveCellMS || cfg.maxSymbols != 150 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.weightBudget(2400) != 1200 {
		t.Fatalf("weight budget = %d, want 1200", cfg.weightBudget(2400))
	}
	if cfg.maxDiskBytes() != 512*1024*1024 {
		t.Fatalf("disk bytes = %d", cfg.maxDiskBytes())
	}
	if cfg.retryPolicy().attempts != 3 {
		t.Fatalf("retry attempts = %d", cfg.retryPolicy().attempts)
	}

	bad := map[string][2]string{
		"cell":        {"cell_ms = 300000", "cell_ms = 60000"},
		"symbols":     {"max_symbols = 150", "max_symbols = 0"},
		"weight":      {"weight_percent = 50", "weight_percent = 0"},
		"disk":        {"max_disk_mib = 512", "max_disk_mib = 0"},
		"absolute":    {`db_path = "var/archive/market.sqlite"`, `db_path = "/var/market.sqlite"`},
		"retries":     {"retry_attempts = 3", "retry_attempts = 0"},
		"retry_order": {"retry_max_ms = 4000", "retry_max_ms = 1"},
		"unknown":     {"max_symbols = 150", "mystery = 1"},
		"missing":     {"max_disk_mib = 512\n", ""},
	}
	for name, change := range bad {
		t.Run(name, func(t *testing.T) {
			body := strings.Replace(validArchiveTOML, change[0], change[1], 1)
			if _, err := loadArchiveConfig(writeTempConfig(t, "archive.toml", body)); err == nil {
				t.Fatalf("config should be rejected: %s", change[1])
			}
		})
	}
	if _, err := loadArchiveConfig(t.TempDir()); err == nil || !strings.Contains(err.Error(), "archive.toml") {
		t.Fatalf("missing file error = %v", err)
	}
}

func TestDatasetConfigParsesAndValidates(t *testing.T) {
	cfg, err := loadDatasetConfig(writeTempConfig(t, "dataset.toml", validDatasetTOML))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.quote != "USDT" || cfg.label.upBP != 2000 || cfg.label.bigBP != 4000 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.baseURL != "https://data.binance.vision" {
		t.Fatalf("base url = %q", cfg.baseURL)
	}
	if cfg.maxUncompressedBytes() != 64*1024*1024 {
		t.Fatalf("uncompressed bytes = %d", cfg.maxUncompressedBytes())
	}

	bad := map[string][2]string{
		"absolute_db":  {`db_path = "var/dataset/market.sqlite"`, `db_path = "/var/dataset.sqlite"`},
		"parent":       {`raw_dir = "var/dataset/raw"`, `raw_dir = "../raw"`},
		"base_url":     {`base_url = "https://data.binance.vision"`, `base_url = "http://insecure.example"`},
		"quote":        {`quote = "USDT"`, `quote = "usdt"`},
		"quote_digit":  {`quote = "USDT"`, `quote = "USDT1"`},
		"disk":         {"max_disk_mib = 20480", "max_disk_mib = 1"},
		"uncompressed": {"max_uncompressed_mib = 64", "max_uncompressed_mib = 0"},
		"up_bp":        {"up_bp = 2000", "up_bp = 0"},
		"big_bp":       {"big_bp = 4000", "big_bp = 2000"},
		"retries":      {"retry_attempts = 3", "retry_attempts = 0"},
		"retry_order":  {"retry_max_ms = 8000", "retry_max_ms = 1"},
	}
	for name, change := range bad {
		t.Run(name, func(t *testing.T) {
			body := strings.Replace(validDatasetTOML, change[0], change[1], 1)
			if _, err := loadDatasetConfig(writeTempConfig(t, "dataset.toml", body)); err == nil {
				t.Fatalf("config should be rejected: %s", change[1])
			}
		})
	}
	withoutLabel := strings.Split(validDatasetTOML, "[label]")[0]
	if _, err := loadDatasetConfig(writeTempConfig(t, "dataset.toml", withoutLabel)); err == nil {
		t.Fatal("a missing [label] table must be rejected")
	}
}

func TestArchiveFixedIsExact(t *testing.T) {
	cases := []struct {
		text   string
		digits int
		want   int64
	}{
		{"0.00139900", scale8, 139_900},
		{"92982.07900000", scale8, 9_298_207_900_000},
		{"6029148207.98293700", scale6, 6_029_148_207_982_937},
		{"-0.00001234", scale9, -12_340},
		{"7", scale8, 700_000_000},
		{"0", scale8, 0},
		{".5", scale8, 50_000_000},
		{"1.50000000", scale8, 150_000_000},
		{"92233720368.54775807", scale8, 9223372036854775807},
	}
	for _, test := range cases {
		got, ok := archiveParseFixed(test.text, test.digits)
		if !ok || got != test.want {
			t.Fatalf("archiveParseFixed(%q, %d) = %d, %v; want %d", test.text, test.digits, got, ok, test.want)
		}
	}
	for _, text := range []string{"1.000000001", "abc", "", "1.2.3", "--1", "1e8"} {
		if _, ok := archiveParseFixed(text, scale8); ok {
			t.Fatalf("%q must be rejected", text)
		}
	}
}

func TestDatasetScaledIsExact(t *testing.T) {
	cases := []struct {
		text   string
		digits int
		want   int64
	}{
		{"93548.80", scale8, 9_354_880_000_000},
		{"0.00001234", scale8, 1234},
		{"1", scale8, 100_000_000},
		{"0.00010000", scale9, 100_000},
		{"-0.000012345", scale9, -12_345},
		{"5.5E-7", scale9, 550},
		{"1E-9", scale9, 1},
		{"-2.5E-7", scale9, -250},
		{"1E2", scale8, 10_000_000_000},
		{"1.5E-6", scale8, 150},
		{"341.604", 4, 3_416_040},
		{"94882042450", 4, 948_820_424_500_000},
	}
	for _, test := range cases {
		got, err := scaledParse(test.text, test.digits)
		if err != nil || got != test.want {
			t.Fatalf("scaledParse(%q, %d) = %d, %v; want %d", test.text, test.digits, got, err, test.want)
		}
	}
	for _, test := range []struct {
		text   string
		digits int
	}{
		{"1.234567891E-2", scale8},
		{"1.2345678912E-9", scale9},
		{"1E", scale8},
		{"1E+", scale8},
		{"1E999", scale8},
		{"+1", scale8},
		{" 1", scale8},
		{"0.00001", 4},
		{"1000000000000000", 4},
	} {
		if _, err := scaledParse(test.text, test.digits); err == nil {
			t.Fatalf("%q at scale %d must be rejected", test.text, test.digits)
		}
	}
}

func TestMonthParsingOrderingAndRanges(t *testing.T) {
	if _, err := parseMonth("2025-01"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"2025-1", "2025-013", "25-01", "2025/01", "2025-00", "2025-13", ""} {
		if _, err := parseMonth(bad); err == nil {
			t.Fatalf("%q must be rejected", bad)
		}
	}
	january, _ := parseMonth("2025-01")
	december, _ := parseMonth("2024-12")
	if !december.before(january) || january.before(december) {
		t.Fatal("month ordering is wrong")
	}
	if december.next() != january {
		t.Fatal("next month is wrong")
	}
	if previous, ok := january.previous(); !ok || previous != december {
		t.Fatal("previous month is wrong")
	}
	if value, err := monthFromUnixMilli(1_763_333_496_000); err != nil || value.String() != "2025-11" {
		t.Fatalf("from unix millis = %v, %v", value, err)
	}
	months := monthsBetween(mustMonth(t, "2024-11"), mustMonth(t, "2025-02"))
	if len(months) != 4 || months[0].String() != "2024-11" || months[3].String() != "2025-02" {
		t.Fatalf("monthsBetween = %v", months)
	}
	if len(monthsBetween(mustMonth(t, "2025-02"), mustMonth(t, "2025-01"))) != 0 {
		t.Fatal("an inverted range must be empty")
	}
	if value, ok := mustMonth(t, "2025-01").minusMonths(60); !ok || value.String() != "2020-01" {
		t.Fatalf("minusMonths = %v, %v", value, ok)
	}
	if _, ok := mustMonth(t, "2025-01").minusMonths(61); ok {
		t.Fatal("a range before 2020 must fail")
	}
}

func mustMonth(t *testing.T, text string) month {
	t.Helper()
	value, err := parseMonth(text)
	if err != nil {
		t.Fatal(err)
	}
	return value
}
