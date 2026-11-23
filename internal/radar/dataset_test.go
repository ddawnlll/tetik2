package radar

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func createFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "market.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE universe (symbol TEXT NOT NULL, month TEXT NOT NULL);
		CREATE TABLE candles (
			symbol TEXT NOT NULL, interval TEXT NOT NULL, open_ms INTEGER NOT NULL,
			close_ms INTEGER NOT NULL, open_e8 INTEGER NOT NULL, high_e8 INTEGER NOT NULL,
			low_e8 INTEGER NOT NULL, close_e8 INTEGER NOT NULL, volume_e4 INTEGER NOT NULL,
			quote_volume_e8 INTEGER NOT NULL, trades INTEGER NOT NULL,
			taker_buy_base_e4 INTEGER NOT NULL, taker_buy_quote_e8 INTEGER NOT NULL,
			PRIMARY KEY (symbol, interval, open_ms));
		CREATE TABLE funding (
			symbol TEXT NOT NULL, funding_ms INTEGER NOT NULL, rate_ppb INTEGER NOT NULL,
			PRIMARY KEY (symbol, funding_ms));
		INSERT INTO universe VALUES ('AAAUSDT', '2026-01');
		INSERT INTO universe VALUES ('BTCUSDT', '2026-01');
		INSERT INTO candles VALUES
			('AAAUSDT','5m',0,299999,100,110,90,105,10,1000,3,4,40),
			('AAAUSDT','5m',300000,599999,105,115,100,110,20,2000,4,5,50);
		INSERT INTO funding VALUES ('AAAUSDT', 0, 25000);`)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDatasetLoadsBarsAndFundingInExactUnits(t *testing.T) {
	dataset, err := OpenDataset(createFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	defer dataset.Close()
	bars, err := dataset.Bars(context.Background(), "AAAUSDT", 0, 600_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 2 || bars[1].Close != 110 || bars[0].Volume != 10 || bars[0].TakerBuy != 4 {
		t.Fatalf("bars = %+v", bars)
	}
	symbols, err := dataset.Symbols(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(symbols) != 2 || symbols[0] != "AAAUSDT" {
		t.Fatalf("symbols = %v", symbols)
	}
	funding, err := dataset.Funding(context.Background(), "AAAUSDT", 0, 1)
	if err != nil || len(funding) != 1 || funding[0][1] != 25_000 {
		t.Fatalf("funding = %v err=%v", funding, err)
	}
}

func TestStableBaseIsExcluded(t *testing.T) {
	if !IsStableBase("USDCUSDT") || !IsStableBase("EURUSDT") {
		t.Fatal("stable base not detected")
	}
	if IsStableBase("BTCUSDT") || IsStableBase("ETHUSDT") {
		t.Fatal("false positive")
	}
}

func TestParseTimestamp(t *testing.T) {
	date, err := ParseTimestamp("2026-01-02")
	if err != nil || date != 1_767_312_000_000 {
		t.Fatalf("date = %d err=%v", date, err)
	}
	if _, err := ParseTimestamp("not-a-time"); err == nil {
		t.Fatal("expected error")
	}
}
