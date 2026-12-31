package binance

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"tetik/internal/execution"
	"tetik/internal/fixed"
	"tetik/internal/guard"
)

// DemoExecution adds the demo-only maker contract to the protective adapter.
// It is not registered as a production exchange or available to model tools.
type demoAdapter = Demo

type DemoExecution struct {
	*demoAdapter
	journal *entryJournal
	mu      sync.Mutex
	brake   func(context.Context) error // the owner's halt, checked last before an entry
	broken  atomic.Bool                 // a halt or journal step could not be saved

	// What is known about the active trade when no reading works. One goroutine
	// owns the trade, so these need no lock.
	filled  int64 // entry lots that have filled
	covered int64 // lots under a stop that was confirmed or seen
	seen    bool  // covered is known; otherwise the journal is asked
}

var _ execution.Exchange = (*DemoExecution)(nil)

type entryWire struct {
	ID           int64  `json:"orderId"`
	Symbol       string `json:"symbol"`
	ClientID     string `json:"clientOrderId"`
	Status       string `json:"status"`
	TIF          string `json:"timeInForce"`
	Type         string `json:"type"`
	Side         string `json:"side"`
	PositionSide string `json:"positionSide"`
	Executed     string `json:"executedQty"`
	Quantity     string `json:"origQty"`
	Price        string `json:"price"`
	ReduceOnly   *bool  `json:"reduceOnly"`
}

func decodeEntry(w entryWire, id string) (execution.EntryState, error) {
	invalid := errors.New("invalid demo entry acknowledgment")
	empty := execution.EntryState{}
	if w.ID <= 0 || w.Symbol != guard.Symbol || w.ClientID != id || w.TIF != "GTX" || w.Type != "LIMIT" || modelSide(w.Side) == 0 || w.PositionSide != "BOTH" || w.ReduceOnly == nil || *w.ReduceOnly {
		return empty, invalid
	}
	qty, e1 := fixed.Parse(w.Executed, 3)
	original, e2 := fixed.Parse(w.Quantity, 3)
	price, e3 := fixed.Parse(w.Price, 1)
	if e1 != nil || e2 != nil || e3 != nil || price <= 0 || original <= 0 || qty < 0 || qty > original {
		return empty, invalid
	}
	s := execution.EntryState{FilledLots: qty, ExchangeID: w.ID}
	switch w.Status {
	case "NEW":
		s.Resting = true
		if qty != 0 {
			return empty, invalid
		}
	case "PARTIALLY_FILLED":
		s.Resting = true
		if qty <= 0 || qty == original {
			return empty, invalid
		}
	case "FILLED":
		if qty != original {
			return empty, invalid
		}
	case "CANCELED", "EXPIRED", "EXPIRED_IN_MATCH", "REJECTED":
	default:
		return empty, invalid
	}
	return s, nil
}

func validEntryID(id string) bool {
	return strings.HasPrefix(id, "ent-") && len(id) > 4 && validateID(id)
}

// SetBrake sets the check that runs after every other one, directly before an
// entry is saved and sent.
func (d *DemoExecution) SetBrake(check func(context.Context) error) { d.brake = check }

// SubmitPostOnly performs exactly one signed demo write. Leverage and margin
// mode are not changed implicitly; account policy is a separate prerequisite.
// An error with execution.ErrNotSent means that no order left this process.
func (d *DemoExecution) SubmitPostOnly(ctx context.Context, id string, o guard.Order) (execution.EntryState, error) {
	var empty execution.EntryState
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.prepareEntry(ctx, id, o); err != nil {
		return empty, fmt.Errorf("%w: %w", execution.ErrNotSent, err)
	}
	v := symbolValues()
	v.Set("side", wireSide(o.Direction))
	v.Set("positionSide", "BOTH")
	v.Set("type", "LIMIT")
	v.Set("timeInForce", "GTX")
	v.Set("newClientOrderId", id)
	v.Set("quantity", fixed.Format(o.Lots, 3))
	v.Set("price", fixed.Format(o.Entry, 1))
	var wire entryWire
	if err := d.signed(ctx, http.MethodPost, "/fapi/v1/order", v, &wire); err != nil {
		var response apiError
		if errors.As(err, &response) && response.Code == -5022 {
			// Preserve the staged journal and lookup requirement on any POST error.
			return empty, errors.Join(execution.ErrPostOnlyRejected, err)
		}
		return empty, err
	}
	if wire.Side != wireSide(o.Direction) || !equalsUnits(wire.Quantity, 3, o.Lots) || !equalsUnits(wire.Price, 1, o.Entry) {
		return empty, errors.New("demo entry does not match submission")
	}
	s, err := decodeEntry(wire, id)
	d.filled = max(d.filled, s.FilledLots)
	return s, err
}

// prepareEntry checks everything that can refuse an entry, then saves the intent.
func (d *DemoExecution) prepareEntry(ctx context.Context, id string, o guard.Order) error {
	if d.journal == nil {
		return errors.New("demo entry requires a durable journal")
	}
	if !validEntryID(id) || o.Entry <= 0 || o.Lots <= 0 || wireSide(o.Direction) == "" || o.Kind != "post_only" && o.Kind != "limit" || o.Leverage == 0 || o.Leverage > guard.MaxLeverage {
		return errors.New("invalid demo post-only order")
	}
	if reason, err := d.journal.halted(ctx); err != nil {
		return err
	} else if reason != "" || d.broken.Load() {
		return fmt.Errorf("demo entries are halted until the owner clears it: %s", reason)
	}
	recovered, err := d.recover(ctx)
	if err != nil {
		return err
	}
	if recovered.ID != "" {
		return errors.New("demo journal requires a clean reconciliation before entry")
	}
	var positions []struct {
		Symbol   string `json:"symbol"`
		Side     string `json:"positionSide"`
		Mode     string `json:"marginType"`
		Amount   string `json:"positionAmt"`
		Leverage string `json:"leverage"`
	}
	if err := d.signed(ctx, http.MethodGet, "/fapi/v2/positionRisk", symbolValues(), &positions); err != nil {
		return err
	}
	if len(positions) != 1 || positions[0].Symbol != guard.Symbol || positions[0].Side != "BOTH" || positions[0].Mode != "isolated" || !equalsUnits(positions[0].Amount, 3, 0) || positions[0].Leverage != strconv.FormatUint(uint64(o.Leverage), 10) {
		return errors.New("demo entry requires flat isolated one-way account at requested leverage")
	}
	if recovered.Snapshot.Position.Lots != 0 || len(recovered.Snapshot.RegularIDs) != 0 || len(recovered.Snapshot.Triggers) != 0 {
		return errors.New("demo entry requires a clean BTCUSDT account")
	}
	if err := d.checkEntryAccount(ctx, o); err != nil {
		return err
	}
	if err := d.checkMakerQuote(ctx, o); err != nil {
		return err
	}
	if d.brake != nil {
		if err := d.brake(ctx); err != nil {
			return err
		}
	}
	return d.journal.stage(ctx, id, o, d.now().UnixMilli())
}

func equalsUnits(value string, decimals int, expected int64) bool {
	n, err := fixed.Parse(value, decimals)
	return err == nil && n == expected
}

// LookupEntry resolves ambiguous acknowledgment by client ID. A not-found
// response immediately after a write cannot prove the write never happened.
func (d *DemoExecution) LookupEntry(ctx context.Context, id string) (execution.EntryState, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.journal == nil {
		return execution.EntryState{}, false, errors.New("demo lookup requires a durable journal")
	}
	o, err := d.journal.order(ctx, id)
	if err != nil {
		return execution.EntryState{}, false, err
	}
	s, err := d.lookup(ctx, id, o)
	return s, err == nil, err
}

func (d *DemoExecution) lookup(ctx context.Context, id string, o guard.Order) (execution.EntryState, error) {
	var empty execution.EntryState
	if !validEntryID(id) {
		return empty, errors.New("invalid demo entry identifier")
	}
	v := symbolValues()
	v.Set("origClientOrderId", id)
	var wire entryWire
	if err := d.signed(ctx, http.MethodGet, "/fapi/v1/order", v, &wire); err != nil {
		return empty, err
	}
	if wire.Side != wireSide(o.Direction) || !equalsUnits(wire.Quantity, 3, o.Lots) || !equalsUnits(wire.Price, 1, o.Entry) {
		return empty, errors.New("demo lookup does not match original intent")
	}
	s, err := decodeEntry(wire, id)
	d.filled = max(d.filled, s.FilledLots)
	return s, err
}
