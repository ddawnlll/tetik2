package learning

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"tetik/internal/ledger"
)

// These are Go-only tables like go_lesson_evidence. The shared ledger schema
// stays at 0005. go_stage_d_import remembers every imported result, also one
// that confirmed nothing, so that no second result can follow it.
const verdictSchema = `
CREATE TABLE IF NOT EXISTS go_lesson_verdict (
    id            INTEGER PRIMARY KEY,
    lesson_id     INTEGER NOT NULL,
    candidate_id  TEXT NOT NULL,
    plan_sha256   TEXT NOT NULL,
    result_sha256 TEXT NOT NULL,
    result        TEXT NOT NULL CHECK (result IN ('confirmed', 'revoked')),
    at_ms         INTEGER NOT NULL
);
CREATE TRIGGER IF NOT EXISTS go_lesson_verdict_no_update BEFORE UPDATE ON go_lesson_verdict
BEGIN SELECT RAISE(ABORT, 'lesson verdicts are append-only'); END;
CREATE TRIGGER IF NOT EXISTS go_lesson_verdict_no_delete BEFORE DELETE ON go_lesson_verdict
BEGIN SELECT RAISE(ABORT, 'lesson verdicts are append-only'); END;
CREATE TABLE IF NOT EXISTS go_stage_d_import (
    plan_sha256   TEXT PRIMARY KEY,
    result_sha256 TEXT NOT NULL,
    at_ms         INTEGER NOT NULL
);
CREATE TRIGGER IF NOT EXISTS go_stage_d_import_no_update BEFORE UPDATE ON go_stage_d_import
BEGIN SELECT RAISE(ABORT, 'imports are append-only'); END;
CREATE TRIGGER IF NOT EXISTS go_stage_d_import_no_delete BEFORE DELETE ON go_stage_d_import
BEGIN SELECT RAISE(ABORT, 'imports are append-only'); END;
CREATE TABLE IF NOT EXISTS go_lesson_meta (
    lesson_id        INTEGER PRIMARY KEY,
    universe         TEXT NOT NULL,
    direction        TEXT NOT NULL,
    data_source      TEXT NOT NULL,
    strategy_version TEXT NOT NULL,
    valid_from_ms    INTEGER NOT NULL,
    valid_until_ms   INTEGER NOT NULL DEFAULT 0
);
CREATE TRIGGER IF NOT EXISTS go_lesson_meta_no_update BEFORE UPDATE ON go_lesson_meta
BEGIN SELECT RAISE(ABORT, 'lesson metadata is append-only'); END;
CREATE TRIGGER IF NOT EXISTS go_lesson_meta_no_delete BEFORE DELETE ON go_lesson_meta
BEGIN SELECT RAISE(ABORT, 'lesson metadata is append-only'); END;`

// Rules of Stage D in docs/lab/004-plan.md, the only approved plan with a
// holdout. The verdicts of a file must follow from its own numbers.
const (
	minHoldoutIn  = 20
	minHoldoutOut = 40
	holdoutQ      = 0.05
	maxResultSize = 1 << 20
)

// Names are fixed, so that a file cannot bring its own words into a prompt.
var (
	candidateForm = regexp.MustCompile(`^(sweep_reversal|target_first_fvg)\|(1h|4h)\|(htf_aligned|regime_range|regime_trend|band_edge|ny_ldn_hours|vol_high|funding_extreme|btc_aligned|rr_ge_2)\|(take|skip)$`)
	hashForm      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	planLine      = regexp.MustCompile(`(?m)^([0-9a-f]{64})  docs/lab/004-plan\.md$`)
)

type stageDResult struct {
	CandidateID string   `json:"candidate_id"`
	NIn         *int     `json:"n_in"`
	NOut        *int     `json:"n_out"`
	MeanIn      *float64 `json:"mean_in"`
	P           *float64 `json:"p"`
	Verdict     string   `json:"verdict"`
}

type stageDFile struct {
	Plan      string         `json:"plan_sha256"`
	Survivors string         `json:"survivors_sha256"`
	Results   []stageDResult `json:"results"`
}

// ImportStageD creates one recallable lesson per confirmed candidate of a Stage
// D result file and returns how many it created. The plan must be listed in the
// hash file. Importing the same file again does nothing. A different file for
// the same plan is refused, because a holdout is opened only once.
func ImportStageD(ctx context.Context, db *ledger.DB, resultPath, hashesPath string, at int64) (int, error) {
	file, err := os.Open(resultPath)
	if err != nil {
		return 0, fmt.Errorf("stage D result: %w", err)
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxResultSize+1))
	if err != nil {
		return 0, fmt.Errorf("stage D result: %w", err)
	}
	if len(raw) > maxResultSize {
		return 0, errors.New("stage D result: file is too large")
	}
	result, err := parseStageD(raw)
	if err != nil {
		return 0, fmt.Errorf("stage D result: %w", err)
	}
	hashes, err := os.ReadFile(hashesPath)
	if err != nil {
		return 0, fmt.Errorf("plan hashes: %w", err)
	}
	if line := planLine.FindSubmatch(hashes); line == nil || string(line[1]) != result.Plan {
		return 0, fmt.Errorf("stage D result: plan %q is not an approved plan with a holdout", result.Plan)
	}

	tx, err := db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, verdictSchema); err != nil {
		return 0, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	var earlier string
	err = tx.QueryRowContext(ctx, `SELECT result_sha256 FROM go_stage_d_import WHERE plan_sha256=?`, result.Plan).Scan(&earlier)
	switch {
	case err == nil && earlier == digest:
		return 0, nil
	case err == nil:
		return 0, errors.New("stage D result: a different result of this plan has already been imported")
	case !errors.Is(err, sql.ErrNoRows):
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO go_stage_d_import VALUES (?,?,?)`, result.Plan, digest, at); err != nil {
		return 0, err
	}
	created := 0
	for _, r := range result.Results {
		if r.Verdict != "confirmed" {
			continue
		}
		part := candidateForm.FindStringSubmatch(r.CandidateID)
		effect, chance := "better when %s was true, with a positive mean result", fmt.Sprintf("p=%.4f", *r.P)
		if part[4] == "skip" {
			effect = "worse when %s was true"
		}
		if *r.P < 0.0001 {
			chance = "p<0.0001"
		}
		text := fmt.Sprintf("Confirmed on the sealed holdout of plan %s: %s %s setups did "+effect+" (%d evidence items, %s).",
			result.Plan[:8], part[1], part[2], part[3], *r.NIn, chance)
		inserted, err := tx.ExecContext(ctx, `INSERT INTO lessons(text,scope,status,support,contradict) VALUES(?,?,'hypothesis',0,0)`, text, part[1]+"|"+part[2])
		if err != nil {
			return 0, err
		}
		id, err := inserted.LastInsertId()
		if err != nil {
			return 0, err
		}
		if err := addVerdict(ctx, tx, id, r.CandidateID, result.Plan, digest, "confirmed", at); err != nil {
			return 0, err
		}
		universe := "quarterly_universe"
		if part[3] == "btc_aligned" {
			universe = "altcoins"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO go_lesson_meta (lesson_id,universe,direction,data_source,strategy_version,valid_from_ms,valid_until_ms) VALUES (?,?,?,?,?,?,0)`,
			id, universe, part[4], "binance_futures_archive", "plan_004_"+result.Plan[:8], at); err != nil {
			return 0, err
		}
		created++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return created, nil
}

func parseStageD(raw []byte) (stageDFile, error) {
	var out stageDFile
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&out); err != nil {
		return out, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return out, errors.New("unexpected data after the result")
	}
	if !hashForm.MatchString(out.Plan) || !hashForm.MatchString(out.Survivors) {
		return out, errors.New("plan and survivor hashes are required")
	}
	if len(out.Results) == 0 {
		return out, errors.New("no candidates")
	}
	enough := func(r stageDResult) bool { return *r.NIn >= minHoldoutIn && *r.NOut >= minHoldoutOut }
	seen, p := map[string]bool{}, make([]float64, 0, len(out.Results))
	for _, r := range out.Results {
		if !candidateForm.MatchString(r.CandidateID) || seen[r.CandidateID] {
			return out, fmt.Errorf("invalid or repeated candidate %q", r.CandidateID)
		}
		seen[r.CandidateID] = true
		if r.NIn == nil || r.NOut == nil || r.MeanIn == nil || r.P == nil || *r.P < 0 || *r.P > 1 {
			return out, fmt.Errorf("candidate %s is incomplete", r.CandidateID)
		}
		if enough(r) {
			p = append(p, *r.P)
		}
	}
	// Benjamini-Hochberg over all candidates. One without enough items counts
	// in the family and is never rejected.
	slices.Sort(p)
	limit := -1.0
	for i, value := range p {
		if value <= float64(i+1)*holdoutQ/float64(len(out.Results)) {
			limit = value
		}
	}
	for _, r := range out.Results {
		condition, take := strings.CutSuffix(r.CandidateID, "|take")
		want := "failed"
		switch {
		case !enough(r):
			want = "inconclusive"
		case *r.P <= limit && (!take || *r.MeanIn > 0):
			want = "confirmed"
		}
		if r.Verdict != want {
			return out, fmt.Errorf("candidate %s is %q, but its numbers say %q", r.CandidateID, r.Verdict, want)
		}
		if take && want == "confirmed" && slices.ContainsFunc(out.Results, func(o stageDResult) bool {
			return o.CandidateID == condition+"|skip" && o.Verdict == "confirmed"
		}) {
			return out, fmt.Errorf("take and skip of %s are both confirmed", condition)
		}
	}
	return out, nil
}

// Revoke hides a confirmed lesson. The confirmation stays in the ledger.
func Revoke(ctx context.Context, db *ledger.DB, lessonID, at int64) error {
	tx, err := db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, verdictSchema); err != nil {
		return err
	}
	var candidate, plan, digest, result string
	err = tx.QueryRowContext(ctx, `SELECT candidate_id,plan_sha256,result_sha256,result FROM go_lesson_verdict WHERE lesson_id=? ORDER BY id DESC LIMIT 1`, lessonID).
		Scan(&candidate, &plan, &digest, &result)
	if errors.Is(err, sql.ErrNoRows) || err == nil && result != "confirmed" {
		return fmt.Errorf("lesson %d is not confirmed", lessonID)
	}
	if err != nil {
		return err
	}
	if err := addVerdict(ctx, tx, lessonID, candidate, plan, digest, "revoked", at); err != nil {
		return err
	}
	return tx.Commit()
}

func addVerdict(ctx context.Context, tx *sql.Tx, lesson int64, candidate, plan, digest, result string, at int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO go_lesson_verdict (lesson_id,candidate_id,plan_sha256,result_sha256,result,at_ms) VALUES (?,?,?,?,?,?)`,
		lesson, candidate, plan, digest, result, at)
	return err
}
