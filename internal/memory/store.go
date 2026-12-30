// Package memory provides persistent, SQLite-backed episodic memory,
// accumulated research knowledge, AI Trader reflections, evolving playbook
// notes, and a strategy hypothesis queue — all strictly causal (asOfMS-scoped)
// so historical replays never leak future outcomes into past decisions.
package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS paper_checkpoint_v1 (
    singleton INTEGER PRIMARY KEY CHECK(singleton=1),
    as_of_ms INTEGER NOT NULL,
    state BLOB NOT NULL,
    digest BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS paper_steps_v1 (
    as_of_ms INTEGER PRIMARY KEY,
    report BLOB NOT NULL
);

CREATE TABLE IF NOT EXISTS paper_receipts_v1 (
    as_of_ms INTEGER PRIMARY KEY,
    previous_ms INTEGER NOT NULL CHECK(previous_ms >= 0 AND previous_ms < as_of_ms),
    report_digest BLOB NOT NULL CHECK(length(report_digest)=32),
    state_digest BLOB NOT NULL CHECK(length(state_digest)=32)
);
CREATE TRIGGER IF NOT EXISTS paper_steps_no_update BEFORE UPDATE ON paper_steps_v1
BEGIN SELECT RAISE(ABORT,'immutable paper step'); END;
CREATE TRIGGER IF NOT EXISTS paper_steps_no_delete BEFORE DELETE ON paper_steps_v1
BEGIN SELECT RAISE(ABORT,'immutable paper step'); END;
CREATE TRIGGER IF NOT EXISTS paper_steps_no_replace BEFORE INSERT ON paper_steps_v1
WHEN EXISTS(SELECT 1 FROM paper_steps_v1 WHERE as_of_ms=NEW.as_of_ms)
BEGIN SELECT RAISE(ABORT,'duplicate paper step'); END;
CREATE TRIGGER IF NOT EXISTS paper_receipts_no_update BEFORE UPDATE ON paper_receipts_v1
BEGIN SELECT RAISE(ABORT,'immutable paper receipt'); END;
CREATE TRIGGER IF NOT EXISTS paper_receipts_no_delete BEFORE DELETE ON paper_receipts_v1
BEGIN SELECT RAISE(ABORT,'immutable paper receipt'); END;
CREATE TRIGGER IF NOT EXISTS paper_receipts_no_replace BEFORE INSERT ON paper_receipts_v1
WHEN EXISTS(SELECT 1 FROM paper_receipts_v1 WHERE as_of_ms=NEW.as_of_ms)
BEGIN SELECT RAISE(ABORT,'duplicate paper receipt'); END;

CREATE TABLE IF NOT EXISTS knowledge_entries (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    key         TEXT NOT NULL UNIQUE,
    phase       TEXT NOT NULL,
    category    TEXT NOT NULL, -- 'verified_edge', 'risk_rule', 'capital_physics', 'falsified', 'benchmark'
    title       TEXT NOT NULL,
    summary     TEXT NOT NULL,
    tags        TEXT NOT NULL,
    evidence    TEXT NOT NULL,
    created_ms  INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS trade_episodes (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    trader_id        TEXT NOT NULL,
    decision_ms      INTEGER NOT NULL,
    resolved_ms      INTEGER NOT NULL DEFAULT 0,
    regime           TEXT NOT NULL,
    equity_before    REAL NOT NULL,
    equity_after     REAL NOT NULL DEFAULT 0,
    pnl_usd          REAL NOT NULL DEFAULT 0,
    ret_pct          REAL NOT NULL DEFAULT 0,
    experts_json     TEXT NOT NULL,
    cash_pct         REAL NOT NULL,
    direct_json      TEXT NOT NULL,
    thesis           TEXT NOT NULL,
    risk_plan        TEXT NOT NULL,
    attribution_json TEXT NOT NULL DEFAULT '{}',
    outcome_status   TEXT NOT NULL DEFAULT 'open', -- 'open', 'win', 'loss', 'flat'
    lesson_learned   TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS reflections (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    trader_id      TEXT NOT NULL,
    created_ms     INTEGER NOT NULL,
    regime         TEXT NOT NULL,
    category       TEXT NOT NULL, -- 'win_pattern', 'mistake', 'regime_shift', 'risk_lesson', 'general'
    experts_tags   TEXT NOT NULL,
    content        TEXT NOT NULL,
    adjustment     TEXT NOT NULL
);
CREATE TRIGGER IF NOT EXISTS reflections_no_delete BEFORE DELETE ON reflections
BEGIN SELECT RAISE(ABORT, 'reflections are append-only'); END;

CREATE TABLE IF NOT EXISTS playbook_notes (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    trader_id      TEXT NOT NULL,
    note_key       TEXT NOT NULL,
    regime         TEXT NOT NULL,
    rule_text      TEXT NOT NULL,
    confidence     REAL NOT NULL,
    support        INTEGER NOT NULL DEFAULT 1,
    contradict     INTEGER NOT NULL DEFAULT 0,
    updated_ms     INTEGER NOT NULL,
    UNIQUE(trader_id, note_key)
);

CREATE TABLE IF NOT EXISTS strategy_hypotheses (
    id                      INTEGER PRIMARY KEY AUTOINCREMENT,
    trader_id               TEXT NOT NULL,
    created_ms              INTEGER NOT NULL,
    statement               TEXT NOT NULL,
    logic_summary           TEXT NOT NULL,
    expected_regime         TEXT NOT NULL,
    falsification_condition TEXT NOT NULL,
    status                  TEXT NOT NULL DEFAULT 'queued', -- 'queued','testing','promoted','falsified'
    notes                   TEXT NOT NULL DEFAULT ''
);
CREATE TRIGGER IF NOT EXISTS strategy_hypotheses_no_delete BEFORE DELETE ON strategy_hypotheses
BEGIN SELECT RAISE(ABORT, 'strategy hypotheses are append-only'); END;
`

// KnowledgeEntry represents one durable finding from Tetik2 research history.
type KnowledgeEntry struct {
	Key       string `json:"key"`
	Phase     string `json:"phase"`
	Category  string `json:"category"`
	Title     string `json:"title"`
	Summary   string `json:"summary"`
	Tags      string `json:"tags"`
	Evidence  string `json:"evidence"`
	CreatedMS int64  `json:"created_ms"`
}

// Episode records one stateful AI Trader portfolio decision and its eventual outcome.
type Episode struct {
	ID            int64              `json:"id"`
	TraderID      string             `json:"trader_id"`
	DecisionMS    int64              `json:"decision_ms"`
	ResolvedMS    int64              `json:"resolved_ms"`
	Regime        string             `json:"regime"`
	EquityBefore  float64            `json:"equity_before"`
	EquityAfter   float64            `json:"equity_after"`
	PnLUSD        float64            `json:"pnl_usd"`
	RetPct        float64            `json:"ret_pct"`
	Experts       map[string]float64 `json:"experts"`
	CashPct       float64            `json:"cash_pct"`
	DirectTilts   map[string]float64 `json:"direct_tilts"`
	Thesis        string             `json:"thesis"`
	RiskPlan      string             `json:"risk_plan"`
	OutcomeStatus string             `json:"outcome_status"`
	LessonLearned string             `json:"lesson_learned"`
}

// Reflection is a self-critique or insight written by the AI Trader.
type Reflection struct {
	ID          int64  `json:"id"`
	TraderID    string `json:"trader_id"`
	CreatedMS   int64  `json:"created_ms"`
	Regime      string `json:"regime"`
	Category    string `json:"category"`
	ExpertsTags string `json:"experts_tags"`
	Content     string `json:"content"`
	Adjustment  string `json:"adjustment"`
}

// PlaybookNote is an evolving advisory heuristic maintained by the AI Trader.
// It NEVER overrides the independent Go capital/risk engine.
type PlaybookNote struct {
	NoteKey    string  `json:"note_key"`
	Regime     string  `json:"regime"`
	RuleText   string  `json:"rule_text"`
	Confidence float64 `json:"confidence"`
	Support    int     `json:"support"`
	Contradict int     `json:"contradict"`
	UpdatedMS  int64   `json:"updated_ms"`
}

// Hypothesis is a falsifiable new strategy/expert idea proposed by the AI Trader.
type Hypothesis struct {
	ID                     int64  `json:"id"`
	TraderID               string `json:"trader_id"`
	CreatedMS              int64  `json:"created_ms"`
	Statement              string `json:"statement"`
	LogicSummary           string `json:"logic_summary"`
	ExpectedRegime         string `json:"expected_regime"`
	FalsificationCondition string `json:"falsification_condition"`
	Status                 string `json:"status"`
	Notes                  string `json:"notes"`
}

// Store wraps the durable SQLite database backing Tetik2's AI Trader memory.
type Store struct {
	conn *sql.DB
	db   interface {
		ExecContext(context.Context, string, ...any) (sql.Result, error)
		QueryContext(context.Context, string, ...any) (*sql.Rows, error)
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}
	path string
}

// Open opens (or creates) the persistent AI memory SQLite store and seeds the
// verified Phase 1–3 research knowledge base idempotently.
func Open(ctx context.Context, path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("memory store path required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA busy_timeout=5000;`); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.ExecContext(ctx, schemaSQL); err != nil {
		_ = db.Close()
		return nil, err
	}
	s := &Store{conn: db, db: db, path: path}
	if err := s.seedDefaultKnowledge(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the underlying SQLite connection cleanly.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.conn.Close()
}

// ResearchAvailableMS is the commit time of the Phase 1-3 seed and
// handoff in ec84369 and d962622. Do not backdate these observations.
const ResearchAvailableMS int64 = 1798565613000

// SearchKnowledge returns matching entries from Tetik2's durable Phase 1–3
// research memory (both proven edges and falsified traps!).
func (s *Store) SearchKnowledge(ctx context.Context, query string, category string, limit int) ([]KnowledgeEntry, error) {
	return s.SearchKnowledgeAt(ctx, query, category, limit, 1<<63-1)
}

func (s *Store) SearchKnowledgeAt(ctx context.Context, query string, category string, limit int, asOfMS int64) ([]KnowledgeEntry, error) {
	if limit <= 0 || limit > 30 {
		limit = 10
	}
	q := "%" + strings.ToLower(strings.TrimSpace(query)) + "%"
	rows, err := s.db.QueryContext(ctx, `
		SELECT key,phase,category,title,summary,tags,evidence,created_ms
		FROM knowledge_entries
		WHERE created_ms<=? AND (created_ms>0 OR ?>=?) AND (? = '' OR category = ?)
		  AND (? = '%%' OR lower(title) LIKE ? OR lower(summary) LIKE ? OR lower(tags) LIKE ? OR lower(evidence) LIKE ?)
		ORDER BY id ASC LIMIT ?`,
		asOfMS, asOfMS, ResearchAvailableMS, category, category, q, q, q, q, q, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []KnowledgeEntry
	for rows.Next() {
		var e KnowledgeEntry
		if err := rows.Scan(&e.Key, &e.Phase, &e.Category, &e.Title, &e.Summary, &e.Tags, &e.Evidence, &e.CreatedMS); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// RecordEpisode stores a newly opened AI Trader decision episode.
func (s *Store) RecordEpisode(ctx context.Context, ep Episode) (int64, error) {
	expJSON, err := json.Marshal(ep.Experts)
	if err != nil {
		return 0, err
	}
	dirJSON, err := json.Marshal(ep.DirectTilts)
	if err != nil {
		return 0, err
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO trade_episodes
		(trader_id,decision_ms,regime,equity_before,experts_json,cash_pct,direct_json,thesis,risk_plan,outcome_status)
		VALUES (?,?,?,?,?,?,?,?,?,'open')`,
		ep.TraderID, ep.DecisionMS, ep.Regime, ep.EquityBefore, string(expJSON), ep.CashPct, string(dirJSON), ep.Thesis, ep.RiskPlan,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ResolveEpisode attaches the realized dollar outcome to a previously open episode.
func (s *Store) ResolveEpisode(ctx context.Context, id int64, resolvedMS int64, equityAfter float64, lesson string) error {
	var eqBefore float64
	if err := s.db.QueryRowContext(ctx, `SELECT equity_before FROM trade_episodes WHERE id=? AND resolved_ms=0 AND decision_ms<?`, id, resolvedMS).Scan(&eqBefore); err != nil {
		return err
	}
	pnl := equityAfter - eqBefore
	retPct := 0.0
	if eqBefore > 0 {
		retPct = (pnl / eqBefore) * 100.0
	}
	status := "flat"
	if retPct > 0.05 {
		status = "win"
	} else if retPct < -0.05 {
		status = "loss"
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE trade_episodes
		SET resolved_ms=?, equity_after=?, pnl_usd=?, ret_pct=?, outcome_status=?, lesson_learned=?
		WHERE id=? AND resolved_ms=0 AND outcome_status='open'`,
		resolvedMS, equityAfter, pnl, retPct, status, lesson, id,
	)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("episode was not resolved exactly once")
	}
	return nil
}

// RecallEpisodes returns strictly causal past episodes (resolved <= asOfMS) for traderID.
func (s *Store) RecallEpisodes(ctx context.Context, traderID string, asOfMS int64, regime string, limit int) ([]Episode, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id,trader_id,decision_ms,resolved_ms,regime,equity_before,equity_after,pnl_usd,ret_pct,
		       experts_json,cash_pct,direct_json,thesis,risk_plan,outcome_status,lesson_learned
		FROM trade_episodes
		WHERE trader_id=? AND decision_ms <= ? AND (outcome_status='open' OR resolved_ms <= ?)
		  AND (? = '' OR regime = ?)
		ORDER BY id DESC LIMIT ?`,
		traderID, asOfMS, asOfMS, regime, regime, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Episode
	for rows.Next() {
		var ep Episode
		var expJSON, dirJSON string
		if err := rows.Scan(&ep.ID, &ep.TraderID, &ep.DecisionMS, &ep.ResolvedMS, &ep.Regime,
			&ep.EquityBefore, &ep.EquityAfter, &ep.PnLUSD, &ep.RetPct,
			&expJSON, &ep.CashPct, &dirJSON, &ep.Thesis, &ep.RiskPlan, &ep.OutcomeStatus, &ep.LessonLearned); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(expJSON), &ep.Experts) != nil || json.Unmarshal([]byte(dirJSON), &ep.DirectTilts) != nil {
			return nil, errors.New("corrupt episode allocation")
		}
		out = append(out, ep)
	}
	return out, rows.Err()
}

// AddReflection appends a self-critique/experience record written by the AI Trader.
func (s *Store) AddReflection(ctx context.Context, ref Reflection) (int64, error) {
	if strings.TrimSpace(ref.Content) == "" {
		return 0, errors.New("reflection content required")
	}
	if ref.Category == "" {
		ref.Category = "general"
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO reflections (trader_id,created_ms,regime,category,experts_tags,content,adjustment)
		VALUES (?,?,?,?,?,?,?)`,
		ref.TraderID, ref.CreatedMS, ref.Regime, ref.Category, ref.ExpertsTags, ref.Content, ref.Adjustment,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// RecallReflections returns strictly causal reflections (created_ms <= asOfMS).
func (s *Store) RecallReflections(ctx context.Context, traderID string, asOfMS int64, limit int) ([]Reflection, error) {
	if limit <= 0 || limit > 30 {
		limit = 8
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id,trader_id,created_ms,regime,category,experts_tags,content,adjustment
		FROM reflections WHERE trader_id=? AND created_ms <= ? ORDER BY id DESC LIMIT ?`,
		traderID, asOfMS, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Reflection
	for rows.Next() {
		var r Reflection
		if err := rows.Scan(&r.ID, &r.TraderID, &r.CreatedMS, &r.Regime, &r.Category, &r.ExpertsTags, &r.Content, &r.Adjustment); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpsertPlaybookNote saves or updates an evolving cognitive rule note for the AI Trader.
func (s *Store) UpsertPlaybookNote(ctx context.Context, traderID string, note PlaybookNote) error {
	if strings.TrimSpace(note.NoteKey) == "" || strings.TrimSpace(note.RuleText) == "" {
		return errors.New("note_key and rule_text required")
	}
	if note.Confidence < 0 {
		note.Confidence = 0
	}
	if note.Confidence > 1 {
		note.Confidence = 1
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO playbook_notes (trader_id,note_key,regime,rule_text,confidence,support,contradict,updated_ms)
		VALUES (?,?,?,?,?,?,?,?)
		ON CONFLICT(trader_id,note_key) DO UPDATE SET
		  regime=excluded.regime,
		  rule_text=excluded.rule_text,
		  confidence=excluded.confidence,
		  support=playbook_notes.support + CASE WHEN excluded.support > 0 THEN 1 ELSE 0 END,
		  contradict=playbook_notes.contradict + CASE WHEN excluded.contradict > 0 THEN 1 ELSE 0 END,
		  updated_ms=excluded.updated_ms`,
		traderID, note.NoteKey, note.Regime, note.RuleText, note.Confidence, note.Support, note.Contradict, note.UpdatedMS,
	)
	return err
}

// RecallPlaybook returns strictly causal evolving playbook notes for traderID.
func (s *Store) RecallPlaybook(ctx context.Context, traderID string, asOfMS int64, limit int) ([]PlaybookNote, error) {
	if limit <= 0 || limit > 30 {
		limit = 12
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT note_key,regime,rule_text,confidence,support,contradict,updated_ms
		FROM playbook_notes WHERE trader_id=? AND updated_ms <= ? ORDER BY confidence DESC, updated_ms DESC LIMIT ?`,
		traderID, asOfMS, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PlaybookNote
	for rows.Next() {
		var n PlaybookNote
		if err := rows.Scan(&n.NoteKey, &n.Regime, &n.RuleText, &n.Confidence, &n.Support, &n.Contradict, &n.UpdatedMS); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// ProposeHypothesis appends a new strategy/expert hypothesis discovered by the AI Trader.
func (s *Store) ProposeHypothesis(ctx context.Context, h Hypothesis) (int64, error) {
	if strings.TrimSpace(h.Statement) == "" || strings.TrimSpace(h.FalsificationCondition) == "" {
		return 0, errors.New("statement and falsification_condition required")
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO strategy_hypotheses (trader_id,created_ms,statement,logic_summary,expected_regime,falsification_condition,status,notes)
		VALUES (?,?,?,?,?,?,'queued',?)`,
		h.TraderID, h.CreatedMS, h.Statement, h.LogicSummary, h.ExpectedRegime, h.FalsificationCondition, h.Notes,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListHypotheses returns proposed hypotheses causally created <= asOfMS.
func (s *Store) ListHypotheses(ctx context.Context, traderID string, asOfMS int64, limit int) ([]Hypothesis, error) {
	if limit <= 0 || limit > 30 {
		limit = 10
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id,trader_id,created_ms,statement,logic_summary,expected_regime,falsification_condition,status,notes
		FROM strategy_hypotheses WHERE (?='' OR trader_id=?) AND created_ms <= ? ORDER BY id DESC LIMIT ?`,
		traderID, traderID, asOfMS, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Hypothesis
	for rows.Next() {
		var h Hypothesis
		if err := rows.Scan(&h.ID, &h.TraderID, &h.CreatedMS, &h.Statement, &h.LogicSummary, &h.ExpectedRegime, &h.FalsificationCondition, &h.Status, &h.Notes); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Store) seedDefaultKnowledge(ctx context.Context) error {
	entries := []KnowledgeEntry{
		{
			Key: "kyle_slow_mn_core", Phase: "Phase1-3", Category: "verified_edge",
			Title:    "Slow Multi-Horizon Kyle's Lambda Order Flow (7d/14d/30d, Beta-Neutral)",
			Summary:  "Volume-normalized aggressive taker dollar flow (Spot+Perp) long top accumulation vs short heaviest distribution, BTC-beta neutralized. Survives 20-60bp stress, 12h delay, and untouched 2026 Holdout.",
			Tags:     "kyle,order_flow,beta_neutral,core,verified,holdout",
			Evidence: "Large-cap 53m: +1,057%, Sharpe 2.14, DSR 0.980, 5/5 positive years. $100 OptSlow MetaMoE 53m: $100->$712 (Taker), $832 (BinMk), $1,108 (Hybrid), 0 liq, 0% ruin.",
		},
		{
			Key: "kyle_fast_72h_capital_cliff", Phase: "Phase2-3", Category: "capital_physics",
			Title:    "Fast 72h Kyle Flow Requires >=$400 Capital & Maker Execution",
			Summary:  "72h fast flow excels at >=$400 diversification (30+ legs, especially maker execution), but starting cold at $100 with only 5 positions broke down in 2026 Holdout ($67.22, DD 48%).",
			Tags:     "kyle_fast,72h,capital,micro100,holdout,maker",
			Evidence: "53m compounded: $100->$1,320 (BinMk) / $2,442 (HLMk) once >$400; cold $100 HO26: $65.31-$88.68.",
		},
		{
			Key: "broad_trend_diversifier", Phase: "Phase1-3", Category: "verified_edge",
			Title:    "Broad Top-60 Multi-Horizon Trend Complement",
			Summary:  "Inverse-volatility 72h/168h/336h/720h trend diversifies Kyle Flow across secular trends (caught 2026 -37% BTC bear trend cleanly).",
			Tags:     "trend,diversifier,bear_trend,bull_trend,moe",
			Evidence: "Perp-Only MoE 53m: +468.7%, Sharpe 1.81/2.08, MaxDD 14.6%. HO26 DD 9.8%.",
		},
		{
			Key: "micro100_min_notional", Phase: "Phase3", Category: "capital_physics",
			Title:    "Binance $100 Account MIN_NOTIONAL Physics",
			Summary:  "BTC requires $50 min_notional and ETH/SOL require $20; 216 altcoins allow $5. At $100, exclude BTC/ETH, target ~$11.50+/leg (7-8L + 7-8S), compact <$7 dust legs, and keep liquid leader vs weak alt contrast.",
			Tags:     "micro100,min_notional,btc,eth,packing,compaction",
			Evidence: "Cut rejections from 62-95% down to 16-17% (0% in live public smoke test).",
		},
		{
			Key: "cash_optional_advantage", Phase: "Phase3", Category: "verified_edge",
			Title:    "$100 Small-Account Cash Optionality & Dispersion Gating",
			Summary:  "Unlike large funds, a $100 account can move to 100% USDT cash instantaneously during high_vol_shock or compressed cross-sectional dispersion.",
			Tags:     "cash,dispersion,shock,micro100,advantage",
			Evidence: "CashOpt_DispKyle sat 27-31% in cash; $100->$701 Hybrid 53m, HO26 $131.03 (+2.49%/mo), 0 liq.",
		},
		{
			Key: "llm_cost_drag_trap", Phase: "Phase3", Category: "risk_rule",
			Title:    "Fixed LLM API Dollar Cost Can Bankrupt a $100 Account",
			Summary:  "On $100.00, $5/mo API cost is -60%/yr guaranteed negative alpha and drove the account to $0.00 bankrupt. Event-driven wakes must keep real token spend minimal (cents, not dollars per month).",
			Tags:     "llm,cost,api,bankruptcy,micro100,budget",
			Evidence: "$0/mo->$1,320; $0.50/mo->$1,149; $5/mo->$0.00 bankrupt; $60/mo->$0.00 in <2m.",
		},
		{
			Key: "falsified_short_reversal", Phase: "Phase1", Category: "falsified",
			Title:    "FALSIFIED: 4h-24h Cross-Sectional Residual Reversal & Taker Fade",
			Summary:  "Short-horizon crypto taker flow and residual moves are PERSISTENT, not mean-reverting. Fading 24h losers/winners loses even BEFORE fees.",
			Tags:     "falsified,reversal,fade,range,mistake",
			Evidence: "Gross 0bp Sharpe -0.47 to -1.52; Perp taker fade S18 gross Sharpe -1.08.",
		},
		{
			Key: "falsified_tight_stops", Phase: "Phase3", Category: "falsified",
			Title:    "FALSIFIED: Tight 5-8% Directional Stops on 1h Altcoins",
			Summary:  "1h High/Low altcoin wicks relentlessly chop tight 5-8% stops. Catastrophic 20% squeeze stops paired with portfolio vol-targeting and smooth DD scaling vastly outperform.",
			Tags:     "falsified,stop_loss,wick,micro100",
			Evidence: "Tight stops M2A/B/C: $53-$70 (DD 41-52%) vs 20% squeeze stop: 0 liq, DD 18-22%.",
		},
		{
			Key: "falsified_smallcap_only", Phase: "Phase3", Category: "falsified",
			Title:    "FALSIFIED: Excluding Large-Cap Leaders ($500k-$25M Only)",
			Summary:  "Excluding >$25M liquid leaders destroyed cross-sectional contrast in Kyle Flow. Keep liquid leaders alongside mid-caps.",
			Tags:     "falsified,small_cap,universe,micro100",
			Evidence: "M1A/M1C IS: $74.31 / $78.12 (DD 38-42%).",
		},
		{
			Key: "falsified_post_listing_and_clock", Phase: "Phase2", Category: "falsified",
			Title:    "FALSIFIED: Post-Listing Shorts, Funding Clock Avoidance, DeFiLlama Fee Growth",
			Summary:  "Post-listing shorts suffered squeeze tail risk (-44bp adverse selection), funding-clock trades failed both signs, and DeFiLlama fee growth failed 2026 Holdout.",
			Tags:     "falsified,listing,settlement,defillama,holdout",
			Evidence: "HO26 Sharpe: PL3 -2.30, Settlement -0.96, DeFiLlama FD1 -1.53.",
		},
		{
			Key: "falsified_overgated_snipers", Phase: "Phase3", Category: "falsified",
			Title:    "FALSIFIED: Over-Gated 7-Condition 99%-Cash Snipers",
			Summary:  "Stacking too many filters traps the account in 83-100% cash and starves compounding. Both DeepSeek and Muse falsified their own Stage-1 sniper designs.",
			Tags:     "falsified,overgated,sniper,cash_trap,llm",
			Evidence: "LLM Stage-1 snipers IS: $83.73-$106.43 (Sharpe -0.83 to +0.26).",
		},
		{
			Key: "dvol_vrp_stabilizer", Phase: "Phase2", Category: "verified_edge",
			Title:    "Deribit DVOL VRP Regime Gate Improves Defensive Low-Vol Tilt",
			Summary:  "Shorting high-vol alts unconditionally loses in bull rallies; gating defensive low-vol strictly outside bull trends beats unconditional placebo by +1.1 to +2.8 Sharpe.",
			Tags:     "dvol,vrp,defensive,low_vol,regime",
			Evidence: "HO26 +0.12 vs -1.49 placebo; OOS-1 +1.95 vs -0.88.",
		},
		{
			Key: "risk_non_negotiables", Phase: "Core", Category: "risk_rule",
			Title:    "Independent Go Risk Guard Invariants",
			Summary:  "Hard gross leverage <= 2.4x, max single position <= 30%, 20% intra-bar catastrophic stop, 12% daily breaker, 22% DD halt, 1% MMR liquidation protection, zero martingale, zero live writes.",
			Tags:     "risk,guard,leverage,stop,safety",
			Evidence: "Enforced outside LLM control by Go arena/paper engine.",
		},
	}
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `
		INSERT OR IGNORE INTO knowledge_entries (key,phase,category,title,summary,tags,evidence,created_ms)
		VALUES (?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, e := range entries {
		if _, err := stmt.ExecContext(ctx, e.Key, e.Phase, e.Category, e.Title, e.Summary, e.Tags, e.Evidence, ResearchAvailableMS); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Outcome contains only observed fields. Free-form notes remain behind the
// explicit recall tool and cannot be substituted for performance measurements.
type Outcome struct {
	DecisionMS int64   `json:"decision_ms"`
	ResolvedMS int64   `json:"resolved_ms"`
	ReturnPct  float64 `json:"return_pct"`
	CashPct    float64 `json:"cash_pct"`
	Status     string  `json:"outcome"`
}

func (s *Store) RecentOutcomes(ctx context.Context, trader string, asOf int64, regime string) ([]Outcome, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT decision_ms,resolved_ms,ret_pct,cash_pct,outcome_status
 FROM trade_episodes WHERE trader_id=? AND regime=? AND resolved_ms>0 AND resolved_ms<=?
 ORDER BY resolved_ms DESC,id DESC LIMIT 6`, trader, regime, asOf)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Outcome
	for rows.Next() {
		var o Outcome
		if err := rows.Scan(&o.DecisionMS, &o.ResolvedMS, &o.ReturnPct, &o.CashPct, &o.Status); err != nil {
			return nil, err
		}
		if o.ResolvedMS <= o.DecisionMS || o.CashPct < 0 || o.CashPct > 100 || (o.Status != "win" && o.Status != "flat" && o.Status != "loss") {
			return nil, errors.New("invalid episode outcome")
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// OpenRegime ties the strategy currently in force to its actual decision
// hour, even across restarts, missed bars and event cooldowns.
func (s *Store) OpenRegime(ctx context.Context, trader string, id, decisionMS int64) (string, error) {
	var count int
	var savedID, savedMS int64
	var regime string
	err := s.db.QueryRowContext(ctx, `SELECT count(*),coalesce(max(id),0),coalesce(max(decision_ms),0),coalesce(max(regime),'')
 FROM trade_episodes WHERE trader_id=? AND resolved_ms=0 AND outcome_status='open'`, trader).Scan(&count, &savedID, &savedMS, &regime)
	if err != nil {
		return "", err
	}
	if id == 0 && decisionMS == 0 && count == 0 {
		return "", nil
	}
	if count != 1 || regime == "" || id != savedID || decisionMS != savedMS {
		return "", errors.New("episode and paper checkpoint disagree")
	}
	return regime, nil
}

// VerifyTerminalEpisode distinguishes a final cash exit from a lost episode.
func (s *Store) VerifyTerminalEpisode(ctx context.Context, trader string, lastWake, asOf int64) error {
	if _, err := s.OpenRegime(ctx, trader, 0, 0); err != nil {
		return err
	}
	var total int
	var last, resolved int64
	if err := s.db.QueryRowContext(ctx, `SELECT count(*),coalesce(max(decision_ms),0),coalesce(max(resolved_ms),0)
 FROM trade_episodes WHERE trader_id=?`, trader).Scan(&total, &last, &resolved); err != nil {
		return err
	}
	if total == 0 && lastWake == 0 {
		return nil
	}
	if last != lastWake || resolved <= lastWake || resolved > asOf {
		return errors.New("terminal episode and checkpoint disagree")
	}
	return nil
}
