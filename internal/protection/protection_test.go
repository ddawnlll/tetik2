package protection

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

type fake struct {
	snap  Snapshot
	calls []string
	fail  bool
}

func (f *fake) Snapshot(context.Context) (Snapshot, error) { return f.snap, nil }
func (f *fake) PlaceTrigger(_ context.Context, t Trigger) error {
	f.calls = append(f.calls, "place:"+t.ID[:2])
	if f.fail {
		return errors.New("rejected")
	}
	return nil
}
func (f *fake) Cancel(_ context.Context, id string) error {
	f.calls = append(f.calls, "cancel:"+id)
	return nil
}
func (f *fake) Close(_ context.Context, _ string, side, qty int64) error {
	f.calls = append(f.calls, "close")
	if side != -1 || qty != 2 {
		return errors.New("wrong close")
	}
	return nil
}

func TestNewStopAcknowledgedBeforeCancel(t *testing.T) {
	p := Position{Lots: 2, Entry: 700000, Leverage: 20}
	f := &fake{snap: Snapshot{Position: p, Triggers: []Trigger{{ID: "sl-old", Side: -1, Lots: 2, Price: 680000, Stop: true, ReduceOnly: true}}}}
	if err := Ensure(t.Context(), f, p, 690000, 725000); err != nil {
		t.Fatal(err)
	}
	if want := []string{"place:sl", "cancel:sl-old", "place:tp"}; !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %v, want %v", f.calls, want)
	}
	f.calls = nil
	f.fail = true
	if err := Ensure(t.Context(), f, p, 690000, 725000); err == nil {
		t.Fatal("failed stop reported success")
	}
	if want := []string{"place:sl", "place:sl"}; !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("already protected: %v, want %v", f.calls, want)
	}
	f.calls = nil
	f.snap.Triggers = nil
	if err := Ensure(t.Context(), f, p, 690000, 725000); err == nil {
		t.Fatal("naked stop failure reported success")
	}
	if want := []string{"place:sl", "place:sl", "close"}; !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %v, want %v", f.calls, want)
	}
}

func TestWatchdogOnlyCancelsEntriesUntilNakedGrace(t *testing.T) {
	f := &fake{snap: Snapshot{Position: Position{Lots: 2, Entry: 700000, Leverage: 20}, RegularIDs: []string{"ent-first", "entry-not-owned", "sl-protection", "tp-target", "exit-another"}}}
	var w Watchdog
	now := time.Unix(100, 0)
	if err := w.Poll(t.Context(), f, now, now.Add(-31*time.Second), 30*time.Second, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if want := []string{"cancel:ent-first"}; !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %v, want %v", f.calls, want)
	}
	f.calls = nil
	if err := w.Poll(t.Context(), f, now.Add(5*time.Second), now, 30*time.Second, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if want := []string{"place:sl"}; !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %v, want %v", f.calls, want)
	}
}

// moving returns a scripted reading for each call, then repeats the last one.
type moving struct {
	fake
	reads  []Snapshot
	errs   int // failed readings first
	placed []Trigger
}

func (m *moving) Snapshot(context.Context) (Snapshot, error) {
	if m.errs > 0 {
		m.errs--
		return Snapshot{}, errors.New("timeout")
	}
	s := m.reads[0]
	if len(m.reads) > 1 {
		m.reads = m.reads[1:]
	}
	return s, nil
}
func (m *moving) PlaceTrigger(ctx context.Context, t Trigger) error {
	m.placed = append(m.placed, t)
	return m.fake.PlaceTrigger(ctx, t)
}

func TestEnsureRetriesItsFirstReading(t *testing.T) {
	p := Position{Lots: 2, Entry: 700000, Leverage: 20}
	m := &moving{errs: 2, reads: []Snapshot{{Position: p}}}
	if err := Ensure(t.Context(), m, p, 690000, 0); err != nil || len(m.placed) != 1 {
		t.Fatalf("%v %v", m.placed, err)
	}
}

func TestEnsureProtectsAChangedPosition(t *testing.T) {
	seen := Position{Lots: 1, Entry: 700000, Leverage: 20}
	for _, tc := range []struct {
		name string
		now  Position
		side int64
		lots int64
		stop int64
	}{
		{"grown", Position{Lots: 3, Entry: 700100, Leverage: 20}, -1, 3, 690000},
		{"stop no longer on the losing side", Position{Lots: 3, Entry: 689000, Leverage: 20}, -1, 3, 0},
		{"other direction", Position{Lots: -2, Entry: 700000, Leverage: 20}, 1, 2, 0},
	} {
		m := &moving{reads: []Snapshot{{Position: tc.now}}}
		if err := Ensure(t.Context(), m, seen, 690000, 725000); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		got := m.placed[0]
		if !goodStop(tc.now, 0, got) || got.Side != tc.side || got.Lots != tc.lots || tc.stop != 0 && got.Price != tc.stop {
			t.Fatalf("%s: %+v", tc.name, got)
		}
		if tc.side == 1 && len(m.placed) != 1 {
			t.Fatalf("%s: kept a target of the other direction: %+v", tc.name, m.placed)
		}
	}
	flat := &moving{reads: []Snapshot{{}}}
	if err := Ensure(t.Context(), flat, seen, 690000, 0); err == nil || len(flat.placed) != 0 {
		t.Fatalf("a flat account got a stop, or a success: %v %v", flat.placed, err)
	}
}

// TestEnsureWithoutAnyReading: a position that has no known stop gets one, or a
// close. A position that was just seen with a stop is left as it is.
func TestEnsureWithoutAnyReading(t *testing.T) {
	p := Position{Lots: 2, Entry: 700000, Leverage: 20}
	for _, tc := range []struct {
		name   string
		reject bool
		run    func(context.Context, Exchange, Position, int64, int64) error
		calls  []string
		ok     bool
	}{
		{"naked", false, Ensure, []string{"place:sl"}, true},
		{"naked, stop refused", true, Ensure, []string{"place:sl", "place:sl", "close"}, false},
		{"already protected", false, Adjust, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := &moving{errs: 1 << 30, fake: fake{fail: tc.reject}}
			if err := tc.run(t.Context(), m, p, 690000, 0); (err == nil) != tc.ok || !reflect.DeepEqual(m.calls, tc.calls) {
				t.Fatalf("%v %v", m.calls, err)
			}
		})
	}
}
