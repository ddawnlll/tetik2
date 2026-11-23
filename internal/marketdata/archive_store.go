package marketdata

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// archiveCellMS is the only cell length V01 writes.
const archiveCellMS int64 = 300_000

const (
	scale8 = 8
	scale6 = 6
	scale9 = 9
)

type archiveDataset string

const (
	datasetUniverse     archiveDataset = "universe"
	datasetMarks        archiveDataset = "marks"
	datasetOpenInterest archiveDataset = "open_interest"
	datasetTakerFlow    archiveDataset = "taker_flow"
)

var archiveDatasets = []archiveDataset{
	datasetUniverse, datasetMarks, datasetOpenInterest, datasetTakerFlow,
}

type universeEntry struct {
	symbol        string
	rank          int64
	quoteVolumeE8 int64
	contractType  string
	status        string
	tickSizeE8    int64
	stepSizeE8    int64
}

type mark struct {
	markPriceE8   int64
	fundingPPB    int64
	nextFundingMS int64
	sourceMS      int64
}

type cycleRecord struct {
	cellMS     int64
	startedMS  int64
	finishedMS *int64
	outcome    string
	reason     *string
	requests   int64
	symbols    int64
}

type missingRow struct {
	dataset  archiveDataset
	symbol   string
	cellMS   int64
	reason   string
	attempts int64
}

type presentRow struct {
	symbol string
	cellMS int64
}

type archiveStore struct {
	db   *sql.DB
	path string
}

const archiveSchema = `
CREATE TABLE IF NOT EXISTS cycles (
    cell_ms INTEGER PRIMARY KEY,
    started_ms INTEGER NOT NULL,
    finished_ms INTEGER,
    outcome TEXT NOT NULL,
    reason TEXT,
    requests INTEGER NOT NULL,
    symbols INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS universe (
    cell_ms INTEGER NOT NULL,
    symbol TEXT NOT NULL,
    rank INTEGER NOT NULL,
    quote_volume_e8 INTEGER NOT NULL,
    contract_type TEXT NOT NULL,
    status TEXT NOT NULL,
    tick_size_e8 INTEGER NOT NULL,
    step_size_e8 INTEGER NOT NULL,
    collected_ms INTEGER NOT NULL,
    PRIMARY KEY (cell_ms, symbol)
);
CREATE TABLE IF NOT EXISTS marks (
    symbol TEXT NOT NULL,
    cell_ms INTEGER NOT NULL,
    mark_price_e8 INTEGER NOT NULL,
    funding_ppb INTEGER NOT NULL,
    next_funding_ms INTEGER NOT NULL,
    source_ms INTEGER NOT NULL,
    collected_ms INTEGER NOT NULL,
    PRIMARY KEY (symbol, cell_ms)
);
CREATE TABLE IF NOT EXISTS open_interest (
    symbol TEXT NOT NULL,
    cell_ms INTEGER NOT NULL,
    oi_e8 INTEGER NOT NULL,
    oi_value_e8 INTEGER NOT NULL,
    collected_ms INTEGER NOT NULL,
    PRIMARY KEY (symbol, cell_ms)
);
CREATE TABLE IF NOT EXISTS taker_flow (
    symbol TEXT NOT NULL,
    cell_ms INTEGER NOT NULL,
    buy_e8 INTEGER NOT NULL,
    sell_e8 INTEGER NOT NULL,
    collected_ms INTEGER NOT NULL,
    PRIMARY KEY (symbol, cell_ms)
);
CREATE TABLE IF NOT EXISTS missing (
    dataset TEXT NOT NULL,
    symbol TEXT NOT NULL,
    cell_ms INTEGER NOT NULL,
    reason TEXT NOT NULL,
    attempts INTEGER NOT NULL,
    recorded_ms INTEGER NOT NULL,
    PRIMARY KEY (dataset, symbol, cell_ms)
);
`

func openArchiveStore(path string) (*archiveStore, error) {
	if parent := filepath.Dir(path); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return nil, err
		}
	}
	dsn := path
	db, err := sql.Open("sqlite", dsn)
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
	if _, err := db.Exec(archiveSchema); err != nil {
		db.Close()
		return nil, err
	}
	if err := probeArchiveSchema(db, path); err != nil {
		db.Close()
		return nil, err
	}
	return &archiveStore{db: db, path: path}, nil
}

func openArchiveStoreReadOnly(path string) (*archiveStore, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return &archiveStore{db: db, path: path}, nil
}

func (s *archiveStore) Close() error { return s.db.Close() }

// probeArchiveSchema fails closed when the file predates this schema:
// CREATE TABLE IF NOT EXISTS cannot add a column.
func probeArchiveSchema(db *sql.DB, path string) error {
	probes := []string{
		"SELECT mark_price_e8, funding_ppb FROM marks LIMIT 0",
		"SELECT oi_e8, oi_value_e8 FROM open_interest LIMIT 0",
		"SELECT buy_e8, sell_e8 FROM taker_flow LIMIT 0",
		"SELECT quote_volume_e8, tick_size_e8 FROM universe LIMIT 0",
		"SELECT dataset, reason FROM missing LIMIT 0",
		"SELECT outcome, requests FROM cycles LIMIT 0",
	}
	for _, query := range probes {
		rows, err := db.Query(query)
		if err != nil {
			return fmt.Errorf("%s does not match this archive version (%v); move the old file aside", path, err)
		}
		rows.Close()
	}
	return nil
}

func (s *archiveStore) diskBytes() int64 {
	var total int64
	if info, err := os.Stat(s.path); err == nil {
		total += info.Size()
	}
	if info, err := os.Stat(s.path + "-wal"); err == nil {
		total += info.Size()
	}
	return total
}

func (s *archiveStore) writeUniverse(cellMS int64, entries []universeEntry, collectedMS int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	statement, err := tx.Prepare(`INSERT INTO universe
        (cell_ms, symbol, rank, quote_volume_e8, contract_type, status, tick_size_e8, step_size_e8, collected_ms)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (cell_ms, symbol) DO NOTHING`)
	if err != nil {
		return err
	}
	defer statement.Close()
	for _, entry := range entries {
		if _, err := statement.Exec(cellMS, entry.symbol, entry.rank, entry.quoteVolumeE8,
			entry.contractType, entry.status, entry.tickSizeE8, entry.stepSizeE8, collectedMS); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *archiveStore) lastUniverse() ([]universeEntry, error) {
	rows, err := s.db.Query(`SELECT symbol, rank, quote_volume_e8, contract_type, status,
        tick_size_e8, step_size_e8 FROM universe
        WHERE cell_ms = (SELECT MAX(cell_ms) FROM universe) ORDER BY rank`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []universeEntry
	for rows.Next() {
		var entry universeEntry
		if err := rows.Scan(&entry.symbol, &entry.rank, &entry.quoteVolumeE8, &entry.contractType,
			&entry.status, &entry.tickSizeE8, &entry.stepSizeE8); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func (s *archiveStore) writeMark(symbol string, cellMS int64, value mark, collectedMS int64) error {
	_, err := s.db.Exec(`INSERT INTO marks
        (symbol, cell_ms, mark_price_e8, funding_ppb, next_funding_ms, source_ms, collected_ms)
        VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (symbol, cell_ms) DO NOTHING`,
		symbol, cellMS, value.markPriceE8, value.fundingPPB, value.nextFundingMS, value.sourceMS, collectedMS)
	if err != nil {
		return err
	}
	return s.clearMissing(datasetMarks, symbol, cellMS)
}

func (s *archiveStore) writeOpenInterest(symbol string, cellMS, oiE8, oiValueE8, collectedMS int64) error {
	_, err := s.db.Exec(`INSERT INTO open_interest (symbol, cell_ms, oi_e8, oi_value_e8, collected_ms)
        VALUES (?, ?, ?, ?, ?) ON CONFLICT (symbol, cell_ms) DO NOTHING`,
		symbol, cellMS, oiE8, oiValueE8, collectedMS)
	if err != nil {
		return err
	}
	return s.clearMissing(datasetOpenInterest, symbol, cellMS)
}

func (s *archiveStore) writeTakerFlow(symbol string, cellMS, buyE8, sellE8, collectedMS int64) error {
	_, err := s.db.Exec(`INSERT INTO taker_flow (symbol, cell_ms, buy_e8, sell_e8, collected_ms)
        VALUES (?, ?, ?, ?, ?) ON CONFLICT (symbol, cell_ms) DO NOTHING`,
		symbol, cellMS, buyE8, sellE8, collectedMS)
	if err != nil {
		return err
	}
	return s.clearMissing(datasetTakerFlow, symbol, cellMS)
}

func (s *archiveStore) markMissing(dataset archiveDataset, symbol string, cellMS int64, reason string, attempts, recordedMS int64) error {
	_, err := s.db.Exec(`INSERT INTO missing (dataset, symbol, cell_ms, reason, attempts, recorded_ms)
        VALUES (?, ?, ?, ?, ?, ?)
        ON CONFLICT (dataset, symbol, cell_ms) DO UPDATE SET
            reason = excluded.reason,
            attempts = missing.attempts + excluded.attempts,
            recorded_ms = excluded.recorded_ms`,
		string(dataset), symbol, cellMS, reason, attempts, recordedMS)
	return err
}

func (s *archiveStore) clearMissing(dataset archiveDataset, symbol string, cellMS int64) error {
	_, err := s.db.Exec(`DELETE FROM missing WHERE dataset = ? AND symbol = ? AND cell_ms = ?`,
		string(dataset), symbol, cellMS)
	return err
}

func (s *archiveStore) writeCycle(cycle cycleRecord) error {
	_, err := s.db.Exec(`INSERT INTO cycles
        (cell_ms, started_ms, finished_ms, outcome, reason, requests, symbols)
        VALUES (?, ?, ?, ?, ?, ?, ?)
        ON CONFLICT (cell_ms) DO UPDATE SET
            finished_ms = excluded.finished_ms,
            outcome = excluded.outcome,
            reason = excluded.reason,
            requests = cycles.requests + excluded.requests,
            symbols = excluded.symbols`,
		cycle.cellMS, cycle.startedMS, cycle.finishedMS, cycle.outcome, cycle.reason,
		cycle.requests, cycle.symbols)
	return err
}

func (s *archiveStore) present(dataset archiveDataset, fromMS, toMS int64) ([]presentRow, error) {
	query := fmt.Sprintf("SELECT symbol, cell_ms FROM %s WHERE cell_ms BETWEEN ? AND ?", dataset)
	rows, err := s.db.Query(query, fromMS, toMS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []presentRow
	for rows.Next() {
		var row presentRow
		if err := rows.Scan(&row.symbol, &row.cellMS); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func (s *archiveStore) missing(fromMS, toMS int64) ([]missingRow, error) {
	rows, err := s.db.Query(`SELECT dataset, symbol, cell_ms, reason, attempts FROM missing
        WHERE cell_ms BETWEEN ? AND ? ORDER BY dataset, cell_ms, symbol`, fromMS, toMS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []missingRow
	for rows.Next() {
		var row missingRow
		var dataset string
		if err := rows.Scan(&dataset, &row.symbol, &row.cellMS, &row.reason, &row.attempts); err != nil {
			return nil, err
		}
		row.dataset = archiveDatasetOf(dataset)
		result = append(result, row)
	}
	return result, rows.Err()
}

func (s *archiveStore) cycles(fromMS, toMS int64) ([]int64, error) {
	rows, err := s.db.Query("SELECT cell_ms FROM cycles WHERE cell_ms BETWEEN ? AND ? ORDER BY cell_ms", fromMS, toMS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []int64
	for rows.Next() {
		var cell int64
		if err := rows.Scan(&cell); err != nil {
			return nil, err
		}
		result = append(result, cell)
	}
	return result, rows.Err()
}

func (s *archiveStore) universeSymbols(fromMS, toMS int64) ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT symbol FROM universe WHERE cell_ms BETWEEN ? AND ?
        ORDER BY symbol`, fromMS, toMS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var symbol string
		if err := rows.Scan(&symbol); err != nil {
			return nil, err
		}
		result = append(result, symbol)
	}
	return result, rows.Err()
}

func (s *archiveStore) lastCycle() (*int64, error) {
	var value sql.NullInt64
	err := s.db.QueryRow("SELECT MAX(cell_ms) FROM cycles").Scan(&value)
	if err != nil {
		return nil, err
	}
	if !value.Valid {
		return nil, nil
	}
	return &value.Int64, nil
}

func archiveDatasetOf(name string) archiveDataset {
	switch archiveDataset(name) {
	case datasetUniverse, datasetOpenInterest, datasetTakerFlow, datasetMarks:
		return archiveDataset(name)
	default:
		return datasetMarks
	}
}

func (s *archiveStore) countRows(table string) (int64, error) {
	var count int64
	err := s.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count)
	return count, err
}
