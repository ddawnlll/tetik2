package demoloop

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
	"tetik/internal/guard"
)

// JournalEntry is one durably persisted step in the demo entry loop.
type JournalEntry struct {
	Seq           int64  `json:"seq"`
	TimestampMS   int64  `json:"ts_ms"`
	TradeID       string `json:"trade_id"`
	Step          string `json:"step"`
	ClientOrderID string `json:"client_order_id,omitempty"`
	Payload       string `json:"payload"`
}

// TradeRecord tracks an active or terminal trade intent for idempotency and restart recovery.
type TradeRecord struct {
	TradeID       string
	ClientOrderID string
	StopClientID  string
	Order         guard.Order
	Status        string // RESERVED, SUBMITTED, PARTIAL, PROTECTED, CLOSED, ABORTED, FLATTENED
	FilledLots    int64
	StopConfirmed bool
}

// Journal is a durable SQLite journal where every transition is persisted before the next step runs.
type Journal struct {
	db *sql.DB
}

// OpenJournal opens (or initializes) the SQLite journal tables on db (or path if db == nil).
func OpenJournal(ctx context.Context, path string) (*Journal, error) {
	if path == "" {
		return nil, errors.New("demo journal path is required")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := initJournalSchema(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Journal{db: db}, nil
}

// AttachJournal initializes the demo journal tables on an existing SQLite *sql.DB.
func AttachJournal(ctx context.Context, db *sql.DB) (*Journal, error) {
	if db == nil {
		return nil, errors.New("nil database")
	}
	if err := initJournalSchema(ctx, db); err != nil {
		return nil, err
	}
	return &Journal{db: db}, nil
}

func initJournalSchema(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `
		PRAGMA busy_timeout=3000;
		PRAGMA journal_mode=WAL;
		PRAGMA synchronous=FULL;
		CREATE TABLE IF NOT EXISTS demo_loop_state (
			slot INTEGER PRIMARY KEY CHECK (slot = 1),
			halted INTEGER NOT NULL DEFAULT 0,
			halt_reason TEXT NOT NULL DEFAULT '',
			completed_trades INTEGER NOT NULL DEFAULT 0
		);
		INSERT INTO demo_loop_state (slot, halted, halt_reason, completed_trades)
		VALUES (1, 0, '', 0) ON CONFLICT(slot) DO NOTHING;

		CREATE TABLE IF NOT EXISTS demo_loop_journal (
			seq INTEGER PRIMARY KEY AUTOINCREMENT,
			ts_ms INTEGER NOT NULL,
			trade_id TEXT NOT NULL,
			step TEXT NOT NULL,
			client_order_id TEXT NOT NULL DEFAULT '',
			payload_json TEXT NOT NULL
		);

		CREATE TABLE IF NOT EXISTS demo_loop_trades (
			trade_id TEXT PRIMARY KEY,
			client_order_id TEXT NOT NULL UNIQUE,
			stop_client_id TEXT NOT NULL DEFAULT '',
			order_json TEXT NOT NULL,
			status TEXT NOT NULL,
			filled_lots INTEGER NOT NULL DEFAULT 0,
			stop_confirmed INTEGER NOT NULL DEFAULT 0,
			updated_ms INTEGER NOT NULL
		);
	`)
	return err
}

// Close closes the underlying SQLite connection.
func (j *Journal) Close() error {
	if j == nil || j.db == nil {
		return nil
	}
	return j.db.Close()
}

// DeterministicClientID derives a stable, Binance-valid client order ID (<= 36 chars)
// from tradeID and order intent so retries never duplicate an entry.
func DeterministicClientID(tradeID string, o guard.Order) string {
	raw := fmt.Sprintf("tetik:demo:%s:%d:%d:%d:%d:%d:%s",
		tradeID, o.Direction, o.Lots, o.Entry, o.Stop, o.Leverage, o.Kind)
	sum := sha256.Sum256([]byte(raw))
	return "ent-" + hex.EncodeToString(sum[:12])
}

// DeterministicStopID derives a stable stop clientAlgoId for a trade and qty.
func DeterministicStopID(clientOrderID string, lots, stopTicks int64) string {
	raw := fmt.Sprintf("sl:%s:%d:%d", clientOrderID, lots, stopTicks)
	sum := sha256.Sum256([]byte(raw))
	return "sl-" + hex.EncodeToString(sum[:12])
}

// DeterministicFlattenID derives a stable flatten clientOrderId.
func DeterministicFlattenID(clientOrderID string, lots int64) string {
	raw := fmt.Sprintf("cl:%s:%d", clientOrderID, lots)
	sum := sha256.Sum256([]byte(raw))
	return "cl-" + hex.EncodeToString(sum[:12])
}

// Append writes one durable step to demo_loop_journal.
func (j *Journal) Append(ctx context.Context, at time.Time, tradeID, step, clientOrderID string, payload any) error {
	blob, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = j.db.ExecContext(ctx,
		`INSERT INTO demo_loop_journal (ts_ms, trade_id, step, client_order_id, payload_json) VALUES (?, ?, ?, ?, ?)`,
		at.UnixMilli(), tradeID, step, clientOrderID, string(blob),
	)
	return err
}

// Entries returns all journal rows in sequence order.
func (j *Journal) Entries(ctx context.Context) ([]JournalEntry, error) {
	rows, err := j.db.QueryContext(ctx,
		`SELECT seq, ts_ms, trade_id, step, client_order_id, payload_json FROM demo_loop_journal ORDER BY seq ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []JournalEntry
	for rows.Next() {
		var e JournalEntry
		if err := rows.Scan(&e.Seq, &e.TimestampMS, &e.TradeID, &e.Step, &e.ClientOrderID, &e.Payload); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Halted reports whether the demo loop is durably halted.
func (j *Journal) Halted(ctx context.Context) (bool, string, error) {
	var h int
	var reason string
	if err := j.db.QueryRowContext(ctx, `SELECT halted, halt_reason FROM demo_loop_state WHERE slot=1`).Scan(&h, &reason); err != nil {
		return true, "journal_read_error", err
	}
	return h != 0, reason, nil
}

// SetHalted persists a halt reason.
func (j *Journal) SetHalted(ctx context.Context, reason string) error {
	_, err := j.db.ExecContext(ctx, `UPDATE demo_loop_state SET halted=1, halt_reason=? WHERE slot=1`, reason)
	return err
}

// CompletedTrades returns how many demo trades have completed (for the first-10 --confirm-each rule).
func (j *Journal) CompletedTrades(ctx context.Context) (int64, error) {
	var n int64
	err := j.db.QueryRowContext(ctx, `SELECT completed_trades FROM demo_loop_state WHERE slot=1`).Scan(&n)
	return n, err
}

// IncrementCompletedTrades increments the completed demo trade counter.
func (j *Journal) IncrementCompletedTrades(ctx context.Context) error {
	_, err := j.db.ExecContext(ctx, `UPDATE demo_loop_state SET completed_trades = completed_trades + 1 WHERE slot=1`)
	return err
}

// ReserveTrade atomically records a new trade reservation, rejecting duplicate trade/client IDs
// or a second concurrent active trade.
func (j *Journal) ReserveTrade(ctx context.Context, at time.Time, rec TradeRecord) error {
	var activeCount int
	if err := j.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM demo_loop_trades WHERE status IN ('RESERVED','SUBMITTED','PARTIAL','PROTECTED')`).Scan(&activeCount); err != nil {
		return err
	}
	if activeCount > 0 {
		return errors.New("risk_reservation_active: another demo trade is already open or pending")
	}
	var dupCount int
	if err := j.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM demo_loop_trades WHERE trade_id=? OR client_order_id=?`,
		rec.TradeID, rec.ClientOrderID).Scan(&dupCount); err != nil {
		return err
	}
	if dupCount > 0 {
		return errors.New("duplicate_entry_id: deterministic client order ID already recorded in journal")
	}
	blob, err := json.Marshal(rec.Order)
	if err != nil {
		return err
	}
	_, err = j.db.ExecContext(ctx,
		`INSERT INTO demo_loop_trades (trade_id, client_order_id, stop_client_id, order_json, status, filled_lots, stop_confirmed, updated_ms)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.TradeID, rec.ClientOrderID, rec.StopClientID, string(blob), rec.Status, rec.FilledLots, boolToInt(rec.StopConfirmed), at.UnixMilli(),
	)
	return err
}

// UpdateTrade updates status, stop ID, filled lots, and stop confirmation durably.
func (j *Journal) UpdateTrade(ctx context.Context, at time.Time, rec TradeRecord) error {
	_, err := j.db.ExecContext(ctx,
		`UPDATE demo_loop_trades SET stop_client_id=?, status=?, filled_lots=?, stop_confirmed=?, updated_ms=? WHERE trade_id=?`,
		rec.StopClientID, rec.Status, rec.FilledLots, boolToInt(rec.StopConfirmed), at.UnixMilli(), rec.TradeID,
	)
	return err
}

// ActiveTrade returns the currently active (non-terminal) trade, if any.
func (j *Journal) ActiveTrade(ctx context.Context) (*TradeRecord, error) {
	row := j.db.QueryRowContext(ctx,
		`SELECT trade_id, client_order_id, stop_client_id, order_json, status, filled_lots, stop_confirmed
		 FROM demo_loop_trades
		 WHERE status IN ('RESERVED','SUBMITTED','PARTIAL','PROTECTED')
		 ORDER BY updated_ms DESC LIMIT 1`)
	return scanTrade(row)
}

// LookupByClientID returns any trade (active or terminal) matching clientOrderID.
func (j *Journal) LookupByClientID(ctx context.Context, clientOrderID string) (*TradeRecord, error) {
	row := j.db.QueryRowContext(ctx,
		`SELECT trade_id, client_order_id, stop_client_id, order_json, status, filled_lots, stop_confirmed
		 FROM demo_loop_trades WHERE client_order_id=?`, clientOrderID)
	return scanTrade(row)
}

// KnownClientID reports whether clientID is recorded as an entry or stop in demo_loop_trades.
func (j *Journal) KnownClientID(ctx context.Context, clientID string) (bool, error) {
	var n int
	err := j.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM demo_loop_trades WHERE client_order_id=? OR stop_client_id=?`,
		clientID, clientID).Scan(&n)
	return n > 0, err
}

func scanTrade(row *sql.Row) (*TradeRecord, error) {
	var rec TradeRecord
	var orderJSON string
	var confirmed int
	err := row.Scan(&rec.TradeID, &rec.ClientOrderID, &rec.StopClientID, &orderJSON, &rec.Status, &rec.FilledLots, &confirmed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(orderJSON), &rec.Order); err != nil {
		return nil, err
	}
	rec.StopConfirmed = confirmed != 0
	return &rec, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
