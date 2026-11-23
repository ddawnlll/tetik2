package radar

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Candidate TTLs.
const (
	// WatchTTLMS is the TTL of a watch-list candidate.
	WatchTTLMS int64 = 4 * 60 * 60 * 1000
	// ReadyTTLMS is the TTL of a ready candidate waiting for a trigger.
	ReadyTTLMS int64 = 60 * 60 * 1000
)

// Transition is one state change emitted by a scan or an expiry pass.
type Transition struct {
	Symbol string `json:"symbol"`
	AtMS   int64  `json:"at_ms"`
	From   State  `json:"from,omitempty"`
	To     State  `json:"to"`
	Reason string `json:"reason"`
}

// ActiveRow is one active candidate row.
type ActiveRow struct {
	ID           int64  `json:"id"`
	Symbol       string `json:"symbol"`
	Side         string `json:"side"`
	Kind         string `json:"kind"`
	Phase        string `json:"phase"`
	State        State  `json:"state"`
	Score        int64  `json:"score"`
	FirstMS      int64  `json:"first_ms"`
	LastMS       int64  `json:"last_ms"`
	ExpireMS     int64  `json:"expire_ms"`
	FeaturesJSON string `json:"features_json"`
	AxesJSON     string `json:"axes_json"`
}

// Store is the radar's durable lifecycle memory.
type Store struct {
	db   *sql.DB
	path string
}

// OpenStore opens or creates a radar store.
func OpenStore(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create radar store dir: %w", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open radar store: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA busy_timeout = 10000; PRAGMA journal_mode = WAL;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("open radar store: %w", err)
	}
	store := &Store{db: db, path: path}
	if err := store.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return store, nil
}

// OpenMemoryStore opens an in-memory store for tests.
func OpenMemoryStore() (*Store, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, fmt.Errorf("open memory store: %w", err)
	}
	db.SetMaxOpenConns(1)
	store := &Store{db: db, path: ":memory:"}
	if err := store.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return store, nil
}

// Close releases the store.
func (s *Store) Close() error { return s.db.Close() }

// Path returns the database path.
func (s *Store) Path() string { return s.path }

func (s *Store) migrate(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS candidates (
			id            INTEGER PRIMARY KEY,
			symbol        TEXT NOT NULL,
			first_ms      INTEGER NOT NULL,
			last_ms       INTEGER NOT NULL,
			expire_ms     INTEGER NOT NULL,
			side          TEXT NOT NULL,
			kind          TEXT NOT NULL,
			phase         TEXT NOT NULL,
			state         TEXT NOT NULL,
			score         INTEGER NOT NULL,
			scans         INTEGER NOT NULL DEFAULT 1,
			axes_json     TEXT NOT NULL,
			features_json TEXT NOT NULL,
			reason        TEXT
		);
		CREATE UNIQUE INDEX IF NOT EXISTS candidates_one_active
			ON candidates(symbol)
			WHERE state IN ('discovered','watching','ready','triggered','active');
		CREATE INDEX IF NOT EXISTS candidates_state ON candidates(state, last_ms);
		CREATE TABLE IF NOT EXISTS events (
			id         INTEGER PRIMARY KEY,
			symbol     TEXT NOT NULL,
			at_ms      INTEGER NOT NULL,
			from_state TEXT,
			to_state   TEXT NOT NULL,
			reason     TEXT NOT NULL,
			score      INTEGER
		);
		CREATE TABLE IF NOT EXISTS plans (
			id          INTEGER PRIMARY KEY,
			symbol      TEXT NOT NULL,
			at_ms       INTEGER NOT NULL,
			strategy    TEXT NOT NULL,
			side        TEXT NOT NULL,
			entry_e8    INTEGER NOT NULL,
			stop_e8     INTEGER NOT NULL,
			target_e8   INTEGER NOT NULL,
			qty_e8      INTEGER NOT NULL,
			risk_micro  INTEGER NOT NULL,
			net_r_ppm   INTEGER NOT NULL,
			json        TEXT NOT NULL
		);
		CREATE TABLE IF NOT EXISTS decisions (
			id             INTEGER PRIMARY KEY,
			symbol         TEXT NOT NULL,
			at_ms          INTEGER NOT NULL,
			verdict        TEXT NOT NULL,
			confidence     INTEGER NOT NULL,
			chief          TEXT NOT NULL,
			skeptic        TEXT NOT NULL,
			model          TEXT NOT NULL,
			cost_micro_usd INTEGER NOT NULL,
			raw            TEXT NOT NULL
		);
		CREATE TABLE IF NOT EXISTS paper_trades (
			id         INTEGER PRIMARY KEY,
			symbol     TEXT NOT NULL,
			strategy   TEXT NOT NULL,
			side       TEXT NOT NULL,
			alert_ms   INTEGER NOT NULL,
			entry_ms   INTEGER NOT NULL,
			exit_ms    INTEGER NOT NULL,
			entry_e8   INTEGER NOT NULL,
			exit_e8    INTEGER NOT NULL,
			qty_e8     INTEGER NOT NULL,
			risk_micro INTEGER NOT NULL,
			pnl_micro  INTEGER NOT NULL,
			r_ppm      INTEGER NOT NULL,
			reason     TEXT NOT NULL
		);`)
	if err != nil {
		return fmt.Errorf("migrate radar store: %w", err)
	}
	return nil
}

// RecordScan records one scan and returns the state transitions it caused.
func (s *Store) RecordScan(ctx context.Context, atMS int64, candidates []Candidate, ttlWatchMS, ttlReadyMS int64) ([]Transition, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	transitions := make([]Transition, 0)
	for _, candidate := range candidates {
		var id, previousScore, scans int64
		var currentText string
		err := tx.QueryRowContext(ctx, `
			SELECT id, state, score, scans FROM candidates
			WHERE symbol = ?1 AND state IN ('discovered','watching','ready','triggered','active')
			ORDER BY id DESC LIMIT 1`, candidate.Symbol).Scan(&id, &currentText, &previousScore, &scans)
		axesJSON, _ := json.Marshal(candidate.Axes)
		featuresJSON, _ := json.Marshal(candidate.Snapshot)
		expire := satAdd(atMS, ttlWatchMS)
		if candidate.State == StateReady {
			expire = satAdd(atMS, ttlReadyMS)
		}
		switch {
		case err == sql.ErrNoRows:
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO candidates
				(symbol, first_ms, last_ms, expire_ms, side, kind, phase, state, score, scans, axes_json, features_json, reason)
				VALUES (?1, ?2, ?2, ?3, ?4, ?5, ?6, ?7, ?8, 1, ?9, ?10, ?11)`,
				candidate.Symbol, atMS, expire, string(candidate.Side), string(candidate.Kind),
				string(candidate.Phase), string(StateDiscovered), candidate.Total, string(axesJSON),
				string(featuresJSON), candidate.Reason); err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO events (symbol, at_ms, from_state, to_state, reason, score)
				 VALUES (?1, ?2, NULL, ?3, 'first_sighting', ?4)`,
				candidate.Symbol, atMS, string(StateDiscovered), candidate.Total); err != nil {
				return nil, err
			}
			transitions = append(transitions, Transition{
				Symbol: candidate.Symbol, AtMS: atMS, To: StateDiscovered, Reason: "first_sighting",
			})
		case err != nil:
			return nil, err
		default:
			current := parseState(currentText)
			next := promote(current, candidate.State)
			if _, err := tx.ExecContext(ctx, `
				UPDATE candidates
				SET last_ms = ?1, expire_ms = ?2, side = ?3, kind = ?4, phase = ?5,
				    state = ?6, score = ?7, scans = ?8, axes_json = ?9,
				    features_json = ?10, reason = ?11
				WHERE id = ?12`,
				atMS, expire, string(candidate.Side), string(candidate.Kind), string(candidate.Phase),
				string(next), candidate.Total, scans+1, string(axesJSON), string(featuresJSON),
				candidate.Reason, id); err != nil {
				return nil, err
			}
			if next != current || absDiff(candidate.Total, previousScore) >= 5 {
				reason := fmt.Sprintf("score %d -> %d", previousScore, candidate.Total)
				if next != current {
					reason = string(current) + " -> " + string(next)
				}
				if _, err := tx.ExecContext(ctx,
					`INSERT INTO events (symbol, at_ms, from_state, to_state, reason, score)
					 VALUES (?1, ?2, ?3, ?4, ?5, ?6)`,
					candidate.Symbol, atMS, string(current), string(next), reason, candidate.Total); err != nil {
					return nil, err
				}
				transitions = append(transitions, Transition{
					Symbol: candidate.Symbol, AtMS: atMS, From: current, To: next, Reason: reason,
				})
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return transitions, nil
}

// Expire marks candidates whose TTL has passed.
func (s *Store) Expire(ctx context.Context, nowMS int64) ([]Transition, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, symbol, state FROM candidates
		WHERE state IN ('discovered','watching','ready') AND expire_ms <= ?1`, nowMS)
	if err != nil {
		return nil, err
	}
	type row struct {
		id     int64
		symbol string
		state  string
	}
	var expired []row
	for rows.Next() {
		var value row
		if err := rows.Scan(&value.id, &value.symbol, &value.state); err != nil {
			rows.Close()
			return nil, err
		}
		expired = append(expired, value)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	transitions := make([]Transition, 0, len(expired))
	for _, value := range expired {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE candidates SET state = 'expired', last_ms = ?1, reason = 'ttl' WHERE id = ?2`,
			nowMS, value.id); err != nil {
			return nil, err
		}
		if _, err := s.db.ExecContext(ctx,
			`INSERT INTO events (symbol, at_ms, from_state, to_state, reason, score)
			 VALUES (?1, ?2, ?3, 'expired', 'ttl', NULL)`,
			value.symbol, nowMS, value.state); err != nil {
			return nil, err
		}
		transitions = append(transitions, Transition{
			Symbol: value.symbol, AtMS: nowMS, From: parseState(value.state), To: StateExpired, Reason: "ttl",
		})
	}
	return transitions, nil
}

// Mark moves a symbol to a new state.
func (s *Store) Mark(ctx context.Context, symbol string, state State, reason string, atMS int64) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE candidates SET state = ?1, last_ms = ?2, reason = ?3
		 WHERE symbol = ?4 AND state IN ('discovered','watching','ready','triggered','active')`,
		string(state), atMS, reason, symbol); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO events (symbol, at_ms, from_state, to_state, reason, score)
		 VALUES (?1, ?2, NULL, ?3, ?4, NULL)`, symbol, atMS, string(state), reason)
	return err
}

// Active returns the current active rows.
func (s *Store) Active(ctx context.Context) ([]ActiveRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, symbol, side, kind, phase, state, score, first_ms, last_ms,
		       expire_ms, features_json, axes_json
		FROM candidates
		WHERE state IN ('discovered','watching','ready','triggered','active')
		ORDER BY score DESC, last_ms DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	active := make([]ActiveRow, 0)
	for rows.Next() {
		var value ActiveRow
		var state string
		if err := rows.Scan(&value.ID, &value.Symbol, &value.Side, &value.Kind, &value.Phase,
			&state, &value.Score, &value.FirstMS, &value.LastMS, &value.ExpireMS,
			&value.FeaturesJSON, &value.AxesJSON); err != nil {
			return nil, err
		}
		value.State = parseState(state)
		active = append(active, value)
	}
	return active, rows.Err()
}

// InsertPlan writes a paper plan.
func (s *Store) InsertPlan(ctx context.Context, plan TradePlan) error {
	raw, _ := json.Marshal(plan)
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO plans
		(symbol, at_ms, strategy, side, entry_e8, stop_e8, target_e8, qty_e8, risk_micro, net_r_ppm, json)
		VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11)`,
		plan.Symbol, plan.AtMS, string(plan.Strategy), string(plan.Side), plan.Entry, plan.Stop,
		plan.Target, plan.QtyE8, plan.RiskMicro, plan.NetRPPM, string(raw))
	return err
}

// InsertPaperTrades writes closed paper trades.
func (s *Store) InsertPaperTrades(ctx context.Context, trades []BookTrade) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, trade := range trades {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO paper_trades
			(symbol, strategy, side, alert_ms, entry_ms, exit_ms, entry_e8, exit_e8,
			 qty_e8, risk_micro, pnl_micro, r_ppm, reason)
			VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13)`,
			trade.Symbol, string(trade.Strategy), string(trade.Side), trade.AlertMS, trade.EntryMS,
			trade.ExitMS, trade.Entry, trade.Exit, trade.QtyE8, trade.RiskMicro, trade.PnLMicro,
			trade.RPPM, string(trade.Reason)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Counts returns candidate counts grouped by a whitelisted column.
func (s *Store) Counts(ctx context.Context, column string) ([]struct {
	Key   string
	Count int64
}, error) {
	if column != "state" && column != "kind" && column != "phase" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+column+`, COUNT(*) FROM candidates GROUP BY `+column+` ORDER BY `+column)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := make([]struct {
		Key   string
		Count int64
	}, 0)
	for rows.Next() {
		var value struct {
			Key   string
			Count int64
		}
		if err := rows.Scan(&value.Key, &value.Count); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

// TableCount returns the number of rows in a whitelisted table.
func (s *Store) TableCount(ctx context.Context, table string) (int64, error) {
	switch table {
	case "candidates", "events", "plans", "decisions", "paper_trades":
	default:
		return 0, nil
	}
	var value int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&value)
	return value, err
}

// SideText returns the stable database text for a side.
func SideText(side Side) string { return string(side) }

func rank(state State) uint8 {
	switch state {
	case StateDiscovered:
		return 0
	case StateWatching:
		return 1
	case StateReady:
		return 2
	case StateTriggered:
		return 3
	case StateActive:
		return 4
	default:
		return 5
	}
}

func promote(current, scanned State) State {
	switch current {
	case StateTriggered, StateActive, StateClosed, StateExpired, StateRejected:
		return current
	}
	if scanned == StateReady {
		return StateReady
	}
	if rank(scanned) > rank(current) {
		return scanned
	}
	return current
}

func parseState(text string) State {
	switch text {
	case string(StateWatching):
		return StateWatching
	case string(StateReady):
		return StateReady
	case string(StateTriggered):
		return StateTriggered
	case string(StateActive):
		return StateActive
	case string(StateClosed):
		return StateClosed
	case string(StateExpired):
		return StateExpired
	case string(StateRejected):
		return StateRejected
	default:
		return StateDiscovered
	}
}

// NowMS returns the current clock in Unix milliseconds.
func NowMS() int64 { return time.Now().UTC().UnixMilli() }

// FormatPath makes a store path relative and readable in reports.
func FormatPath(path string) string { return strings.TrimSpace(path) }
