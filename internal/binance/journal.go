package binance

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	if err := pinDirectory(dir, d.binding()); err != nil {
		return nil, err
	}
	return d.withJournal(ctx, dir)
}

func (d *Demo) binding() string { return signature("tetik:demo:BTCUSDT:"+d.key, d.secret) }

// pinDirectory ties a demo account to the first journal directory that this user
// opened for it. Another directory would hide a halt and a blocked order, and it
// would allow a second writer.
func pinDirectory(dir, binding string) error {
	if dir == "" {
		return errors.New("demo execution requires a journal directory")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path, err := filepath.Abs(dir)
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		return err
	}
	state := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(state) {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		state = filepath.Join(home, ".local", "state")
	}
	state = filepath.Join(state, "tetik")
	if err := os.MkdirAll(state, 0700); err != nil {
		return err
	}
	pin := filepath.Join(state, fmt.Sprintf("demo-%.16x", sha256.Sum256([]byte(binding))))
	// Link is atomic and never replaces a pin, so it is complete or absent.
	draft, err := os.CreateTemp(state, ".demo-pin-*")
	if err != nil {
		return err
	}
	defer os.Remove(draft.Name())
	_, err = draft.WriteString(path)
	if err = errors.Join(err, draft.Sync(), draft.Close()); err != nil {
		return err
	}
	if err := os.Link(draft.Name(), pin); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	pinned, err := os.ReadFile(pin)
	if err != nil {
		return err
	}
	if string(pinned) != path {
		return fmt.Errorf("this demo account belongs to the directory %s; run the command there or give it as --dir", pinned)
	}
	return nil
}

// WithJournal adds the entry journal of a loopback adapter, for offline tests.
func (d *Demo) WithJournal(ctx context.Context, dir string) (*DemoExecution, error) {
	if !d.loopback {
		return nil, errors.New("use OpenDemoExecution for the demo host")
	}
	return d.withJournal(ctx, dir)
}

func (d *Demo) withJournal(ctx context.Context, dir string) (*DemoExecution, error) {
	j, err := openEntryJournal(ctx, dir, d.binding())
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
	INSERT INTO demo_cursor VALUES(1,0,0,0) ON CONFLICT(slot) DO NOTHING;
	CREATE TABLE IF NOT EXISTS demo_halt (slot INTEGER PRIMARY KEY CHECK(slot=1), at_ms INTEGER NOT NULL, reason TEXT NOT NULL);
	CREATE TABLE IF NOT EXISTS demo_step (seq INTEGER PRIMARY KEY AUTOINCREMENT, at_ms INTEGER NOT NULL, intent_id TEXT NOT NULL, kind TEXT NOT NULL, detail TEXT NOT NULL);`)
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

// stage saves the intent and its first step together, before the order is sent.
func (j *entryJournal) stage(ctx context.Context, id string, o guard.Order, at int64) error {
	data, err := json.Marshal(o)
	if err != nil {
		return err
	}
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO demo_intent(id,original) VALUES(?,?) ON CONFLICT DO NOTHING`, id, data)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return errors.New("demo journal has an unreconciled intent or this ID has already been used")
	}
	if err := step(ctx, tx, at, id, "staged", ""); err != nil {
		return err
	}
	return tx.Commit()
}

type execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func step(ctx context.Context, db execer, at int64, id, kind, detail string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO demo_step(at_ms,intent_id,kind,detail) VALUES(?,?,?,?)`, at, id, kind, detail)
	return err
}

func (j *entryJournal) active(ctx context.Context) (string, error) {
	var id string
	err := j.db.QueryRowContext(ctx, `SELECT id FROM demo_intent WHERE active=1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// note appends a step to the active intent. A failed write refuses later entries,
// but it never changes the result of a protective action that has succeeded.
func (d *DemoExecution) note(ctx context.Context, kind, detail string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	id, err := d.journal.active(ctx)
	if err == nil {
		err = step(ctx, d.journal.db, d.now().UnixMilli(), id, kind, detail)
	}
	if err != nil {
		d.broken.Store(true)
	}
	return err
}

func (j *entryJournal) halted(ctx context.Context) (string, error) {
	var reason string
	err := j.db.QueryRowContext(ctx, `SELECT reason FROM demo_halt WHERE slot=1`).Scan(&reason)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return reason, err
}

// Halted returns the reason of the durable halt, or an empty string.
func (d *DemoExecution) Halted(ctx context.Context) (string, error) { return d.journal.halted(ctx) }

// Halt refuses every later entry, also after a restart, until ClearByOwner. The
// first reason is kept.
func (d *DemoExecution) Halt(ctx context.Context, reason string) error {
	if reason == "" {
		reason = "unspecified"
	}
	result, err := d.journal.db.ExecContext(ctx, `INSERT INTO demo_halt VALUES(1,?,?) ON CONFLICT(slot) DO NOTHING`, d.now().UnixMilli(), reason)
	if err != nil {
		d.broken.Store(true)
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err // already halted
	}
	return d.note(ctx, "halted", reason)
}

// PlaceTrigger records each stop that the exchange has confirmed.
func (d *DemoExecution) PlaceTrigger(ctx context.Context, t protection.Trigger) error {
	err := d.demoAdapter.PlaceTrigger(ctx, t)
	if err == nil && t.Stop {
		d.covered, d.seen = t.Lots, true
		_ = d.note(ctx, "stop_confirmed", t.ID) // remembered in broken
	}
	return err
}

// ClosedTrade is a settled trade with its result after fees, without funding.
type ClosedTrade struct {
	ID                 string
	Original           guard.Order
	OpenedMS, ClosedMS int64
	Lots               int64 // entry lots
	NetMicroUSDT       int64
}

// ClosedTrades lists the settled trades that had a fill, oldest first.
func (d *DemoExecution) ClosedTrades(ctx context.Context) ([]ClosedTrade, error) {
	rows, err := d.journal.db.QueryContext(ctx, `SELECT i.id,i.original,f.fill FROM demo_fill f JOIN demo_intent i ON i.id=f.intent_id WHERE i.active=0 ORDER BY f.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ClosedTrade
	for rows.Next() {
		var id string
		var original, body []byte
		var fill DemoFill
		if err := rows.Scan(&id, &original, &body); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ID != id {
			out = append(out, ClosedTrade{ID: id})
			if err := json.Unmarshal(original, &out[len(out)-1].Original); err != nil {
				return nil, err
			}
		}
		if err := json.Unmarshal(body, &fill); err != nil {
			return nil, err
		}
		t := &out[len(out)-1]
		if t.OpenedMS == 0 {
			t.OpenedMS = fill.TimeMS
		}
		if fill.Side == t.Original.Direction {
			t.Lots += fill.Lots
		}
		t.ClosedMS = max(t.ClosedMS, fill.TimeMS)
		t.NetMicroUSDT += fill.RealizedMicroUSDT - fill.FeeMicroUSDT
	}
	return out, rows.Err()
}

// errNoSuchOrder is the exchange code for an order that it does not know.
const errNoSuchOrder = -2013

// ClearByOwner removes the halt. If the exchange does not know the active order,
// the owner must name it to drop it. Everything else must be flat and settled.
// Only the owner may call it; it sends read requests only.
func (d *DemoExecution) ClearByOwner(ctx context.Context, orderID string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.journal == nil {
		return "", errors.New("demo clear requires a durable journal")
	}
	r, err := d.recover(ctx)
	if err == nil && r.ID != "" {
		r, err = d.recover(ctx) // the first one may just have settled it
	}
	var problem apiError
	switch {
	case err == nil && r.ID != "":
		return "", errors.New("the trade " + r.ID + " is still open")
	case err == nil && orderID != "":
		return "", errors.New("no order needs to be dropped")
	case err == nil:
	case !errors.As(err, &problem) || problem.Code != errNoSuchOrder || r.ID == "":
		return "", err
	case orderID != r.ID:
		return "", errors.New("the exchange does not know the order " + r.ID + "; name it to drop it")
	default:
		if err := d.provenUnused(ctx, r.ID); err != nil {
			return "", err
		}
	}
	tx, err := d.journal.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var reason string
	if err := tx.QueryRowContext(ctx, `SELECT reason FROM demo_halt WHERE slot=1`).Scan(&reason); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM demo_halt`); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE demo_intent SET active=0 WHERE active=1 AND id=?`, orderID); err != nil {
		return "", err
	}
	if err := step(ctx, tx, d.now().UnixMilli(), orderID, "owner_cleared", reason); err != nil {
		return "", err
	}
	return reason, tx.Commit()
}

// provenUnused checks that an order unknown to the exchange left no trace. One
// minute must have passed, because a new order may not be visible at once.
func (d *DemoExecution) provenUnused(ctx context.Context, id string) error {
	var staged int64
	if err := d.journal.db.QueryRowContext(ctx, `SELECT at_ms FROM demo_step WHERE intent_id=? AND kind='staged'`, id).Scan(&staged); err != nil {
		return err
	}
	if age := d.now().UnixMilli() - staged; age < time.Minute.Milliseconds() {
		return errors.New("wait one minute after the entry before dropping it")
	}
	snap, err := d.snapshot(ctx, true)
	if err != nil {
		return err
	}
	if snap.Position.Lots != 0 || len(snap.RegularIDs) != 0 || len(snap.Triggers) != 0 {
		return errors.New("the demo account is not flat and empty")
	}
	// No intent means that every fill after the checkpoint is an error.
	_, err = d.reconcileFills(ctx, DemoRecovery{Snapshot: snap}, false)
	return err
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
	return d.Supervise(ctx, true)
}

// Supervise runs one supervision cycle. It cancels a resting entry when stopEntry
// is set or part of it is filled, protects the open position, removes the stops
// of a closed one and settles the trade. An empty ID in the result means that no
// trade is active. If the exchange evidence stays inconsistent, it halts and
// protects what the account shows.
func (d *DemoExecution) Supervise(ctx context.Context, stopEntry bool) (DemoRecovery, error) {
	if err := ctx.Err(); err != nil {
		return DemoRecovery{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.journal == nil {
		return DemoRecovery{}, errors.New("demo recovery requires a durable journal")
	}
	// A cycle that has begun is finished. A stop signal is not bad evidence.
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
	defer cancel()
	r, err := d.recoverSteady(bounded)
	if err != nil {
		return d.protectUnknown(bounded, r, err)
	}
	var result error
	if r.Entry.Resting && (stopEntry || r.Entry.FilledLots > 0) {
		result = d.Cancel(bounded, r.ID)
		again, err := d.recoverSteady(bounded)
		if err != nil {
			return d.protectUnknown(bounded, again, errors.Join(result, err))
		}
		if r = again; r.Entry.Resting {
			// A failed cancel must not keep the filled part without a stop.
			result = errors.Join(result, errors.New("demo maker residual is still resting"))
		} else {
			result = nil
		}
	}
	if p := r.Snapshot.Position; p.Lots != 0 {
		stop := protection.StopFor(p, r.Original.Stop)
		if !covered(r.Snapshot, stop, r.Original.Target) {
			protect := protection.Ensure
			if protection.Protected(r.Snapshot) {
				protect = protection.Adjust
			}
			if err := protect(bounded, d, p, stop, r.Original.Target); err != nil {
				return r, errors.Join(result, err, d.Halt(bounded, "stop not confirmed"))
			}
			again, err := d.recoverSteady(bounded)
			if err != nil {
				return d.protectUnknown(bounded, again, errors.Join(result, err))
			}
			r = again
		}
	}
	d.recordStop(bounded, r)
	if d.broken.Load() {
		// A saved halt replaces the lost step, so a restart does not forget it.
		d.broken.Store(false)
		err := d.Halt(bounded, "a journal step was lost")
		result = errors.Join(result, errors.New("the demo journal could not save a step; new entries are refused"), err)
	}
	return r, result
}

// covered reports whether the wanted stop, and the target if there is one, exist
// for the whole position.
func covered(s protection.Snapshot, stop, target int64) bool {
	hasStop, hasTarget := false, target == 0
	for _, t := range s.Triggers {
		whole := t.ReduceOnly && t.Lots >= max(s.Position.Lots, -s.Position.Lots) && t.Side*s.Position.Lots < 0
		hasStop = hasStop || whole && t.Stop && t.Price == stop
		hasTarget = hasTarget || whole && !t.Stop && t.Price == target
	}
	return hasStop && hasTarget
}

// recoverSteady repeats recover for a short, fixed time. Its requests are not one
// atomic reading, so a fill between two of them looks like an inconsistency.
func (d *DemoExecution) recoverSteady(ctx context.Context) (DemoRecovery, error) {
	limit := time.After(1500 * time.Millisecond)
	for {
		r, err := d.recover(ctx)
		if errors.Is(err, errLeftover) {
			err = d.cancelLeftovers(ctx, r.Snapshot)
			if err == nil {
				r, err = d.recover(ctx)
			}
		}
		if err == nil {
			return r, nil
		}
		select {
		case <-ctx.Done():
			return r, err
		case <-limit:
			return r, err
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// cancelLeftovers removes the stop and target of a closed position. Cancel
// refuses every order that Tetik did not create.
func (d *DemoExecution) cancelLeftovers(ctx context.Context, s protection.Snapshot) error {
	var errs error
	for _, t := range s.Triggers {
		errs = errors.Join(errs, d.Cancel(ctx, t.ID))
	}
	return errs
}

// protectUnknown handles evidence that stays missing or inconsistent. It never
// reports success. It cancels entries, protects the position that the account
// shows, and halts. If the account is unreadable while a fill has no confirmed
// stop, it sends a reduce-only close.
func (d *DemoExecution) protectUnknown(ctx context.Context, r DemoRecovery, cause error) (DemoRecovery, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	read := func() (protection.Snapshot, error) {
		short, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		return protection.ReadSnapshot(short, d)
	}
	snap, err := read()
	errs := errors.Join(cause, err)
	if err == nil {
		canceled := false
		for _, id := range snap.RegularIDs {
			if strings.HasPrefix(id, "ent-") {
				canceled = true
				errs = errors.Join(errs, d.Cancel(ctx, id))
			}
		}
		if canceled { // it may have filled just before
			if snap, err = read(); err != nil {
				errs = errors.Join(errs, err)
			}
		}
	}
	if err != nil {
		if r.ID != "" {
			errs = errors.Join(errs, d.closeUncovered(ctx, r))
			// The entry may still rest. Cancelling it needs no reading.
			errs = errors.Join(errs, d.Cancel(ctx, r.ID))
		}
		return r, errors.Join(errs, d.Halt(ctx, "account unreadable"))
	}
	if p := snap.Position; !protection.Protected(snap) {
		errs = errors.Join(errs, protection.Ensure(ctx, d, p, protection.StopFor(p, r.Original.Stop), 0))
	}
	if after, err := read(); err == nil {
		snap = after
	}
	r.Snapshot = snap
	d.remember(r)
	d.recordStop(ctx, r)
	return r, errors.Join(errs, d.Halt(ctx, "demo state inconsistent"))
}

// remember keeps what a good reading proved, for the time when no reading works.
func (d *DemoExecution) remember(r DemoRecovery) {
	if r.ID == "" {
		d.filled, d.covered, d.seen = 0, 0, false
		return
	}
	d.filled = max(d.filled, r.Entry.FilledLots)
	if lots := max(r.Snapshot.Position.Lots, -r.Snapshot.Position.Lots); lots != 0 {
		d.covered, d.seen = 0, true
		if protection.Protected(r.Snapshot) {
			d.covered = lots
		}
	}
}

// Snapshot also remembers a stop that it shows. The protection code may see the
// stop only here, when the confirmation of the order itself was lost.
func (d *DemoExecution) Snapshot(ctx context.Context) (protection.Snapshot, error) {
	s, err := d.demoAdapter.Snapshot(ctx)
	if err == nil && s.Position.Lots != 0 && protection.Protected(s) {
		d.covered, d.seen = max(s.Position.Lots, -s.Position.Lots), true
	}
	return s, err
}

// closeUncovered sends a reduce-only close for the filled lots that no stop is
// known to cover, while the account is unreadable.
func (d *DemoExecution) closeUncovered(ctx context.Context, r DemoRecovery) error {
	covered := d.covered
	if !d.seen {
		var err error
		if covered, err = d.journal.stopLots(ctx, r.ID); err != nil {
			return err // an unreadable step does not prove that there is no stop
		}
	}
	// The checkpoint knows which part of the entry has been closed again.
	var closed int64
	if err := d.journal.db.QueryRowContext(ctx, `SELECT entry_lots-abs(lots) FROM demo_cursor WHERE slot=1`).Scan(&closed); err != nil {
		return err
	}
	filled := max(d.filled, r.Entry.FilledLots)
	naked := filled - closed - covered
	if naked <= 0 {
		return nil
	}
	err := d.Close(ctx, "cl-"+r.ID[len("ent-"):], -r.Original.Direction, naked)
	if err == nil {
		d.covered, d.seen = filled, true // never close the same lots twice
	}
	return err
}

// stopLots returns the size of the largest stop that was confirmed for a trade
// since its position was last flat. An older stop is used up.
func (j *entryJournal) stopLots(ctx context.Context, id string) (int64, error) {
	rows, err := j.db.QueryContext(ctx, `SELECT detail FROM demo_step WHERE intent_id=?1 AND kind='stop_confirmed' AND seq>(SELECT coalesce(max(seq),0) FROM demo_step WHERE intent_id=?1 AND kind='flat')`, id)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var most int64
	for rows.Next() {
		var stop string
		if err := rows.Scan(&stop); err != nil {
			return 0, err
		}
		var lots, price int64
		if _, err := fmt.Sscanf(stop, "sl-%x-%x", &lots, &price); err == nil {
			most = max(most, lots)
		}
	}
	return most, rows.Err()
}

// recordStop saves a stop that a good reading shows. Its own confirmation may
// have been lost, or the watchdog may have placed it.
func (d *DemoExecution) recordStop(ctx context.Context, r DemoRecovery) {
	if r.ID == "" || r.Snapshot.Position.Lots == 0 || !protection.Protected(r.Snapshot) {
		return
	}
	known, err := d.journal.stopLots(ctx, r.ID)
	if err != nil {
		d.broken.Store(true)
		return
	}
	for _, t := range r.Snapshot.Triggers {
		if t.Stop && t.Lots > known && strings.HasPrefix(t.ID, "sl-") {
			_ = d.note(ctx, "stop_confirmed", t.ID) // remembered in broken
			return
		}
	}
}

func (d *DemoExecution) recover(ctx context.Context) (r DemoRecovery, err error) {
	if r.ID, err = d.journal.active(ctx); err != nil {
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
	d.remember(r)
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
	leftover := lots == 0 && !r.Entry.Resting && len(snap.Triggers) != 0
	r.FillCursor, err = d.reconcileFills(ctx, r, r.ID != "" && !r.Entry.Resting && lots == 0 && !leftover)
	if err == nil && leftover {
		return r, errLeftover
	}
	return r, err
}

// errLeftover means that the fills prove a flat account, but its stop or target
// is still open.
var errLeftover = errors.New("demo conditional orders remain on a flat account")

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
	wasFlat := false // the stops so far are used up; a later fill needs its own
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
			wasFlat = wasFlat || lots == 0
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
		if err := step(ctx, tx, d.now().UnixMilli(), r.ID, "settled", ""); err != nil {
			return initial, err
		}
		entryLots = 0
	} else if wasFlat {
		if err := step(ctx, tx, d.now().UnixMilli(), r.ID, "flat", ""); err != nil {
			return initial, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE demo_cursor SET id=?,lots=?,entry_lots=? WHERE slot=1`, cursor, lots, entryLots); err != nil {
		return initial, err
	}
	if err := tx.Commit(); err != nil {
		return initial, err
	}
	if lots == 0 {
		d.covered, d.seen = 0, true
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
