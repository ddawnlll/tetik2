package runtime

import (
	"bytes"
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"tetik/internal/binance"
	"tetik/internal/config"
	"tetik/internal/guard"
	"tetik/internal/ledger"
)

// demoRig runs core --demo-entry against the fake exchange. Every test opens the
// same directory again to act as a restarted process.
type demoRig struct {
	t      *testing.T
	x      *fakeDemo
	url    string
	dir    string
	answer func(context.Context, string) (bool, error)
	maker  time.Duration
	clock  func() time.Time

	mu  sync.Mutex
	log bytes.Buffer
}

func (r *demoRig) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.log.Write(p)
}

func (r *demoRig) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.log.String()
}

func newDemoRig(t *testing.T) *demoRig {
	t.Helper()
	t.Parallel()
	f, url := newFakeDemo(t)
	return &demoRig{t: t, x: f, url: url, dir: t.TempDir(), maker: 10 * time.Second, clock: time.Now,
		answer: func(context.Context, string) (bool, error) { return true, nil }}
}

func (r *demoRig) open() *demoEntry {
	r.t.Helper()
	d, err := binance.NewLoopback(r.url, r.clock)
	if err != nil {
		r.t.Fatal(err)
	}
	x, err := d.WithJournal(r.t.Context(), r.dir)
	if err != nil {
		r.t.Fatal(err)
	}
	db, err := ledger.Open(r.t.Context(), filepath.Join(r.dir, "ledger.sqlite"))
	if err != nil {
		r.t.Fatal(err)
	}
	guards, err := config.LoadGuardRuntime(filepath.Join("..", "..", "config"))
	if err != nil {
		r.t.Fatal(err)
	}
	e, err := newDemoEntry(x, db, guards, config.Demo{MakerTimeout: r.maker, ConfirmFirst: 10, Poll: 20 * time.Millisecond}, filepath.Join(r.dir, "heartbeat"), r.clock, r.answer, r)
	if err != nil {
		r.t.Fatal(err)
	}
	return e
}

func (r *demoRig) close(e *demoEntry) {
	r.t.Helper()
	if err := errors.Join(e.x.CloseJournal(), e.db.Close()); err != nil {
		r.t.Fatal(err)
	}
}

func demoOrder() *guard.Order {
	return &guard.Order{Direction: 1, Lots: 4, Entry: 700_000, Stop: 697_000, Target: 710_000, Leverage: 5, Kind: "post_only"}
}

// start runs one trade in the background. The returned function waits for it.
func (r *demoRig) start(ctx context.Context, trade string, o *guard.Order) func() error {
	r.t.Helper()
	e := r.open()
	done := make(chan error, 1)
	go func() { done <- e.run(ctx, demoClientID(trade), o) }()
	return func() error {
		r.t.Helper()
		select {
		case err := <-done:
			r.close(e)
			return err
		case <-time.After(60 * time.Second):
			r.t.Fatalf("the trade did not end: %s", r.text())
			return nil
		}
	}
}

// until waits for a condition on the fake exchange.
func (r *demoRig) until(what string, ok func() bool) {
	r.t.Helper()
	for limit := time.Now().Add(30 * time.Second); time.Now().Before(limit); time.Sleep(5 * time.Millisecond) {
		r.x.mu.Lock()
		found := ok()
		r.x.mu.Unlock()
		if found {
			return
		}
	}
	r.t.Fatalf("never happened: %s; %s", what, r.text())
}

func (r *demoRig) stopFor(lots int64) func() bool {
	return func() bool { n, have := r.x.stops(); return n == 1 && have == lots && r.x.lots == lots }
}

func (r *demoRig) entries() (n int) {
	r.x.mu.Lock()
	defer r.x.mu.Unlock()
	for _, w := range r.x.writes {
		if strings.HasPrefix(w, "POST ent-") {
			n++
		}
	}
	return n
}

// flat checks that nothing is left on the exchange.
func (r *demoRig) flat() {
	r.t.Helper()
	r.x.mu.Lock()
	defer r.x.mu.Unlock()
	if r.x.lots != 0 || len(r.x.algos) != 0 {
		r.t.Fatalf("left: %d lots, triggers %v", r.x.lots, r.x.algos)
	}
	for _, o := range r.x.orders {
		if o.state == "NEW" || o.state == "PARTIALLY_FILLED" {
			r.t.Fatalf("left: order %+v", o)
		}
	}
}

func (r *demoRig) inspect(look func(*demoEntry)) {
	r.t.Helper()
	e := r.open()
	defer r.close(e)
	look(e)
}

func (r *demoRig) haltReason() (reason string) {
	r.t.Helper()
	r.inspect(func(e *demoEntry) {
		var err error
		if reason, err = e.x.Halted(r.t.Context()); err != nil {
			r.t.Fatal(err)
		}
	})
	return reason
}

func TestDemoEntryFullFill(t *testing.T) {
	r := newDemoRig(t)
	r.x.fill = 4
	wait := r.start(t.Context(), "one", demoOrder())
	r.until("a stop for four lots and a target", func() bool { return r.stopFor(4)() && len(r.x.algos) == 2 })
	r.x.with(r.x.trigger)
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	r.flat() // the target that the stop left behind is gone
	if r.haltReason() != "" || r.entries() != 1 {
		t.Fatalf("halt %q, %d entries", r.haltReason(), r.entries())
	}
	// The result reaches the condition and tilt rules, exactly once.
	r.inspect(func(e *demoEntry) {
		for range 2 {
			if err := e.record(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		got, err := e.db.RecentEpisodeOutcomes(t.Context(), 10)
		// 4 lots times 3000 ticks lost, and two fees of 0.01.
		if err != nil || len(got) != 1 || got[0].NetMicroUSD != -1_200_000-20_000 {
			t.Fatalf("%+v %v", got, err)
		}
	})
}

func TestDemoEntryPartialFill(t *testing.T) {
	r := newDemoRig(t)
	r.x.fill = 1
	wait := r.start(t.Context(), "one", demoOrder())
	r.until("the rest cancelled and a stop for one lot", func() bool {
		return r.stopFor(1)() && r.x.orders[demoClientID("one")].state == "CANCELED"
	})
	r.x.with(r.x.trigger)
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	r.flat()
}

func TestDemoEntryLateFill(t *testing.T) {
	r := newDemoRig(t)
	id := demoClientID("one")
	wait := r.start(t.Context(), "one", demoOrder())
	r.until("a resting entry", func() bool { return r.x.orders[id] != nil })
	r.x.with(func() { r.x.fillEntry(id, 4) })
	r.until("a stop for four lots", r.stopFor(4))
	r.x.with(r.x.trigger)
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	r.flat()
	if r.haltReason() != "" {
		t.Fatal(r.haltReason())
	}
}

func TestDemoEntryMakerTimeout(t *testing.T) {
	r := newDemoRig(t)
	r.maker = 300 * time.Millisecond
	if err := r.start(t.Context(), "one", demoOrder())(); err != nil {
		t.Fatal(err)
	}
	r.flat()
	if got := r.x.orders[demoClientID("one")].state; got != "CANCELED" {
		t.Fatal(got)
	}
	r.inspect(func(e *demoEntry) {
		if trades, err := e.x.ClosedTrades(t.Context()); err != nil || len(trades) != 0 {
			t.Fatalf("an unfilled entry counts as a trade: %v %v", trades, err)
		}
	})
}

func TestDemoEntryRejectedStop(t *testing.T) {
	r := newDemoRig(t)
	r.x.fill, r.x.rejectStop = 4, true
	if err := r.start(t.Context(), "one", demoOrder())(); err == nil || !strings.Contains(err.Error(), "protective stop placement failed") {
		t.Fatal(err)
	}
	r.flat()
	if r.haltReason() == "" {
		t.Fatal("not halted")
	}
	// The halt survives the restart. Only the owner's command clears it.
	r.x.with(func() { r.x.rejectStop = false })
	if err := r.start(t.Context(), "two", demoOrder())(); err == nil || !strings.Contains(err.Error(), "halted") || r.entries() != 1 {
		t.Fatalf("%v, %d entries", err, r.entries())
	}
	r.inspect(func(e *demoEntry) {
		if reason, err := e.x.ClearByOwner(t.Context(), ""); err != nil || reason == "" {
			t.Fatal(reason, err)
		}
	})
	if r.haltReason() != "" {
		t.Fatal("still halted")
	}
}

// TestDemoEntryStopTimeout: the exchange accepts the stop but never shows it.
func TestDemoEntryStopTimeout(t *testing.T) {
	r := newDemoRig(t)
	r.x.fill, r.x.hideStop = 4, true
	if err := r.start(t.Context(), "one", demoOrder())(); err == nil {
		t.Fatal("an unconfirmed stop reported success")
	}
	if r.x.lots != 0 || r.haltReason() == "" {
		t.Fatalf("%d lots without a confirmed stop, halt %q", r.x.lots, r.haltReason())
	}
}

func TestDemoEntryFillShownLate(t *testing.T) {
	r := newDemoRig(t)
	r.x.fill, r.x.hideFill = 4, 3
	wait := r.start(t.Context(), "one", demoOrder())
	r.until("a stop for four lots", r.stopFor(4))
	r.x.with(r.x.trigger)
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	r.flat()
}

// TestDemoEntryAccountDown: after the fill no reading works, so the only safe
// action is a reduce-only close.
func TestDemoEntryAccountDown(t *testing.T) {
	r := newDemoRig(t)
	id := demoClientID("one")
	wait := r.start(t.Context(), "one", demoOrder())
	r.until("a resting entry", func() bool { return r.x.orders[id] != nil })
	r.x.with(func() { r.x.fillEntry(id, 4); r.x.accountDown = true })
	time.Sleep(time.Second)
	r.x.with(func() { r.x.accountDown = false })
	r.until("a stop or a close", func() bool { n, _ := r.x.stops(); return n == 1 || r.x.lots == 0 })
	r.x.with(func() {
		if r.x.lots != 0 {
			r.x.trigger()
		}
	})
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	r.flat()
}

func TestDemoEntryRestartInTheMiddle(t *testing.T) {
	for _, tc := range []struct {
		name string
		fill int64
		lose bool // the stop disappears while no process runs
	}{{"resting", 0, false}, {"filled and protected", 4, false}, {"filled without a stop", 4, true}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newDemoRig(t)
			r.x.fill = tc.fill
			ctx, stop := context.WithCancel(t.Context())
			wait := r.start(ctx, "one", demoOrder())
			r.until("the first process at work", func() bool {
				return tc.fill == 0 && r.x.orders[demoClientID("one")] != nil || tc.fill > 0 && r.stopFor(tc.fill)()
			})
			stop()
			if err := wait(); tc.fill > 0 && (err == nil || !strings.Contains(err.Error(), "run core --demo-entry again")) {
				t.Fatal(err)
			}
			r.x.with(func() {
				if o := r.x.orders[demoClientID("one")]; tc.fill == 0 && o.state != "CANCELED" {
					t.Errorf("a stopped process left a resting entry: %+v", o)
				}
				if tc.lose {
					clear(r.x.algos)
				}
			})
			again := r.start(t.Context(), "two", demoOrder())
			if tc.fill > 0 {
				r.until("a stop after the restart", r.stopFor(tc.fill))
				r.x.with(r.x.trigger)
				if err := again(); err == nil || !strings.Contains(err.Error(), "earlier trade was finished") || r.entries() != 1 {
					t.Fatalf("%v, %d entries", err, r.entries())
				}
				r.flat()
				return
			}
			// The first trade ended without a fill, so the second one may start.
			r.until("the second entry", func() bool { return r.x.orders[demoClientID("two")] != nil })
			r.x.with(func() { r.x.fillEntry(demoClientID("two"), 4) })
			r.until("a stop", r.stopFor(4))
			r.x.with(r.x.trigger)
			if err := again(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDemoEntryDuplicateSubmit(t *testing.T) {
	r := newDemoRig(t)
	r.maker = 200 * time.Millisecond
	if err := r.start(t.Context(), "one", demoOrder())(); err != nil {
		t.Fatal(err)
	}
	if err := r.start(t.Context(), "one", demoOrder())(); err == nil || !strings.Contains(err.Error(), "already been used") || r.entries() != 1 {
		t.Fatalf("%v, %d entries", err, r.entries())
	}
	if demoClientID("one") == demoClientID("two") || len(demoClientID("one")) > 36 {
		t.Fatal(demoClientID("one"))
	}
}

// TestDemoEntryLostReply: the order exists although the answer was an error.
func TestDemoEntryLostReply(t *testing.T) {
	r := newDemoRig(t)
	r.x.fill, r.x.lostReply = 4, true
	wait := r.start(t.Context(), "one", demoOrder())
	r.until("a stop for four lots", r.stopFor(4))
	r.x.with(r.x.trigger)
	if err := wait(); err != nil || r.entries() != 1 {
		t.Fatalf("%v, %d entries", err, r.entries())
	}
}

// TestDemoEntryRejectedOrderStaysBlocked is the owner's fourth decision in ADR 0015.
func TestDemoEntryRejectedOrderStaysBlocked(t *testing.T) {
	r := newDemoRig(t)
	r.maker, r.x.rejectEntry = 100*time.Millisecond, true
	id := demoClientID("one")
	if err := r.start(t.Context(), "one", demoOrder())(); err == nil || !strings.Contains(err.Error(), "--demo-clear") {
		t.Fatal(err)
	}
	r.x.with(func() { r.x.rejectEntry = false })
	if err := r.start(t.Context(), "two", demoOrder())(); err == nil || r.entries() != 1 {
		t.Fatalf("a second entry was sent: %v", err)
	}
	clearing := func(order, want string) {
		t.Helper()
		r.inspect(func(e *demoEntry) {
			_, err := e.x.ClearByOwner(t.Context(), order)
			if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
				t.Fatalf("clear %q: %v, want %q", order, err, want)
			}
		})
	}
	clearing("", "name it to drop it")
	clearing(id, "wait one minute")
	r.clock = func() time.Time { return time.Now().Add(2 * time.Minute) }
	r.x.with(func() { r.x.lots, r.x.entry = 1, 700_000 })
	clearing(id, "not flat")
	r.x.with(func() { r.x.lots, r.x.entry = 0, 0 })
	clearing(id, "")
	r.clock = time.Now
	if r.haltReason() != "" {
		t.Fatal("still halted")
	}
	if err := r.start(t.Context(), "one", demoOrder())(); err == nil || !strings.Contains(err.Error(), "already been used") {
		t.Fatalf("a dropped ID was reused: %v", err)
	}
}

func TestDemoEntryHaltWithPendingEntry(t *testing.T) {
	for _, tc := range []struct {
		name string
		fill int64
	}{{"resting", 0}, {"filled", 4}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newDemoRig(t)
			r.x.fill = tc.fill
			wait := r.start(t.Context(), "one", demoOrder())
			r.until("an entry", func() bool { return r.x.orders[demoClientID("one")] != nil && (tc.fill == 0 || r.stopFor(4)()) })
			owner, err := ledger.Open(t.Context(), filepath.Join(r.dir, "ledger.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer owner.Close()
			if _, err := owner.AppendEvent(t.Context(), time.Now().UnixMilli(), "human", []byte(`{"human":{"halt":{}}}`)); err != nil {
				t.Fatal(err)
			}
			if tc.fill > 0 {
				// The stop stays; the trade is followed until it closes.
				time.Sleep(300 * time.Millisecond)
				r.until("the kept stop", r.stopFor(4))
				r.x.with(r.x.trigger)
			}
			if err := wait(); err != nil {
				t.Fatal(err)
			}
			r.flat()
			if !strings.Contains(r.haltReason(), "halted by the owner") {
				t.Fatalf("halt %q", r.haltReason())
			}
			if err := r.start(t.Context(), "two", demoOrder())(); err == nil || r.entries() != 1 {
				t.Fatalf("entry after a halt: %v", err)
			}
		})
	}
}

func TestDemoEntryNeedsConfirmation(t *testing.T) {
	r := newDemoRig(t)
	r.answer = func(_ context.Context, text string) (bool, error) {
		if !strings.Contains(text, "trade 1 of the first 10: BUY at most 0.004 BTC at 70000.0, stop 69700.0, target 71000.0, 5x") {
			t.Errorf("summary %q", text)
		}
		return false, nil
	}
	if err := r.start(t.Context(), "one", demoOrder())(); err == nil || !strings.Contains(err.Error(), "not confirmed") {
		t.Fatal(err)
	}
	// Evidence that turns bad while the owner thinks stops the entry.
	r.answer = func(context.Context, string) (bool, error) {
		r.x.with(func() { r.x.quoteAge = time.Minute })
		return true, nil
	}
	if err := r.start(t.Context(), "one", demoOrder())(); err == nil || !strings.Contains(err.Error(), "quote") {
		t.Fatal(err)
	}
	if len(r.x.writes) != 0 {
		t.Fatal(r.x.writes)
	}
	for text, want := range map[string]bool{"yes\n": true, "y\n": false, "\n": false, "": false, "yes": false, "no\n": false} {
		if got, err := askOwner(strings.NewReader(text), r)(t.Context(), "x"); got != want || err != nil {
			t.Errorf("answer %q: %v %v", text, got, err)
		}
	}
}

func TestDemoEntryRefusesBadEvidence(t *testing.T) {
	for name, change := range map[string]func(*fakeDemo, *guard.Order){
		"stale quote":           func(f *fakeDemo, _ *guard.Order) { f.quoteAge = 5 * time.Second },
		"account unreadable":    func(f *fakeDemo, _ *guard.Order) { f.accountDown = true },
		"empty wallet":          func(f *fakeDemo, _ *guard.Order) { f.wallet = "0" },
		"order in other symbol": func(f *fakeDemo, _ *guard.Order) { f.otherOrders = true },
		"other leverage":        func(f *fakeDemo, _ *guard.Order) { f.leverage = 10 },
		"crossing price":        func(_ *fakeDemo, o *guard.Order) { o.Entry = 700_010 },
		"no stop":               func(_ *fakeDemo, o *guard.Order) { o.Stop = 0 },
		"stop in the noise":     func(_ *fakeDemo, o *guard.Order) { o.Stop = 699_900 },
		"stop beyond crash":     func(_ *fakeDemo, o *guard.Order) { o.Stop = 500_000 },
		"too much risk":         func(_ *fakeDemo, o *guard.Order) { o.Lots = 100_000 },
		"position not ours":     func(f *fakeDemo, _ *guard.Order) { f.lots, f.entry = 1, 700_000 },
	} {
		t.Run(name, func(t *testing.T) {
			r := newDemoRig(t)
			r.maker = 100 * time.Millisecond
			o := demoOrder()
			change(r.x, o)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := r.start(ctx, "one", o)(); err == nil || r.entries() != 0 {
				t.Fatalf("%v, %d entries", err, r.entries())
			}
			if name == "position not ours" {
				if n, lots := r.x.stops(); n != 1 || lots != 1 {
					t.Fatal("an unknown position must still get a stop")
				}
			} else if len(r.x.writes) != 0 {
				t.Fatal(r.x.writes)
			}
		})
	}
}

func TestDemoRefusesProductionHost(t *testing.T) {
	for _, host := range []string{"https://fapi.binance.com", "https://demo-fapi.binance.com", "https://demo-fapi.binance.com.evil.example", "http://192.0.2.1:80", "http://localhost:80",
		"http://127.0.0.1@fapi.binance.com", "https://127.0.0.1:1", "http://127.0.0.1:1/x", "", "://"} {
		if _, err := binance.NewLoopback(host, time.Now); err == nil {
			t.Errorf("fixture adapter accepts %q", host)
		}
	}
	t.Setenv("TETIK_DEMO_API_KEY", "not-a-real-key")
	t.Setenv("TETIK_DEMO_API_SECRET", "not-a-real-secret")
	for _, env := range []string{"", "live"} {
		t.Setenv("BINANCE_ENV", env)
		dir := filepath.Join(t.TempDir(), "must-not-exist")
		for _, command := range []string{"--demo-entry", "--demo-reconcile", "--demo-protect"} {
			args := []string{command, "--dir", dir}
			if command == "--demo-entry" {
				args = append(args, "--config-dir", filepath.Join("..", "..", "config"))
			}
			if err := Run(t.Context(), "core", args, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "BINANCE_ENV=demo") {
				t.Errorf("%s with BINANCE_ENV=%q: %v", command, env, err)
			}
		}
	}
	// A live key under its usual name is never used.
	t.Setenv("BINANCE_ENV", "demo")
	t.Setenv("TETIK_DEMO_API_KEY", "")
	t.Setenv("BINANCE_API_KEY", "not-a-real-key")
	t.Setenv("BINANCE_API_SECRET", "not-a-real-secret")
	if _, err := binance.NewDemo(time.Now); err == nil || !strings.Contains(err.Error(), "TETIK_DEMO_API_KEY") {
		t.Fatalf("live credential names accepted: %v", err)
	}
}

// TestOnlyOneSignedEntryPath reads the source: one function in one package builds
// the entry order, one executor calls it, and one command builds the executor.
func TestOnlyOneSignedEntryPath(t *testing.T) {
	found := map[string][]string{}
	add := func(what, where string) {
		if !slices.Contains(found[what], where) {
			found[what] = append(found[what], where)
		}
	}
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != root && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		for _, decl := range file.Decls {
			where := filepath.ToSlash(rel)
			if fn, ok := decl.(*ast.FuncDecl); ok {
				where += ":" + fn.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.BasicLit:
					if text, err := strconv.Unquote(n.Value); err == nil && n.Kind == token.STRING {
						switch {
						case text == "GTX" && strings.HasSuffix(where, ":SubmitPostOnly"), text == "newClientOrderId":
							add(text, where)
						case strings.Contains(text, "X-MBX-APIKEY"):
							add("signed request", where)
						case strings.Contains(text, "batchOrders"), strings.Contains(text, "order/modify"):
							add("other order endpoint", where)
						}
					}
				case *ast.CallExpr:
					if call, ok := n.Fun.(*ast.SelectorExpr); ok {
						pkg, _ := call.X.(*ast.Ident)
						switch {
						case call.Sel.Name == "SubmitPostOnly":
							add("submit call", where)
						case call.Sel.Name == "New" && pkg != nil && pkg.Name == "execution":
							add("executor", where)
						}
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for what, want := range map[string][]string{
		"GTX": {"internal/binance/entry.go:SubmitPostOnly"},
		// Close sends the reduce-only market order.
		"newClientOrderId":     {"internal/binance/demo.go:Close", "internal/binance/entry.go:SubmitPostOnly"},
		"signed request":       {"internal/binance/demo.go:signed"},
		"other order endpoint": nil,
		"submit call":          {"internal/execution/execution.go:Enter"},
		"executor":             {"internal/runtime/demo_entry.go:newDemoEntry"},
	} {
		if !slices.Equal(found[what], want) {
			t.Errorf("%s in %v, want %v", what, found[what], want)
		}
	}
}
