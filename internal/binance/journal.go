package binance

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite"
	"tetik/internal/execution"
	"tetik/internal/guard"
	"tetik/internal/protection"
)

type entryJournal struct {
	db   *sql.DB
	lock *os.File
}

// OpenDemoExecution opens an isolated journal and pins credentials for this
// instance. It makes no HTTP requests and does not enable a trading loop.
func OpenDemoExecution(ctx context.Context, dir string, now func() time.Time) (*DemoExecution, error) {
	d, err := NewDemo(now)
	if err != nil {
		return nil, err
	}
	d.key, d.secret = os.Getenv("BINANCE_API_KEY"), os.Getenv("BINANCE_API_SECRET")
	if d.key == "" || d.secret == "" {
		return nil, errors.New("demo exchange credentials missing")
	}
	j, err := openEntryJournal(ctx, dir, signature("tetik:demo:BTCUSDT:"+d.key, d.secret))
	if err != nil {
		return nil, err
	}
	return &DemoExecution{demoAdapter: d, journal: j}, nil
}

func openEntryJournal(ctx context.Context, dir, account string) (*entryJournal, error) {
	if dir == "" || account == "" {
		return nil, errors.New("demo execution requires an isolated journal directory and account binding")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path, err := filepath.Abs(filepath.Join(dir, "demo-execution.sqlite"))
	if err != nil {
		return nil, err
	}
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() || err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("invalid demo journal path")
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			lock.Close()
		}
	}()
	info, err := lock.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("invalid demo journal lock")
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, errors.New("demo journal already in use")
	}
	u := url.URL{Scheme: "file", Path: path}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	defer func() {
		if !ok {
			db.Close()
		}
	}()
	_, err = db.ExecContext(ctx, `PRAGMA busy_timeout=3000; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL;
	CREATE TABLE IF NOT EXISTS demo_account (slot INTEGER PRIMARY KEY CHECK(slot=1), binding TEXT NOT NULL);
	CREATE TABLE IF NOT EXISTS demo_intent (id TEXT PRIMARY KEY, original BLOB NOT NULL, active INTEGER NOT NULL DEFAULT 1 CHECK(active IN (0,1)));
	CREATE UNIQUE INDEX IF NOT EXISTS demo_one_active ON demo_intent(active) WHERE active=1;`)
	if err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO demo_account VALUES(1,?) ON CONFLICT(slot) DO NOTHING`, account); err != nil {
		return nil, err
	}
	var binding string
	if err := db.QueryRowContext(ctx, `SELECT binding FROM demo_account WHERE slot=1`).Scan(&binding); err != nil {
		return nil, err
	}
	if binding != account {
		return nil, errors.New("demo journal belongs to another credential; do not reuse it")
	}
	ok = true
	return &entryJournal{db: db, lock: lock}, nil
}

func (d *DemoExecution) CloseJournal() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.journal == nil {
		return nil
	}
	err := errors.Join(d.journal.db.Close(), d.journal.lock.Close())
	d.journal = nil
	return err
}

func (j *entryJournal) stage(ctx context.Context, id string, o guard.Order) error {
	data, err := json.Marshal(o)
	if err != nil {
		return err
	}
	result, err := j.db.ExecContext(ctx, `INSERT INTO demo_intent(id,original) VALUES(?,?) ON CONFLICT DO NOTHING`, id, data)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return errors.New("demo journal has an unreconciled intent or this ID has already been used")
	}
	return nil
}

func (j *entryJournal) order(ctx context.Context, id string) (o guard.Order, err error) {
	var data []byte
	if err = j.db.QueryRowContext(ctx, `SELECT original FROM demo_intent WHERE id=? AND active=1`, id).Scan(&data); err == nil {
		err = json.Unmarshal(data, &o)
	}
	return o, err
}

// DemoRecovery carries the original admitted order and current exchange state;
// a startup supervisor must protect fills before accepting another entry.
type DemoRecovery struct {
	ID       string
	Original guard.Order
	Entry    execution.EntryState
	Snapshot protection.Snapshot
}

// Recover performs read-only recovery and closes a journal intent only after a
// terminal order and clean flat snapshot. An unknown reply never permits reuse.
func (d *DemoExecution) Recover(ctx context.Context) (DemoRecovery, error) {
	var r DemoRecovery
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.journal == nil {
		return r, errors.New("demo recovery requires a durable journal")
	}
	err := d.journal.db.QueryRowContext(ctx, `SELECT id FROM demo_intent WHERE active=1`).Scan(&r.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return r, err
	}
	if r.ID != "" {
		if r.Original, err = d.journal.order(ctx, r.ID); err != nil {
			return r, err
		}
		if r.Entry, err = d.lookup(ctx, r.ID, r.Original); err != nil {
			return r, fmt.Errorf("demo intent outcome unknown: %w", err)
		}
	}
	if r.Snapshot, err = d.snapshot(ctx, true); err != nil {
		return r, err
	}
	snap := r.Snapshot
	for _, id := range snap.RegularIDs {
		if id != r.ID || !r.Entry.Resting {
			return r, errors.New("unexpected resting demo order")
		}
	}
	if (len(snap.RegularIDs) == 1) != r.Entry.Resting || len(snap.RegularIDs) > 1 {
		return r, errors.New("inconsistent demo resting order state")
	}
	lots := snap.Position.Lots
	if lots != 0 && (r.ID == "" || lots > 0 && r.Original.Direction != 1 || lots < 0 && r.Original.Direction != -1 || max(lots, -lots) > r.Entry.FilledLots || snap.Position.Leverage != r.Original.Leverage) {
		return r, errors.New("unexpected demo exposure")
	}
	if r.Entry.Resting || lots != 0 {
		return r, nil
	}
	if len(snap.Triggers) != 0 {
		return r, errors.New("demo conditional orders remain on a flat account")
	}
	if r.ID != "" {
		_, err = d.journal.db.ExecContext(ctx, `UPDATE demo_intent SET active=0 WHERE id=?`, r.ID)
	}
	return r, err
}
