package binance

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"tetik/internal/execution"
	"tetik/internal/guard"
)

func TestDemoRestartsWithUncertainEntry(t *testing.T) {
	t.Run("ambiguous", func(t *testing.T) { exerciseUncertainEntry(t, false) })
	t.Run("post_only_rejected_5022", func(t *testing.T) { exerciseUncertainEntry(t, true) })
}

func exerciseUncertainEntry(t *testing.T, rejected bool) {
	ctx := t.Context()
	dir := t.TempDir()
	var posted atomic.Int32
	var phase atomic.Int32
	var canTrade atomic.Bool
	var staleQuote atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch r.URL.Path {
		case "/fapi/v2/positionRisk":
			fmt.Fprint(w, `[{"symbol":"BTCUSDT","positionSide":"BOTH","positionAmt":"0","marginType":"isolated","leverage":"2"}]`)
		case "/fapi/v1/openOrders", "/fapi/v1/openAlgoOrders", "/fapi/v1/userTrades":
			fmt.Fprint(w, `[]`)
		case "/fapi/v2/account":
			fmt.Fprintf(w, `{"canTrade":%t,"multiAssetsMargin":false,"assets":[{"asset":"USDT","availableBalance":"500"}],"positions":[]}`, canTrade.Load())
		case "/fapi/v1/ticker/bookTicker":
			at := time.Now()
			if staleQuote.Load() {
				at = at.Add(-time.Minute)
			}
			fmt.Fprintf(w, `{"symbol":"BTCUSDT","bidPrice":"70000.0","askPrice":"70000.1","time":%d}`, at.UnixMilli())
		case "/fapi/v1/order":
			if r.Method == http.MethodPost {
				posted.Add(1)
				if q.Get("newClientOrderId") != "ent-one" || q.Get("timeInForce") != "GTX" || q.Get("quantity") != "0.003" || q.Get("side") != "BUY" || q.Get("positionSide") != "BOTH" {
					t.Error("bad maker parameters")
				}
				if rejected {
					w.WriteHeader(400)
					fmt.Fprint(w, `{"code":-5022}`)
					return
				}
				w.WriteHeader(503)
				return
			}
			if r.Method != http.MethodGet || q.Get("origClientOrderId") != "ent-one" {
				t.Error("bad reconciliation query")
			}
			if phase.Load() == 0 {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"code":-2013}`)
				return
			}
			io.WriteString(w, `{"orderId":5,"symbol":"BTCUSDT","clientOrderId":"ent-one","status":"CANCELED","timeInForce":"GTX","type":"LIMIT","side":"BUY","positionSide":"BOTH","executedQty":"0.000","origQty":"0.003","price":"70000.0","reduceOnly":false}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	open := func() *DemoExecution {
		t.Helper()
		j, err := openEntryJournal(ctx, dir, "fixture")
		if err != nil {
			t.Fatal(err)
		}
		return &DemoExecution{journal: j, demoAdapter: &Demo{endpoint: server.URL, loopback: true, client: server.Client(), now: time.Now, key: "fixture", secret: "fixture"}}
	}
	d := open()
	defer d.CloseJournal()
	if extra, err := openEntryJournal(ctx, dir, "fixture"); err == nil {
		extra.db.Close()
		extra.lock.Close()
		t.Fatal("second writer acquired journal")
	}
	o := guard.Order{Direction: 1, Lots: 3, Entry: 700000, Stop: 690000, Leverage: 2, Kind: "post_only"}
	if _, err := d.SubmitPostOnly(ctx, "ent-denied", o); err == nil || posted.Load() != 0 {
		t.Fatalf("missing permission allowed: %v", err)
	}
	canTrade.Store(true)
	staleQuote.Store(true)
	if _, err := d.SubmitPostOnly(ctx, "ent-stale", o); err == nil || posted.Load() != 0 {
		t.Fatalf("stale quote allowed: %v", err)
	}
	staleQuote.Store(false)
	if _, err := d.SubmitPostOnly(ctx, "ent-one", o); err == nil || posted.Load() != 1 || errors.Is(err, execution.ErrPostOnlyRejected) != rejected || errors.Is(err, execution.ErrNotSent) {
		t.Fatalf("did not exercise ambiguous POST: %v, writes=%d", err, posted.Load())
	}
	if err := d.CloseJournal(); err != nil {
		t.Fatal(err)
	}
	d = open()
	defer d.CloseJournal()
	if r, err := d.Recover(ctx); err == nil || r.ID != "ent-one" || r.Original != o {
		t.Fatalf("lost unsettled intent: %+v %v", r, err)
	}
	if _, err := d.SubmitPostOnly(ctx, "ent-two", o); err == nil {
		t.Fatal("second entry accepted while first unknown")
	}
	phase.Store(1)
	if r, err := d.Recover(ctx); err != nil || r.ID != "ent-one" {
		t.Fatalf("terminal recovery: %+v %v", r, err)
	}
	if r, err := d.Recover(ctx); err != nil || r.ID != "" {
		t.Fatalf("clean recovery: %+v %v", r, err)
	}
	if _, err := d.SubmitPostOnly(ctx, "ent-one", o); err == nil || posted.Load() != 1 {
		t.Fatalf("reused ID or duplicate write: %d, %v", posted.Load(), err)
	}
	if err := d.CloseJournal(); err != nil {
		t.Fatal(err)
	}
	if other, err := openEntryJournal(ctx, dir, "other"); err == nil {
		other.db.Close()
		other.lock.Close()
		t.Fatal("cross-account journal opened")
	}
}
