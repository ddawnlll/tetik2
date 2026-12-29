package memory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
)

// PaperState scans the append-only history in one consistent snapshot.
// Old checkpoints without receipts cannot prove the report history.
func (s *Store) PaperState(ctx context.Context) (int64, []byte, error) {
	tx, err := s.conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT s.as_of_ms,s.report,r.previous_ms,r.report_digest
        FROM paper_steps_v1 s LEFT JOIN paper_receipts_v1 r USING(as_of_ms)
        ORDER BY s.as_of_ms`)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	var count int
	var latest int64
	for rows.Next() {
		var ms int64
		var prev sql.NullInt64
		var report, digest []byte
		if err := rows.Scan(&ms, &report, &prev, &digest); err != nil {
			return 0, nil, err
		}
		hash := sha256.Sum256(report)
		if !prev.Valid || prev.Int64 != latest || ms <= latest || !json.Valid(report) || !bytes.Equal(hash[:], digest) {
			return 0, nil, errors.New("missing or inconsistent paper history receipt")
		}
		latest = ms
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	var receipts int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM paper_receipts_v1").Scan(&receipts); err != nil {
		return 0, nil, err
	}
	if receipts != count {
		return 0, nil, errors.New("orphan paper receipt")
	}
	ms, raw, err := paperHead(ctx, tx)
	if err != nil {
		return 0, nil, err
	}
	if latest != ms {
		return 0, nil, errors.New("inconsistent paper history head")
	}
	return ms, raw, nil
}

// Verify the current checkpoint and its receipt before any model I/O.
func paperHead(ctx context.Context, tx *sql.Tx) (int64, []byte, error) {
	var latest, head int64
	if err := tx.QueryRowContext(ctx, `SELECT coalesce((SELECT max(as_of_ms) FROM paper_steps_v1),0),
       coalesce((SELECT max(as_of_ms) FROM paper_receipts_v1),0)`).Scan(&latest, &head); err != nil {
		return 0, nil, err
	}
	if latest != head {
		return 0, nil, errors.New("unmatched paper report")
	}
	var ms int64
	var state, digest, receipt, report, reportDigest []byte
	err := tx.QueryRowContext(ctx, `SELECT c.as_of_ms,c.state,c.digest,r.state_digest,s.report,r.report_digest
        FROM paper_checkpoint_v1 c LEFT JOIN paper_receipts_v1 r USING(as_of_ms)
        LEFT JOIN paper_steps_v1 s USING(as_of_ms)`).Scan(&ms, &state, &digest, &receipt, &report, &reportDigest)
	if errors.Is(err, sql.ErrNoRows) && latest == 0 {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	hash := sha256.Sum256(state)
	summary := sha256.Sum256(report)
	if ms <= 0 || ms != latest || !bytes.Equal(hash[:], digest) || !bytes.Equal(hash[:], receipt) || !bytes.Equal(summary[:], reportDigest) {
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
	current, _, err := paperHead(ctx, tx)
	if err != nil {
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
	reportHash := sha256.Sum256(summary)
	if _, err = tx.ExecContext(ctx, "INSERT INTO paper_receipts_v1 VALUES(?,?,?,?)", ms, previous, reportHash[:], hash[:]); err != nil {
		return err
	}
	return tx.Commit()
}
