package ledger

import (
	"context"
	"database/sql"
	"errors"

	"tetik/internal/fixed"
)

// SetPaperMaxSize stores a BTC quantity in the reference directives layout.
// The caller must already have authenticated the owner and selected Go paper.
func SetPaperMaxSize(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, at int64, value, source string, expires *int64) error {
	lots, err := fixed.Parse(value, 3)
	if len(value) > 32 || err != nil || lots <= 0 || at <= 0 || expires != nil && *expires <= at {
		return errors.New("invalid paper max_size directive")
	}
	_, err = db.ExecContext(ctx, `INSERT INTO directives(kind,value,set_by,set_ms,expires_ms,active) VALUES('max_size',?,?,?,?,1)`, fixed.Format(lots, 3), source, at, expires)
	return err
}

// PaperMaxLots returns the most restrictive active size cap or zero if absent.
func (db *DB) PaperMaxLots(ctx context.Context, at int64) (int64, error) {
	rows, err := db.sql.QueryContext(ctx, `SELECT value FROM directives WHERE kind='max_size' AND active=1 AND (expires_ms IS NULL OR expires_ms>?)`, at)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var limit int64
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return 0, err
		}
		lots, err := fixed.Parse(value, 3)
		if err != nil || lots <= 0 {
			return 0, errors.New("invalid active paper MaxSize directive")
		}
		if limit == 0 || lots < limit {
			limit = lots
		}
	}
	return limit, rows.Err()
}
