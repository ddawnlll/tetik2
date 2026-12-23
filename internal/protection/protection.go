// Package protection enforces exchange-side stops independently of the Trader.
package protection

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"tetik/internal/guard"
)

// Position is the authoritative open position; Lots is signed.
type Position struct {
	Lots, Entry int64
	Leverage    uint32
}

// Trigger records an acknowledged conditional order without assuming its ID is trustworthy.
type Trigger struct {
	ID                string
	Side, Lots, Price int64
	Stop, ReduceOnly  bool
}

// Snapshot holds one internally consistent account observation.
type Snapshot struct {
	Position   Position
	RegularIDs []string
	Triggers   []Trigger
}

// Exchange performs bounded, idempotent management writes. Implementations must
// enforce reduce-only at the exchange, including on an emergency close.
type Exchange interface {
	Snapshot(context.Context) (Snapshot, error)
	PlaceTrigger(context.Context, Trigger) error
	Cancel(context.Context, string) error
	Close(context.Context, string, int64, int64) error
}

func closeSide(lots int64) int64 {
	if lots > 0 {
		return -1
	}
	return 1
}
func size(lots int64) int64 {
	if lots < 0 {
		return -lots
	}
	return lots
}
func wellFormed(p Position) bool {
	return p.Lots != 0 && size(p.Lots) > 0 && p.Entry > 0 && p.Leverage > 0 && p.Leverage <= guard.MaxLeverage
}
func losing(p Position, price int64) bool {
	return price > 0 && (p.Lots > 0 && price < p.Entry || p.Lots < 0 && price > p.Entry)
}
func goodStop(p Position, t Trigger) bool {
	return t.Stop && t.ReduceOnly && t.Side == closeSide(p.Lots) && t.Lots >= size(p.Lots) && losing(p, t.Price)
}

// Protected reports whether an authoritative stop covers the entire position.
func Protected(s Snapshot) bool {
	if s.Position.Lots == 0 {
		return true
	}
	if !wellFormed(s.Position) {
		return false
	}
	for _, t := range s.Triggers {
		if goodStop(s.Position, t) {
			return true
		}
	}
	return false
}

// StopFor returns the wanted stop when it is on the losing side of the position
// and not beyond the crash stop, and the crash stop otherwise.
func StopFor(p Position, wanted int64) int64 {
	direction := -closeSide(p.Lots)
	crash := guard.CrashStop(direction, p.Entry, p.Leverage)
	if !losing(p, wanted) || direction*(wanted-crash) < 0 {
		return crash
	}
	return wanted
}

const retryEvery = 100 * time.Millisecond

// ReadSnapshot repeats a failed account reading until the context ends.
func ReadSnapshot(ctx context.Context, x Exchange) (Snapshot, error) {
	for {
		snap, err := x.Snapshot(ctx)
		if err == nil {
			return snap, nil
		}
		select {
		case <-ctx.Done():
			return Snapshot{}, err
		case <-time.After(retryEvery):
		}
	}
}

// Time limits of Ensure. One request may take about half a second, and a reading
// needs three of them.
const (
	stopTimeout  = 5 * time.Second // reading, stop and its confirmation
	checkTimeout = 2 * time.Second
	closeTimeout = 4 * time.Second
)

// Ensure gives a position that has no known stop its stop, or closes it. It
// installs the new stop before canceling any superseded Tetik stops. If the
// position has changed since the caller read it, the real one is protected. If
// the account is unreadable, the stop is sent for the position of the caller.
// A failed target or superseded-order cancellation never removes protection.
func Ensure(ctx context.Context, x Exchange, p Position, stop, target int64) error {
	return ensure(ctx, x, p, stop, target, false)
}

// Adjust is Ensure for a position that was just seen with a stop. It never closes
// the position only because the account is unreadable.
func Adjust(ctx context.Context, x Exchange, p Position, stop, target int64) error {
	return ensure(ctx, x, p, stop, target, true)
}

func ensure(ctx context.Context, x Exchange, p Position, stop, target int64, protected bool) error {
	if !wellFormed(p) || !losing(p, stop) {
		return errors.New("invalid protective stop")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout+checkTimeout+closeTimeout)
	defer cancel()
	attemptCtx, stopAttempts := context.WithTimeout(ctx, stopTimeout)
	defer stopAttempts()
	readCtx, stopReading := context.WithTimeout(attemptCtx, checkTimeout)
	snap, err := ReadSnapshot(readCtx, x)
	stopReading()
	if err != nil {
		if protected {
			return fmt.Errorf("position unreadable, the known stop was kept: %w", err)
		}
		snap = Snapshot{Position: p}
	}
	if snap.Position.Lots == 0 {
		return errors.New("position closed during protection")
	}
	if snap.Position != p {
		// Protect what is really open. The wanted stop and target stay only when
		// they fit the new position.
		if !wellFormed(snap.Position) {
			side, lots := closeSide(snap.Position.Lots), size(snap.Position.Lots)
			return errors.Join(errors.New("position changed to an invalid one; reduce-only close sent"), x.Close(ctx, fmt.Sprintf("cl-%x", lots), side, lots))
		}
		if (snap.Position.Lots > 0) != (p.Lots > 0) {
			target = 0
		}
		p = snap.Position
		stop = StopFor(p, stop)
	}
	lots, side := size(p.Lots), closeSide(p.Lots)
	prefix := func(kind string, price int64) string { return fmt.Sprintf("%s-%x-%x", kind, lots, price) }
	stopRequest := Trigger{ID: prefix("sl", stop), Side: side, Lots: lots, Price: stop, Stop: true, ReduceOnly: true}
	install := func(t Trigger, kind string) error {
		for _, old := range snap.Triggers {
			if old == t {
				return nil
			}
		}
		err := x.PlaceTrigger(attemptCtx, t)
		if err != nil && t.Stop && attemptCtx.Err() == nil {
			err = x.PlaceTrigger(attemptCtx, t)
		}
		if err != nil {
			return err
		}
		for _, old := range snap.Triggers {
			if old.ID != t.ID && strings.HasPrefix(old.ID, kind+"-") {
				_ = x.Cancel(ctx, old.ID)
			}
		}
		return nil
	}
	if err := install(stopRequest, "sl"); err != nil {
		check, stopCheck := context.WithTimeout(ctx, checkTimeout)
		latest, readErr := ReadSnapshot(check, x)
		stopCheck()
		if readErr == nil && latest.Position == p && slices.Contains(latest.Triggers, stopRequest) {
			return nil // confirmed late
		}
		if readErr == nil && (latest.Position.Lots == 0 || Protected(latest)) {
			return errors.Join(errors.New("requested stop was not confirmed; position is already flat or protected"), err)
		}
		if readErr != nil && protected {
			return errors.Join(errors.New("requested stop was not confirmed; the known stop was kept"), err, readErr)
		}
		closeErr := x.Close(ctx, prefix("cl", p.Entry), side, lots)
		return errors.Join(errors.New("protective stop placement failed"), err, readErr, closeErr)
	}
	if target > 0 && (p.Lots > 0 && target > p.Entry || p.Lots < 0 && target < p.Entry) {
		_ = install(Trigger{ID: prefix("tp", target), Side: side, Lots: lots, Price: target, ReduceOnly: true}, "tp")
	}
	return nil
}

// Watchdog is a sequential polling state machine, separate from model execution.
type Watchdog struct {
	previous         Position
	unprotectedSince time.Time
}

// Poll cancels only resting entry IDs on a stale heartbeat, and protects a
// naked position after the configured grace interval even if the core is alive.
func (w *Watchdog) Poll(ctx context.Context, x Exchange, now, heartbeat time.Time, staleAfter, nakedAfter time.Duration) error {
	s, err := x.Snapshot(ctx)
	if err != nil {
		return err
	}
	var result error
	if heartbeat.IsZero() || heartbeat.After(now) || now.Sub(heartbeat) > staleAfter {
		for _, id := range s.RegularIDs {
			if strings.HasPrefix(id, "ent-") {
				result = errors.Join(result, x.Cancel(ctx, id))
			}
		}
	}
	if Protected(s) {
		w.previous = Position{}
		w.unprotectedSince = time.Time{}
		return result
	}
	p := s.Position
	if p != w.previous || w.unprotectedSince.IsZero() || now.Before(w.unprotectedSince) {
		w.previous = p
		w.unprotectedSince = now
		return result
	}
	if now.Sub(w.unprotectedSince) < nakedAfter {
		return result
	}
	if !wellFormed(p) {
		return errors.Join(result, errors.New("invalid unprotected position"))
	}
	stop := guard.CrashStop(-closeSide(p.Lots), p.Entry, p.Leverage)
	return errors.Join(result, Ensure(ctx, x, p, stop, 0))
}
