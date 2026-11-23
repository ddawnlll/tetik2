package radar

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Dataset is a read-only connection to the historical market database.
type Dataset struct {
	db *sql.DB
}

// OpenDataset opens the V02 dataset without taking a write lock.
func OpenDataset(path string) (*Dataset, error) {
	dsn := "file:" + path + "?mode=ro"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open dataset: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA busy_timeout = 10000; PRAGMA query_only = ON;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("open dataset: %w", err)
	}
	return &Dataset{db: db}, nil
}

// Close releases the dataset connection.
func (d *Dataset) Close() error { return d.db.Close() }

// Symbols returns every symbol the archive has ever listed.
func (d *Dataset) Symbols(ctx context.Context) ([]string, error) {
	rows, err := d.db.QueryContext(ctx, "SELECT DISTINCT symbol FROM universe ORDER BY symbol")
	if err != nil {
		return nil, fmt.Errorf("dataset symbols: %w", err)
	}
	defer rows.Close()
	symbols := make([]string, 0)
	for rows.Next() {
		var symbol string
		if err := rows.Scan(&symbol); err != nil {
			return nil, err
		}
		symbols = append(symbols, symbol)
	}
	return symbols, rows.Err()
}

// SymbolsWithData returns symbols with at least one candle in [from, to),
// ordered by quote volume in the window.
func (d *Dataset) SymbolsWithData(ctx context.Context, fromMS, toMS int64) ([]string, error) {
	rows, err := d.db.QueryContext(ctx, `
		SELECT symbol, MAX(quote_volume_e8) AS qv
		FROM candles
		WHERE interval = '5m' AND open_ms >= ?1 AND open_ms < ?2
		GROUP BY symbol
		HAVING qv > 0
		ORDER BY qv DESC`, fromMS, toMS)
	if err != nil {
		return nil, fmt.Errorf("dataset symbols: %w", err)
	}
	defer rows.Close()
	symbols := make([]string, 0)
	for rows.Next() {
		var symbol string
		var qv int64
		if err := rows.Scan(&symbol, &qv); err != nil {
			return nil, err
		}
		symbols = append(symbols, symbol)
	}
	return symbols, rows.Err()
}

// Bars loads closed five-minute bars in [from, to) ordered by open time.
func (d *Dataset) Bars(ctx context.Context, symbol string, fromMS, toMS int64) ([]Bar, error) {
	rows, err := d.db.QueryContext(ctx, `
		SELECT open_ms, open_e8, high_e8, low_e8, close_e8,
		       volume_e4, quote_volume_e8, taker_buy_base_e4, trades
		FROM candles
		WHERE symbol = ?1 AND interval = '5m'
		  AND open_ms >= ?2 AND open_ms < ?3
		ORDER BY open_ms`, symbol, fromMS, toMS)
	if err != nil {
		return nil, fmt.Errorf("dataset bars: %w", err)
	}
	defer rows.Close()
	bars := make([]Bar, 0)
	for rows.Next() {
		var bar Bar
		if err := rows.Scan(&bar.OpenMS, &bar.Open, &bar.High, &bar.Low, &bar.Close,
			&bar.Volume, &bar.QuoteVolume, &bar.TakerBuy, &bar.Trades); err != nil {
			return nil, err
		}
		bars = append(bars, bar)
	}
	return bars, rows.Err()
}

// FirstBarMS returns the first candle time for a symbol.
func (d *Dataset) FirstBarMS(ctx context.Context, symbol string) (int64, bool, error) {
	var value sql.NullInt64
	err := d.db.QueryRowContext(ctx,
		"SELECT MIN(open_ms) FROM candles WHERE symbol = ?1 AND interval = '5m'", symbol).Scan(&value)
	if err != nil {
		return 0, false, err
	}
	return value.Int64, value.Valid, nil
}

// NewestBarMS returns the newest candle time in the dataset.
func (d *Dataset) NewestBarMS(ctx context.Context) (int64, bool, error) {
	var value sql.NullInt64
	err := d.db.QueryRowContext(ctx,
		"SELECT MAX(open_ms) FROM candles WHERE interval = '5m'").Scan(&value)
	if err != nil {
		return 0, false, err
	}
	return value.Int64, value.Valid, nil
}

// Funding returns funding rates in [from, to) as time and parts per billion.
func (d *Dataset) Funding(ctx context.Context, symbol string, fromMS, toMS int64) ([][2]int64, error) {
	rows, err := d.db.QueryContext(ctx, `
		SELECT funding_ms, rate_ppb FROM funding
		WHERE symbol = ?1 AND funding_ms >= ?2 AND funding_ms < ?3
		ORDER BY funding_ms`, symbol, fromMS, toMS)
	if err != nil {
		if isMissingTable(err, "funding") {
			return nil, nil
		}
		return nil, fmt.Errorf("dataset funding: %w", err)
	}
	defer rows.Close()
	values := make([][2]int64, 0)
	for rows.Next() {
		var at, rate int64
		if err := rows.Scan(&at, &rate); err != nil {
			return nil, err
		}
		values = append(values, [2]int64{at, rate})
	}
	return values, rows.Err()
}

// HasWarmup reports whether the dataset covers at least one full day before atMS.
func (d *Dataset) HasWarmup(ctx context.Context, symbol string, atMS int64) (bool, error) {
	first, ok, err := d.FirstBarMS(ctx, symbol)
	if err != nil || !ok {
		return false, err
	}
	return satSub(atMS, first) >= DayMS, nil
}

func isMissingTable(err error, table string) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "no such table: "+table)
}

// Archive is a read-only connection to the V01 live archive.
type Archive struct {
	db *sql.DB
}

// OpenArchive opens the archive without taking a write lock.
func OpenArchive(path string) (*Archive, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return nil, fmt.Errorf("open archive: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA busy_timeout = 5000; PRAGMA query_only = ON;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("open archive: %w", err)
	}
	return &Archive{db: db}, nil
}

// Close releases the archive connection.
func (a *Archive) Close() error { return a.db.Close() }

// FundingPPB returns the newest funding rate no older than maxAgeMS.
func (a *Archive) FundingPPB(ctx context.Context, symbol string, atMS, maxAgeMS int64) (*int64, error) {
	var value int64
	err := a.db.QueryRowContext(ctx, `
		SELECT funding_ppb FROM marks
		WHERE symbol = ?1 AND cell_ms <= ?2 AND cell_ms >= ?3
		ORDER BY cell_ms DESC LIMIT 1`, symbol, atMS, satSub(atMS, maxAgeMS)).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &value, nil
}

// OIChangePPM returns open-interest change over windowMS when two snapshots exist.
func (a *Archive) OIChangePPM(ctx context.Context, symbol string, atMS, windowMS, maxAgeMS int64) (*int64, error) {
	rows, err := a.db.QueryContext(ctx, `
		SELECT cell_ms, oi_e8 FROM open_interest
		WHERE symbol = ?1 AND cell_ms <= ?2 AND cell_ms >= ?3
		ORDER BY cell_ms ASC`, symbol, atMS, satSub(atMS, windowMS))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var firstAt, firstOI, lastAt, lastOI int64
	count := 0
	for rows.Next() {
		var at, oi int64
		if err := rows.Scan(&at, &oi); err != nil {
			return nil, err
		}
		if count == 0 {
			firstAt, firstOI = at, oi
		}
		lastAt, lastOI = at, oi
		count++
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if count < 2 || firstOI <= 0 || lastAt == firstAt || lastAt < satSub(atMS, maxAgeMS) {
		return nil, nil
	}
	value := retPPM(firstOI, lastOI)
	return &value, nil
}

// TakerRatioPPM returns the newest taker buy/sell ratio when a recent cell exists.
func (a *Archive) TakerRatioPPM(ctx context.Context, symbol string, atMS, maxAgeMS int64) (*int64, error) {
	var buy, sell int64
	err := a.db.QueryRowContext(ctx, `
		SELECT buy_e8, sell_e8 FROM taker_flow
		WHERE symbol = ?1 AND cell_ms <= ?2 AND cell_ms >= ?3
		ORDER BY cell_ms DESC LIMIT 1`, symbol, atMS, satSub(atMS, maxAgeMS)).Scan(&buy, &sell)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	total := satAdd(buy, sell)
	if total <= 0 {
		return nil, nil
	}
	value := mulDiv(buy, 1_000_000, total)
	return &value, nil
}

// IsStableBase reports whether a symbol is a stablecoin or fiat base.
func IsStableBase(symbol string) bool {
	stable := []string{"USDC", "FDUSD", "TUSD", "BUSD", "USDP", "DAI", "EUR", "GBP", "AEUR", "USD1"}
	for _, base := range stable {
		if strings.HasPrefix(symbol, base) {
			return true
		}
	}
	return false
}

// ParseTimestamp parses a UTC date or RFC3339 timestamp.
func ParseTimestamp(value string) (int64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, errors.New("empty timestamp")
	}
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed.UTC().UnixMilli(), nil
	}
	if parsed, err := time.Parse("2006-01-02", value); err == nil {
		return parsed.UTC().UnixMilli(), nil
	}
	if parsed, err := time.Parse("2006-01-02T15:04", value); err == nil {
		return parsed.UTC().UnixMilli(), nil
	}
	return 0, fmt.Errorf("invalid timestamp %q: use YYYY-MM-DD or RFC3339", value)
}
