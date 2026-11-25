package execution

import (
	"context"
	"errors"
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
