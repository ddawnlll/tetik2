package learning

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"tetik/internal/ledger"
)

// Append-only Go-only tables for the candidate journal, blind-then-unblinded
// reviewer pipeline, error taxonomy, and offline hypothesis queue (Section 4).
// The shared ledger schema stays at 0005.
const reviewPipelineSchema = `
CREATE TABLE IF NOT EXISTS go_candidate_journal (
    id                  INTEGER PRIMARY KEY,
    candidate_id        TEXT NOT NULL UNIQUE,
    symbol              TEXT NOT NULL,
    setup               TEXT NOT NULL,
    direction           TEXT NOT NULL CHECK (direction IN ('long', 'short')),
    decision            TEXT NOT NULL CHECK (decision IN ('approved', 'rejected', 'unfilled', 'wait')),
    entry_ticks         INTEGER NOT NULL,
    stop_ticks          INTEGER NOT NULL,
    target_ticks        INTEGER NOT NULL,
    invalidation        TEXT NOT NULL,
    expires_at_ms       INTEGER NOT NULL,
    est_cost_micro_usdt INTEGER NOT NULL,
    allowed_exits       TEXT NOT NULL,
    decision_at_ms      INTEGER NOT NULL,
    wake_id             INTEGER NOT NULL DEFAULT 0
);
CREATE TRIGGER IF NOT EXISTS go_candidate_journal_no_update BEFORE UPDATE ON go_candidate_journal
BEGIN SELECT RAISE(ABORT, 'candidate journal is append-only'); END;
CREATE TRIGGER IF NOT EXISTS go_candidate_journal_no_delete BEFORE DELETE ON go_candidate_journal
BEGIN SELECT RAISE(ABORT, 'candidate journal is append-only'); END;

CREATE TABLE IF NOT EXISTS go_candidate_shadow_outcome (
    id             INTEGER PRIMARY KEY,
    candidate_id   TEXT NOT NULL UNIQUE,
    filled         INTEGER NOT NULL CHECK (filled IN (0, 1)),
    net_micro_usdt INTEGER NOT NULL,
    net_r_ppm      INTEGER NOT NULL,
    exit_reason    TEXT NOT NULL,
    resolved_at_ms INTEGER NOT NULL
);
CREATE TRIGGER IF NOT EXISTS go_candidate_shadow_outcome_no_update BEFORE UPDATE ON go_candidate_shadow_outcome
BEGIN SELECT RAISE(ABORT, 'candidate shadow outcomes are append-only'); END;
CREATE TRIGGER IF NOT EXISTS go_candidate_shadow_outcome_no_delete BEFORE DELETE ON go_candidate_shadow_outcome
BEGIN SELECT RAISE(ABORT, 'candidate shadow outcomes are append-only'); END;

CREATE TABLE IF NOT EXISTS go_review_blind (
    id                 INTEGER PRIMARY KEY,
    candidate_id       TEXT NOT NULL,
    episode_id         INTEGER NOT NULL DEFAULT 0,
    reviewer_model     TEXT NOT NULL,
    process_score_ppm  INTEGER NOT NULL CHECK (process_score_ppm >= 0 AND process_score_ppm <= 1000000),
    data_quality_ok    INTEGER NOT NULL CHECK (data_quality_ok IN (0, 1)),
    data_quality_notes TEXT NOT NULL,
    process_notes      TEXT NOT NULL,
    outcome_hidden     INTEGER NOT NULL CHECK (outcome_hidden = 1),
    reviewed_at_ms     INTEGER NOT NULL
);
CREATE TRIGGER IF NOT EXISTS go_review_blind_no_update BEFORE UPDATE ON go_review_blind
BEGIN SELECT RAISE(ABORT, 'blind reviews are append-only'); END;
CREATE TRIGGER IF NOT EXISTS go_review_blind_no_delete BEFORE DELETE ON go_review_blind
BEGIN SELECT RAISE(ABORT, 'blind reviews are append-only'); END;

CREATE TABLE IF NOT EXISTS go_review_unblinded (
    id                      INTEGER PRIMARY KEY,
    blind_review_id         INTEGER NOT NULL,
    candidate_id            TEXT NOT NULL,
    episode_id              INTEGER NOT NULL DEFAULT 0,
    error_category          TEXT NOT NULL CHECK (error_category IN ('setup', 'forecast', 'latency', 'fill', 'exit', 'normal_variance')),
    realized_net_r_ppm      INTEGER NOT NULL,
    realized_net_micro_usdt INTEGER NOT NULL,
    analysis_notes          TEXT NOT NULL,
    reviewed_at_ms          INTEGER NOT NULL
);
CREATE TRIGGER IF NOT EXISTS go_review_unblinded_no_update BEFORE UPDATE ON go_review_unblinded
BEGIN SELECT RAISE(ABORT, 'unblinded reviews are append-only'); END;
CREATE TRIGGER IF NOT EXISTS go_review_unblinded_no_delete BEFORE DELETE ON go_review_unblinded
BEGIN SELECT RAISE(ABORT, 'unblinded reviews are append-only'); END;

CREATE TABLE IF NOT EXISTS go_review_causes (
    review_id INTEGER PRIMARY KEY REFERENCES go_review_unblinded(id),
    cause_tags TEXT NOT NULL
);
CREATE TRIGGER IF NOT EXISTS go_review_causes_no_update BEFORE UPDATE ON go_review_causes
BEGIN SELECT RAISE(ABORT, 'review causes are append-only'); END;
CREATE TRIGGER IF NOT EXISTS go_review_causes_no_delete BEFORE DELETE ON go_review_causes
BEGIN SELECT RAISE(ABORT, 'review causes are append-only'); END;

CREATE TABLE IF NOT EXISTS go_hypothesis_queue (
    id                      INTEGER PRIMARY KEY,
    unblinded_review_id     INTEGER NOT NULL DEFAULT 0,
    statement               TEXT NOT NULL,
    counter_example         TEXT NOT NULL,
    scope                   TEXT NOT NULL,
    metric                  TEXT NOT NULL,
    falsification_condition TEXT NOT NULL,
    universe                TEXT NOT NULL,
    direction               TEXT NOT NULL,
    data_source             TEXT NOT NULL,
    strategy_version        TEXT NOT NULL,
    status                  TEXT NOT NULL CHECK (status = 'queued'),
    created_at_ms           INTEGER NOT NULL
);
CREATE TRIGGER IF NOT EXISTS go_hypothesis_queue_no_update BEFORE UPDATE ON go_hypothesis_queue
BEGIN SELECT RAISE(ABORT, 'hypothesis queue is append-only'); END;
CREATE TRIGGER IF NOT EXISTS go_hypothesis_queue_no_delete BEFORE DELETE ON go_hypothesis_queue
BEGIN SELECT RAISE(ABORT, 'hypothesis queue is append-only'); END;`

// ErrorCategory is the fixed six-category unblinded error taxonomy (Section 4).
type ErrorCategory string

const (
	ErrorSetup          ErrorCategory = "setup"
	ErrorForecast       ErrorCategory = "forecast"
	ErrorLatency        ErrorCategory = "latency"
	ErrorFill           ErrorCategory = "fill"
	ErrorExit           ErrorCategory = "exit"
	ErrorNormalVariance ErrorCategory = "normal_variance"
)

func validErrorCategory(c ErrorCategory) bool {
	switch c {
	case ErrorSetup, ErrorForecast, ErrorLatency, ErrorFill, ErrorExit, ErrorNormalVariance:
		return true
	default:
		return false
	}
}

// CandidateJournalEntry records an approved, rejected, unfilled, or wait
// opportunity with immutable identity, levels, invalidation, expiry, and costs.
type CandidateJournalEntry struct {
	ID               int64                   `json:"id,omitempty"`
	CandidateID      string                  `json:"candidate_id"`
	Symbol           string                  `json:"symbol"`
	Setup            string                  `json:"setup"`
	Direction        string                  `json:"direction"` // "long" or "short"
	Decision         string                  `json:"decision"`  // "approved", "rejected", "unfilled", "wait"
	EntryTicks       int64                   `json:"entry_ticks"`
	StopTicks        int64                   `json:"stop_ticks"`
	TargetTicks      int64                   `json:"target_ticks"`
	Invalidation     string                  `json:"invalidation"`
	ExpiresAtMS      int64                   `json:"expires_at_ms"`
	EstCostMicroUSDT int64                   `json:"est_cost_micro_usdt"`
	AllowedExits     string                  `json:"allowed_exits"`
	DecisionAtMS     int64                   `json:"decision_at_ms"`
	WakeID           uint64                  `json:"wake_id,omitempty"`
	ShadowOutcome    *CandidateShadowOutcome `json:"shadow_outcome,omitempty"`
}

// CandidateShadowOutcome records the counterfactual or realized outcome for a
// journaled candidate without mutating the original journal row.
type CandidateShadowOutcome struct {
	CandidateID  string `json:"candidate_id"`
	Filled       bool   `json:"filled"`
	NetMicroUSDT int64  `json:"net_micro_usdt"`
	NetRPPM      int64  `json:"net_r_ppm"`
	ExitReason   string `json:"exit_reason"`
	ResolvedAtMS int64  `json:"resolved_at_ms"`
}

// BlindReview stores Stage 1 process and data-quality evaluation performed with
// the trade outcome hidden (OutcomeHidden MUST be true).
type BlindReview struct {
	ID               int64  `json:"id,omitempty"`
	CandidateID      string `json:"candidate_id"`
	EpisodeID        int64  `json:"episode_id,omitempty"`
	ReviewerModel    string `json:"reviewer_model"`
	ProcessScorePPM  int64  `json:"process_score_ppm"` // 0..1_000_000
	DataQualityOK    bool   `json:"data_quality_ok"`
	DataQualityNotes string `json:"data_quality_notes"`
	ProcessNotes     string `json:"process_notes"`
	OutcomeHidden    bool   `json:"outcome_hidden"`
	ReviewedAtMS     int64  `json:"reviewed_at_ms"`
}

// UnblindedReview stores Stage 2 post-outcome error classification linked to a
// prior BlindReview row.
type UnblindedReview struct {
	CauseTags            []string      `json:"cause_tags"`
	ID                   int64         `json:"id,omitempty"`
	BlindReviewID        int64         `json:"blind_review_id"`
	CandidateID          string        `json:"candidate_id"`
	EpisodeID            int64         `json:"episode_id,omitempty"`
	ErrorCategory        ErrorCategory `json:"error_category"`
	RealizedNetRPPM      int64         `json:"realized_net_r_ppm"`
	RealizedNetMicroUSDT int64         `json:"realized_net_micro_usdt"`
	AnalysisNotes        string        `json:"analysis_notes"`
	ReviewedAtMS         int64         `json:"reviewed_at_ms"`
}

// HypothesisItem is a falsifiable offline research hypothesis produced by the
// reviewer. It NEVER modifies live rules or confirmed lessons directly.
type HypothesisItem struct {
	ID                     int64  `json:"id,omitempty"`
	UnblindedReviewID      int64  `json:"unblinded_review_id,omitempty"`
	Statement              string `json:"statement"`
	CounterExample         string `json:"counter_example"`
	Scope                  string `json:"scope"`
	Metric                 string `json:"metric"`
	FalsificationCondition string `json:"falsification_condition"`
	Universe               string `json:"universe"`
	Direction              string `json:"direction"`
	DataSource             string `json:"data_source"`
	StrategyVersion        string `json:"strategy_version"`
	Status                 string `json:"status,omitempty"` // always "queued"
	CreatedAtMS            int64  `json:"created_at_ms"`
}

// EnsureReviewPipelineSchema initializes the append-only candidate journal,
// blind/unblinded review, and hypothesis queue tables.
func EnsureReviewPipelineSchema(ctx context.Context, db *ledger.DB) error {
	if db == nil {
		return errors.New("nil ledger db")
	}
	_, err := db.SQL().ExecContext(ctx, reviewPipelineSchema)
	return err
}

// RecordCandidate appends one immutable candidate opportunity (approved,
// rejected, unfilled, or wait) to go_candidate_journal.
func RecordCandidate(ctx context.Context, db *ledger.DB, e CandidateJournalEntry) (int64, error) {
	if err := EnsureReviewPipelineSchema(ctx, db); err != nil {
		return 0, err
	}
	if strings.TrimSpace(e.CandidateID) == "" || strings.TrimSpace(e.Symbol) == "" || strings.TrimSpace(e.Setup) == "" ||
		strings.TrimSpace(e.Invalidation) == "" || strings.TrimSpace(e.AllowedExits) == "" {
		return 0, errors.New("candidate journal entry missing required fields")
	}
	if e.Direction != "long" && e.Direction != "short" {
		return 0, errors.New("invalid candidate direction")
	}
	switch e.Decision {
	case "approved", "rejected", "unfilled", "wait":
	default:
		return 0, errors.New("invalid candidate decision")
	}
	if e.EntryTicks <= 0 || e.StopTicks <= 0 || e.TargetTicks < 0 || e.EstCostMicroUSDT < 0 || e.ExpiresAtMS <= 0 || e.DecisionAtMS <= 0 {
		return 0, errors.New("invalid candidate levels or timestamps")
	}
	if e.ExpiresAtMS <= e.DecisionAtMS {
		return 0, errors.New("candidate expires_at_ms must be after decision_at_ms")
	}
	if e.Direction == "long" && (e.StopTicks >= e.EntryTicks || e.TargetTicks > 0 && e.TargetTicks <= e.EntryTicks) {
		return 0, errors.New("invalid long stop/target geometry")
	}
	if e.Direction == "short" && (e.StopTicks <= e.EntryTicks || e.TargetTicks > 0 && e.TargetTicks >= e.EntryTicks) {
		return 0, errors.New("invalid short stop/target geometry")
	}
	res, err := db.SQL().ExecContext(ctx, `
		INSERT INTO go_candidate_journal
		(candidate_id,symbol,setup,direction,decision,entry_ticks,stop_ticks,target_ticks,
		 invalidation,expires_at_ms,est_cost_micro_usdt,allowed_exits,decision_at_ms,wake_id)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.CandidateID, e.Symbol, e.Setup, e.Direction, e.Decision,
		e.EntryTicks, e.StopTicks, e.TargetTicks,
		e.Invalidation, e.ExpiresAtMS, e.EstCostMicroUSDT, e.AllowedExits,
		e.DecisionAtMS, e.WakeID,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// RecordCandidateShadowOutcome appends the resolved shadow outcome for an
// existing journaled candidate.
func RecordCandidateShadowOutcome(ctx context.Context, db *ledger.DB, o CandidateShadowOutcome) (int64, error) {
	if err := EnsureReviewPipelineSchema(ctx, db); err != nil {
		return 0, err
	}
	if strings.TrimSpace(o.CandidateID) == "" || strings.TrimSpace(o.ExitReason) == "" || o.ResolvedAtMS <= 0 {
		return 0, errors.New("shadow outcome missing required fields")
	}
	var decisionAtMS int64
	if err := db.SQL().QueryRowContext(ctx, `SELECT decision_at_ms FROM go_candidate_journal WHERE candidate_id=?`, o.CandidateID).Scan(&decisionAtMS); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, errors.New("unknown candidate_id for shadow outcome")
		}
		return 0, err
	}
	if o.ResolvedAtMS < decisionAtMS {
		return 0, errors.New("shadow outcome cannot precede candidate decision timestamp")
	}
	filledInt := 0
	if o.Filled {
		filledInt = 1
	}
	res, err := db.SQL().ExecContext(ctx, `
		INSERT INTO go_candidate_shadow_outcome
		(candidate_id,filled,net_micro_usdt,net_r_ppm,exit_reason,resolved_at_ms)
		VALUES (?,?,?,?,?,?)`,
		o.CandidateID, filledInt, o.NetMicroUSDT, o.NetRPPM, o.ExitReason, o.ResolvedAtMS,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListCandidates returns journaled candidates (optionally filtered by decision)
// joined with any recorded shadow outcome.
func ListCandidates(ctx context.Context, db *ledger.DB, decisionFilter string, limit int) ([]CandidateJournalEntry, error) {
	if limit < 1 || limit > 1000 {
		return nil, errors.New("invalid candidate list limit")
	}
	if err := EnsureReviewPipelineSchema(ctx, db); err != nil {
		return nil, err
	}
	rows, err := db.SQL().QueryContext(ctx, `
		SELECT j.id,j.candidate_id,j.symbol,j.setup,j.direction,j.decision,
		       j.entry_ticks,j.stop_ticks,j.target_ticks,j.invalidation,
		       j.expires_at_ms,j.est_cost_micro_usdt,j.allowed_exits,j.decision_at_ms,j.wake_id,
		       s.filled,s.net_micro_usdt,s.net_r_ppm,s.exit_reason,s.resolved_at_ms
		FROM go_candidate_journal j
		LEFT JOIN go_candidate_shadow_outcome s ON s.candidate_id = j.candidate_id
		WHERE (? = '' OR j.decision = ?)
		ORDER BY j.id DESC LIMIT ?`, decisionFilter, decisionFilter, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CandidateJournalEntry, 0)
	for rows.Next() {
		var e CandidateJournalEntry
		var sFilled, sNet, sRPPM, sResolved sql.NullInt64
		var sReason sql.NullString
		if err := rows.Scan(
			&e.ID, &e.CandidateID, &e.Symbol, &e.Setup, &e.Direction, &e.Decision,
			&e.EntryTicks, &e.StopTicks, &e.TargetTicks, &e.Invalidation,
			&e.ExpiresAtMS, &e.EstCostMicroUSDT, &e.AllowedExits, &e.DecisionAtMS, &e.WakeID,
			&sFilled, &sNet, &sRPPM, &sReason, &sResolved,
		); err != nil {
			return nil, err
		}
		if sResolved.Valid {
			e.ShadowOutcome = &CandidateShadowOutcome{
				CandidateID:  e.CandidateID,
				Filled:       sFilled.Int64 != 0,
				NetMicroUSDT: sNet.Int64,
				NetRPPM:      sRPPM.Int64,
				ExitReason:   sReason.String,
				ResolvedAtMS: sResolved.Int64,
			}
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// RecordBlindReview appends a Stage 1 process & data-quality review with the
// outcome strictly hidden.
func RecordBlindReview(ctx context.Context, db *ledger.DB, r BlindReview) (int64, error) {
	if err := EnsureReviewPipelineSchema(ctx, db); err != nil {
		return 0, err
	}
	if !r.OutcomeHidden {
		return 0, errors.New("blind review requires outcome_hidden=true")
	}
	if strings.TrimSpace(r.CandidateID) == "" || strings.TrimSpace(r.ReviewerModel) == "" ||
		strings.TrimSpace(r.ProcessNotes) == "" || r.ReviewedAtMS <= 0 {
		return 0, errors.New("blind review missing required fields")
	}
	if r.ProcessScorePPM < 0 || r.ProcessScorePPM > 1_000_000 {
		return 0, errors.New("process_score_ppm out of [0, 1000000]")
	}
	dq := 0
	if r.DataQualityOK {
		dq = 1
	}
	res, err := db.SQL().ExecContext(ctx, `
		INSERT INTO go_review_blind
		(candidate_id,episode_id,reviewer_model,process_score_ppm,data_quality_ok,data_quality_notes,process_notes,outcome_hidden,reviewed_at_ms)
		VALUES (?,?,?,?,?,?,?,1,?)`,
		r.CandidateID, r.EpisodeID, r.ReviewerModel, r.ProcessScorePPM, dq, r.DataQualityNotes, r.ProcessNotes, r.ReviewedAtMS,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// Review causes are retrospective labels only (legacy ADR 0008). They
// never become entry gates, confirmed lessons or inputs to the risk engine.
func reviewCauses(tags []string) (string, error) {
	if len(tags) == 0 {
		return "", errors.New("review requires a cause tag")
	}
	seen := map[string]bool{}
	for _, tag := range tags {
		switch tag {
		case "entry_timing", "chased_entry", "stop_too_tight", "stop_too_wide", "against_htf_bias",
			"premium_discount_violation", "no_sweep", "no_displacement", "early_exit", "late_exit",
			"oversized", "overtrading", "fee_drag", "news_shock", "execution_slippage":
		default:
			return "", errors.New("unknown review cause")
		}
		if seen[tag] {
			return "", errors.New("duplicate review cause")
		}
		seen[tag] = true
	}
	raw, err := json.Marshal(tags)
	return string(raw), err
}

// RecordUnblindedReview appends a Stage 2 error taxonomy record, enforcing that
// a matching blind review for the same candidate already exists and preceded it.
func RecordUnblindedReview(ctx context.Context, db *ledger.DB, r UnblindedReview) (int64, error) {
	if err := EnsureReviewPipelineSchema(ctx, db); err != nil {
		return 0, err
	}
	if r.BlindReviewID <= 0 || strings.TrimSpace(r.CandidateID) == "" || strings.TrimSpace(r.AnalysisNotes) == "" || r.ReviewedAtMS <= 0 {
		return 0, errors.New("unblinded review missing required fields")
	}
	if !validErrorCategory(r.ErrorCategory) {
		return 0, errors.New("invalid error_category")
	}
	var blindCand string
	var blindAt int64
	if err := db.SQL().QueryRowContext(ctx, `SELECT candidate_id, reviewed_at_ms FROM go_review_blind WHERE id=?`, r.BlindReviewID).Scan(&blindCand, &blindAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, errors.New("matching blind review required before unblinded review")
		}
		return 0, err
	}
	if blindCand != r.CandidateID {
		return 0, errors.New("blind review candidate_id mismatch")
	}
	if r.ReviewedAtMS < blindAt {
		return 0, errors.New("unblinded review cannot precede blind review timestamp")
	}
	causes, err := reviewCauses(r.CauseTags)
	if err != nil {
		return 0, err
	}
	tx, err := db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `
		INSERT INTO go_review_unblinded
		(blind_review_id,candidate_id,episode_id,error_category,realized_net_r_ppm,realized_net_micro_usdt,analysis_notes,reviewed_at_ms)
		VALUES (?,?,?,?,?,?,?,?)`,
		r.BlindReviewID, r.CandidateID, r.EpisodeID, string(r.ErrorCategory), r.RealizedNetRPPM, r.RealizedNetMicroUSDT, r.AnalysisNotes, r.ReviewedAtMS,
	)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO go_review_causes(review_id,cause_tags) VALUES(?,?)`, id, causes); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

// EnqueueHypothesis appends a falsifiable hypothesis to the offline experiment
// queue. It requires counter_example, scope, metric, falsification_condition,
// universe, direction, data_source, and strategy_version, and NEVER modifies
// live rules or confirmed lessons.
func EnqueueHypothesis(ctx context.Context, db *ledger.DB, h HypothesisItem) (int64, error) {
	if err := EnsureReviewPipelineSchema(ctx, db); err != nil {
		return 0, err
	}
	for _, field := range []string{
		h.Statement, h.CounterExample, h.Scope, h.Metric,
		h.FalsificationCondition, h.Universe, h.Direction, h.DataSource, h.StrategyVersion,
	} {
		if strings.TrimSpace(field) == "" {
			return 0, errors.New("hypothesis missing required falsifiability or scope metadata")
		}
	}
	if h.CreatedAtMS <= 0 {
		return 0, errors.New("hypothesis created_at_ms required")
	}
	if h.UnblindedReviewID > 0 {
		var exists bool
		if err := db.SQL().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM go_review_unblinded WHERE id=?)`, h.UnblindedReviewID).Scan(&exists); err != nil {
			return 0, err
		}
		if !exists {
			return 0, errors.New("unknown unblinded_review_id")
		}
	}
	res, err := db.SQL().ExecContext(ctx, `
		INSERT INTO go_hypothesis_queue
		(unblinded_review_id,statement,counter_example,scope,metric,falsification_condition,universe,direction,data_source,strategy_version,status,created_at_ms)
		VALUES (?,?,?,?,?,?,?,?,?,?,'queued',?)`,
		h.UnblindedReviewID, h.Statement, h.CounterExample, h.Scope, h.Metric,
		h.FalsificationCondition, h.Universe, h.Direction, h.DataSource, h.StrategyVersion, h.CreatedAtMS,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListHypotheses returns queued hypotheses for offline experiment evaluation.
func ListHypotheses(ctx context.Context, db *ledger.DB, limit int) ([]HypothesisItem, error) {
	if limit < 1 || limit > 1000 {
		return nil, errors.New("invalid hypothesis list limit")
	}
	if err := EnsureReviewPipelineSchema(ctx, db); err != nil {
		return nil, err
	}
	rows, err := db.SQL().QueryContext(ctx, `
		SELECT id,unblinded_review_id,statement,counter_example,scope,metric,
		       falsification_condition,universe,direction,data_source,strategy_version,status,created_at_ms
		FROM go_hypothesis_queue ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]HypothesisItem, 0)
	for rows.Next() {
		var h HypothesisItem
		if err := rows.Scan(
			&h.ID, &h.UnblindedReviewID, &h.Statement, &h.CounterExample, &h.Scope, &h.Metric,
			&h.FalsificationCondition, &h.Universe, &h.Direction, &h.DataSource, &h.StrategyVersion, &h.Status, &h.CreatedAtMS,
		); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
