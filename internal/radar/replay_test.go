package radar

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func createSyntheticMarket(t *testing.T) (string, int64) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "market.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`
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
		INSERT INTO universe VALUES ('BTCUSDT', '2026-01');`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO candles
		(symbol, interval, open_ms, close_ms, open_e8, high_e8, low_e8, close_e8,
		 volume_e4, quote_volume_e8, trades, taker_buy_base_e4, taker_buy_quote_e8)
		VALUES (?1, '5m', ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12)`)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	// 2016 five-minute bars are exactly seven days, so a six-day window starts
	// on an hourly decision boundary.
	const count = 2016
	for index := 0; index < count; index++ {
		openMS := int64(index) * M5MS
		price := int64(10_000_000_000)
		btcPrice := int64(10_000_000_000)
		if index >= count-60 {
			price += int64(index-(count-60)+1) * 20_000_000
		}
		if index == count-1 {
			price += 50_000_000
		}
		volume := int64(1_000_000)
		if index >= count-BarsPerHour {
			volume = 5_000_000
		}
		takerBuy := volume * 60 / 100
		if _, err := stmt.Exec("BTCUSDT", openMS, openMS+M5MS, btcPrice, btcPrice+20_000_000,
			btcPrice-20_000_000, btcPrice, volume, 2_000_000_000_000, 1_000, takerBuy, 1_200_000_000_000); err != nil {
			t.Fatal(err)
		}
		if _, err := stmt.Exec("AAAUSDT", openMS, openMS+M5MS, price, price+20_000_000,
			price-20_000_000, price, volume, 2_000_000_000_000, 1_000, takerBuy, 1_200_000_000_000); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return path, count * M5MS
}

func TestRunReplayProducesShadowReport(t *testing.T) {
	path, atMS := createSyntheticMarket(t)
	dataset, err := OpenDataset(path)
	if err != nil {
		t.Fatal(err)
	}
	defer dataset.Close()
	cfg := DefaultScanCfg()
	cfg.MaxSymbols = 10
	report, err := RunReplay(context.Background(), dataset, atMS-6*DayMS, atMS+1, cfg, DefaultBookCfg(), DefaultPlanCfg())
	if err != nil {
		t.Fatal(err)
	}
	if report.Symbols < 2 || report.Scanned == 0 || report.Candidates == 0 {
		t.Fatalf("report = %+v", report)
	}
	if report.Alerts == 0 {
		t.Fatalf("no alerts: %+v", report)
	}
}

func TestRunBaselineReturnsPPMCounts(t *testing.T) {
	path, atMS := createSyntheticMarket(t)
	dataset, err := OpenDataset(path)
	if err != nil {
		t.Fatal(err)
	}
	defer dataset.Close()
	cfg := DefaultScanCfg()
	cfg.MaxSymbols = 10
	report, err := RunBaseline(context.Background(), dataset, atMS-10*DayMS, atMS, cfg, 1_400)
	if err != nil {
		t.Fatal(err)
	}
	if report.Samples == 0 || report.Symbols < 2 {
		t.Fatalf("report = %+v", report)
	}
}

func TestHitPPM(t *testing.T) {
	if got := hitPPM([]int64{1, -2, 3, 4}); got != 750_000 {
		t.Fatalf("hit = %d", got)
	}
	if got := hitPPM(nil); got != 0 {
		t.Fatalf("empty = %d", got)
	}
}

func TestScanDefaultsAreConservative(t *testing.T) {
	cfg := DefaultScanCfg()
	if cfg.StepHours != 1 || cfg.AlertCooldownMS != 4*H1MS || cfg.MinQuoteVolume24h != 500_000_000_000_000 {
		t.Fatalf("cfg = %+v", cfg)
	}
}
