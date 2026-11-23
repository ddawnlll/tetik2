package marketdata

import (
	"database/sql"
	"os"
	"path/filepath"
)

type datasetStore struct {
	db   *sql.DB
	path string
}

const datasetSchema = `
CREATE TABLE IF NOT EXISTS candles (
    symbol              TEXT    NOT NULL,
    interval            TEXT    NOT NULL,
    open_ms             INTEGER NOT NULL,
    close_ms            INTEGER NOT NULL,
    open_e8             INTEGER NOT NULL,
    high_e8             INTEGER NOT NULL,
    low_e8              INTEGER NOT NULL,
    close_e8            INTEGER NOT NULL,
    volume_e4           INTEGER NOT NULL,
    quote_volume_e8     INTEGER NOT NULL,
    trades              INTEGER NOT NULL,
    taker_buy_base_e4   INTEGER NOT NULL,
    taker_buy_quote_e8  INTEGER NOT NULL,
    PRIMARY KEY (symbol, interval, open_ms)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS funding (
    symbol      TEXT    NOT NULL,
    funding_ms  INTEGER NOT NULL,
    rate_ppb    INTEGER NOT NULL,
    PRIMARY KEY (symbol, funding_ms)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS months (
    symbol      TEXT    NOT NULL,
    dataset     TEXT    NOT NULL,
    interval    TEXT    NOT NULL,
    month       TEXT    NOT NULL,
    rows        INTEGER NOT NULL,
    bytes       INTEGER NOT NULL,
    ingested_ms INTEGER NOT NULL,
    PRIMARY KEY (symbol, dataset, interval, month)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS universe (
    symbol TEXT NOT NULL,
    month  TEXT NOT NULL,
    PRIMARY KEY (symbol, month)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS days (
    symbol           TEXT    NOT NULL,
    interval         TEXT    NOT NULL,
    day_ms           INTEGER NOT NULL,
    open_e8          INTEGER NOT NULL,
    high_e8          INTEGER NOT NULL,
    low_e8           INTEGER NOT NULL,
    close_e8         INTEGER NOT NULL,
    quote_volume_e8  INTEGER NOT NULL,
    trades           INTEGER NOT NULL,
    candles          INTEGER NOT NULL,
    complete         INTEGER NOT NULL,
    PRIMARY KEY (symbol, interval, day_ms)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS labels (
    symbol         TEXT    NOT NULL,
    interval       TEXT    NOT NULL,
    day_ms         INTEGER NOT NULL,
    ref_close_e8   INTEGER NOT NULL,
    close_e8       INTEGER NOT NULL,
    high_e8        INTEGER NOT NULL,
    ret_ppb        INTEGER NOT NULL,
    excursion_ppb  INTEGER NOT NULL,
    up20           INTEGER NOT NULL,
    up40           INTEGER NOT NULL,
    complete       INTEGER NOT NULL,
    PRIMARY KEY (symbol, interval, day_ms)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS failures (
    symbol   TEXT    NOT NULL,
    dataset  TEXT    NOT NULL,
    interval TEXT    NOT NULL,
    month    TEXT    NOT NULL,
    reason   TEXT    NOT NULL,
    attempts INTEGER NOT NULL,
    at_ms    INTEGER NOT NULL,
    PRIMARY KEY (symbol, dataset, interval, month)
) WITHOUT ROWID;
`

func openDatasetStore(path string) (*datasetStore, error) {
	if parent := filepath.Dir(path); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA busy_timeout=5000",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, err
		}
	}
	if _, err := db.Exec(datasetSchema); err != nil {
		db.Close()
		return nil, err
	}
	return &datasetStore{db: db, path: path}, nil
}

func (s *datasetStore) Close() error { return s.db.Close() }

func (s *datasetStore) hasMonth(kind datasetKind, symbol, interval string, value month) (bool, error) {
	var found int64
	err := s.db.QueryRow(`SELECT 1 FROM months
        WHERE symbol = ? AND dataset = ? AND interval = ? AND month = ?`,
		symbol, string(kind), interval, value.String()).Scan(&found)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *datasetStore) writeKlines(symbol, interval string, value month, rows []klineRow, bytes, nowMS int64) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	insert, err := tx.Prepare(`INSERT INTO candles (
        symbol, interval, open_ms, close_ms, open_e8, high_e8, low_e8,
        close_e8, volume_e4, quote_volume_e8, trades,
        taker_buy_base_e4, taker_buy_quote_e8
    ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
    ON CONFLICT (symbol, interval, open_ms) DO NOTHING`)
	if err != nil {
		return 0, err
	}
	for _, row := range rows {
		if _, err := insert.Exec(symbol, interval, row.openMS, row.closeMS, row.openE8,
			row.highE8, row.lowE8, row.closeE8, row.volumeE4, row.quoteVolumeE8,
			row.trades, row.takerBuyBaseE4, row.takerBuyQuoteE8); err != nil {
			insert.Close()
			return 0, err
		}
	}
	insert.Close()
	if _, err := tx.Exec(`INSERT INTO months (symbol, dataset, interval, month, rows, bytes, ingested_ms)
        VALUES (?, ?, ?, ?, ?, ?, ?)
        ON CONFLICT (symbol, dataset, interval, month) DO NOTHING`,
		symbol, string(kindKlines), interval, value.String(), int64(len(rows)), bytes, nowMS); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`INSERT INTO universe (symbol, month) VALUES (?, ?) ON CONFLICT DO NOTHING`,
		symbol, value.String()); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM failures
        WHERE symbol = ? AND dataset = ? AND interval = ? AND month = ?`,
		symbol, string(kindKlines), interval, value.String()); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(rows), nil
}

func (s *datasetStore) writeFunding(symbol string, value month, rows []fundingRow, bytes, nowMS int64) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	insert, err := tx.Prepare(`INSERT INTO funding (symbol, funding_ms, rate_ppb)
        VALUES (?, ?, ?) ON CONFLICT (symbol, funding_ms) DO NOTHING`)
	if err != nil {
		return 0, err
	}
	for _, row := range rows {
		if _, err := insert.Exec(symbol, row.fundingMS, row.ratePPB); err != nil {
			insert.Close()
			return 0, err
		}
	}
	insert.Close()
	if _, err := tx.Exec(`INSERT INTO months (symbol, dataset, interval, month, rows, bytes, ingested_ms)
        VALUES (?, ?, '', ?, ?, ?, ?)
        ON CONFLICT (symbol, dataset, interval, month) DO NOTHING`,
		symbol, string(kindFunding), value.String(), int64(len(rows)), bytes, nowMS); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM failures
        WHERE symbol = ? AND dataset = ? AND interval = '' AND month = ?`,
		symbol, string(kindFunding), value.String()); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(rows), nil
}

func (s *datasetStore) recordFailure(kind datasetKind, symbol, interval string, value month, reason string, attempts, atMS int64) error {
	_, err := s.db.Exec(`INSERT INTO failures
        (symbol, dataset, interval, month, reason, attempts, at_ms)
        VALUES (?, ?, ?, ?, ?, ?, ?)
        ON CONFLICT (symbol, dataset, interval, month) DO UPDATE SET
            reason = excluded.reason,
            attempts = excluded.attempts,
            at_ms = excluded.at_ms`,
		symbol, string(kind), interval, value.String(), reason, attempts, atMS)
	return err
}

func (s *datasetStore) countCandles(symbol, interval string) (int64, error) {
	var count int64
	err := s.db.QueryRow("SELECT COUNT(*) FROM candles WHERE symbol = ? AND interval = ?",
		symbol, interval).Scan(&count)
	return count, err
}

func (s *datasetStore) recordedFailure(symbol, monthText string) (string, bool, error) {
	var reason string
	err := s.db.QueryRow(`SELECT reason FROM failures WHERE symbol = ? AND month = ?
        ORDER BY dataset, interval LIMIT 1`, symbol, monthText).Scan(&reason)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return reason, true, nil
}

func (s *datasetStore) diskBytes() int64 {
	var total int64
	if info, err := os.Stat(s.path); err == nil {
		total += info.Size()
	}
	if info, err := os.Stat(s.path + "-wal"); err == nil {
		total += info.Size()
	}
	return total
}

type monthCoverage struct {
	expected int64
	present  int64
	rows     int64
	failures int64
	missing  []string
}

func (s *datasetStore) monthCoverage(kind datasetKind, interval string, value month) (monthCoverage, error) {
	monthText := value.String()
	var coverage monthCoverage
	if err := s.db.QueryRow("SELECT COUNT(*) FROM universe WHERE month = ?", monthText).Scan(&coverage.expected); err != nil {
		return monthCoverage{}, err
	}
	if err := s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(rows), 0) FROM months
        WHERE dataset = ? AND interval = ? AND month = ?`,
		string(kind), interval, monthText).Scan(&coverage.present, &coverage.rows); err != nil {
		return monthCoverage{}, err
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM failures
        WHERE dataset = ? AND interval = ? AND month = ?`,
		string(kind), interval, monthText).Scan(&coverage.failures); err != nil {
		return monthCoverage{}, err
	}
	rows, err := s.db.Query(`SELECT symbol FROM universe
        WHERE month = ? AND symbol NOT IN (
            SELECT symbol FROM months WHERE dataset = ? AND interval = ? AND month = ?
        ) ORDER BY symbol LIMIT 10`, monthText, string(kind), interval, monthText)
	if err != nil {
		return monthCoverage{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var symbol string
		if err := rows.Scan(&symbol); err != nil {
			return monthCoverage{}, err
		}
		coverage.missing = append(coverage.missing, symbol)
	}
	return coverage, rows.Err()
}
