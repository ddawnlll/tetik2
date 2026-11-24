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
