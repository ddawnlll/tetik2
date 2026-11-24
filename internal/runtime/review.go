package runtime

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"tetik/internal/ledger"
)

func (s *shadow) flushPaperReview(ctx context.Context) error {
	review := s.paper.ReviewOutbox
	if review == nil {
		return nil
	}
	if err := s.writePaperReview(ctx, *review); err != nil {
		s.gate.Halt()
		s.halted = true
		return fmt.Errorf("%w: persist paper episode: %w", errPaperPersistence, err)
	}
	next := *s.paper
	next.ReviewOutbox = nil
	return s.commitPaper(next)
}

func (s *shadow) writePaperReview(ctx context.Context, review paperReviewClosed) error {
	if review.Open.Sequence > 1<<63-1 {
		return errors.New("paper episode sequence exhausted")
	}
	side := ledger.Long
	if review.Open.Direction < 0 {
		side = ledger.Short
	}
	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS go_paper_episode(sequence INTEGER PRIMARY KEY, episode_id INTEGER NOT NULL UNIQUE)`); err != nil {
		return err
	}
	var existing int64
	err = tx.QueryRowContext(ctx, `SELECT episode_id FROM go_paper_episode WHERE sequence=?`, review.Open.Sequence).Scan(&existing)
	if err == nil {
		var matches bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM episodes WHERE id=? AND mode='paper' AND side=? AND opened_ms=? AND closed_ms=? AND pnl_micro_usd=?)`, existing, string(side), review.Open.At, review.Closed, review.Net).Scan(&matches)
		if err != nil {
			return err
		}
		if !matches {
			return errors.New("paper episode sequence refers to a different outcome")
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO episodes(mode,side,opened_ms,closed_ms,pnl_micro_usd) VALUES('paper',?,?,?,?)`, string(side), review.Open.At, review.Closed, review.Net)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO go_paper_episode VALUES(?,?)`, review.Open.Sequence, id); err != nil {
		return err
	}
	return tx.Commit()
}
