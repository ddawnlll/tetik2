package runtime

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tetik/internal/binance"
	cfg "tetik/internal/config"
	"tetik/internal/execution"
	"tetik/internal/fixed"
	"tetik/internal/guard"
	"tetik/internal/ledger"
	"tetik/internal/protection"
	"tetik/internal/signals"
)

// demoDir is the one state directory of every demo command. A second directory
// would allow a second writer for the same account.
const demoDir = "var/demo"

// demoEntry runs one owner-ordered demo trade: entry, stop, supervision, close.
type demoEntry struct {
	x       *binance.DemoExecution
	db      *ledger.DB
	gate    *guard.Gate
	flight  *guard.Preflight
	exec    *execution.Executor
	feed    publicFeed
	guard   cfg.GuardRuntimeConfig
	demo    cfg.Demo
	now     func() time.Time
	confirm func(context.Context, string) (bool, error)
	out     io.Writer
	beat    string // heartbeat file for the watchdog
	beatErr error  // of the last heartbeat write; it refuses new entries only

	stopLimit time.Duration // how long a stop request waits for a protected trade

	brakeBaseline int64
	brakeReady    bool
}

func newDemoEntry(x *binance.DemoExecution, db *ledger.DB, g cfg.GuardRuntimeConfig, d cfg.Demo, beat string, now func() time.Time, confirm func(context.Context, string) (bool, error), out io.Writer) (*demoEntry, error) {
	base, err := x.Endpoint()
	if err != nil {
		return nil, err
	}
	e := &demoEntry{x: x, db: db, guard: g, demo: d, beat: beat, now: now, confirm: confirm, out: out, flight: &guard.Preflight{}, stopLimit: demoStopLimit}
	e.feed = publicFeed{base: base, http: &http.Client{Transport: checkedTransport{func() error { _, err := x.Endpoint(); return err }}, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	e.gate = guard.New(db.SQL(), x, now).EnableConditionGate(g.Condition, g.Tilt)
	x.SetBrake(e.brake)
	e.exec, err = execution.New(x, e, e.gate, e.flight, now)
	return e, err
}

// checkedTransport checks the demo host before every public request.
type checkedTransport struct{ check func() error }

func (c checkedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := c.check(); err != nil {
		return nil, err
	}
	return http.DefaultTransport.RoundTrip(r)
}

// State reads the balance, the result of the UTC day and the quote from the demo
// exchange. A missing or stale value is an error, so it denies the entry. The
// version is the close time of the newest 15m candle that the preflight used.
func (e *demoEntry) State(ctx context.Context) (execution.State, error) {
	state, _, err := e.observe(ctx)
	if err == nil {
		err = e.brake(ctx) // last, so that a halt during the reading counts
	}
	return state, err
}

func (e *demoEntry) observe(ctx context.Context) (execution.State, guard.PreflightView, error) {
	var none execution.State
	var view guard.PreflightView
	bars, err := e.feed.klines(ctx, "15m", e.now())
	if err != nil {
		return none, view, err
	}
	fifteen := make([]signals.Candle, len(bars))
	for i, c := range bars {
		if i > 0 && c.At-bars[i-1].At != (15*time.Minute).Milliseconds() {
			return none, view, errors.New("15m candle gap")
		}
		fifteen[i] = signals.Candle{CloseMS: c.At, Open: c.Open, High: c.High, Low: c.Low, Close: c.Close, Volume: c.Volume, Closed: true}
	}
	now := e.now()
	last := bars[len(bars)-1].At
	if now.UnixMilli()-last > (20 * time.Minute).Milliseconds() {
		return none, view, errors.New("15m candles stale")
	}
	view = guard.PreflightView{Version: uint64(last), ATR15Ticks: atr15(bars), Fees: e.guard.Fees}
	if regime := signals.BuildDossier(now.UnixMilli(), map[string][]signals.Candle{"15m": fifteen}).Regime; regime != nil && regime.Kind == signals.Range {
		view.Range, view.RangePositionPct = true, int(regime.PositionPct)
	}
	// Account and Balance check their own age against the exchange clock.
	position, err := e.x.Account(ctx)
	if err != nil {
		return none, view, err
	}
	today, err := e.x.History(ctx, now.UTC().Truncate(24*time.Hour), e.now())
	if err != nil {
		return none, view, err
	}
	account := guard.Account{Position: position.Position, Balance: position.Wallet}
	for _, row := range today.Income {
		switch row.Kind {
		case "REALIZED_PNL:USDT", "COMMISSION:USDT", "FUNDING_FEE:USDT":
			if account.Realized, err = sum(account.Realized, row.Amount); err != nil {
				return none, view, err
			}
		}
	}
	market, err := e.feed.quote(ctx)
	if err != nil {
		return none, view, err
	}
	if age := e.now().Sub(market.At); age < 0 || age > guard.MaxAge {
		return none, view, errors.New("fresh demo quote unavailable")
	}
	return execution.State{Version: view.Version, Account: account, Market: market, Policy: guard.DefaultPolicy()}, view, nil
}

// brake applies the owner's halt command, and fails closed when it is unreadable.
func (e *demoEntry) brake(ctx context.Context) error {
	baseline := int64(-1)
	if e.brakeReady {
		baseline = e.brakeBaseline
	}
	decision, row, err := e.db.OwnerBrake(ctx, baseline)
	if err == nil && !e.brakeReady {
		e.brakeBaseline, e.brakeReady = row, true
	}
	if err != nil {
		return errors.Join(errors.New("owner halt state unavailable"), err)
	}
	if decision == ledger.OwnerHaltHalted {
		return errors.New("halted by the owner")
	}
	return nil
}

// preflight reads fresh evidence and grants exactly this order.
func (e *demoEntry) preflight(ctx context.Context, o guard.Order) (uint64, error) {
	if err := e.brake(ctx); err != nil {
		return 0, err
	}
	if reason, err := e.x.Halted(ctx); err != nil || reason != "" {
		return 0, errors.Join(err, fmt.Errorf("demo entries are halted (%s); see core --demo-clear", reason))
	}
	crash := guard.CrashStop(o.Direction, o.Entry, o.Leverage)
	if o.Stop <= 0 || crash <= 0 || o.Direction*(o.Stop-crash) < 0 {
		return 0, errors.New("a stop that is not beyond the crash stop is required")
	}
	state, view, err := e.observe(ctx)
	if err != nil {
		return 0, err
	}
	if state.Account.Position != 0 {
		return 0, errors.New("position_already_open")
	}
	if v := e.flight.Grant(o, view, e.now()); !v.Allowed() {
		return 0, fmt.Errorf("preflight denied: %s", v.Clause)
	}
	return state.Version, nil
}

// cycle runs one supervision cycle and then, only if it was complete and
// successful, renews the heartbeat. No timer writes it, because a stuck core
// would then look alive. Without a heartbeat the watchdog cancels the entry.
func (e *demoEntry) cycle(ctx context.Context, stopEntry bool) (binance.DemoRecovery, error) {
	r, err := e.x.Supervise(ctx, stopEntry)
	if err == nil {
		if e.beatErr = writeHeartbeat(e.beat); e.beatErr != nil {
			e.report("heartbeat", e.beatErr)
		}
	}
	return r, err
}

// enter asks the owner when required, then checks everything again: the answer
// may take minutes. No lock is held while it waits.
func (e *demoEntry) enter(ctx context.Context, id string, o guard.Order) error {
	version, err := e.preflight(ctx, o)
	if err != nil {
		return err
	}
	done, err := e.x.ClosedTrades(ctx)
	if err != nil {
		return err
	}
	if len(done) < e.demo.ConfirmFirst {
		ok, err := e.confirm(ctx, fmt.Sprintf("demo trade %d of the first %d: %s, order %s", len(done)+1, e.demo.ConfirmFirst, describe(o), id))
		if err != nil || !ok {
			return errors.Join(err, errors.New("entry not confirmed by the owner"))
		}
		// The heartbeat is as old as the answer. The entry needs a fresh one.
		if r, err := e.cycle(ctx, true); err != nil || r.ID != "" {
			return errors.Join(err, errors.New("the demo account changed while the owner was asked"))
		}
		if version, err = e.preflight(ctx, o); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if e.beatErr != nil {
		return fmt.Errorf("no entry without a heartbeat for the watchdog: %w", e.beatErr)
	}
	// From here a stop signal must not cut off the answer of the exchange.
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	return e.exec.Enter(bounded, id, o, version)
}

func describe(o guard.Order) string {
	side, target := "BUY", "none"
	if o.Direction < 0 {
		side = "SELL"
	}
	if o.Target != 0 {
		target = fixed.Format(o.Target, 1)
	}
	return fmt.Sprintf("%s at most %s BTC at %s, stop %s, target %s, %dx", side, fixed.Format(o.Lots, 3), fixed.Format(o.Entry, 1), fixed.Format(o.Stop, 1), target, o.Leverage)
}

// supervise polls until the trade is settled. It cancels the entry at the maker
// timeout, on an owner halt and when the process is asked to stop. A stop request
// ends it when a reading proves that the position has its stop, or after
// stopLimit; the watchdog remains.
func (e *demoEntry) supervise(ctx context.Context, deadline time.Time) error {
	halted := false
	var stopBy time.Time
	for {
		stopping := ctx.Err() != nil
		if stopping && stopBy.IsZero() {
			stopBy = time.Now().Add(e.stopLimit)
		}
		step, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		if err := e.brake(step); err != nil && !halted {
			halted = true
			e.report("halt", errors.Join(err, e.exec.Halt(step, err.Error())))
		}
		late := !e.now().Before(deadline)
		r, err := e.cycle(step, stopping || halted || late)
		// An order that the exchange never confirms ends the wait only when a new
		// reading proves an empty account.
		unknown := err != nil && (r.ID == "" || late && r.Entry.ExchangeID == 0)
		if unknown {
			s, readErr := e.x.Snapshot(step)
			unknown = readErr == nil && s.Position.Lots == 0 && len(s.RegularIDs) == 0 && len(s.Triggers) == 0
		}
		cancel()
		switch {
		case err == nil && r.ID == "":
			return nil
		case unknown && r.ID == "":
			return fmt.Errorf("no trade is active and the account is empty, but: %w", err)
		case unknown:
			return fmt.Errorf("the exchange does not confirm the order %s; it stays blocked until the owner runs core --demo-clear: %w", r.ID, err)
		case err != nil:
			e.report("supervision", err)
		}
		if p := r.Snapshot; stopping && err != nil && p.Position.Lots != 0 && safe(r) && len(p.RegularIDs) == 0 {
			return fmt.Errorf("stopped; the position has a stop, but its evidence is inconsistent: %w", err)
		}
		if stopping && err != nil && time.Now().After(stopBy) {
			return fmt.Errorf("stopped WITHOUT proof that the trade %s has a stop; check the account now: %w", r.ID, err)
		}
		if stopping && err == nil && safe(r) {
			return fmt.Errorf("stopped while the trade %s is active; run core --demo-entry again to supervise it", r.ID)
		}
		if stopping {
			time.Sleep(e.demo.Poll)
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(e.demo.Poll):
		}
	}
}

// demoStopLimit is the default of stopLimit.
const demoStopLimit = 2 * time.Minute

// safe reports whether no entry rests and the whole position has a stop.
func safe(r binance.DemoRecovery) bool {
	return r.ID == "" || !r.Entry.Resting && protection.Protected(r.Snapshot)
}

// protectDemo repeats the protection until a reading proves it, for a fixed time.
func protectDemo(ctx context.Context, x *binance.DemoExecution, limit, every time.Duration) (binance.DemoRecovery, error) {
	ctx = context.WithoutCancel(ctx) // a stop signal must not leave a naked position
	for end := time.Now().Add(limit); ; time.Sleep(every) {
		r, err := x.ProtectRecovered(ctx)
		if err == nil && !safe(r) {
			err = errors.New("the demo position is not protected")
		}
		if err == nil || time.Now().After(end) {
			return r, err
		}
	}
}

// notHalted turns a halt during the trade into an error, so that an emergency
// close or an owner halt never looks like a normal end.
func (e *demoEntry) notHalted(ctx context.Context) error {
	reason, err := e.x.Halted(ctx)
	if err == nil && reason != "" {
		err = fmt.Errorf("the trade has ended, but demo entries are halted (%s); see core --demo-clear", reason)
	}
	return err
}

func (e *demoEntry) report(what string, err error) {
	_, _ = fmt.Fprintf(e.out, "demo %s: %v\n", what, err)
}

// record copies settled trades to the ledger, where the condition and tilt rules
// read them. The order row comes last and marks the trade as copied, so a crash
// can repeat a result but never lose one.
func (e *demoEntry) record(ctx context.Context) error {
	trades, err := e.x.ClosedTrades(ctx)
	if err != nil {
		return err
	}
	for _, t := range trades {
		if _, found, err := e.db.OrderRow(ctx, t.ID); err != nil {
			return err
		} else if found {
			continue
		}
		side, wire := ledger.Long, "buy"
		if t.Original.Direction < 0 {
			side, wire = ledger.Short, "sell"
		}
		episode, err := e.db.OpenEpisode(ctx, ledger.NewEpisode{Mode: "demo", Side: &side, OpenedMS: t.OpenedMS})
		if err != nil {
			return err
		}
		risk := t.Original.Direction * (t.Original.Entry - t.Original.Stop) * t.Lots * 100
		closed := ledger.EpisodeClose{ClosedMS: t.ClosedMS, PnlMicroUSD: t.NetMicroUSDT}
		if risk > 0 {
			closed.RMultiple = float64(t.NetMicroUSDT) / float64(risk) // statistics only
		}
		if err := e.db.CloseEpisode(ctx, episode, closed); err != nil {
			return err
		}
		if err := e.db.RecordOrder(ctx, ledger.NewOrder{ClientID: t.ID, Kind: t.Original.Kind, Side: wire, PriceTicks: &t.Original.Entry, QtyLots: t.Lots, Status: "closed", EpisodeID: &episode, CreatedMS: t.OpenedMS}); err != nil {
			return err
		}
	}
	return nil
}

// run finishes an earlier trade if there is one. Otherwise it enters the given
// order and supervises it until the account is flat again.
func (e *demoEntry) run(ctx context.Context, id string, order *guard.Order) error {
	finish := context.WithoutCancel(ctx)
	earlier, err := e.cycle(finish, true)
	if err != nil || earlier.ID != "" {
		if err != nil {
			e.report("recovery", err)
		}
		if err := e.supervise(ctx, e.now().Add(e.demo.MakerTimeout)); err != nil {
			return errors.Join(err, e.record(finish))
		}
		return errors.Join(errors.New("an earlier trade was finished; no new entry was sent"), e.record(finish), e.notHalted(finish))
	}
	if err := e.record(ctx); err != nil {
		return err
	}
	if order == nil {
		return errors.New("no trade is active; give --trade-id, --side, --lots, --entry, --stop and --leverage")
	}
	if ready, err := e.x.CheckReadiness(ctx); err != nil {
		return err
	} else if !ready.Flat || ready.OpenOrders+ready.ConditionalOrders != 0 {
		return errors.New("the demo account is not flat and empty")
	}
	err = e.enter(ctx, id, *order)
	if err != nil {
		e.report("entry", err)
		// Without an active intent nothing left this process.
		if after, check := e.x.Recover(context.WithoutCancel(ctx)); check == nil && after.ID == "" {
			return err
		}
	}
	if ended := e.supervise(ctx, e.now().Add(e.demo.MakerTimeout)); ended != nil {
		return errors.Join(err, ended, e.record(finish))
	}
	return errors.Join(err, e.record(finish), e.notHalted(finish))
}

// demoClientID derives the order ID from the owner's trade name, so a repeated
// command reuses the ID and the journal refuses it.
func demoClientID(trade string) string {
	hash := sha256.Sum256([]byte("tetik-demo:" + trade))
	return "ent-" + hex.EncodeToString(hash[:])[:24]
}

// askOwner accepts only the word yes from the terminal.
func askOwner(in io.Reader, out io.Writer) func(context.Context, string) (bool, error) {
	return func(ctx context.Context, summary string) (bool, error) {
		if _, err := fmt.Fprintf(out, "%s\nType yes to send it: ", summary); err != nil {
			return false, err
		}
		answer := make(chan string, 1)
		go func() {
			line, err := bufio.NewReader(in).ReadString('\n')
			if err != nil {
				line = "" // an unfinished line is not an answer
			}
			answer <- line
		}()
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case line := <-answer:
			return strings.TrimSpace(line) == "yes", nil
		}
	}
}

func runDemoEntry(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	flags := flag.NewFlagSet("core --demo-entry", flag.ContinueOnError)
	flags.SetOutput(out)
	dir := flags.String("dir", demoDir, "demo state directory, the same for every demo command")
	config := flags.String("config-dir", "config", "configuration directory")
	beat := flags.String("heartbeat", heartbeatFile, "file that shows the watchdog a working supervision; use the same path there")
	trade := flags.String("trade-id", "", "name of the trade; a repeated name is refused")
	side := flags.String("side", "", "buy or sell")
	lots := flags.Int64("lots", 0, "quantity in 0.001 BTC")
	entry := flags.Int64("entry", 0, "post-only limit price in 0.1 USDT")
	stop := flags.Int64("stop", 0, "stop price in 0.1 USDT")
	target := flags.Int64("target", 0, "optional target price in 0.1 USDT")
	leverage := flags.Uint("leverage", 0, "must equal the leverage set on the account")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if flags.NArg() != 0 || *dir == "" {
		return errors.New("invalid demo entry arguments")
	}
	var order *guard.Order
	if *trade != "" {
		direction := map[string]int64{"buy": 1, "sell": -1}[*side]
		if direction == 0 || *lots <= 0 || *entry <= 0 || *stop <= 0 || *target < 0 || *leverage < 1 || *leverage > guard.MaxLeverage {
			return errors.New("--side, --lots, --entry, --stop and --leverage are required")
		}
		order = &guard.Order{Direction: direction, Lots: *lots, Entry: *entry, Stop: *stop, Target: *target, Leverage: uint32(*leverage), Kind: "post_only"}
	}
	settings, err := cfg.LoadDemo(*config)
	if err != nil {
		return err
	}
	guards, err := cfg.LoadGuardRuntime(*config)
	if err != nil {
		return err
	}
	x, err := binance.OpenDemoExecution(ctx, *dir, time.Now)
	if err != nil {
		return err
	}
	defer x.CloseJournal()
	db, err := ledger.OpenDurable(ctx, filepath.Join(*dir, "ledger.sqlite"))
	if err != nil {
		return err
	}
	defer db.Close()
	e, err := newDemoEntry(x, db, guards, settings, *beat, time.Now, askOwner(in, out), out)
	if err != nil {
		return err
	}
	if err := e.run(ctx, demoClientID(*trade), order); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(map[string]any{"mode": "demo", "trade": *trade, "order": demoClientID(*trade), "settled": true})
}

func runDemoClear(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	flags := flag.NewFlagSet("core --demo-clear", flag.ContinueOnError)
	flags.SetOutput(out)
	dir := flags.String("dir", demoDir, "demo state directory, the same for every demo command")
	order := flags.String("order", "", "order that the exchange does not know and that may be dropped")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if flags.NArg() != 0 || *dir == "" {
		return errors.New("invalid demo clear arguments")
	}
	if _, err := os.Stat(filepath.Join(*dir, "demo-execution.sqlite")); err != nil {
		return errors.New("no demo journal in this directory")
	}
	x, err := binance.OpenDemoExecution(ctx, *dir, time.Now)
	if err != nil {
		return err
	}
	defer x.CloseJournal()
	reason, err := x.Halted(ctx)
	if err != nil {
		return err
	}
	ok, err := askOwner(in, out)(ctx, fmt.Sprintf("Owner only. Clear the demo halt (reason: %q) and drop the unknown order %q.", reason, *order))
	if err != nil || !ok {
		return errors.Join(err, errors.New("not confirmed by the owner"))
	}
	if reason, err = x.ClearByOwner(ctx, *order); err != nil {
		return err
	}
	// An owner halt in the ledger ends only with a later resume.
	if err := demoCommand(ctx, *dir, "resume", nil); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(map[string]any{"mode": "demo", "exchange_writes": 0, "cleared_halt": reason, "dropped_order": *order})
}

// demoCommand saves an owner command where the running demo process reads it.
func demoCommand(ctx context.Context, dir, command string, body map[string]any) error {
	if body == nil {
		body = map[string]any{}
	}
	at := time.Now().UnixMilli()
	body["at"] = at
	payload, err := json.Marshal(map[string]any{"human": map[string]any{command: body}})
	if err != nil {
		return err
	}
	db, err := ledger.OpenDurable(ctx, filepath.Join(dir, "ledger.sqlite"))
	if err != nil {
		return err
	}
	_, err = db.AppendEvent(ctx, at, "human", payload)
	return errors.Join(err, db.Close())
}

// runDemoHalt works without credentials and while the demo process runs. That
// process then cancels a resting entry, keeps the stop, and refuses new entries.
func runDemoHalt(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("core --demo-halt", flag.ContinueOnError)
	flags.SetOutput(out)
	dir := flags.String("dir", demoDir, "demo state directory, the same for every demo command")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if flags.NArg() != 0 || *dir == "" {
		return errors.New("invalid demo halt arguments")
	}
	if _, err := os.Stat(filepath.Join(*dir, "ledger.sqlite")); err != nil {
		return errors.New("no demo ledger in this directory; nothing was halted")
	}
	if err := demoCommand(ctx, *dir, "halt", map[string]any{"reason": "core --demo-halt"}); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(map[string]any{"mode": "demo", "exchange_writes": 0, "halted": true})
}
