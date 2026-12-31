package radar

// This file is the restart-safe shadow paper book used by `radar live --paper`.
//
// It is deliberately a separate state machine from the offline replay book in
// book.go: a live cycle may be interrupted, so open positions, pending limit
// orders, per-position candle cursors and the risk state are all durable in
// their own SQLite file. Every cycle first manages existing risk, then fills or
// expires resting entries, and only then considers new candidates.
//
// The book never reads credentials and never signs, sends or enables an order.
// It only records hypothetical fills from public five-minute candles.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// LivePaperCfg is the risk and execution policy of the live paper book.
type LivePaperCfg struct {
	StartEquityMicroUSDT int64  `json:"start_equity_micro_usdt"`
	RiskPPM              int64  `json:"risk_ppm"`
	MaxConcurrent        int    `json:"max_concurrent"`
	MaxSameSide          int    `json:"max_same_side"`
	DailyLossPPM         int64  `json:"daily_loss_ppm"`
	CooldownMS           int64  `json:"cooldown_ms"`
	LossStreak           uint32 `json:"loss_streak"`
	StepE8               int64  `json:"step_e8"`
	StaleMS              int64  `json:"stale_ms"`
	MinNotionalMicroUSDT int64  `json:"min_notional_micro_usdt"`
}

// DefaultLivePaperCfg is the conservative live paper policy. It matches the
// reference implementation, which is tighter than the offline replay book.
func DefaultLivePaperCfg() LivePaperCfg {
	return LivePaperCfg{
		StartEquityMicroUSDT: 1_000_000_000,
		RiskPPM:              2_500,
		MaxConcurrent:        2,
		MaxSameSide:          1,
		DailyLossPPM:         20_000,
		CooldownMS:           4 * H1MS,
		LossStreak:           2,
		StepE8:               100_000,
		StaleMS:              10 * 60 * 1_000,
		MinNotionalMicroUSDT: 5_000_000,
	}
}

// LivePaperState is the durable risk state.
type LivePaperState struct {
	EquityMicroUSDT int64  `json:"equity_micro_usdt"`
	DayMS           int64  `json:"day_ms"`
	DayPnLMicroUSDT int64  `json:"day_pnl_micro_usdt"`
	LossStreak      uint32 `json:"loss_streak"`
	Halted          bool   `json:"halted"`
	LastScanMS      int64  `json:"last_scan_ms"`
}

// LivePaperPosition is one open or closed shadow position.
type LivePaperPosition struct {
	ID          int64      `json:"id"`
	Symbol      string     `json:"symbol"`
	Side        Side       `json:"side"`
	Strategy    Strategy   `json:"strategy"`
	AlertMS     int64      `json:"alert_ms"`
	EntryMS     int64      `json:"entry_ms"`
	Entry       int64      `json:"entry_e8"`
	QtyE8       int64      `json:"qty_e8"`
	Stop        int64      `json:"stop_e8"`
	Target      int64      `json:"target_e8"`
	RiskMicro   int64      `json:"risk_micro_usdt"`
	CostPPM     int64      `json:"cost_ppm"`
	HoldMS      int64      `json:"hold_ms"`
	ScoreTotal  int64      `json:"score_total"`
	LastBarMS   int64      `json:"last_bar_ms"`
	PassiveFill bool       `json:"passive_fill,omitempty"`
	Status      string     `json:"status"`
	ExitMS      int64      `json:"exit_ms,omitempty"`
	Exit        int64      `json:"exit_e8,omitempty"`
	PnLMicro    int64      `json:"pnl_micro_usdt,omitempty"`
	RPPM        int64      `json:"r_ppm,omitempty"`
	Reason      ExitReason `json:"reason,omitempty"`
}

// LivePaperOrder is one pending limit entry.
type LivePaperOrder struct {
	ID         int64    `json:"id"`
	Symbol     string   `json:"symbol"`
	Side       Side     `json:"side"`
	Strategy   Strategy `json:"strategy"`
	CreatedMS  int64    `json:"created_ms"`
	ExpireMS   int64    `json:"expire_ms"`
	Entry      int64    `json:"entry_e8"`
	QtyE8      int64    `json:"qty_e8"`
	Stop       int64    `json:"stop_e8"`
	Target     int64    `json:"target_e8"`
	RiskMicro  int64    `json:"risk_micro_usdt"`
	CostPPM    int64    `json:"cost_ppm"`
	HoldMS     int64    `json:"hold_ms"`
	ScoreTotal int64    `json:"score_total"`
}

// LivePaperReport is the outcome of one live paper cycle.
type LivePaperReport struct {
	AtMS            int64    `json:"at_ms"`
	NowMS           int64    `json:"now_ms"`
	EquityMicroUSDT int64    `json:"equity_micro_usdt"`
	DayPnLMicroUSDT int64    `json:"day_pnl_micro_usdt"`
	OpenPositions   int      `json:"open_positions"`
	PendingOrders   int      `json:"pending_orders"`
	Opened          int      `json:"opened"`
	Closed          int      `json:"closed"`
	Halted          bool     `json:"halted"`
	Stale           bool     `json:"stale"`
	KillSwitch      bool     `json:"kill_switch"`
	Errors          []string `json:"errors"`
	Note            string   `json:"note"`
}

// Healthy is true when the cycle had no fetch or persistence errors.
func (r *LivePaperReport) Healthy() bool { return r != nil && len(r.Errors) == 0 }

// BarSource fetches closed five-minute bars. It must only perform public reads.
type BarSource func(ctx context.Context, symbol string, limit int, nowMS int64) ([]Bar, error)

// PublicBarSource returns a bar source backed by the public REST endpoint.
func PublicBarSource(baseURL string, timeoutMS int64) BarSource {
	base := strings.TrimRight(baseURL, "/")
	if base == "" {
		base = PublicREST
	}
	if timeoutMS < 1_000 {
		timeoutMS = 1_000
	}
	client := &http.Client{Timeout: time.Duration(timeoutMS) * time.Millisecond}
	return func(ctx context.Context, symbol string, limit int, nowMS int64) ([]Bar, error) {
		return fetchBars(ctx, client, base, symbol, limit, nowMS)
	}
}

// LivePaper is the durable live shadow book.
type LivePaper struct {
	db     *sql.DB
	path   string
	cfg    LivePaperCfg
	lock   *paperLock
	closed bool
}

// OpenLivePaper opens or creates the live paper database.
func OpenLivePaper(path string, cfg LivePaperCfg) (*LivePaper, error) {
	if cfg.StartEquityMicroUSDT <= 0 || cfg.StepE8 <= 0 {
		return nil, errors.New("paper config: equity and step must be positive")
	}
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 1
	}
	if cfg.MaxSameSide <= 0 {
		cfg.MaxSameSide = 1
	}
	if cfg.StaleMS <= 0 {
		cfg.StaleMS = 10 * 60 * 1_000
	}
	memory := path == ":memory:"
	if !memory {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create paper database dir: %w", err)
		}
	}
	lock, err := acquirePaperLock(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		lock.Release()
		return nil, fmt.Errorf("open paper database: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA busy_timeout = 10000; PRAGMA journal_mode = WAL;"); err != nil {
		db.Close()
		lock.Release()
		return nil, fmt.Errorf("open paper database: %w", err)
	}
	book := &LivePaper{db: db, path: path, cfg: cfg, lock: lock}
	if err := book.migrate(); err != nil {
		db.Close()
		lock.Release()
		return nil, err
	}
	if err := book.Reconcile(); err != nil {
		db.Close()
		lock.Release()
		return nil, err
	}
	return book, nil
}

// OpenMemoryLivePaper opens an in-memory book for tests.
func OpenMemoryLivePaper(cfg LivePaperCfg) (*LivePaper, error) {
	return OpenLivePaper(":memory:", cfg)
}

// Close releases the database and the single-writer lock.
func (b *LivePaper) Close() error {
	if b == nil || b.closed {
		return nil
	}
	b.closed = true
	err := b.db.Close()
	b.lock.Release()
	return err
}

// Path is the database path.
func (b *LivePaper) Path() string { return b.path }

func (b *LivePaper) migrate() error {
	_, err := b.db.Exec(`
		CREATE TABLE IF NOT EXISTS paper_state (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);
		CREATE TABLE IF NOT EXISTS paper_positions (
			id               INTEGER PRIMARY KEY,
			symbol           TEXT NOT NULL,
			side             TEXT NOT NULL,
			strategy         TEXT NOT NULL,
			alert_ms         INTEGER NOT NULL,
			entry_ms         INTEGER NOT NULL,
			entry_e8         INTEGER NOT NULL,
			qty_e8           INTEGER NOT NULL,
			stop_e8          INTEGER NOT NULL,
			target_e8        INTEGER NOT NULL,
			risk_micro_usdt  INTEGER NOT NULL,
			cost_ppm         INTEGER NOT NULL,
			hold_ms          INTEGER NOT NULL,
			score_total      INTEGER NOT NULL,
			last_bar_ms      INTEGER NOT NULL,
			status           TEXT NOT NULL CHECK (status IN ('open','closed')),
			exit_ms          INTEGER,
			exit_e8          INTEGER,
			pnl_micro_usdt   INTEGER,
			r_ppm            INTEGER,
			reason           TEXT
		);
		CREATE UNIQUE INDEX IF NOT EXISTS paper_positions_one_open
			ON paper_positions(symbol) WHERE status = 'open';
		CREATE INDEX IF NOT EXISTS paper_positions_status
			ON paper_positions(status, exit_ms);
		CREATE TABLE IF NOT EXISTS paper_orders (
			id               INTEGER PRIMARY KEY,
			symbol           TEXT NOT NULL,
			side             TEXT NOT NULL,
			strategy         TEXT NOT NULL,
			created_ms       INTEGER NOT NULL,
			expire_ms        INTEGER NOT NULL,
			entry_e8         INTEGER NOT NULL,
			qty_e8           INTEGER NOT NULL,
			stop_e8          INTEGER NOT NULL,
			target_e8        INTEGER NOT NULL,
			risk_micro_usdt  INTEGER NOT NULL,
			cost_ppm         INTEGER NOT NULL,
			hold_ms          INTEGER NOT NULL,
			score_total      INTEGER NOT NULL,
			status           TEXT NOT NULL CHECK (status IN ('pending','filled','cancelled'))
		);
		CREATE UNIQUE INDEX IF NOT EXISTS paper_orders_one_pending
			ON paper_orders(symbol) WHERE status = 'pending';`)
	if err != nil {
		return fmt.Errorf("migrate paper database: %w", err)
	}
	return nil
}

// State returns the durable risk state.
func (b *LivePaper) State() (LivePaperState, error) {
	var text string
	err := b.db.QueryRow(`SELECT value FROM paper_state WHERE key = 'state'`).Scan(&text)
	if err == sql.ErrNoRows {
		return LivePaperState{EquityMicroUSDT: b.cfg.StartEquityMicroUSDT}, nil
	}
	if err != nil {
		return LivePaperState{}, err
	}
	var state LivePaperState
	if err := json.Unmarshal([]byte(text), &state); err != nil {
		return LivePaperState{}, fmt.Errorf("decode paper state: %w", err)
	}
	return state, nil
}

func (b *LivePaper) saveState(state LivePaperState) error {
	text, err := json.Marshal(state)
	if err != nil {
		return err
	}
	_, err = b.db.Exec(`
		INSERT INTO paper_state (key, value) VALUES ('state', ?1)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, string(text))
	return err
}

// Reconcile rebuilds realized equity, the day PnL and the loss streak from
// closed rows, so a crash between a close and the state write cannot lose PnL.
func (b *LivePaper) Reconcile() error {
	state, err := b.State()
	if err != nil {
		return err
	}
	var closed int64
	if err := b.db.QueryRow(
		`SELECT COALESCE(SUM(pnl_micro_usdt), 0) FROM paper_positions WHERE status = 'closed'`).
		Scan(&closed); err != nil {
		return err
	}
	state.EquityMicroUSDT = satAdd(b.cfg.StartEquityMicroUSDT, closed)
	dayStart := satMul(state.DayMS, DayMS)
	var today int64
	if err := b.db.QueryRow(
		`SELECT COALESCE(SUM(pnl_micro_usdt), 0) FROM paper_positions
		 WHERE status = 'closed' AND exit_ms >= ?1`, dayStart).Scan(&today); err != nil {
		return err
	}
	state.DayPnLMicroUSDT = today

	rows, err := b.db.Query(
		`SELECT COALESCE(pnl_micro_usdt, 0) FROM paper_positions
		 WHERE status = 'closed' ORDER BY exit_ms DESC, id DESC LIMIT 32`)
	if err != nil {
		return err
	}
	var streak uint32
	for rows.Next() {
		var pnl int64
		if err := rows.Scan(&pnl); err != nil {
			rows.Close()
			return err
		}
		if pnl > 0 {
			break
		}
		if streak < ^uint32(0) {
			streak++
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	state.LossStreak = streak
	return b.saveState(state)
}

// Positions returns the open positions.
func (b *LivePaper) Positions() ([]LivePaperPosition, error) {
	rows, err := b.db.Query(`
		SELECT id, symbol, side, strategy, alert_ms, entry_ms, entry_e8, qty_e8,
		       stop_e8, target_e8, risk_micro_usdt, cost_ppm, hold_ms, score_total,
		       last_bar_ms, status, exit_ms, exit_e8, pnl_micro_usdt, r_ppm, reason
		FROM paper_positions WHERE status = 'open' ORDER BY entry_ms`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	positions := make([]LivePaperPosition, 0)
	for rows.Next() {
		position, err := scanLivePosition(rows)
		if err != nil {
			return nil, err
		}
		positions = append(positions, position)
	}
	return positions, rows.Err()
}

// Orders returns the pending limit orders.
func (b *LivePaper) Orders() ([]LivePaperOrder, error) {
	rows, err := b.db.Query(`
		SELECT id, symbol, side, strategy, created_ms, expire_ms, entry_e8, qty_e8,
		       stop_e8, target_e8, risk_micro_usdt, cost_ppm, hold_ms, score_total
		FROM paper_orders WHERE status = 'pending' ORDER BY created_ms`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	orders := make([]LivePaperOrder, 0)
	for rows.Next() {
		order, err := scanLiveOrder(rows)
		if err != nil {
			return nil, err
		}
		orders = append(orders, order)
	}
	return orders, rows.Err()
}

func scanLivePosition(rows *sql.Rows) (LivePaperPosition, error) {
	var position LivePaperPosition
	var side, strategy, status string
	var exitMS, exit, pnl, rppm sql.NullInt64
	var reason sql.NullString
	err := rows.Scan(&position.ID, &position.Symbol, &side, &strategy, &position.AlertMS,
		&position.EntryMS, &position.Entry, &position.QtyE8, &position.Stop, &position.Target,
		&position.RiskMicro, &position.CostPPM, &position.HoldMS, &position.ScoreTotal,
		&position.LastBarMS, &status, &exitMS, &exit, &pnl, &rppm, &reason)
	if err != nil {
		return LivePaperPosition{}, err
	}
	position.Side = Side(side)
	position.Strategy = Strategy(strategy)
	position.Status = status
	position.ExitMS = exitMS.Int64
	position.Exit = exit.Int64
	position.PnLMicro = pnl.Int64
	position.RPPM = rppm.Int64
	position.Reason = ExitReason(reason.String)
	return position, nil
}

func scanLiveOrder(rows *sql.Rows) (LivePaperOrder, error) {
	var order LivePaperOrder
	var side, strategy string
	err := rows.Scan(&order.ID, &order.Symbol, &side, &strategy, &order.CreatedMS,
		&order.ExpireMS, &order.Entry, &order.QtyE8, &order.Stop, &order.Target,
		&order.RiskMicro, &order.CostPPM, &order.HoldMS, &order.ScoreTotal)
	if err != nil {
		return LivePaperOrder{}, err
	}
	order.Side = Side(side)
	order.Strategy = Strategy(strategy)
	return order, nil
}

// Step runs one paper cycle against a live scan.
//
// source fetches public closed candles. A scan failure may pass an empty,
// deliberately stale report: it refuses new entries but still manages stops,
// targets and time exits from fresh bars.
func (b *LivePaper) Step(ctx context.Context, report *LiveReport, nowMS int64, source BarSource) (*LivePaperReport, error) {
	if b == nil {
		return nil, errors.New("paper book is not open")
	}
	if report == nil {
		return nil, errors.New("paper cycle needs a live report")
	}
	if source == nil {
		return nil, errors.New("paper cycle needs a bar source")
	}
	if nowMS <= 0 {
		nowMS = NowMS()
	}
	day := nowMS / DayMS
	state, err := b.State()
	if err != nil {
		return nil, err
	}
	if state.DayMS != day {
		state.DayMS = day
		state.DayPnLMicroUSDT = 0
		state.Halted = false
		if err := b.saveState(state); err != nil {
			return nil, err
		}
	}
	if err := b.Reconcile(); err != nil {
		return nil, err
	}
	if state, err = b.State(); err != nil {
		return nil, err
	}

	errorsFound := make([]string, 0)
	closed := 0

	// 1. Manage open positions before anything can add risk.
	positions, err := b.Positions()
	if err != nil {
		return nil, err
	}
	for _, position := range positions {
		bars, err := source(ctx, position.Symbol, 1_000, nowMS)
		if err != nil {
			errorsFound = append(errorsFound, fmt.Sprintf("%s bars: %v", position.Symbol, err))
			continue
		}
		if !liveBarsFresh(bars, nowMS, b.cfg.StaleMS) {
			errorsFound = append(errorsFound, fmt.Sprintf("%s bars stale", position.Symbol))
			continue
		}
		exit, lastBar := walkLivePosition(&position, bars, nowMS)
		if exit != nil {
			pnl, rppm := liveClosePnL(&position, exit.price, b.cfg.StartEquityMicroUSDT, b.cfg.RiskPPM)
			if err := b.closePosition(position.ID, exit.price, exit.exitMS, exit.reason, pnl, rppm); err != nil {
				return nil, err
			}
			state.EquityMicroUSDT = satAdd(state.EquityMicroUSDT, pnl)
			state.DayPnLMicroUSDT = satAdd(state.DayPnLMicroUSDT, pnl)
			if pnl > 0 {
				state.LossStreak = 0
			} else if state.LossStreak < ^uint32(0) {
				state.LossStreak++
			}
			closed++
		} else if lastBar > position.LastBarMS {
			if _, err := b.db.Exec(`UPDATE paper_positions SET last_bar_ms = ?1 WHERE id = ?2`,
				lastBar, position.ID); err != nil {
				return nil, err
			}
		}
	}

	killSwitch := os.Getenv("TETIK_RADAR_NO_NEW") != ""
	if err := b.updateHalt(&state); err != nil {
		return nil, err
	}
	if killSwitch {
		if err := b.cancelPending(); err != nil {
			return nil, err
		}
	}

	// 2. Fill or expire pending limit orders. A resting order is new risk, so
	// it is cancelled on a halt or the environment kill switch.
	opened := 0
	orders, err := b.Orders()
	if err != nil {
		return nil, err
	}
	for _, order := range orders {
		bars, err := source(ctx, order.Symbol, 1_000, nowMS)
		if err != nil {
			errorsFound = append(errorsFound, fmt.Sprintf("%s bars: %v", order.Symbol, err))
			if nowMS >= order.ExpireMS {
				if err := b.cancelOrder(order.ID); err != nil {
					return nil, err
				}
			}
			continue
		}
		if !liveBarsFresh(bars, nowMS, b.cfg.StaleMS) {
			errorsFound = append(errorsFound, fmt.Sprintf("%s bars stale", order.Symbol))
			if nowMS >= order.ExpireMS {
				if err := b.cancelOrder(order.ID); err != nil {
					return nil, err
				}
			}
			continue
		}
		fill, fillMS, ok := fillLiveOrder(&order, bars, nowMS)
		if !ok {
			if nowMS >= order.ExpireMS {
				if err := b.cancelOrder(order.ID); err != nil {
					return nil, err
				}
			}
			continue
		}
		if !entryBetween(order.Side, order.Stop, order.Target, fill) {
			// A gap through the structural stop would put the stop on the
			// wrong side of the fill. Refuse it instead of opening bad risk.
			if err := b.cancelOrder(order.ID); err != nil {
				return nil, err
			}
			continue
		}
		// Conservative fill-bar rule for passive limit fills: if the fill bar
		// itself hit the structural stop, keep last_bar_ms at fillMS so the stop
		// executes; otherwise advance last_bar_ms past the fill bar so an
		// optimistic same-bar target touch is never credited.
		nextBarMS := satAdd(fillMS, M5MS)
		for _, bar := range bars {
			if bar.OpenMS == fillMS {
				if (order.Side == Long && bar.Low <= order.Stop) || (order.Side == Short && bar.High >= order.Stop) {
					nextBarMS = fillMS
				}
				break
			}
		}
		if err := b.fillOrder(&order, fill, fillMS, nextBarMS); err != nil {
			return nil, err
		}
		opened++
	}

	// 3. Consider new entries only on a fresh scan, outside a halt.
	stale := satSub(nowMS, report.AtMS) > b.cfg.StaleMS
	if err := b.updateHalt(&state); err != nil {
		return nil, err
	}
	fresh := report.AtMS > state.LastScanMS
	if !stale && !killSwitch && !state.Halted && fresh {
		positions, err := b.Positions()
		if err != nil {
			return nil, err
		}
		orders, err := b.Orders()
		if err != nil {
			return nil, err
		}
		used := len(positions) + len(orders)
		longUsed, shortUsed := 0, 0
		for _, value := range positions {
			if value.Side == Long {
				longUsed++
			} else {
				shortUsed++
			}
		}
		for _, value := range orders {
			if value.Side == Long {
				longUsed++
			} else {
				shortUsed++
			}
		}
		for _, value := range report.Candidates {
			if used >= b.cfg.MaxConcurrent {
				break
			}
			if value.Candidate.State != StateReady || value.Plan == nil {
				continue
			}
			plan := value.Plan
			if (plan.Side == Long && longUsed >= b.cfg.MaxSameSide) ||
				(plan.Side == Short && shortUsed >= b.cfg.MaxSameSide) {
				continue
			}
			busy, err := b.symbolBusy(plan.Symbol)
			if err != nil {
				return nil, err
			}
			if busy {
				continue
			}
			cooling, err := b.cooling(plan.Symbol, nowMS)
			if err != nil {
				return nil, err
			}
			if cooling {
				continue
			}
			price := report.Prices[plan.Symbol]
			if price <= 0 {
				price = plan.Entry
			}
			if price <= 0 {
				continue
			}
			crossed := (plan.Side == Long && price <= plan.Entry) ||
				(plan.Side == Short && price >= plan.Entry)
			factor := int64(1_000_000)
			if state.LossStreak >= b.cfg.LossStreak {
				factor = 500_000
			}
			if plan.EntryKind == EntryMarket || crossed {
				fill := liveEntryFill(plan, price)
				qty, ok := liveSizedQty(plan, fill, b.cfg, factor)
				if !ok {
					continue
				}
				if err := b.insertPlanPosition(plan, qty, fill, nowMS, value.Candidate.Total); err != nil {
					return nil, err
				}
				opened++
			} else {
				qty, ok := liveSizedQty(plan, plan.Entry, b.cfg, factor)
				if !ok {
					continue
				}
				if err := b.insertOrder(plan, qty, value.Candidate.Total, nowMS); err != nil {
					return nil, err
				}
			}
			used++
			if plan.Side == Long {
				longUsed++
			} else {
				shortUsed++
			}
		}
	}

	if report.AtMS > state.LastScanMS {
		state.LastScanMS = report.AtMS
	}
	if err := b.saveState(state); err != nil {
		return nil, err
	}
	openPositions, err := b.Positions()
	if err != nil {
		return nil, err
	}
	pending, err := b.Orders()
	if err != nil {
		return nil, err
	}
	return &LivePaperReport{
		AtMS:            report.AtMS,
		NowMS:           nowMS,
		EquityMicroUSDT: state.EquityMicroUSDT,
		DayPnLMicroUSDT: state.DayPnLMicroUSDT,
		OpenPositions:   len(openPositions),
		PendingOrders:   len(pending),
		Opened:          opened,
		Closed:          closed,
		Halted:          state.Halted,
		Stale:           stale,
		KillSwitch:      killSwitch,
		Errors:          errorsFound,
		Note:            "Shadow paper book only. No order was signed, sent or enabled.",
	}, nil
}

func liveBarsFresh(bars []Bar, nowMS, staleMS int64) bool {
	if len(bars) == 0 {
		return false
	}
	last := bars[len(bars)-1]
	limit := staleMS
	if 2*M5MS > limit {
		limit = 2 * M5MS
	}
	return satSub(nowMS, satAdd(last.OpenMS, M5MS)) <= limit
}

func (b *LivePaper) updateHalt(state *LivePaperState) error {
	limit := mulDiv(b.cfg.DailyLossPPM, b.cfg.StartEquityMicroUSDT, 1_000_000)
	// Sticky for the UTC day: a later win must not re-enable entries.
	if !state.Halted && state.DayPnLMicroUSDT <= -limit {
		state.Halted = true
	}
	if state.Halted {
		if err := b.cancelPending(); err != nil {
			return err
		}
		return b.saveState(*state)
	}
	return nil
}

func (b *LivePaper) cancelPending() error {
	_, err := b.db.Exec(`UPDATE paper_orders SET status = 'cancelled' WHERE status = 'pending'`)
	return err
}

func (b *LivePaper) cancelOrder(id int64) error {
	_, err := b.db.Exec(`UPDATE paper_orders SET status = 'cancelled' WHERE id = ?1`, id)
	return err
}

func (b *LivePaper) symbolBusy(symbol string) (bool, error) {
	var count int
	err := b.db.QueryRow(`
		SELECT (SELECT COUNT(*) FROM paper_positions WHERE symbol = ?1 AND status = 'open')
		     + (SELECT COUNT(*) FROM paper_orders WHERE symbol = ?1 AND status = 'pending')`,
		symbol).Scan(&count)
	return count > 0, err
}

func (b *LivePaper) cooling(symbol string, nowMS int64) (bool, error) {
	var last int64
	if err := b.db.QueryRow(`
		SELECT COALESCE(MAX(exit_ms), 0) FROM paper_positions
		WHERE symbol = ?1 AND status = 'closed'`, symbol).Scan(&last); err != nil {
		return false, err
	}
	return last > 0 && satSub(nowMS, last) < b.cfg.CooldownMS, nil
}

func (b *LivePaper) insertPlanPosition(plan *TradePlan, qty, price, entryMS, score int64) error {
	risk := int64(0)
	if plan.QtyE8 > 0 {
		risk = mulDiv(plan.RiskMicro, qty, plan.QtyE8)
	}
	_, err := b.db.Exec(`
		INSERT INTO paper_positions
		(symbol, side, strategy, alert_ms, entry_ms, entry_e8, qty_e8, stop_e8,
		 target_e8, risk_micro_usdt, cost_ppm, hold_ms, score_total, last_bar_ms, status)
		VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?5, 'open')`,
		plan.Symbol, string(plan.Side), string(plan.Strategy), plan.AtMS, entryMS, price, qty,
		plan.Stop, plan.Target, risk, plan.CostPPM, plan.HoldMS, score)
	return err
}

func (b *LivePaper) insertOrder(plan *TradePlan, qty, score, createdMS int64) error {
	risk := int64(0)
	if plan.QtyE8 > 0 {
		risk = mulDiv(plan.RiskMicro, qty, plan.QtyE8)
	}
	_, err := b.db.Exec(`
		INSERT INTO paper_orders
		(symbol, side, strategy, created_ms, expire_ms, entry_e8, qty_e8, stop_e8,
		 target_e8, risk_micro_usdt, cost_ppm, hold_ms, score_total, status)
		VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, 'pending')`,
		plan.Symbol, string(plan.Side), string(plan.Strategy), createdMS,
		satAdd(createdMS, plan.EntryValidMS), plan.Entry, qty, plan.Stop, plan.Target,
		risk, plan.CostPPM, plan.HoldMS, score)
	return err
}

// fillOrder marks an order filled and opens its position in one transaction.
func (b *LivePaper) fillOrder(order *LivePaperOrder, price, entryMS, lastBarMS int64) error {
	tx, err := b.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE paper_orders SET status = 'filled' WHERE id = ?1`, order.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		INSERT INTO paper_positions
		(symbol, side, strategy, alert_ms, entry_ms, entry_e8, qty_e8, stop_e8,
		 target_e8, risk_micro_usdt, cost_ppm, hold_ms, score_total, last_bar_ms, status)
		VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, 'open')`,
		order.Symbol, string(order.Side), string(order.Strategy), order.CreatedMS, entryMS,
		price, order.QtyE8, order.Stop, order.Target, order.RiskMicro, order.CostPPM,
		order.HoldMS, order.ScoreTotal, lastBarMS); err != nil {
		return err
	}
	return tx.Commit()
}

func (b *LivePaper) closePosition(id, price, exitMS int64, reason ExitReason, pnl, rppm int64) error {
	_, err := b.db.Exec(`
		UPDATE paper_positions
		SET status = 'closed', exit_e8 = ?1, exit_ms = ?2, pnl_micro_usdt = ?3,
		    r_ppm = ?4, reason = ?5
		WHERE id = ?6`, price, exitMS, pnl, rppm, string(reason), id)
	return err
}

// liveExit is one resolved paper exit.
type liveExit struct {
	price  int64
	exitMS int64
	reason ExitReason
}

// walkLivePosition walks newly closed bars for a stop, target or time exit.
// A stop wins ties inside one bar, matching the conservative offline book.
func walkLivePosition(position *LivePaperPosition, bars []Bar, nowMS int64) (*liveExit, int64) {
	long := position.Side == Long
	deadline := satAdd(position.EntryMS, position.HoldMS)
	last := position.LastBarMS
	ordered := append([]Bar(nil), bars...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].OpenMS < ordered[j].OpenMS })
	for _, bar := range ordered {
		if satAdd(bar.OpenMS, M5MS) > nowMS {
			break
		}
		if bar.OpenMS < last {
			continue
		}
		if bar.OpenMS > deadline {
			return &liveExit{price: bar.Open, exitMS: bar.OpenMS, reason: ExitTime}, last
		}
		stopped := (long && bar.Low <= position.Stop) || (!long && bar.High >= position.Stop)
		if stopped {
			fill := bar.Open
			if long {
				if position.Stop < fill {
					fill = position.Stop
				}
			} else if position.Stop > fill {
				fill = position.Stop
			}
			return &liveExit{price: fill, exitMS: satAdd(bar.OpenMS, M5MS), reason: ExitStop}, last
		}
		// Conservative fill-bar rule (matching Experiment 004 and internal/sim):
		// for a passive limit fill, a stop CAN fire on the fill bar whereas an
		// optimistic target fill on the fill bar is suppressed.
		allowTarget := !(position.PassiveFill && bar.OpenMS == position.EntryMS)
		reached := allowTarget && ((long && bar.High >= position.Target) || (!long && bar.Low <= position.Target))
		if reached {
			return &liveExit{price: position.Target, exitMS: satAdd(bar.OpenMS, M5MS), reason: ExitTarget}, last
		}
		last = satAdd(bar.OpenMS, M5MS)
	}
	return nil, last
}

// fillLiveOrder finds a fill for a pending limit order.
func fillLiveOrder(order *LivePaperOrder, bars []Bar, nowMS int64) (int64, int64, bool) {
	long := order.Side == Long
	ordered := append([]Bar(nil), bars...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].OpenMS < ordered[j].OpenMS })
	for _, bar := range ordered {
		if satAdd(bar.OpenMS, M5MS) > nowMS || bar.OpenMS < order.CreatedMS {
			continue
		}
		if bar.OpenMS > order.ExpireMS {
			break
		}
		touched := (long && bar.Low <= order.Entry) || (!long && bar.High >= order.Entry)
		if !touched {
			continue
		}
		price := order.Entry
		if long && bar.Open < price {
			price = bar.Open
		}
		if !long && bar.Open > price {
			price = bar.Open
		}
		return price, bar.OpenMS, true
	}
	return 0, 0, false
}

// entryBetween is true when a fill is strictly between the structural stop and
// the target.
func entryBetween(side Side, stop, target, fill int64) bool {
	switch side {
	case Long:
		return fill > stop && fill < target
	case Short:
		return fill < stop && fill > target
	default:
		return false
	}
}

// liveEntryFill is the price a live paper entry fills at.
func liveEntryFill(plan *TradePlan, price int64) int64 {
	if plan.EntryKind == EntryMarket {
		return price
	}
	if plan.Side == Long {
		if plan.Entry < price {
			return plan.Entry
		}
		return price
	}
	if plan.Entry > price {
		return plan.Entry
	}
	return price
}

// liveSizedQty re-sizes an entry at the actual fill so a worse price cannot
// exceed the risk budget.
func liveSizedQty(plan *TradePlan, fill int64, cfg LivePaperCfg, lossFactor int64) (int64, bool) {
	if cfg.StepE8 <= 0 || fill <= 0 {
		return 0, false
	}
	var distance int64
	if plan.Side == Long {
		if fill <= plan.Stop {
			return 0, false
		}
		distance = satSub(fill, plan.Stop)
	} else {
		if plan.Stop <= fill {
			return 0, false
		}
		distance = satSub(plan.Stop, fill)
	}
	beyondTarget := (plan.Side == Long && fill >= plan.Target) ||
		(plan.Side == Short && fill <= plan.Target)
	if beyondTarget {
		return 0, false
	}
	effective := satAdd(distance, mulDiv(fill, plan.CostPPM, 1_000_000))
	perTrade := mulDiv(plan.RiskMicro, cfg.RiskPPM, 5_000)
	budget := mulDiv(perTrade, lossFactor, 1_000_000)
	if budget <= 0 || effective <= 0 {
		return 0, false
	}
	qty := mulDiv(budget, 10_000_000_000, effective)
	maxNotional := satMul(cfg.StartEquityMicroUSDT, 5)
	maxQty := mulDiv(maxNotional, 10_000_000_000, fill)
	if maxQty < qty {
		qty = maxQty
	}
	qty = qty / cfg.StepE8 * cfg.StepE8
	if qty < cfg.StepE8 {
		return 0, false
	}
	notional := mulDiv(qty, fill, 10_000_000_000)
	if notional < cfg.MinNotionalMicroUSDT {
		return 0, false
	}
	return qty, true
}

// liveClosePnL computes net PnL and R for one closed position.
func liveClosePnL(position *LivePaperPosition, exit, startEquity, riskPPM int64) (int64, int64) {
	moved := satSub(exit, position.Entry)
	if position.Side != Long {
		moved = satSub(position.Entry, exit)
	}
	gross := mulDiv(moved, position.QtyE8, 10_000_000_000)
	notional := mulDiv(position.Entry, position.QtyE8, 10_000_000_000)
	cost := mulDiv(notional, position.CostPPM, 1_000_000)
	pnl := satSub(gross, cost)
	unit := mulDiv(startEquity, riskPPM, 1_000_000)
	if unit < 1 {
		unit = 1
	}
	return pnl, mulDiv(pnl, 1_000_000, unit)
}

// paperLock is the single-writer lock next to the paper database.
type paperLock struct {
	file *os.File
}

func acquirePaperLock(path string) (*paperLock, error) {
	if path == ":memory:" {
		return nil, nil
	}
	file, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, fmt.Errorf("open paper database lock: %w", err)
	}
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, errors.New("paper database lock must be a regular file")
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		file.Close()
		return nil, fmt.Errorf("paper database is already open or cannot be locked: %w", err)
	}
	return &paperLock{file: file}, nil
}

// Release closes the lock descriptor. Keep the lock file so a new opener
// cannot race with unlink and acquire a lock on a different inode.
func (l *paperLock) Release() {
	if l != nil {
		_ = l.file.Close()
	}
}
