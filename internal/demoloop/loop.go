package demoloop

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	cfgpkg "tetik/internal/config"
	"tetik/internal/guard"
)

// ConfirmFirstNTrades enforces --confirm-each by default for the first 10 demo trades.
const ConfirmFirstNTrades = 10

// Decision is an agent entry proposal entering the demo loop.
type Decision struct {
	TradeID       string
	Reason        string
	Order         guard.Order
	StateVersion  uint64
	Account       guard.Account
	Market        guard.Market
	Policy        guard.Policy
	PreflightView guard.PreflightView
}

// Confirmer asks the owner to approve a demo entry (via CLI or Telegram).
type Confirmer interface {
	Confirm(ctx context.Context, summary string) (bool, error)
}

// CLIConfirmer prompts the owner on out and reads y/yes from in.
type CLIConfirmer struct {
	In  io.Reader
	Out io.Writer
}

// Confirm writes the trade summary and requires an explicit "y" or "yes" response.
func (c CLIConfirmer) Confirm(_ context.Context, summary string) (bool, error) {
	if c.In == nil || c.Out == nil {
		return false, errors.New("CLI confirmer requires non-nil reader and writer")
	}
	if _, err := fmt.Fprintf(c.Out, "CONFIRM DEMO ENTRY? %s [y/N]: ", summary); err != nil {
		return false, err
	}
	sc := bufio.NewScanner(c.In)
	if !sc.Scan() {
		if err := sc.Err(); err != nil {
			return false, err
		}
		return false, nil
	}
	ans := strings.ToLower(strings.TrimSpace(sc.Text()))
	return ans == "y" || ans == "yes", nil
}

// TelegramConfirmer delegates owner confirmation to a Telegram send/wait callback.
type TelegramConfirmer struct {
	Ask func(ctx context.Context, summary string) (bool, error)
}

// Confirm invokes the Telegram callback and fails closed if nil.
func (t TelegramConfirmer) Confirm(ctx context.Context, summary string) (bool, error) {
	if t.Ask == nil {
		return false, errors.New("telegram confirmer callback not configured")
	}
	return t.Ask(ctx, summary)
}

// Loop coordinates the serialized, journaled signed demo entry sequence.
type Loop struct {
	mu                 sync.Mutex
	exchange           Exchange
	journal            *Journal
	gate               *guard.Gate
	preflight          *guard.Preflight
	demoCfg            cfgpkg.DemoLoopConfig
	confirmer          Confirmer
	now                func() time.Time
	pollInterval       time.Duration
	protectionDeadline time.Duration
	makerTimeout       time.Duration
	reconciled         bool
}

// Options configures a Loop instance.
type Options struct {
	Exchange           Exchange
	Journal            *Journal
	Gate               *guard.Gate
	Preflight          *guard.Preflight
	DemoCfg            cfgpkg.DemoLoopConfig
	Confirmer          Confirmer
	Now                func() time.Time
	PollInterval       time.Duration
	ProtectionDeadline time.Duration
	MakerTimeout       time.Duration
}

// NewLoop constructs a Loop without making network calls.
func NewLoop(opts Options) (*Loop, error) {
	if opts.Exchange == nil || opts.Journal == nil || opts.Gate == nil || opts.Preflight == nil {
		return nil, errors.New("demo loop requires exchange, journal, gate, and preflight")
	}
	now := opts.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	poll := opts.PollInterval
	if poll <= 0 {
		poll = 20 * time.Millisecond
	}
	prot := opts.ProtectionDeadline
	if prot <= 0 {
		prot = opts.DemoCfg.ProtectionDeadline
	}
	if prot <= 0 {
		prot = 5 * time.Second
	}
	maker := opts.MakerTimeout
	if maker <= 0 {
		maker = opts.DemoCfg.MakerTimeout
	}
	if maker <= 0 {
		maker = 20 * time.Second
	}
	return &Loop{
		exchange:           opts.Exchange,
		journal:            opts.Journal,
		gate:               opts.Gate,
		preflight:          opts.Preflight,
		demoCfg:            opts.DemoCfg,
		confirmer:          opts.Confirmer,
		now:                now,
		pollInterval:       poll,
		protectionDeadline: prot,
		makerTimeout:       maker,
	}, nil
}

// Startup verifies BTCUSDT-only, isolated, one-way account state and runs crash-restart reconciliation.
func (l *Loop) Startup(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.exchange.VerifyAccount(ctx); err != nil {
		_ = l.journal.Append(ctx, l.now(), "", "startup_verify_failed", "", map[string]any{"error": err.Error()})
		return fmt.Errorf("startup account verification failed: %w", err)
	}
	if err := l.journal.Append(ctx, l.now(), "", "startup_verified", "", map[string]any{"symbol": guard.Symbol, "margin": "isolated", "mode": "one_way"}); err != nil {
		return err
	}
	return l.reconcileLocked(ctx)
}

// Reconcile compares exchange state against the durable journal:
// - Position without a stop => place & confirm stop FIRST (or flatten + halt on failure).
// - Unknown open order => cancel unknown order AND halt.
func (l *Loop) Reconcile(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reconcileLocked(ctx)
}

func (l *Loop) reconcileLocked(ctx context.Context) error {
	snap, err := l.exchange.Snapshot(ctx)
	if err != nil {
		return fmt.Errorf("reconcile snapshot: %w", err)
	}
	active, err := l.journal.ActiveTrade(ctx)
	if err != nil {
		return fmt.Errorf("reconcile journal: %w", err)
	}

	// 1. Check for unknown open orders -> cancel and halt.
	var unknownIDs []string
	for _, o := range snap.OpenOrders {
		known, err := l.journal.KnownClientID(ctx, o.ClientID)
		if err != nil {
			return err
		}
		if !known {
			unknownIDs = append(unknownIDs, o.ClientID)
		}
	}
	if len(unknownIDs) > 0 {
		for _, id := range unknownIDs {
			_ = l.exchange.CancelOrder(ctx, id)
		}
		reason := fmt.Sprintf("unknown_order_reconcile:%s", strings.Join(unknownIDs, ","))
		_ = l.haltLocked(ctx, reason)
		l.reconciled = true
		return fmt.Errorf("reconcile halted: cancelled unknown order(s) %v", unknownIDs)
	}

	// 2. Position without a protective stop -> place stop FIRST!
	if len(snap.Positions) > 1 {
		_ = l.haltLocked(ctx, "multiple_positions")
		return errors.New("reconcile halted: multiple open positions")
	}
	if len(snap.Positions) == 1 {
		pos := snap.Positions[0]
		if pos.Symbol != guard.Symbol {
			_ = l.haltLocked(ctx, "non_btcusdt_position")
			return fmt.Errorf("reconcile halted: unexpected symbol %s", pos.Symbol)
		}
		absLots := abs64(pos.Lots)
		closeSide := int64(-1)
		if pos.Lots < 0 {
			closeSide = 1
		}
		if !hasCoveringStop(snap.Stops, closeSide, absLots) {
			stopTicks := guard.CrashStop(sign64(pos.Lots), pos.EntryTicks, pos.Leverage)
			tradeID := "reconcile"
			clientID := "ent-reconcile"
			if active != nil {
				tradeID = active.TradeID
				clientID = active.ClientOrderID
				if validStopForPosition(pos, active.Order.Stop) {
					stopTicks = active.Order.Stop
				}
			}
			stopID := DeterministicStopID(clientID, absLots, stopTicks)
			_ = l.journal.Append(ctx, l.now(), tradeID, "reconcile_place_stop", stopID, map[string]any{
				"lots": absLots, "stop_ticks": stopTicks, "close_side": closeSide,
			})
			protCtx, cancel := context.WithTimeout(ctx, l.protectionDeadline)
			_, stopErr := l.exchange.PlaceStopMarket(protCtx, stopID, closeSide, absLots, stopTicks)
			cancel()
			if stopErr != nil {
				flattenID := DeterministicFlattenID(clientID, absLots)
				_ = l.journal.Append(ctx, l.now(), tradeID, "reconcile_stop_failed_flatten", flattenID, map[string]any{"error": stopErr.Error()})
				_ = l.exchange.FlattenReduceOnly(ctx, flattenID, closeSide, absLots)
				_ = l.haltLocked(ctx, "reconcile_stop_failed")
				return fmt.Errorf("reconcile stop failed (flattened and halted): %w", stopErr)
			}
			_ = l.journal.Append(ctx, l.now(), tradeID, "reconcile_stop_confirmed", stopID, map[string]any{
				"lots": absLots, "stop_ticks": stopTicks,
			})
			if active != nil {
				active.StopClientID = stopID
				active.FilledLots = absLots
				active.StopConfirmed = true
				active.Status = "PROTECTED"
				_ = l.journal.UpdateTrade(ctx, l.now(), *active)
			}
		}
	} else if active != nil && len(snap.OpenOrders) == 0 {
		// Position is flat and no resting entry order remains: settle active journal entry.
		active.Status = "CLOSED"
		_ = l.journal.UpdateTrade(ctx, l.now(), *active)
	}

	// Sync halt latch from durable journal.
	if halted, _, err := l.journal.Halted(ctx); err == nil && halted {
		l.gate.Halt()
	}
	l.reconciled = true
	return nil
}

// RequiresConfirm reports whether owner confirmation is required for the next demo entry.
// Default ON for the first 10 demo trades; only the owner can turn it off in config/tetik.toml.
func (l *Loop) RequiresConfirm(ctx context.Context) (bool, error) {
	if l.demoCfg.ConfirmEachExplicitly && !l.demoCfg.ConfirmEach {
		return false, nil
	}
	completed, err := l.journal.CompletedTrades(ctx)
	if err != nil {
		return true, err
	}
	if completed < ConfirmFirstNTrades {
		return true, nil
	}
	return l.demoCfg.ConfirmEach, nil
}

// Halt latches the guard, persists halt in the journal, cancels any pending entry orders,
// and LEAVES protective stops in place.
func (l *Loop) Halt(ctx context.Context, reason string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.haltLocked(ctx, reason)
}

func (l *Loop) haltLocked(ctx context.Context, reason string) error {
	l.gate.Halt()
	if err := l.journal.SetHalted(ctx, reason); err != nil {
		return err
	}
	_ = l.journal.Append(ctx, l.now(), "", "halted", "", map[string]any{"reason": reason})
	snap, err := l.exchange.Snapshot(ctx)
	if err != nil {
		return err
	}
	var errs error
	for _, o := range snap.OpenOrders {
		if strings.HasPrefix(o.ClientID, "ent-") {
			if cerr := l.exchange.CancelOrder(ctx, o.ClientID); cerr != nil {
				errs = errors.Join(errs, cerr)
			} else {
				_ = l.journal.Append(ctx, l.now(), "", "halt_cancel_pending_entry", o.ClientID, map[string]any{"status": "canceled"})
			}
		}
	}
	// Protective stops (snap.Stops) are deliberately NEVER cancelled on halt.
	return errs
}

// Enter executes the full journaled sequence for one demo entry:
// decision -> Guard Admit -> preflight -> risk reservation -> confirm-each -> post-only/limit submit -> fill/partial-fill protection.
func (l *Loop) Enter(ctx context.Context, d Decision) (TradeRecord, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !l.reconciled {
		if err := l.reconcileLocked(ctx); err != nil {
			return TradeRecord{}, err
		}
	}
	if halted, reason, err := l.journal.Halted(ctx); err != nil || halted {
		return TradeRecord{}, fmt.Errorf("demo loop halted (%s)", reason)
	}
	if d.TradeID == "" {
		return TradeRecord{}, errors.New("trade_id is required")
	}
	clientID := DeterministicClientID(d.TradeID, d.Order)

	// Idempotency: retries never duplicate an entry.
	if existing, err := l.journal.LookupByClientID(ctx, clientID); err != nil {
		return TradeRecord{}, err
	} else if existing != nil {
		_ = l.journal.Append(ctx, l.now(), d.TradeID, "duplicate_submit_blocked", clientID, map[string]any{"existing_status": existing.Status})
		return *existing, fmt.Errorf("duplicate_submit: client order %s already recorded (%s)", clientID, existing.Status)
	}

	// Step 1: Journal agent decision BEFORE Guard Admit.
	if err := l.journal.Append(ctx, l.now(), d.TradeID, "decision", clientID, map[string]any{
		"reason": d.Reason, "order": d.Order, "state_version": d.StateVersion,
	}); err != nil {
		return TradeRecord{}, err
	}

	// Step 2: Guard Admit (includes ledger-backed condition & tilt checks if enabled on gate).
	call, err := orderToGuardCall(d.Order)
	if err != nil {
		return TradeRecord{}, err
	}
	admit := l.gate.Admit(ctx, call, d.Account, d.Market, d.Policy)
	if err := l.journal.Append(ctx, l.now(), d.TradeID, "guard_admit", clientID, map[string]any{
		"allowed": admit.Allowed(), "clause": admit.Clause, "scaled_qty": admit.Qty,
	}); err != nil {
		return TradeRecord{}, err
	}
	if !admit.Allowed() {
		return TradeRecord{}, fmt.Errorf("guard_admit_denied: %s", admit.Clause)
	}
	order := d.Order
	if admit.Qty > 0 {
		order.Lots = admit.Qty
	}

	// Step 3: Preflight (Grant + Take) journaled BEFORE risk reservation.
	pv := d.PreflightView
	pv.Version = d.StateVersion
	grant := l.preflight.Grant(order, pv, l.now())
	taken := grant.Allowed() && l.preflight.Take(order, d.StateVersion, l.now())
	if err := l.journal.Append(ctx, l.now(), d.TradeID, "preflight", clientID, map[string]any{
		"allowed": taken, "clause": grant.Clause,
	}); err != nil {
		return TradeRecord{}, err
	}
	if !taken {
		clause := grant.Clause
		if clause == "" {
			clause = "preflight_take_failed"
		}
		return TradeRecord{}, fmt.Errorf("preflight_denied: %s", clause)
	}

	// Step 4: Risk reservation durably persisted BEFORE confirmation / submission.
	rec := TradeRecord{
		TradeID:       d.TradeID,
		ClientOrderID: clientID,
		Order:         order,
		Status:        "RESERVED",
	}
	if err := l.journal.ReserveTrade(ctx, l.now(), rec); err != nil {
		return TradeRecord{}, err
	}
	if err := l.journal.Append(ctx, l.now(), d.TradeID, "risk_reservation", clientID, map[string]any{
		"lots": order.Lots, "entry": order.Entry, "stop": order.Stop, "leverage": order.Leverage,
	}); err != nil {
		return TradeRecord{}, err
	}

	// Step 5: --confirm-each owner confirmation.
	needConfirm, err := l.RequiresConfirm(ctx)
	if err != nil {
		return TradeRecord{}, err
	}
	if needConfirm {
		if l.confirmer == nil {
			rec.Status = "ABORTED"
			_ = l.journal.UpdateTrade(ctx, l.now(), rec)
			_ = l.journal.Append(ctx, l.now(), d.TradeID, "confirm_each_denied", clientID, map[string]any{"reason": "confirmer_missing"})
			return rec, errors.New("confirm_each_required: no owner confirmer configured")
		}
		summary := fmt.Sprintf("trade=%s side=%s lots=%d entry=%d stop=%d lev=%dx id=%s",
			d.TradeID, formatWireSide(order.Direction), order.Lots, order.Entry, order.Stop, order.Leverage, clientID)
		ok, cerr := l.confirmer.Confirm(ctx, summary)
		_ = l.journal.Append(ctx, l.now(), d.TradeID, "confirm_each", clientID, map[string]any{"approved": ok, "error": errString(cerr)})
		if cerr != nil || !ok {
			rec.Status = "ABORTED"
			_ = l.journal.UpdateTrade(ctx, l.now(), rec)
			if cerr != nil {
				return rec, fmt.Errorf("confirm_each_error: %w", cerr)
			}
			return rec, errors.New("confirm_each_rejected_by_owner")
		}
	}

	// Step 6: Submit post-only/limit entry with deterministic client ID.
	if err := l.journal.Append(ctx, l.now(), d.TradeID, "entry_submit", clientID, map[string]any{
		"kind": order.Kind, "lots": order.Lots, "price": order.Entry,
	}); err != nil {
		return TradeRecord{}, err
	}
	rec.Status = "SUBMITTED"
	if err := l.journal.UpdateTrade(ctx, l.now(), rec); err != nil {
		return TradeRecord{}, err
	}

	ack, submitErr := l.exchange.SubmitEntry(ctx, clientID, order)
	if submitErr != nil {
		// Reconcile ambiguous submit by deterministic client ID — never blindly retry!
		foundAck, found, lerr := l.exchange.LookupEntry(ctx, clientID)
		if lerr != nil {
			_ = l.haltLocked(ctx, "entry_submit_ambiguous")
			return rec, fmt.Errorf("entry submit ambiguous (halted): %w", errors.Join(submitErr, lerr))
		}
		if !found {
			rec.Status = "ABORTED"
			_ = l.journal.UpdateTrade(ctx, l.now(), rec)
			_ = l.journal.Append(ctx, l.now(), d.TradeID, "entry_rejected", clientID, map[string]any{"error": submitErr.Error()})
			return rec, submitErr
		}
		ack = foundAck
	}

	// Step 7: Observe fill / partial fill / resting timeout and protect filled qty immediately.
	return l.manageEntryLifecycleLocked(ctx, rec, ack)
}

func (l *Loop) manageEntryLifecycleLocked(ctx context.Context, rec TradeRecord, ack OrderAck) (TradeRecord, error) {
	closeSide := -rec.Order.Direction
	deadline := time.Now().Add(l.makerTimeout)
	protectedLots := int64(0)

	for {
		// Check if halted externally while entry was pending.
		if halted, reason, _ := l.journal.Halted(ctx); halted {
			if ack.Status == "NEW" || ack.Status == "PARTIALLY_FILLED" {
				_ = l.exchange.CancelOrder(ctx, rec.ClientOrderID)
			}
			return rec, fmt.Errorf("halted during pending entry (%s)", reason)
		}

		// Protect any newly filled qty IMMEDIATELY!
		if ack.FilledLots > protectedLots {
			step := "entry_fill"
			if ack.FilledLots < ack.OrigLots {
				step = "entry_partial_fill"
				rec.Status = "PARTIAL"
			}
			rec.FilledLots = ack.FilledLots
			_ = l.journal.UpdateTrade(ctx, l.now(), rec)
			_ = l.journal.Append(ctx, l.now(), rec.TradeID, step, rec.ClientOrderID, map[string]any{
				"filled_lots": ack.FilledLots, "orig_lots": ack.OrigLots, "status": ack.Status,
			})

			stopID := DeterministicStopID(rec.ClientOrderID, ack.FilledLots, rec.Order.Stop)
			_ = l.journal.Append(ctx, l.now(), rec.TradeID, "stop_submit", stopID, map[string]any{
				"lots": ack.FilledLots, "stop_ticks": rec.Order.Stop, "close_side": closeSide,
			})
			protCtx, cancel := context.WithTimeout(ctx, l.protectionDeadline)
			_, stopErr := l.exchange.PlaceStopMarket(protCtx, stopID, closeSide, ack.FilledLots, rec.Order.Stop)
			cancel()
			if stopErr != nil {
				// Stop rejected or timed out past protection deadline => flatten reduce-only and HALT!
				flattenID := DeterministicFlattenID(rec.ClientOrderID, ack.FilledLots)
				_ = l.journal.Append(ctx, l.now(), rec.TradeID, "stop_failed_flatten", flattenID, map[string]any{
					"error": stopErr.Error(), "lots": ack.FilledLots,
				})
				if ack.Status == "PARTIALLY_FILLED" {
					_ = l.exchange.CancelOrder(ctx, rec.ClientOrderID)
				}
				_ = l.exchange.FlattenReduceOnly(ctx, flattenID, closeSide, ack.FilledLots)
				rec.Status = "FLATTENED"
				rec.StopConfirmed = false
				_ = l.journal.UpdateTrade(ctx, l.now(), rec)
				_ = l.haltLocked(ctx, "stop_protection_failed")
				return rec, fmt.Errorf("stop protection failed (flattened and halted): %w", stopErr)
			}
			protectedLots = ack.FilledLots
			rec.StopClientID = stopID
			rec.StopConfirmed = true
			if ack.FilledLots == ack.OrigLots || ack.Status == "FILLED" {
				rec.Status = "PROTECTED"
			}
			_ = l.journal.UpdateTrade(ctx, l.now(), rec)
			_ = l.journal.Append(ctx, l.now(), rec.TradeID, "stop_confirmed", stopID, map[string]any{
				"lots": ack.FilledLots, "stop_ticks": rec.Order.Stop,
			})
		}

		// Terminal states.
		if ack.Status == "FILLED" || ack.Status == "CANCELED" || ack.Status == "EXPIRED" || ack.Status == "REJECTED" {
			if rec.FilledLots == 0 {
				rec.Status = "ABORTED"
				_ = l.journal.UpdateTrade(ctx, l.now(), rec)
			} else {
				rec.Status = "PROTECTED"
				_ = l.journal.UpdateTrade(ctx, l.now(), rec)
			}
			return rec, nil
		}

		// Resting (NEW or PARTIALLY_FILLED): cancel remainder on maker timeout.
		if time.Now().After(deadline) {
			_ = l.journal.Append(ctx, l.now(), rec.TradeID, "maker_timeout_cancel", rec.ClientOrderID, map[string]any{
				"filled_lots": rec.FilledLots, "orig_lots": ack.OrigLots,
			})
			_ = l.exchange.CancelOrder(ctx, rec.ClientOrderID)
			// Re-check final order state in case additional qty filled during cancel race.
			if latest, found, err := l.exchange.LookupEntry(ctx, rec.ClientOrderID); err == nil && found {
				ack = latest
				if ack.FilledLots > protectedLots {
					continue
				}
			}
			if rec.FilledLots > 0 {
				rec.Status = "PROTECTED"
			} else {
				rec.Status = "ABORTED"
			}
			_ = l.journal.UpdateTrade(ctx, l.now(), rec)
			return rec, nil
		}

		// Poll exchange for fill updates while releasing mutex so Halt() can preempt cleanly!
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			l.mu.Lock()
			return rec, ctx.Err()
		case <-time.After(l.pollInterval):
			l.mu.Lock()
		}
		latest, found, err := l.exchange.LookupEntry(ctx, rec.ClientOrderID)
		if err != nil {
			continue
		}
		if found {
			ack = latest
		}
	}
}

// RecordExit confirms a flat position on the exchange, journals exit_confirmed,
// settles the active trade, and increments completed_trades.
func (l *Loop) RecordExit(ctx context.Context, tradeID, reason string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	active, err := l.journal.ActiveTrade(ctx)
	if err != nil {
		return err
	}
	if active == nil || active.TradeID != tradeID {
		return fmt.Errorf("no active trade %q", tradeID)
	}
	snap, err := l.exchange.Snapshot(ctx)
	if err != nil {
		return err
	}
	if len(snap.Positions) != 0 {
		return errors.New("cannot record exit while position is still open on exchange")
	}
	active.Status = "CLOSED"
	if err := l.journal.UpdateTrade(ctx, l.now(), *active); err != nil {
		return err
	}
	if err := l.journal.IncrementCompletedTrades(ctx); err != nil {
		return err
	}
	return l.journal.Append(ctx, l.now(), tradeID, "exit_confirmed", active.ClientOrderID, map[string]any{
		"reason": reason, "filled_lots": active.FilledLots,
	})
}

func orderToGuardCall(o guard.Order) (guard.Call, error) {
	side := "buy"
	if o.Direction < 0 {
		side = "sell"
	}
	vals := map[string]any{
		"symbol":   guard.Symbol,
		"side":     side,
		"qty_lots": o.Lots,
		"leverage": o.Leverage,
		"price":    o.Entry,
		"stop":     o.Stop,
	}
	if o.Target != 0 {
		vals["take_profit"] = o.Target
	}
	blob, err := json.Marshal(vals)
	if err != nil {
		return guard.Call{}, err
	}
	c := guard.Call{Tool: "place_order"}
	return c, json.Unmarshal(blob, &c.Args)
}

func hasCoveringStop(stops []StopOrder, closeSide, absLots int64) bool {
	for _, s := range stops {
		if s.ReduceOnly && s.Side == closeSide && s.Lots >= absLots {
			return true
		}
	}
	return false
}

func validStopForPosition(p Position, stopTicks int64) bool {
	if stopTicks <= 0 {
		return false
	}
	if p.Lots > 0 {
		return stopTicks < p.EntryTicks
	}
	return stopTicks > p.EntryTicks
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func sign64(v int64) int64 {
	if v < 0 {
		return -1
	}
	return 1
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
