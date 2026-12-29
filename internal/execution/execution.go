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

// ErrNotSent marks a refusal before the entry left this process. Every other
// submission error means that the outcome is unknown.
var ErrNotSent = errors.New("entry not sent")

// Never substitute market or ordinary limit orders for missing maker support.
var ErrPostOnlyUnsupported = errors.New("post_only_unsupported")
var ErrPostOnlyRejected = errors.New("post_only_rejected_5022")
var ErrProtectionSlow = errors.New("protection_deadline_slow")

// The timing alarm is distinct from the longer cleanup timeout. Keep trying
// protection even after the alarm threshold has been exceeded.
const protectionDeadline = 2 * time.Second

// Exchange implements atomic exchange-side post-only submission and idempotent
// client IDs. Lookup must distinguish a proven absence from an unknown outcome.
// Halt durably refuses new entries until the owner clears it.
type Exchange interface {
	protection.Exchange
	SubmitPostOnly(context.Context, string, guard.Order) (EntryState, error)
	LookupEntry(context.Context, string) (EntryState, bool, error)
	Halt(context.Context, string) error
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
func New(adapter protection.Exchange, state StateSource, gate *guard.Gate, p *guard.Preflight, now func() time.Time) (*Executor, error) {
	x, ok := adapter.(Exchange)
	if !ok {
		return nil, ErrPostOnlyUnsupported
	}
	if x == nil || state == nil || gate == nil || p == nil || now == nil {
		return nil, errors.New("incomplete execution dependencies")
	}
	return &Executor{x: x, state: state, gate: gate, preflight: p, now: now}, nil
}

// halt latches the guard and records the reason durably. After a fill it runs
// last, so that it never delays the protection.
func (e *Executor) halt(ctx context.Context, reason string) error {
	e.gate.Halt()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return e.x.Halt(ctx, reason)
}

// Halt latches the guard and cancels resting entries, never protection orders.
func (e *Executor) Halt(ctx context.Context, reason string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	errs := e.halt(ctx, reason)
	snap, err := e.x.Snapshot(ctx)
	if err != nil {
		return errors.Join(errs, err)
	}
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
	if !validID(id) {
		return errors.New("client_id_invalid")
	}
	if o.Kind != "post_only" && o.Kind != "limit" || o.Direction != 1 && o.Direction != -1 {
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
	v := e.gate.Admit(ctx, call, state.Account, state.Market, state.Policy)
	if !v.Allowed() {
		return fmt.Errorf("entry denied: %s", v.Clause)
	}
	if v.Qty != 0 {
		if v.Qty < 0 || v.Qty > o.Lots {
			return errors.New("invalid guard quantity")
		}
		o.Lots = v.Qty
	}
	if o.Direction > 0 && o.Entry >= state.Market.Ask || o.Direction < 0 && o.Entry <= state.Market.Bid {
		return errors.New("entry_would_cross")
	}
	entry, submitErr := e.x.SubmitPostOnly(ctx, id, o)
	if errors.Is(submitErr, ErrNotSent) {
		return submitErr
	}
	if submitErr != nil {
		var found bool
		entry, found, err = e.x.LookupEntry(ctx, id)
		if err != nil {
			return errors.Join(errors.New("entry outcome unknown; gate halted"), submitErr, err, e.halt(ctx, "entry outcome unknown"))
		}
		if !found {
			return submitErr
		}
	}
	if entry.FilledLots < 0 || entry.FilledLots > o.Lots {
		return errors.Join(errors.New("invalid exchange fill quantity; gate halted"), e.halt(ctx, "invalid fill quantity"))
	}
	if entry.FilledLots == 0 {
		if !entry.Resting {
			return errors.Join(errors.New("no active entry or fill confirmed"), submitErr, e.halt(ctx, "entry rejected or inactive"))
		}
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

// protectFill returns nil only when the exchange confirmed a stop for the whole
// filled position. Any other end halts, after a stop for the position that is
// really open or a reduce-only close has been tried.
func (e *Executor) protectFill(ctx context.Context, id string, o guard.Order, entry EntryState) (err error) {
	// Critical protection must finish under its own short deadline if the
	// controller was canceled just after the exchange reported the fill.
	started := e.now()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	defer func() {
		if elapsed := e.now().Sub(started); elapsed < 0 || elapsed > protectionDeadline {
			err = errors.Join(err, fmt.Errorf("%w: elapsed %v", ErrProtectionSlow, elapsed))
		}
		if err != nil {
			err = errors.Join(err, e.halt(ctx, "fill not protected as ordered"))
		}
	}()
	var cancelErr error
	if entry.Resting {
		short, stop := context.WithTimeout(ctx, readTimeout)
		cancelErr = e.x.Cancel(short, id)
		stop()
	}
	expected := func(p protection.Position) bool {
		lots := p.Lots * o.Direction
		return lots >= entry.FilledLots && lots <= o.Lots && p.Leverage == o.Leverage
	}
	p, readErr := e.readFill(ctx, expected)
	switch {
	case readErr != nil || p.Lots == 0:
		return errors.Join(protection.ErrUnprotected, cancelErr, readErr, errors.New("fill not visible in the account; reduce-only close sent"), e.x.Close(ctx, "cl-"+id[len("ent-"):], -o.Direction, entry.FilledLots))
	case p.Entry <= 0 || p.Leverage == 0 || p.Leverage > guard.MaxLeverage:
		side, lots := int64(-1), p.Lots
		if lots < 0 {
			side, lots = 1, -lots
		}
		return errors.Join(protection.ErrUnprotected, cancelErr, errors.New("invalid position after a fill; reduce-only close sent"), e.x.Close(ctx, "cl-"+id[len("ent-"):], side, lots))
	case !expected(p):
		return errors.Join(cancelErr, errors.New("unexpected fill direction, size or leverage"), protection.Ensure(ctx, e.x, p, protection.StopFor(p, o.Stop), 0))
	}
	return errors.Join(cancelErr, protection.Ensure(ctx, e.x, p, protection.StopFor(p, o.Stop), o.Target))
}

// readTimeout bounds each step before the stop is sent.
const readTimeout = 2 * time.Second

// readFill reads the account until it shows the fill, for a short fixed time.
// It then returns the last good reading, or an error if there was none.
func (e *Executor) readFill(ctx context.Context, expected func(protection.Position) bool) (protection.Position, error) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	var last protection.Position
	var err error
	for good := false; ; {
		snap, readErr := e.x.Snapshot(ctx)
		if readErr == nil {
			last, good, err = snap.Position, true, nil
			if expected(last) {
				return last, nil
			}
		} else if !good {
			err = readErr
		}
		select {
		case <-ctx.Done():
			return last, err
		case <-time.After(100 * time.Millisecond):
		}
	}
}
