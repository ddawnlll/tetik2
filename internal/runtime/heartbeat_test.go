package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tetik/internal/binance"
	"tetik/internal/protection"
)

func beat(t *testing.T, path string) time.Time {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime()
}

func TestHeartbeatReplacesTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "heartbeat")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if err := writeHeartbeat(path); err != nil || time.Since(beat(t, path)) > time.Minute {
		t.Fatalf("%v %v", err, beat(t, path))
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".heartbeat-*")); len(left) != 0 {
		t.Fatal(left)
	}
	if err := writeHeartbeat(filepath.Join(path, "x")); err == nil {
		t.Fatal("a failed write reported success")
	}
}

// TestHeartbeatStopsWhenCoreIsStuck: the file moves only with complete cycles. A
// request that hangs and a cycle that fails must both let it go stale.
func TestHeartbeatStopsWhenCoreIsStuck(t *testing.T) {
	for name, breakIt := range map[string]func(*fakeDemo){
		"hanging": func(f *fakeDemo) { f.hang = make(chan struct{}) },
		"failing": func(f *fakeDemo) { f.accountDown = true },
	} {
		t.Run(name, func(t *testing.T) {
			r := newDemoRig(t)
			r.x.fill = 4
			path := filepath.Join(r.dir, "heartbeat")
			wait := r.start(t.Context(), "one", demoOrder())
			r.until("a stop", r.stopFor(4))
			first := beat(t, path)
			r.until("a moving heartbeat", func() bool { return beat(t, path).After(first) })
			r.x.with(func() { breakIt(r.x) })
			time.Sleep(100 * time.Millisecond) // the cycle that was already past its last request
			stuck := beat(t, path)
			if name == "failing" {
				r.until("a cycle that has ended with an error", func() bool { return strings.Contains(r.text(), "demo supervision:") })
			}
			time.Sleep(1200 * time.Millisecond)
			if now := beat(t, path); !now.Equal(stuck) {
				t.Errorf("the heartbeat moved from %v to %v without a complete cycle", stuck, now)
			}
			r.x.with(func() {
				if r.x.accountDown = false; r.x.hang != nil {
					close(r.x.hang)
					r.x.hang = nil
				}
			})
			r.until("a heartbeat after the recovery", func() bool { return beat(t, path).After(stuck) })
			r.x.with(r.x.trigger)
			// A long failure halts later entries; a short hang does not.
			if err := wait(); name == "hanging" && err != nil || name == "failing" && (err == nil || !strings.Contains(err.Error(), "halted")) {
				t.Fatal(err)
			}
		})
	}
}

// TestHeartbeatStaleCancelsRestingEntries runs the watchdog's poll on an account
// with a resting entry, a position and its stop.
func TestHeartbeatStaleCancelsRestingEntries(t *testing.T) {
	f, url := newFakeDemo(t)
	x, err := binance.NewLoopback(url, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	stop := protection.Trigger{ID: "sl-kept", Side: -1, Lots: 2, Price: 690_000, Stop: true, ReduceOnly: true}
	f.with(func() {
		f.lots, f.entry = 2, 700_000
		f.orders["ent-one"] = &fakeOrder{id: 7, client: "ent-one", side: "BUY", state: "NEW", lots: 2, price: 699_000}
	})
	if err := x.PlaceTrigger(t.Context(), stop); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "heartbeat")
	poll := func() {
		t.Helper()
		var w protection.Watchdog
		if err := w.Poll(t.Context(), x, time.Now(), beat(t, path), 30*time.Second, 5*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeHeartbeat(path); err != nil {
		t.Fatal(err)
	}
	poll()
	if got := f.orders["ent-one"].state; got != "NEW" {
		t.Fatalf("a fresh heartbeat, but the entry is %s", got)
	}
	old := time.Now().Add(-31 * time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	poll()
	if got := f.orders["ent-one"].state; got != "CANCELED" {
		t.Fatalf("a stale heartbeat, but the entry is %s", got)
	}
	if n, lots := f.stops(); n != 1 || lots != 2 || f.lots != 2 {
		t.Fatalf("the stop or the position changed: %d stops for %d lots, position %d", n, lots, f.lots)
	}
}

// TestHeartbeatIsFreshWhenTheEntryIsSent: the owner may think for minutes. The
// watchdog must not see a stale file and cancel the new entry.
func TestHeartbeatIsFreshWhenTheEntryIsSent(t *testing.T) {
	r := newDemoRig(t)
	path := filepath.Join(r.dir, "heartbeat")
	old := time.Now().Add(-time.Hour)
	confirm := r.answer
	r.answer = func(ctx context.Context, text string) (bool, error) {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Error(err)
		}
		return confirm(ctx, text)
	}
	r.x.onEntry = func() {
		if age := time.Since(beat(t, path)); age > 10*time.Second {
			t.Errorf("heartbeat is %v old when the entry arrives", age)
		}
	}
	r.maker = 100 * time.Millisecond
	if err := r.start(t.Context(), "one", demoOrder())(); err != nil || r.entries() != 1 {
		t.Fatal(err)
	}
}

// TestHeartbeatUnwritableRefusesEntries: a running watchdog would cancel the new
// entry. An open trade must still be protected.
func TestHeartbeatUnwritableRefusesEntries(t *testing.T) {
	r := newDemoRig(t)
	block := filepath.Join(r.dir, "heartbeat", "x")
	if err := os.MkdirAll(block, 0700); err != nil {
		t.Fatal(err)
	}
	if err := r.start(t.Context(), "one", demoOrder())(); err == nil || !strings.Contains(err.Error(), "no entry without a heartbeat") || r.entries() != 0 {
		t.Fatalf("%v, %d entries", err, r.entries())
	}
	if err := os.RemoveAll(filepath.Dir(block)); err != nil {
		t.Fatal(err)
	}
	wait := r.start(t.Context(), "two", demoOrder())
	r.until("a resting entry", func() bool { return r.x.orders[demoClientID("two")] != nil })
	if err := errors.Join(os.Remove(filepath.Dir(block)), os.MkdirAll(block, 0700)); err != nil {
		t.Fatal(err)
	}
	r.x.with(func() { r.x.fillEntry(demoClientID("two"), 4) })
	r.until("a stop without a heartbeat", r.stopFor(4))
	r.x.with(r.x.trigger)
	if err := wait(); err != nil {
		t.Fatal(err)
	}
}
