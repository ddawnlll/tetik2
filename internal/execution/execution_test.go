package execution

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"tetik/internal/guard"
	"tetik/internal/ledger"
	"tetik/internal/protection"
)

type testSource struct{ at time.Time }

func (s testSource) Balance(context.Context) (guard.Balance, error) {
	return guard.Balance{Wallet: 20_000_000, Observed: s.at}, nil
}
func (s testSource) Reconstruct(context.Context) (int64, error) { return 0, errors.New("no history") }
func (s testSource) State(context.Context) (State, error) {
	return State{Version: 3, Account: guard.Account{Balance: 20_000_000}, Market: guard.Market{Last: 701000, Mark: 701000, Bid: 700999, Ask: 701001, At: s.at}, Policy: guard.DefaultPolicy()}, nil
}

type fakeExchange struct {
	calls   []string
	pos     protection.Position
	unknown bool
}

func (f *fakeExchange) Snapshot(context.Context) (protection.Snapshot, error) {
	return protection.Snapshot{Position: f.pos}, nil
}
func (f *fakeExchange) PlaceTrigger(_ context.Context, t protection.Trigger) error {
	f.calls = append(f.calls, t.ID[:2])
	return nil
}
func (f *fakeExchange) Cancel(_ context.Context, id string) error {
	f.calls = append(f.calls, "cancel:"+id)
	return nil
}
func (f *fakeExchange) Close(context.Context, string, int64, int64) error {
	f.calls = append(f.calls, "close")
	return nil
}
func (f *fakeExchange) SubmitPostOnly(context.Context, string, guard.Order) (EntryState, error) {
	f.calls = append(f.calls, "submit")
	return EntryState{}, errors.New("ambiguous response")
}
func (f *fakeExchange) LookupEntry(context.Context, string) (EntryState, bool, error) {
	f.calls = append(f.calls, "lookup")
	if f.unknown {
		return EntryState{}, false, errors.New("transport unavailable")
	}
	f.pos = protection.Position{Lots: 1, Entry: 700000, Leverage: 20}
	return EntryState{Resting: true, FilledLots: 1}, true, nil
}

func (f *fakeExchange) Halt(context.Context, string) error { return nil }

func TestAmbiguousMakerFillIsCheckedNotRetried(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		f := &fakeExchange{unknown: unknown}
		src := testSource{at: time.Unix(2_000_000_000, 0)}
		now := func() time.Time { return src.at }
		db, err := ledger.Open(t.Context(), filepath.Join(t.TempDir(), "ledger.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		gate := guard.New(db.SQL(), src, now)
		pv := guard.PreflightView{Version: 3, ATR15Ticks: 900, Fees: guard.FeeSchedule{MakerBPS: 2, TakerBPS: 5}}
		var flight guard.Preflight
		o := guard.Order{Direction: 1, Lots: 2, Entry: 700000, Stop: 697100, Target: 710000, Leverage: 20, Kind: "post_only"}
		if v := flight.Grant(o, pv, now()); !v.Allowed() {
			t.Fatal(v)
		}
		e, err := New(f, src, gate, &flight, now)
		if err != nil {
			t.Fatal(err)
		}
		err = e.Enter(t.Context(), "ent-one", o, 3)
		if unknown {
			if err == nil || !strings.Contains(err.Error(), "outcome unknown") {
				t.Fatalf("error = %v", err)
			}
			if !reflect.DeepEqual(f.calls, []string{"submit", "lookup"}) {
				t.Fatal(f.calls)
			}
			_ = flight.Grant(o, pv, now())
			if err := e.Enter(t.Context(), "ent-two", o, 3); err == nil || !strings.Contains(err.Error(), "halted") {
				t.Fatalf("gate failure: %v", err)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(f.calls, []string{"submit", "lookup", "cancel:ent-one", "sl", "tp"}) {
				t.Fatal(f.calls)
			}
		}
	}
}

// script is an exchange whose readings and answers are set by each test.
type script struct {
	fakeExchange
	entry     EntryState
	submitErr error
	sent      guard.Order
	snaps     []protection.Snapshot // one per reading, the last one repeats
	snapErr   error
	stopErr   error
	cancelErr error
	triggers  []protection.Trigger
	closed    []int64
	halts     []string
	log       []string
}

func (s *script) Snapshot(context.Context) (protection.Snapshot, error) {
	if s.snapErr != nil && s.sent.Lots != 0 {
		return protection.Snapshot{}, s.snapErr
	}
	if s.sent.Lots == 0 || len(s.snaps) == 0 {
		return protection.Snapshot{RegularIDs: s.resting()}, nil
	}
	out := s.snaps[0]
	if len(s.snaps) > 1 {
		s.snaps = s.snaps[1:]
	}
	return out, nil
}
func (s *script) resting() []string {
	if s.entry.Resting && s.sent.Lots != 0 {
		return []string{"ent-one", "sl-kept", "manual"}
	}
	return nil
}
func (s *script) SubmitPostOnly(_ context.Context, _ string, o guard.Order) (EntryState, error) {
	if !errors.Is(s.submitErr, ErrNotSent) {
		s.sent = o
	}
	return s.entry, s.submitErr
}
func (s *script) PlaceTrigger(_ context.Context, t protection.Trigger) error {
	s.log = append(s.log, "stop")
	s.triggers = append(s.triggers, t)
	return s.stopErr
}
func (s *script) Cancel(_ context.Context, id string) error {
	s.log = append(s.log, "cancel:"+id)
	return s.cancelErr
}
func (s *script) Close(_ context.Context, _ string, side, lots int64) error {
	s.log = append(s.log, "close")
	s.closed = append(s.closed, side*lots)
	return nil
}
func (s *script) Halt(_ context.Context, reason string) error {
	s.log = append(s.log, "halt")
	s.halts = append(s.halts, reason)
	return nil
}

var scriptOrder = guard.Order{Direction: 1, Lots: 4, Entry: 700000, Stop: 697100, Leverage: 20, Kind: "post_only"}

// richSource has room for four lots under the risk rules.
type richSource struct{ testSource }

func (s richSource) Balance(context.Context) (guard.Balance, error) {
	return guard.Balance{Wallet: 2_000_000_000, Observed: s.at}, nil
}
func (s richSource) State(ctx context.Context) (State, error) {
	out, err := s.testSource.State(ctx)
	out.Account.Balance = 2_000_000_000
	return out, err
}

func rig(t *testing.T, x Exchange) (*Executor, *guard.Gate) {
	t.Helper()
	src := richSource{testSource{at: time.Unix(2_000_000_000, 0)}}
	now := func() time.Time { return src.at }
	db, err := ledger.Open(t.Context(), filepath.Join(t.TempDir(), "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	// A session of 270 minutes is condition Medium with a 300 minute limit.
	end := src.at.UnixMilli() - 1000
	if err := db.RecordSession(t.Context(), end-270*60_000, end, "sleep"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL().Exec(`INSERT INTO guard_state(day_utc,opening_balance_micro_usdt,source,recorded_at_ms) VALUES(?,2000000000,'recorded',?)`, src.at.Unix()/86400, src.at.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	gate := guard.New(db.SQL(), src, now)
	var flight guard.Preflight
	if v := flight.Grant(scriptOrder, guard.PreflightView{Version: 3, ATR15Ticks: 900, Fees: guard.FeeSchedule{MakerBPS: 2, TakerBPS: 5}}, now()); !v.Allowed() {
		t.Fatal(v)
	}
	e, err := New(x, src, gate, &flight, now)
	if err != nil {
		t.Fatal(err)
	}
	return e, gate
}

func TestMediumConditionSendsTheReducedSize(t *testing.T) {
	x := &script{entry: EntryState{Resting: true}}
	e, gate := rig(t, x)
	gate.EnableConditionGate(guard.ConditionConfig{MediumSleepMinutes: 300, BadSleepMinutes: 240, MediumScorecardBelow: 5, BadScorecardBelow: 3, BadConsecutiveLosses: 3},
		guard.TiltConfig{CooldownAfterStops: 2, Cooldown: 30 * time.Minute, RevengeWindow: 15 * time.Minute})
	if err := e.Enter(t.Context(), "ent-one", scriptOrder, 3); err != nil {
		t.Fatal(err)
	}
	if x.sent.Lots != 2 {
		t.Fatalf("sent %d lots, want half of 4", x.sent.Lots)
	}
}

func TestRefusalBeforeSendingDoesNotHalt(t *testing.T) {
	x := &script{submitErr: fmt.Errorf("%w: stale quote", ErrNotSent)}
	e, gate := rig(t, x)
	if err := e.Enter(t.Context(), "ent-one", scriptOrder, 3); !errors.Is(err, ErrNotSent) {
		t.Fatal(err)
	}
	if len(x.calls)+len(x.halts) != 0 {
		t.Fatalf("lookup or halt after a refusal: %v %v", x.calls, x.halts)
	}
	call, _ := makeCall(scriptOrder)
	src := richSource{testSource{at: time.Unix(2_000_000_000, 0)}}
	state, _ := src.State(t.Context())
	if v := gate.Admit(t.Context(), call, state.Account, state.Market, state.Policy); !v.Allowed() {
		t.Fatalf("gate closed: %v", v)
	}
}

func TestUnknownOutcomeHaltsDurably(t *testing.T) {
	x := &script{submitErr: errors.New("timeout"), fakeExchange: fakeExchange{unknown: true}}
	e, _ := rig(t, x)
	if err := e.Enter(t.Context(), "ent-one", scriptOrder, 3); err == nil || len(x.halts) != 1 {
		t.Fatalf("%v %v", err, x.halts)
	}
}

// TestFillNeverStaysNaked covers gap 7 of ADR 0015: every reading problem after a
// fill ends with a stop for the real position or a reduce-only close.
func TestFillNeverStaysNaked(t *testing.T) {
	pos := func(lots int64, lev uint32) protection.Snapshot {
		return protection.Snapshot{Position: protection.Position{Lots: lots, Entry: 700000, Leverage: lev}}
	}
	filled := EntryState{FilledLots: 4}
	for _, tc := range []struct {
		name    string
		x       *script
		stop    int64 // lots of the stop, signed by its side
		closed  int64
		healthy bool
	}{
		{"shown at once", &script{entry: filled, snaps: []protection.Snapshot{pos(4, 20)}}, -4, 0, true},
		{"shown late", &script{entry: filled, snaps: []protection.Snapshot{{}, pos(1, 20), pos(4, 20)}}, -4, 0, true},
		{"partial fill, the rest is cancelled", &script{entry: EntryState{Resting: true, FilledLots: 1}, snaps: []protection.Snapshot{pos(2, 20)}}, -2, 0, true},
		{"never shown", &script{entry: filled, snaps: []protection.Snapshot{{}}}, 0, -4, false},
		{"unreadable", &script{entry: filled, snapErr: errors.New("timeout")}, 0, -4, false},
		{"smaller than the fill", &script{entry: filled, snaps: []protection.Snapshot{pos(3, 20)}}, -3, 0, false},
		{"larger than the order", &script{entry: filled, snaps: []protection.Snapshot{pos(9, 20)}}, -9, 0, false},
		{"other direction", &script{entry: filled, snaps: []protection.Snapshot{pos(-4, 20)}}, 4, 0, false},
		{"other leverage", &script{entry: filled, snaps: []protection.Snapshot{pos(4, 10)}}, -4, 0, false},
		{"leverage above the envelope", &script{entry: filled, snaps: []protection.Snapshot{pos(4, 50)}}, 0, -4, false},
		{"stop rejected", &script{entry: filled, snaps: []protection.Snapshot{pos(4, 20)}, stopErr: errors.New("rejected")}, -4, -4, false},
		{"cancel fails", &script{entry: EntryState{Resting: true, FilledLots: 1}, snaps: []protection.Snapshot{pos(1, 20)}, cancelErr: errors.New("timeout")}, -1, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, _ := rig(t, tc.x)
			err := e.Enter(t.Context(), "ent-one", scriptOrder, 3)
			var stop, closed int64
			if len(tc.x.triggers) > 0 {
				last := tc.x.triggers[len(tc.x.triggers)-1]
				if !last.Stop || !last.ReduceOnly {
					t.Fatalf("not a reduce-only stop: %+v", last)
				}
				stop = last.Side * last.Lots
			}
			for _, lots := range tc.x.closed {
				closed += lots
			}
			if stop != tc.stop || closed != tc.closed {
				t.Fatalf("stop %d close %d, want %d %d (%v)", stop, closed, tc.stop, tc.closed, err)
			}
			if healthy := err == nil && len(tc.x.halts) == 0; healthy != tc.healthy || (err == nil) != (len(tc.x.halts) == 0) {
				t.Fatalf("err %v, halts %v", err, tc.x.halts)
			}
			if n := len(tc.x.log); !tc.healthy && tc.x.log[n-1] != "halt" {
				t.Fatalf("the halt record must not delay the protection: %v", tc.x.log)
			}
		})
	}
}

func TestHaltCancelsEntriesAndKeepsStops(t *testing.T) {
	x := &script{entry: EntryState{Resting: true}}
	e, gate := rig(t, x)
	if err := e.Enter(t.Context(), "ent-one", scriptOrder, 3); err != nil {
		t.Fatal(err)
	}
	if err := e.Halt(t.Context(), "owner"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"halt", "cancel:ent-one"}; !reflect.DeepEqual(x.log, want) {
		t.Fatalf("%v, want %v", x.log, want)
	}
	call, _ := makeCall(scriptOrder)
	if v := gate.Admit(t.Context(), call, guard.Account{}, guard.Market{}, guard.DefaultPolicy()); v.Clause != "halted" {
		t.Fatal(v)
	}
}

func TestMakerRequiresSupportAndActiveAcknowledgment(t *testing.T) {
	x := &script{}
	// Present an adapter with only the watchdog capability.
	type managementOnly struct{ protection.Exchange }
	e, _ := rig(t, x)
	if _, err := New(managementOnly{x}, e.state, e.gate, e.preflight, e.now); !errors.Is(err, ErrPostOnlyUnsupported) {
		t.Fatalf("missing maker support: %v", err)
	}
	if err := e.Enter(t.Context(), "sl-other", scriptOrder, 3); err == nil || err.Error() != "client_id_invalid" || x.sent.Lots != 0 {
		t.Fatalf("bad id dispatched: %v", err)
	}
	if err := e.Enter(t.Context(), "ent-one", scriptOrder, 3); err == nil || len(x.halts) != 1 {
		t.Fatalf("inactive acknowledgment accepted: %v", err)
	}
}

func TestProtectionAlarmAndClose(t *testing.T) {
	for _, tc := range []struct {
		name    string
		elapsed time.Duration
		fail    bool
		want    error
	}{
		{"on_deadline", 2 * time.Second, false, nil},
		{"protection_deadline_slow", 2001 * time.Millisecond, false, ErrProtectionSlow},
		{"position_unprotected", time.Second, true, protection.ErrUnprotected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := &script{sent: scriptOrder, snaps: []protection.Snapshot{{Position: protection.Position{Lots: 4, Entry: 700000, Leverage: 20}}}}
			if tc.fail {
				x.stopErr = errors.New("stop refused")
			}
			e, _ := rig(t, x)
			start := e.now()
			clock := start
			e.now = func() time.Time { v := clock; clock = start.Add(tc.elapsed); return v }
			err := e.ProtectFill(t.Context(), "ent-one", scriptOrder, EntryState{FilledLots: 4})
			if !errors.Is(err, tc.want) || (len(x.halts) > 0) != (tc.want != nil) {
				t.Fatalf("err=%v halts=%v", err, x.halts)
			}
			if tc.fail && (len(x.triggers) != 2 || len(x.closed) != 1 || x.closed[0] != -4) {
				t.Fatalf("emergency close: %+v", x.log)
			}
			if !tc.fail && (len(x.triggers) != 1 || len(x.closed) > 0) {
				t.Fatalf("lost protection: %+v", x.log)
			}
		})
	}
}
