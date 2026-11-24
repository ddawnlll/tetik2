package binance

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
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
	CREATE UNIQUE INDEX IF NOT EXISTS demo_one_active ON demo_intent(active) WHERE active=1;
	CREATE TABLE IF NOT EXISTS demo_fill (id INTEGER PRIMARY KEY, intent_id TEXT NOT NULL, fill BLOB NOT NULL);
	CREATE TABLE IF NOT EXISTS demo_cursor (slot INTEGER PRIMARY KEY CHECK(slot=1), id INTEGER NOT NULL, lots INTEGER NOT NULL, entry_lots INTEGER NOT NULL);
	INSERT INTO demo_cursor VALUES(1,0,0,0) ON CONFLICT(slot) DO NOTHING;`)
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
	ID         string               `json:"client_order_id"`
	Original   guard.Order          `json:"original"`
	Entry      execution.EntryState `json:"entry"`
	Snapshot   protection.Snapshot  `json:"account"`
	FillCursor int64                `json:"fill_cursor"`
}

// Recover performs read-only exchange recovery and settles a journal intent only after a
// terminal order and clean flat snapshot. An unknown reply never permits reuse.
func (d *DemoExecution) Recover(ctx context.Context) (DemoRecovery, error) {
	var r DemoRecovery
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.journal == nil {
		return r, errors.New("demo recovery requires a durable journal")
	}
	return d.recover(ctx)
}

// ProtectRecovered guarantees the recovery result is not based on caller
// supplied intent. It first stops the remaining maker order, then rereads
// the account so a cancel race cannot leave a larger position unprotected.
// The independent watchdog is still required when exchange evidence is lost.
func (d *DemoExecution) ProtectRecovered(ctx context.Context) (DemoRecovery, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.journal == nil {
		return DemoRecovery{}, errors.New("demo recovery requires a durable journal")
	}
	r, err := d.recover(ctx)
	if err != nil || !r.Entry.Resting && r.Snapshot.Position.Lots == 0 {
		return r, err
	}
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer cancel()
	if r.Entry.Resting {
		if err := d.Cancel(bounded, r.ID); err != nil {
			return r, err
		}
		if r, err = d.recover(bounded); err != nil {
			return r, err
		}
		if r.Entry.Resting {
			return r, errors.New("demo maker residual is still resting")
		}
	}
	p := r.Snapshot.Position
	if p.Lots == 0 {
		return r, nil
	}
	stop := r.Original.Stop
	crash := guard.CrashStop(r.Original.Direction, p.Entry, p.Leverage)
	if stop <= 0 || r.Original.Direction == 1 && (stop >= p.Entry || stop < crash) || r.Original.Direction == -1 && (stop <= p.Entry || stop > crash) {
		stop = crash
	}
	if err := protection.Ensure(bounded, d, p, stop, r.Original.Target); err != nil {
		return r, err
	}
	return d.recover(bounded)
}

func (d *DemoExecution) recover(ctx context.Context) (r DemoRecovery, err error) {
	err = d.journal.db.QueryRowContext(ctx, `SELECT id FROM demo_intent WHERE active=1`).Scan(&r.ID)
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
	if lots == 0 && !r.Entry.Resting && len(snap.Triggers) != 0 {
		return r, errors.New("demo conditional orders remain on a flat account")
	}
	r.FillCursor, err = d.reconcileFills(ctx, r, r.ID != "" && !r.Entry.Resting && lots == 0)
	return r, err
}

func (d *DemoExecution) reconcileFills(ctx context.Context, r DemoRecovery, settle bool) (int64, error) {
	var cursor, lots, entryLots int64
	if err := d.journal.db.QueryRowContext(ctx, `SELECT id,lots,entry_lots FROM demo_cursor WHERE slot=1`).Scan(&cursor, &lots, &entryLots); err != nil {
		return 0, err
	}
	initial := cursor
	if entryLots < 0 || entryLots > r.Entry.FilledLots || lots < -entryLots || lots > entryLots || r.ID == "" && (lots != 0 || entryLots != 0) {
		return initial, errors.New("inconsistent demo fill checkpoint")
	}
	var fills []DemoFill
	reductions := make(map[int64]int64)
	done := false
	for range 4 {
		page, more, err := d.FillsAfter(ctx, cursor, 250)
		if err != nil {
			return initial, err
		}
		for _, fill := range page {
			if r.ID == "" {
				return initial, errors.New("unowned demo fill")
			}
			if fill.OrderID == r.Entry.ExchangeID {
				if fill.Side != r.Original.Direction || !fill.Maker || fill.RealizedMicroUSDT != 0 || fill.Lots > r.Entry.FilledLots-entryLots || fill.Side > 0 && fill.PriceTicks > r.Original.Entry || fill.Side < 0 && fill.PriceTicks < r.Original.Entry {
					return initial, errors.New("demo maker fill does not match recovered order")
				}
				entryLots += fill.Lots
			} else {
				if lots == 0 || lots > 0 && fill.Side != -1 || lots < 0 && fill.Side != 1 || fill.Lots > max(lots, -lots) {
					return initial, errors.New("unattributed demo exposure")
				}
				side, known := reductions[fill.OrderID]
				if !known {
					if len(reductions) >= 16 {
						return initial, errors.New("too many unidentified demo reductions in one reconciliation")
					}
					var err error
					side, err = d.reductionSide(ctx, fill.OrderID)
					if err != nil {
						return initial, err
					}
					reductions[fill.OrderID] = side
				}
				if side != fill.Side {
					return initial, errors.New("demo fill side differs from reduction order")
				}
			}
			lots += fill.Side * fill.Lots
			cursor = fill.ID
			fills = append(fills, fill)
		}
		if !more {
			done = true
			break
		}
	}
	if !done || lots != r.Snapshot.Position.Lots || entryLots != r.Entry.FilledLots {
		return initial, errors.New("demo fills and account snapshot do not agree; checkpoint unchanged")
	}
	if initial == cursor && !settle {
		return cursor, nil
	}
	tx, err := d.journal.db.BeginTx(ctx, nil)
	if err != nil {
		return initial, err
	}
	defer tx.Rollback()
	for _, fill := range fills {
		body, err := json.Marshal(fill)
		if err != nil {
			return initial, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO demo_fill VALUES(?,?,?)`, fill.ID, r.ID, body); err != nil {
			return initial, err
		}
	}
	if settle {
		if _, err := tx.ExecContext(ctx, `UPDATE demo_intent SET active=0 WHERE id=? AND active=1`, r.ID); err != nil {
			return initial, err
		}
		entryLots = 0
	}
	if _, err := tx.ExecContext(ctx, `UPDATE demo_cursor SET id=?,lots=?,entry_lots=? WHERE slot=1`, cursor, lots, entryLots); err != nil {
		return initial, err
	}
	if err := tx.Commit(); err != nil {
		return initial, err
	}
	return cursor, nil
}

func (d *DemoExecution) reductionSide(ctx context.Context, id int64) (int64, error) {
	q := symbolValues()
	q.Set("orderId", strconv.FormatInt(id, 10))
	var wire entryWire
	if err := d.signed(ctx, http.MethodGet, "/fapi/v1/order", q, &wire); err != nil {
		return 0, err
	}
	side := modelSide(wire.Side)
	if wire.Symbol != guard.Symbol || wire.ID != id || wire.PositionSide != "BOTH" || side == 0 || wire.ReduceOnly == nil || !*wire.ReduceOnly {
		return 0, errors.New("unverified demo reduction order")
	}
	return side, nil
}
