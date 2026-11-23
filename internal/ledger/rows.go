package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
)

// Side is a position or order direction.
type Side string

const (
	// Long is a buy-side position.
	Long Side = "long"
	// Short is a sell-side position.
	Short Side = "short"
)

// Opposite returns the side that closes this one.
func (s Side) Opposite() Side {
	if s == Long {
		return Short
	}
	return Long
}

func parseSide(value string) (Side, error) {
	switch Side(value) {
	case Long, Short:
		return Side(value), nil
	default:
		return "", fmt.Errorf("unknown side %q", value)
	}
}

// NewEpisode is a new episode row before the ledger assigns its id.
type NewEpisode struct {
	SetupID       *string
	Mode          string
	Side          *Side
	SnapshotID    *int64
	OpenedMS      int64
	PolicyVersion int64
}

// NewOrder is an order row to insert or refresh.
type NewOrder struct {
	ClientID   string
	ExchangeID *string
	Kind       string
	Side       string
	PriceTicks *int64
	QtyLots    int64
	Status     string
	EpisodeID  *int64
	CreatedMS  int64
}

// NewFill is one fill exactly as the exchange reported it.
type NewFill struct {
	ClientID    string
	PriceTicks  int64
	QtyLots     int64
	FeeMicroUSD int64
	Maker       bool
	TSms        int64
}

// EpisodeClose is the measured outcome that closes an episode.
type EpisodeClose struct {
	ClosedMS    int64
	PnlMicroUSD int64
	RMultiple   float64
	MAETicks    int64
	MFETicks    int64
}

// EpisodeRow is one stored episode.
type EpisodeRow struct {
	ID          int64
	Mode        string
	Side        *Side
	OpenedMS    *int64
	ClosedMS    *int64
	PnlMicroUSD *int64
	RMultiple   *float64
	MAETicks    *int64
	MFETicks    *int64
}

// OrderRow is one stored order.
type OrderRow struct {
	ClientID  string
	Kind      *string
	Side      *string
	QtyLots   *int64
	Status    *string
	EpisodeID *int64
	CreatedMS *int64
	UpdatedMS *int64
}

// ClosedTradeFill is one closed episode with its first and last fill.
type ClosedTradeFill struct {
	EpisodeID  int64
	ClosedMS   int64
	Side       Side
	Entry      int64
	Exit       int64
	EntryMaker bool
	ExitMaker  bool
}

// ClosedEpisodeOutcome is one measured closed episode.
type ClosedEpisodeOutcome struct {
	NetMicroUSD int64
	ClosedMS    int64
}

// TradeTable names a table the trade record writes.
type TradeTable int

const (
	// TradeEpisodes is the episodes table.
	TradeEpisodes TradeTable = iota
	// TradeOrders is the orders table.
	TradeOrders
	// TradeFills is the fills table.
	TradeFills
)

// OpenEpisode inserts one episode and returns its id.
func (db *DB) OpenEpisode(ctx context.Context, episode NewEpisode) (int64, error) {
	if episode.Mode == "" {
		return 0, errors.New("episode mode is empty")
	}
	if episode.OpenedMS < 0 {
		return 0, errors.New("episode opened_ms is negative")
	}
	var side any
	if episode.Side != nil {
		side = string(*episode.Side)
	}
	result, err := db.sql.ExecContext(ctx,
		`INSERT INTO episodes (setup_id, mode, side, snapshot_id, opened_ms, policy_version)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		episode.SetupID, episode.Mode, side, episode.SnapshotID,
		episode.OpenedMS, episode.PolicyVersion)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// RecordOrder inserts or refreshes one order row.
func (db *DB) RecordOrder(ctx context.Context, order NewOrder) error {
	if order.ClientID == "" {
		return errors.New("order client id is empty")
	}
	if order.QtyLots <= 0 {
		return errors.New("order quantity is not positive")
	}
	_, err := db.sql.ExecContext(ctx,
		`INSERT INTO orders (client_id, exchange_id, kind, side, price_ticks, qty_lots,
		 status, episode_id, created_ms, updated_ms)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(client_id) DO UPDATE SET
		   exchange_id = excluded.exchange_id, kind = excluded.kind,
		   side = excluded.side, price_ticks = excluded.price_ticks,
		   qty_lots = excluded.qty_lots, status = excluded.status,
		   episode_id = excluded.episode_id, updated_ms = excluded.updated_ms`,
		order.ClientID, order.ExchangeID, order.Kind, order.Side, order.PriceTicks,
		order.QtyLots, order.Status, order.EpisodeID, order.CreatedMS, order.CreatedMS)
	return err
}

// RecordFill inserts one fill row.
func (db *DB) RecordFill(ctx context.Context, fill NewFill) error {
	if fill.ClientID == "" {
		return errors.New("fill client id is empty")
	}
	if fill.QtyLots <= 0 {
		return errors.New("fill quantity is not positive")
	}
	if fill.PriceTicks <= 0 {
		return errors.New("fill price is not positive")
	}
	maker := 0
	if fill.Maker {
		maker = 1
	}
	_, err := db.sql.ExecContext(ctx,
		`INSERT INTO fills (client_id, price_ticks, qty_lots, fee_micro_usd, maker, ts_ms)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		fill.ClientID, fill.PriceTicks, fill.QtyLots, fill.FeeMicroUSD, maker, fill.TSms)
	return err
}

// UpdateOrderStatus updates one order's status and updated timestamp. An
// unknown client id is not an error.
func (db *DB) UpdateOrderStatus(ctx context.Context, clientID, status string, updatedMS int64) error {
	_, err := db.sql.ExecContext(ctx,
		`UPDATE orders SET status = ?, updated_ms = ? WHERE client_id = ?`,
		status, updatedMS, clientID)
	return err
}

// CloseEpisode writes the measured outcome and closes one episode.
func (db *DB) CloseEpisode(ctx context.Context, id int64, close EpisodeClose) error {
	var side sql.NullString
	var opened sql.NullInt64
	err := db.sql.QueryRowContext(ctx,
		`SELECT side, opened_ms FROM episodes WHERE id = ?`, id).Scan(&side, &opened)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("episode %d does not exist", id)
	}
	if err != nil {
		return err
	}
	if !side.Valid {
		return fmt.Errorf("episode %d has no side", id)
	}
	if _, err := parseSide(side.String); err != nil {
		return fmt.Errorf("episode %d has an unknown side: %s", id, side.String)
	}
	if !opened.Valid {
		return fmt.Errorf("episode %d has no opened_ms", id)
	}
	if err := close.validate(opened.Int64); err != nil {
		return err
	}
	_, err = db.sql.ExecContext(ctx,
		`UPDATE episodes SET closed_ms = ?, pnl_micro_usd = ?, r_multiple = ?,
		 mae_ticks = ?, mfe_ticks = ? WHERE id = ? AND closed_ms IS NULL`,
		close.ClosedMS, close.PnlMicroUSD, close.RMultiple, close.MAETicks, close.MFETicks, id)
	return err
}

func (close EpisodeClose) validate(openedMS int64) error {
	if close.ClosedMS < openedMS {
		return fmt.Errorf("closed_ms %d is before opened_ms %d", close.ClosedMS, openedMS)
	}
	if close.MAETicks < 0 || close.MFETicks < 0 {
		return errors.New("MAE and MFE are distances and cannot be negative")
	}
	if math.IsNaN(close.RMultiple) || math.IsInf(close.RMultiple, 0) {
		return errors.New("R multiple must be finite")
	}
	return nil
}

// RecordSession records one rest period.
func (db *DB) RecordSession(ctx context.Context, startedMS, endedMS int64, reason string) error {
	_, err := db.sql.ExecContext(ctx,
		`INSERT INTO sessions (started_ms, ended_ms, reason) VALUES (?, ?, ?)`,
		startedMS, endedMS, reason)
	return err
}

// LLMStepRow is one model call row.
type LLMStepRow struct {
	SessionID      *int64
	Role           string
	Model          string
	Provider       string
	PromptSHA      string
	InputTokens    int64
	CacheHitTokens int64
	OutputTokens   int64
	CostMicroUSD   int64
	LatencyMS      int64
	RequestBlob    []byte
	ResponseBlob   []byte
}

// RecordLLMStep records one model call.
func (db *DB) RecordLLMStep(ctx context.Context, step LLMStepRow) error {
	_, err := db.sql.ExecContext(ctx,
		`INSERT INTO llm_steps (session_id, role, model, provider, prompt_sha,
		 input_tokens, cache_hit_tokens, output_tokens, cost_micro_usd, latency_ms,
		 request_blob, response_blob)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		step.SessionID, step.Role, step.Model, step.Provider, step.PromptSHA,
		step.InputTokens, step.CacheHitTokens, step.OutputTokens, step.CostMicroUSD,
		step.LatencyMS, step.RequestBlob, step.ResponseBlob)
	return err
}

// NextEpisodeID returns the highest episode id plus one, or one when empty.
func (db *DB) NextEpisodeID(ctx context.Context) (int64, error) {
	var id int64
	err := db.sql.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(id), 0) + 1 FROM episodes`).Scan(&id)
	return id, err
}

// EpisodeRow reads one episode.
func (db *DB) EpisodeRow(ctx context.Context, id int64) (EpisodeRow, bool, error) {
	var row EpisodeRow
	var side sql.NullString
	var opened, closed, pnl, mae, mfe sql.NullInt64
	var r sql.NullFloat64
	err := db.sql.QueryRowContext(ctx,
		`SELECT id, mode, side, opened_ms, closed_ms, pnl_micro_usd, r_multiple,
		 mae_ticks, mfe_ticks FROM episodes WHERE id = ?`, id).
		Scan(&row.ID, &row.Mode, &side, &opened, &closed, &pnl, &r, &mae, &mfe)
	if errors.Is(err, sql.ErrNoRows) {
		return EpisodeRow{}, false, nil
	}
	if err != nil {
		return EpisodeRow{}, false, err
	}
	if side.Valid {
		parsed, err := parseSide(side.String)
		if err != nil {
			return EpisodeRow{}, false, err
		}
		row.Side = &parsed
	}
	if opened.Valid {
		row.OpenedMS = &opened.Int64
	}
	if closed.Valid {
		row.ClosedMS = &closed.Int64
	}
	if pnl.Valid {
		row.PnlMicroUSD = &pnl.Int64
	}
	if r.Valid {
		row.RMultiple = &r.Float64
	}
	if mae.Valid {
		row.MAETicks = &mae.Int64
	}
	if mfe.Valid {
		row.MFETicks = &mfe.Int64
	}
	return row, true, nil
}

// OrderRow reads one order by client id.
func (db *DB) OrderRow(ctx context.Context, clientID string) (OrderRow, bool, error) {
	var row OrderRow
	var kind, side, status sql.NullString
	var qty, episode, created, updated sql.NullInt64
	err := db.sql.QueryRowContext(ctx,
		`SELECT client_id, kind, side, qty_lots, status, episode_id, created_ms, updated_ms
		 FROM orders WHERE client_id = ?`, clientID).
		Scan(&row.ClientID, &kind, &side, &qty, &status, &episode, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return OrderRow{}, false, nil
	}
	if err != nil {
		return OrderRow{}, false, err
	}
	if kind.Valid {
		row.Kind = &kind.String
	}
	if side.Valid {
		row.Side = &side.String
	}
	if qty.Valid {
		row.QtyLots = &qty.Int64
	}
	if status.Valid {
		row.Status = &status.String
	}
	if episode.Valid {
		row.EpisodeID = &episode.Int64
	}
	if created.Valid {
		row.CreatedMS = &created.Int64
	}
	if updated.Valid {
		row.UpdatedMS = &updated.Int64
	}
	return row, true, nil
}

// FillCount counts fills recorded for one client order id.
func (db *DB) FillCount(ctx context.Context, clientID string) (int64, error) {
	var count int64
	err := db.sql.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM fills WHERE client_id = ?`, clientID).Scan(&count)
	return count, err
}

// ClosedTradeFills reads closed episodes that have at least one fill at each
// end. Single-fill episodes never held a position and are skipped.
func (db *DB) ClosedTradeFills(ctx context.Context) ([]ClosedTradeFill, error) {
	rows, err := db.sql.QueryContext(ctx,
		`SELECT e.id, e.closed_ms, e.side, f.price_ticks, f.maker, f.ts_ms, f.id
		 FROM episodes e
		 JOIN orders o ON o.episode_id = e.id
		 JOIN fills f ON f.client_id = o.client_id
		 WHERE e.closed_ms IS NOT NULL
		   AND f.ts_ms IS NOT NULL AND f.price_ticks IS NOT NULL
		 ORDER BY e.id ASC, f.ts_ms ASC, f.id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type state struct {
		trade ClosedTradeFill
		fills int
	}
	order := []int64{}
	byEpisode := map[int64]*state{}
	for rows.Next() {
		var id, closed, price, maker, ts, fillID int64
		var side sql.NullString
		if err := rows.Scan(&id, &closed, &side, &price, &maker, &ts, &fillID); err != nil {
			return nil, err
		}
		if existing, ok := byEpisode[id]; ok {
			existing.trade.Exit = price
			existing.trade.ExitMaker = maker != 0
			existing.fills++
			continue
		}
		if !side.Valid {
			continue
		}
		parsed, err := parseSide(side.String)
		if err != nil {
			return nil, err
		}
		byEpisode[id] = &state{
			trade: ClosedTradeFill{
				EpisodeID: id, ClosedMS: closed, Side: parsed,
				Entry: price, Exit: price,
				EntryMaker: maker != 0, ExitMaker: maker != 0,
			},
			fills: 1,
		}
		order = append(order, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	trades := make([]ClosedTradeFill, 0, len(order))
	for _, id := range order {
		state := byEpisode[id]
		if state.fills >= 2 {
			trades = append(trades, state.trade)
		}
	}
	return trades, nil
}

// RecentEpisodeOutcomes returns the newest closed outcomes, oldest first.
func (db *DB) RecentEpisodeOutcomes(ctx context.Context, limit uint32) ([]ClosedEpisodeOutcome, error) {
	rows, err := db.sql.QueryContext(ctx,
		`SELECT pnl_micro_usd, closed_ms FROM episodes
		 WHERE closed_ms IS NOT NULL AND pnl_micro_usd IS NOT NULL
		 ORDER BY closed_ms DESC, id DESC LIMIT ?`, int64(limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var outcomes []ClosedEpisodeOutcome
	for rows.Next() {
		var outcome ClosedEpisodeOutcome
		if err := rows.Scan(&outcome.NetMicroUSD, &outcome.ClosedMS); err != nil {
			return nil, err
		}
		outcomes = append(outcomes, outcome)
	}
	for i, j := 0, len(outcomes)-1; i < j; i, j = i+1, j-1 {
		outcomes[i], outcomes[j] = outcomes[j], outcomes[i]
	}
	return outcomes, rows.Err()
}

// SleptMinutesBetween returns sleep minutes overlapping [startMS, endMS). The
// boolean is false when the ledger has no sleep row in the window.
func (db *DB) SleptMinutesBetween(ctx context.Context, startMS, endMS int64) (uint32, bool, error) {
	var count, overlap int64
	err := db.sql.QueryRowContext(ctx,
		`SELECT COUNT(*),
		        COALESCE(SUM(MIN(ended_ms, ?2) - MAX(started_ms, ?1)), 0)
		 FROM sessions
		 WHERE reason = 'sleep' AND ended_ms IS NOT NULL
		   AND ended_ms > ?1 AND started_ms < ?2`, startMS, endMS).Scan(&count, &overlap)
	if err != nil {
		return 0, false, err
	}
	if count == 0 {
		return 0, false, nil
	}
	if overlap < 0 {
		overlap = 0
	}
	minutes := overlap / 60_000
	if minutes > math.MaxUint32 {
		minutes = math.MaxUint32
	}
	return uint32(minutes), true, nil
}

// RealizedTodayMicroUSDT sums every episode closed since dayStartMS.
func (db *DB) RealizedTodayMicroUSDT(ctx context.Context, dayStartMS int64) (int64, error) {
	var total int64
	err := db.sql.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(pnl_micro_usd), 0) FROM episodes
		 WHERE closed_ms >= ? AND pnl_micro_usd IS NOT NULL`, dayStartMS).Scan(&total)
	return total, err
}

// TradeRowCount counts rows in one trade-record table.
func (db *DB) TradeRowCount(ctx context.Context, table TradeTable) (int64, error) {
	sqlText := ""
	switch table {
	case TradeEpisodes:
		sqlText = `SELECT COUNT(*) FROM episodes`
	case TradeOrders:
		sqlText = `SELECT COUNT(*) FROM orders`
	case TradeFills:
		sqlText = `SELECT COUNT(*) FROM fills`
	default:
		return 0, errors.New("unknown trade table")
	}
	var count int64
	err := db.sql.QueryRowContext(ctx, sqlText).Scan(&count)
	return count, err
}
