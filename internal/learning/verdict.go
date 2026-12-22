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
	"strings"

	"tetik/internal/ledger"
)

// go_lesson_verdict is a Go-only table like go_lesson_evidence. The shared
// ledger schema stays at 0005.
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
BEGIN SELECT RAISE(ABORT, 'lesson verdicts are append-only'); END;`

// Limits of Stage D in docs/lab/004-plan.md. A "confirmed" verdict that breaks
// them was not produced by an approved run.
const (
	minHoldoutIn  = 20
	minHoldoutOut = 40
	maxHoldoutP   = 0.05
	maxResultSize = 1 << 20
)

var (
	candidateForm = regexp.MustCompile(`^([a-z0-9_]{1,40})\|(1h|4h)\|([a-z0-9_]{1,40})\|(take|skip)$`)
	hashForm      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	planLine      = regexp.MustCompile(`(?m)^([0-9a-f]{64})  docs/lab/[0-9]{3}-plan\.md$`)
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
	approved := false
	for _, line := range planLine.FindAllSubmatch(hashes, -1) {
		approved = approved || string(line[1]) == result.Plan
	}
	if !approved {
		return 0, fmt.Errorf("stage D result: plan %q is not an approved plan", result.Plan)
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
	err = tx.QueryRowContext(ctx, `SELECT result_sha256 FROM go_lesson_verdict WHERE plan_sha256=? LIMIT 1`, result.Plan).Scan(&earlier)
	switch {
	case err == nil && earlier == digest:
		return 0, nil
	case err == nil:
		return 0, errors.New("stage D result: a different result of this plan has already been imported")
	case !errors.Is(err, sql.ErrNoRows):
		return 0, err
	}
	created := 0
	for _, r := range result.Results {
		if r.Verdict != "confirmed" {
			continue
		}
		part := candidateForm.FindStringSubmatch(r.CandidateID)
		advice := "prefer"
		if part[4] == "skip" {
			advice = "avoid"
		}
		text := fmt.Sprintf("Confirmed on the sealed holdout of plan %s: %s %s %s setups when %s is true (%d evidence items, p=%.4f).",
			result.Plan[:8], advice, part[1], part[2], part[3], *r.NIn, *r.P)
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
	seen := map[string]bool{}
	for _, r := range out.Results {
		if !candidateForm.MatchString(r.CandidateID) || seen[r.CandidateID] {
			return out, fmt.Errorf("invalid or repeated candidate %q", r.CandidateID)
		}
		seen[r.CandidateID] = true
		if r.NIn == nil || r.NOut == nil || r.MeanIn == nil || r.P == nil {
			return out, fmt.Errorf("candidate %s is incomplete", r.CandidateID)
		}
		switch r.Verdict {
		case "failed", "inconclusive":
		case "confirmed":
			take := strings.HasSuffix(r.CandidateID, "|take")
			if *r.NIn < minHoldoutIn || *r.NOut < minHoldoutOut || *r.P < 0 || *r.P > maxHoldoutP || take && *r.MeanIn <= 0 {
				return out, fmt.Errorf("candidate %s cannot be confirmed by its own numbers", r.CandidateID)
			}
		default:
			return out, fmt.Errorf("candidate %s has unknown verdict %q", r.CandidateID, r.Verdict)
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
