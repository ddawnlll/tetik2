// Package execution coordinates entry admission, maker fills and stop installation.
package execution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"tetik/internal/guard"
	"tetik/internal/protection"
)

// EntryState describes an entry as acknowledged by the exchange.
type EntryState struct {
	Resting    bool
	FilledLots int64
	ExchangeID int64
}

// Exchange implements atomic exchange-side post-only submission and idempotent
// client IDs. Lookup must distinguish a proven absence from an unknown outcome.
type Exchange interface {
	protection.Exchange
	SubmitPostOnly(context.Context, string, guard.Order) (EntryState, error)
	LookupEntry(context.Context, string) (EntryState, bool, error)
}

// State is the latest authoritative admission view produced by the runtime.
type State struct {
	Version uint64
	Account guard.Account
	Market  guard.Market
	Policy  guard.Policy
}

// StateSource reads a versioned, consistent view, never guesses missing fields.
type StateSource interface {
	State(context.Context) (State, error)
}

// Executor serializes entry dispatch and owner halts. One runtime owns it.
type Executor struct {
	mu        sync.Mutex
	x         Exchange
	state     StateSource
	gate      *guard.Gate
	preflight *guard.Preflight
	now       func() time.Time
}

// New creates an executor without making a network call.
func New(x Exchange, state StateSource, gate *guard.Gate, p *guard.Preflight, now func() time.Time) (*Executor, error) {
	if x == nil || state == nil || gate == nil || p == nil || now == nil {
		return nil, errors.New("incomplete execution dependencies")
	}
	return &Executor{x: x, state: state, gate: gate, preflight: p, now: now}, nil
}

// Halt latches the guard and cancels resting entries, never protection orders.
func (e *Executor) Halt(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.gate.Halt()
	snap, err := e.x.Snapshot(ctx)
	if err != nil {
		return err
	}
	var errs error
	for _, id := range snap.RegularIDs {
		if strings.HasPrefix(id, "ent-") {
			errs = errors.Join(errs, e.x.Cancel(ctx, id))
		}
	}
	return errs
}

func validID(id string) bool {
	if len(id) < 5 || len(id) > 36 || !strings.HasPrefix(id, "ent-") {
		return false
	}
	for _, r := range id {
		if r != '-' && r != '_' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}

func makeCall(o guard.Order) (guard.Call, error) {
	side := "buy"
	if o.Direction < 0 {
		side = "sell"
	}
	vals := map[string]any{"side": side, "symbol": guard.Symbol, "qty_lots": o.Lots, "leverage": o.Leverage, "price": o.Entry}
	if o.Stop != 0 {
		vals["stop_price"] = o.Stop
	}
	if o.Target != 0 {
		vals["take_profit"] = o.Target
	}
	buf, err := json.Marshal(vals)
	if err != nil {
		return guard.Call{}, err
	}
	c := guard.Call{Tool: "place_order"}
	err = json.Unmarshal(buf, &c.Args)
	return c, err
}

// Enter validates a fresh exact preflight, rejects crossing quotes and submits
// exactly once. Ambiguous responses are reconciled by client ID, not retried.
func (e *Executor) Enter(ctx context.Context, id string, o guard.Order, version uint64) error {
	if !validID(id) || o.Kind != "post_only" && o.Kind != "limit" || o.Direction != 1 && o.Direction != -1 {
		return errors.New("invalid post-only entry")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	state, err := e.state.State(ctx)
	if err != nil {
		return err
	}
	if state.Version != version {
		return errors.New("stale_state_version")
	}
	if state.Account.Position != 0 {
		return errors.New("position_already_open")
	}
	snap, err := e.x.Snapshot(ctx)
	if err != nil {
		return err
	}
	if snap.Position.Lots != 0 {
		return errors.New("position_already_open")
	}
	for _, known := range snap.RegularIDs {
		if strings.HasPrefix(known, "ent-") {
			return errors.New("entry_already_resting")
		}
	}
	if !e.preflight.Take(o, version, e.now()) {
		return errors.New("preflight_required")
	}
	call, err := makeCall(o)
	if err != nil {
		return err
	}
	if v := e.gate.Admit(ctx, call, state.Account, state.Market, state.Policy); !v.Allowed() {
		return fmt.Errorf("entry denied: %s", v.Clause)
	}
	if o.Direction > 0 && o.Entry >= state.Market.Ask || o.Direction < 0 && o.Entry <= state.Market.Bid {
		return errors.New("entry_would_cross")
	}
	entry, submitErr := e.x.SubmitPostOnly(ctx, id, o)
	if submitErr != nil {
		var found bool
		entry, found, err = e.x.LookupEntry(ctx, id)
		if err != nil {
			e.gate.Halt()
			return errors.Join(errors.New("entry outcome unknown; gate halted"), submitErr, err)
		}
		if !found {
			return submitErr
		}
	}
	if entry.FilledLots < 0 || entry.FilledLots > o.Lots {
		e.gate.Halt()
		return errors.New("invalid exchange fill quantity; gate halted")
	}
	if entry.FilledLots == 0 {
		return nil
	}
	return e.protectFill(ctx, id, o, entry)
}

// ProtectFill handles an asynchronous fill on a previously admitted maker order.
// The caller must supply the durable original admitted order, never model input.
func (e *Executor) ProtectFill(ctx context.Context, id string, o guard.Order, entry EntryState) error {
	if !validID(id) || entry.FilledLots <= 0 || entry.FilledLots > o.Lots || o.Direction != 1 && o.Direction != -1 || o.Leverage == 0 || o.Leverage > guard.MaxLeverage {
		return errors.New("invalid fill report")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.protectFill(ctx, id, o, entry)
}

func (e *Executor) protectFill(ctx context.Context, id string, o guard.Order, entry EntryState) error {
	// Critical protection must finish under its own short deadline if the
	// controller was canceled just after the exchange reported the fill.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var cancelErr error
	if entry.Resting {
		cancelErr = e.x.Cancel(ctx, id)
		if cancelErr != nil {
			e.gate.Halt()
		}
	}
	snap, err := e.x.Snapshot(ctx)
	if err != nil {
		e.gate.Halt()
		return errors.Join(cancelErr, err)
	}
	p := snap.Position
	if p.Lots == 0 {
		e.gate.Halt()
		return errors.Join(cancelErr, errors.New("fill missing from snapshot; gate halted"))
	}
	if p.Lots > 0 && o.Direction != 1 || p.Lots < 0 && o.Direction != -1 {
		e.gate.Halt()
		return errors.Join(cancelErr, errors.New("unexpected fill direction"))
	}
	if p.Lots < -o.Lots || p.Lots > o.Lots || p.Leverage != o.Leverage {
		e.gate.Halt()
		return errors.Join(cancelErr, errors.New("unexpected fill size or leverage; gate halted"))
	}
	stop := o.Stop
	if stop == 0 || o.Direction > 0 && stop >= p.Entry || o.Direction < 0 && stop <= p.Entry {
		stop = guard.CrashStop(o.Direction, p.Entry, p.Leverage)
	}
	protectErr := protection.Ensure(ctx, e.x, p, stop, o.Target)
	if protectErr != nil {
		e.gate.Halt()
	}
	return errors.Join(cancelErr, protectErr)
}
