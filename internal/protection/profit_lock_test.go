package protection

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestProfitLockBreakevenAndNonWideningAcceptance exercises the full
// acceptance matrix for long and short positions: initial stop, breakeven,
// profit-lock, widening refusal, partial close, unreadable exchange outage,
// watchdog recognition, and restart continuity.
func TestProfitLockBreakevenAndNonWideningAcceptance(t *testing.T) {
	ctx := t.Context()

	for _, tc := range []struct {
		name         string
		lots         int64
		entry        int64
		initStop     int64
		beMark       int64
		profitMark   int64
		profitStop   int64
		tooWideStop  int64
		widenBack    int64
		gapMark      int64
		reducedLots  int64
		closeSideVal int64
	}{
		{
			name:         "long",
			lots:         3,
			entry:        700_000,
			initStop:     690_000,
			beMark:       720_000,
			profitMark:   780_000,
			profitStop:   760_000, // +60,000 ticks (> entry crash bound 29,750), 20,000 below mark
			tooWideStop:  740_000, // 40,000 below mark > 29,750 bound
			widenBack:    755_000,
			gapMark:      755_000, // mark gapped below requested 760_000
			reducedLots:  2,
			closeSideVal: -1,
		},
		{
			name:         "short",
			lots:         -3,
			entry:        700_000,
			initStop:     710_000,
			beMark:       680_000,
			profitMark:   620_000,
			profitStop:   640_000, // +60,000 ticks profit lock, 20,000 above mark
			tooWideStop:  660_000, // 40,000 above mark > 29,750 bound
			widenBack:    645_000,
			gapMark:      645_000,
			reducedLots:  -2,
			closeSideVal: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Position{Lots: tc.lots, Entry: tc.entry, Leverage: 20}
			m := &moving{
				reads: []Snapshot{{
					Position: p,
					Mark:     tc.beMark,
					Triggers: []Trigger{{ID: "sl-init", Side: tc.closeSideVal, Lots: size(tc.lots), Price: tc.initStop, Stop: true, ReduceOnly: true}},
				}},
			}

			// 1. Initial stop is recognized as protected.
			if !Protected(m.reads[0]) {
				t.Fatal("initial stop not recognized as protected")
			}

			// 2. Move stop to breakeven: new stop placed before old stop canceled.
			if err := AdjustAt(ctx, m, p, tc.entry, 0, tc.beMark); err != nil {
				t.Fatalf("breakeven AdjustAt failed: %v", err)
			}
			if want := []string{"place:sl", "cancel:sl-init"}; !reflect.DeepEqual(m.calls, want) {
				t.Fatalf("breakeven calls = %v, want %v", m.calls, want)
			}
			beTrigger := m.placed[len(m.placed)-1]
			beSnap := Snapshot{Position: p, Mark: tc.profitMark, Triggers: []Trigger{beTrigger}}
			if !Protected(beSnap) {
				t.Fatal("breakeven stop not recognized as protected")
			}

			// 3. Move stop to profit-lock (far beyond entry crash distance, within mark crash distance).
			m.calls = nil
			m.reads = []Snapshot{beSnap}
			if err := AdjustAt(ctx, m, p, tc.profitStop, 0, tc.profitMark); err != nil {
				t.Fatalf("profit-lock AdjustAt failed: %v", err)
			}
			if len(m.calls) != 2 || m.calls[0] != "place:sl" || !strings.HasPrefix(m.calls[1], "cancel:sl-") {
				t.Fatalf("profit-lock calls = %v", m.calls)
			}
			lockTrigger := m.placed[len(m.placed)-1]
			lockSnap := Snapshot{Position: p, Mark: tc.profitMark, Triggers: []Trigger{lockTrigger}}
			if !Protected(lockSnap) {
				t.Fatal("profit-lock stop not recognized as protected")
			}

			// 4. Watchdog must recognize profit-lock stop (and breakeven stop) and NOT replace it with crash stop.
			var w Watchdog
			m.calls = nil
			m.reads = []Snapshot{lockSnap}
			now := time.Unix(1000, 0)
			if err := w.Poll(ctx, m, now, now, 30*time.Second, 5*time.Second); err != nil {
				t.Fatalf("watchdog poll 1: %v", err)
			}
			if err := w.Poll(ctx, m, now.Add(10*time.Second), now.Add(10*time.Second), 30*time.Second, 5*time.Second); err != nil {
				t.Fatalf("watchdog poll 2: %v", err)
			}
			if len(m.calls) != 0 {
				t.Fatalf("watchdog touched a profit-locked position: %v", m.calls)
			}

			// 5. Reject stop widening back toward entry or breakeven.
			m.calls = nil
			m.reads = []Snapshot{lockSnap}
			if err := AdjustAt(ctx, m, p, tc.widenBack, 0, tc.profitMark); err == nil || !strings.Contains(err.Error(), "widening") {
				t.Fatalf("widening was not refused: %v", err)
			}
			if len(m.calls) != 0 {
				t.Fatalf("widening attempt wrote to exchange: %v", m.calls)
			}

			// 6. Reject profit-lock stop farther from mark than crash bound.
			if err := AdjustAt(ctx, m, p, tc.tooWideStop, 0, tc.profitMark); err == nil {
				t.Fatal("stop farther from mark than crash bound was accepted")
			}

			// 7. Reject stop that is no longer protective because mark gapped past it.
			m.reads = []Snapshot{{Position: p, Mark: tc.gapMark, Triggers: []Trigger{beTrigger}}}
			if err := AdjustAt(ctx, m, p, tc.profitStop, 0, tc.profitMark); err == nil {
				t.Fatal("stop invalid after mark gap was accepted")
			}

			// 8. Partial close: stop coverage must cover remaining size and adjust cleanly.
			reduced := Position{Lots: tc.reducedLots, Entry: tc.entry, Leverage: 20}
			m.calls = nil
			m.reads = []Snapshot{{Position: reduced, Mark: tc.profitMark, Triggers: []Trigger{lockTrigger}}}
			if !Protected(m.reads[0]) {
				t.Fatal("trigger covering larger lots than reduced position should still protect it")
			}
			// Under-covering trigger (1 lot for 2-lot position) is NOT protected.
			underSnap := Snapshot{Position: reduced, Mark: tc.profitMark, Triggers: []Trigger{{ID: "sl-small", Side: tc.closeSideVal, Lots: 1, Price: tc.profitStop, Stop: true, ReduceOnly: true}}}
			if Protected(underSnap) {
				t.Fatal("under-covering stop reported as protected")
			}
			if err := AdjustAt(ctx, m, p, tc.profitStop, 0, tc.profitMark); err != nil {
				t.Fatalf("partial close re-size failed: %v", err)
			}
			if got := m.placed[len(m.placed)-1]; got.Lots != size(tc.reducedLots) || got.Price != tc.profitStop {
				t.Fatalf("resized trigger = %+v", got)
			}

			// 9. Unreadable exchange during adjustment keeps known stop and never closes.
			outage := &moving{errs: 1 << 30}
			if err := AdjustAt(ctx, outage, p, tc.profitStop, 0, tc.profitMark); err == nil || len(outage.calls) != 0 {
				t.Fatalf("outage modified exchange: calls=%v err=%v", outage.calls, err)
			}

			// 10. Restart continuity: a fresh Watchdog reading the persisted profit-lock snapshot stays calm.
			var restarted Watchdog
			m.calls = nil
			m.reads = []Snapshot{{Position: reduced, Mark: tc.profitMark, Triggers: []Trigger{{ID: "sl-restarted", Side: tc.closeSideVal, Lots: size(tc.reducedLots), Price: tc.profitStop, Stop: true, ReduceOnly: true}}}}
			if err := restarted.Poll(ctx, m, now, now, 30*time.Second, 5*time.Second); err != nil || len(m.calls) != 0 {
				t.Fatalf("restarted watchdog altered profit-locked stop: calls=%v err=%v", m.calls, err)
			}
		})
	}
}

func TestStopForAtAndCrashStopFallback(t *testing.T) {
	longPos := Position{Lots: 2, Entry: 700_000, Leverage: 20}
	if got := StopForAt(longPos, 760_000, 780_000); got != 760_000 {
		t.Fatalf("profit lock StopForAt = %d, want 760000", got)
	}
	if got := StopForAt(longPos, 700_000, 720_000); got != 700_000 {
		t.Fatalf("breakeven StopForAt = %d, want 700000", got)
	}
	// Too far below mark falls back to crash stop.
	if got := StopForAt(longPos, 740_000, 780_000); got != 670_250 {
		t.Fatalf("wide profit lock StopForAt = %d, want crash 670250", got)
	}
	// StopFor (without mark) keeps legacy losing-side demo behavior.
	if got := StopFor(longPos, 760_000); got != 670_250 {
		t.Fatalf("legacy StopFor changed: %d", got)
	}
	// Resting stop worse than crash is rejected by Protected.
	badSnap := Snapshot{
		Position: longPos,
		Triggers: []Trigger{{ID: "sl-too-wide", Side: -1, Lots: 2, Price: 500_000, Stop: true, ReduceOnly: true}},
	}
	if Protected(badSnap) {
		t.Fatal("stop worse than crash stop reported as protected")
	}
	// Zero mark is rejected by AdjustAt.
	if err := AdjustAt(context.Background(), &fake{}, longPos, 700_000, 0, 0); err == nil {
		t.Fatal("AdjustAt accepted zero mark")
	}
	// Breakeven stop remains valid even when mark is far above entry (> entry crash bound).
	if got := StopForAt(longPos, 700_000, 780_000); got != 700_000 {
		t.Fatalf("breakeven StopForAt far from mark = %d, want 700000", got)
	}
	shortPos := Position{Lots: -2, Entry: 700_000, Leverage: 20}
	if got := StopForAt(shortPos, 700_000, 620_000); got != 700_000 {
		t.Fatalf("short breakeven StopForAt far from mark = %d, want 700000", got)
	}
}
