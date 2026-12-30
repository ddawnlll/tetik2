package replay

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPostOnlyReferenceCrossing(t *testing.T) {
	sim := NewFillSim(DefaultFeeSchedule(), DefaultSimConfig())
	order := RecordedToolCall{Name: "place_order", Arguments: json.RawMessage(`{"type":"post_only","side":"buy","qty_lots":1,"leverage":1,"price":1000}`)}
	for _, tc := range []struct {
		mark int64
		code string
	}{{0, "post_only_mark_unavailable"}, {999, "post_only_rejected (-2010)"}, {1000, ""}} {
		if tc.mark != 0 {
			sim.SetMark(tc.mark)
		}
		fills, err := applyToolCall(sim, order, 0, 0, 1)
		if len(fills) != 0 || tc.code == "" && err != nil || tc.code != "" && (err == nil || !strings.Contains(err.Error(), tc.code) || len(sim.resting) > 0) {
			t.Fatalf("mark %d: %v %v", tc.mark, fills, err)
		}
	}
	if len(sim.resting) != 1 {
		t.Fatal("at-mark order did not rest")
	}
}

func TestReplayProtectionCannotReverseOrSurviveFlat(t *testing.T) {
	for _, side := range []Side{Long, Short} {
		for _, stop := range []bool{false, true} {
			sim := NewFillSim(DefaultFeeSchedule(), DefaultSimConfig())
			sim.SetMark(1000)
			if _, err := sim.Place(OrderRequest{ClientID: "entry", Side: side, Qty: 3}, 1); err != nil {
				t.Fatal(err)
			}
			if _, err := sim.Place(OrderRequest{ClientID: "wrong", Side: side, Qty: 1, ReduceOnly: true}, 1); err == nil {
				t.Fatal("increasing reduction")
			}
			sl, tp := int64(990), int64(1010)
			if side == Short {
				sl, tp = tp, sl
			}
			for _, a := range []AlgoOrderRequest{{"sl", sl, side.Opposite(), 3, true}, {"tp", tp, side.Opposite(), 3, false}} {
				if err := sim.PlaceAlgo(a); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := sim.Place(OrderRequest{ClientID: "reduce", Side: side.Opposite(), Qty: 2, ReduceOnly: true}, 2); err != nil {
				t.Fatal(err)
			}
			price, want := tp, tp
			if stop {
				if side == Long {
					price, want = 980, 979
				} else {
					price, want = 1020, 1021
				}
			}
			fills := sim.Step(SimCandle{At: 3, Open: price, Low: price, High: price, Close: price})
			if len(fills) != 1 || fills[0].Price != want || fills[0].Qty != 1 || sim.Position() != nil || len(sim.orders) != 0 {
				t.Fatalf("side %s stop %v: %+v", side, stop, fills)
			}
			if f := sim.Step(SimCandle{Open: 1000, Low: 970, High: 1030, Close: 1000, At: 4}); len(f) != 0 {
				t.Fatal("orphan trigger")
			}
		}
	}
}
