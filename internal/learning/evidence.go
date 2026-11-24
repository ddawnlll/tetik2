package learning

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"unicode/utf8"

	"tetik/internal/ledger"
)

// Create records a local hypothesis in the reference lessons table. The
// caller must select an isolated Go-owned ledger and authenticate the owner.
func Create(ctx context.Context, db *ledger.DB, text, scope string) (int64, error) {
	text, scope = strings.TrimSpace(text), strings.TrimSpace(scope)
	if !validText(text, 512) || !validText(scope, 128) {
		return 0, errors.New("lesson requires bounded nonempty text and scope")
	}
	res, err := db.SQL().ExecContext(ctx, `INSERT INTO lessons(text,scope,status,support,contradict) VALUES(?,?,'hypothesis',0,0)`, text, scope)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func validText(s string, maxLen int) bool {
	return len(s) > 0 && len(s) <= maxLen && utf8.ValidString(s) && !strings.ContainsAny(s, "\r\n\x00")
}

// Reinforce records at most one owner verdict per lesson and closed episode.
// Drawdown or profit alone is not evidence that a thesis was correct.
func Reinforce(ctx context.Context, db *ledger.DB, lessonID, episodeID int64, agrees bool) error {
	if lessonID <= 0 || episodeID <= 0 {
		return errors.New("positive lesson and episode IDs required")
	}
	tx, err := db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS go_lesson_evidence(lesson_id INTEGER NOT NULL, episode_id INTEGER NOT NULL, agrees INTEGER NOT NULL CHECK(agrees IN (0,1)), PRIMARY KEY(lesson_id,episode_id)) WITHOUT ROWID`); err != nil {
		return err
	}
	var old bool
	err = tx.QueryRowContext(ctx, `SELECT agrees FROM go_lesson_evidence WHERE lesson_id=? AND episode_id=?`, lessonID, episodeID).Scan(&old)
	if err == nil {
		if old != agrees {
			return errors.New("opposite evidence has already been recorded for this episode")
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var eligible bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM episodes WHERE id=? AND closed_ms >= opened_ms AND pnl_micro_usd IS NOT NULL)`, episodeID).Scan(&eligible); err != nil {
		return err
	}
	if !eligible {
		return errors.New("lesson evidence requires a closed measured episode")
	}
	var s, c uint32
	if err := tx.QueryRowContext(ctx, `SELECT support,contradict FROM lessons WHERE id=?`, lessonID).Scan(&s, &c); err != nil {
		return err
	}
	if agrees && s == math.MaxUint32 || !agrees && c == math.MaxUint32 {
		return errors.New("lesson evidence counter exhausted")
	}
	if agrees {
		s++
	} else {
		c++
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO go_lesson_evidence VALUES(?,?,?)`, lessonID, episodeID, agrees); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE lessons SET support=?,contradict=?,status=? WHERE id=?`, s, c, classify(s, c, Confidence(s, c)), lessonID); err != nil {
		return err
	}
	return tx.Commit()
}
