package memory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
)

// PaperState verifies the checkpoint and its matching audit row before restart.
func (s *Store) PaperState(ctx context.Context) (int64, []byte, error) {
	var ms, latest int64
	var state, digest []byte
	if err := s.db.QueryRowContext(ctx, "SELECT coalesce(max(as_of_ms),0) FROM paper_steps_v1").Scan(&latest); err != nil {
		return 0, nil, err
	}
	err := s.db.QueryRowContext(ctx, "SELECT as_of_ms,state,digest FROM paper_checkpoint_v1").Scan(&ms, &state, &digest)
	if errors.Is(err, sql.ErrNoRows) && latest == 0 {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	hash := sha256.Sum256(state)
	if ms <= 0 || ms != latest || !bytes.Equal(hash[:], digest) {
		return 0, nil, errors.New("inconsistent paper checkpoint")
	}
	return ms, state, nil
}

// CommitPaper owns the transaction. The callback must discard its working
// arena on any failure, including an ambiguous commit.
func (s *Store) CommitPaper(ctx context.Context, previous, ms int64, step func(*Store) (any, any, error)) error {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t := &Store{db: tx, path: s.path}
	var current int64
	if err = tx.QueryRowContext(ctx, "SELECT coalesce(max(as_of_ms),0) FROM paper_steps_v1").Scan(&current); err != nil {
		return err
	}
	if previous != current || ms <= current {
		return errors.New("stale paper step")
	}
	state, report, err := step(t)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	summary, err := json.Marshal(report)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(raw)
	if _, err = tx.ExecContext(ctx, "INSERT INTO paper_steps_v1 VALUES(?,?)", ms, summary); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO paper_checkpoint_v1 VALUES(1,?,?,?)", ms, raw, hash[:]); err != nil {
		return err
	}
	return tx.Commit()
}
