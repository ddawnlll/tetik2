package binance

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tetik/internal/guard"
	"tetik/internal/protection"
)

func TestBinanceReferenceSignature(t *testing.T) {
	q := "symbol=LTCBTC&side=BUY&type=LIMIT&timeInForce=GTC&quantity=1&price=0.1&recvWindow=5000&timestamp=1499827319559"
	k := "NhqPtmdSJYdKjVHjA7PZj4Mge3R5YNiP1e3UZjInClVN65XAbvqqM6A7H5fATj0j"
	if got := signature(q, k); got != "c8db56825ae71d6d79447849e617115f4a920fa2acdcab2b053c4b2838bd6b71" {
		t.Fatal(got)
	}
}

func TestDemoProtectiveWireContract(t *testing.T) {
	var placed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fields := r.URL.Query()
		payload, sig, ok := strings.Cut(r.URL.RawQuery, "&signature=")
		if !ok || sig != signature(payload, "fixture-secret") || r.Header.Get("X-MBX-APIKEY") != "fixture-key" || fields.Get("symbol") != "BTCUSDT" {
			t.Error("invalid signature or symbol")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /fapi/v2/positionRisk":
			fmt.Fprint(w, `[{"symbol":"BTCUSDT","positionSide":"BOTH","positionAmt":"0.001","entryPrice":"70000.0","leverage":"20"}]`)
		case "GET /fapi/v1/openOrders":
			fmt.Fprint(w, `[{"symbol":"BTCUSDT","clientOrderId":"ent-example"}]`)
		case "GET /fapi/v1/openAlgoOrders":
			if placed.Load() {
				fmt.Fprint(w, `[{"symbol":"BTCUSDT","clientAlgoId":"sl-new","side":"SELL","orderType":"STOP_MARKET","quantity":"0.001","triggerPrice":"68500.0","reduceOnly":true,"workingType":"MARK_PRICE"}]`)
				return
			}
			fmt.Fprint(w, `[{"symbol":"BTCUSDT","clientAlgoId":"sl-example","side":"SELL","orderType":"STOP_MARKET","quantity":"0.001","triggerPrice":"68000.0","reduceOnly":true,"workingType":"MARK_PRICE"}]`)
		case "POST /fapi/v1/algoOrder":
			if fields.Get("reduceOnly") != "true" || fields.Get("side") != "SELL" || fields.Get("triggerPrice") != "68500.0" || fields.Get("type") != "STOP_MARKET" || fields.Get("quantity") != "0.001" || fields.Get("workingType") != "MARK_PRICE" {
				t.Error("invalid trigger fields")
			}
			fmt.Fprint(w, `{"algoId":123,"clientAlgoId":"sl-new"}`)
			placed.Store(true)
		case "POST /fapi/v1/order":
			if fields.Get("reduceOnly") != "true" || fields.Get("side") != "SELL" || fields.Get("type") != "MARKET" || fields.Get("quantity") != "0.001" {
				t.Error("invalid emergency close")
			}
			fmt.Fprint(w, `{"orderId":123,"clientOrderId":"cl-certain"}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	d := &Demo{endpoint: server.URL, loopback: true, client: server.Client(), now: func() time.Time { return time.UnixMilli(1234) }, key: "fixture-key", secret: "fixture-secret"}
	snap, err := d.Snapshot(t.Context())
	if err != nil || !protection.Protected(snap) {
		t.Fatalf("snapshot %+v: %v", snap, err)
	}
	if err = d.PlaceTrigger(t.Context(), protection.Trigger{ID: "sl-new", Side: -1, Lots: 1, Price: 685000, Stop: true, ReduceOnly: true}); err != nil {
		t.Fatal(err)
	}
	if err = d.Close(t.Context(), "cl-certain", -1, 1); err != nil {
		t.Fatal(err)
	}
	if err = d.Cancel(t.Context(), "manual"); err == nil {
		t.Fatal("unowned cancel allowed")
	}
}

// countingTransport fails the test when a request leaves the process.
type countingTransport struct{ t *testing.T }

func (c countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.t.Errorf("a request was sent to %s", r.URL.Host)
	return nil, http.ErrHandlerTimeout
}

// TestDemoRefusesProductionHost changes the host after construction, so only a
// check on every request can stop it.
func TestDemoRefusesProductionHost(t *testing.T) {
	ctx := t.Context()
	for _, host := range []string{"https://fapi.binance.com", "https://api.binance.com", "http://demo-fapi.binance.com", "https://demo-fapi.binance.com:444", "https://demo-fapi.binance.com/x", "http://192.0.2.1", ""} {
		for _, loopback := range []bool{false, true} {
			d := &Demo{endpoint: host, loopback: loopback, client: &http.Client{Transport: countingTransport{t}}, now: time.Now, key: "fixture", secret: "fixture"}
			j, err := openEntryJournal(ctx, t.TempDir(), "fixture")
			if err != nil {
				t.Fatal(err)
			}
			x := &DemoExecution{demoAdapter: d, journal: j}
			calls := map[string]func() error{
				"snapshot": func() error { _, err := d.Snapshot(ctx); return err },
				"trigger": func() error {
					return d.PlaceTrigger(ctx, protection.Trigger{ID: "sl-x", Side: -1, Lots: 1, Price: 1, Stop: true, ReduceOnly: true})
				},
				"cancel":    func() error { return d.Cancel(ctx, "ent-x") },
				"close":     func() error { return d.Close(ctx, "cl-x", 1, 1) },
				"fills":     func() error { _, _, err := d.FillsAfter(ctx, 0, 1); return err },
				"account":   func() error { _, err := d.Account(ctx); return err },
				"history":   func() error { _, err := d.History(ctx, time.Now().Add(-time.Hour), time.Now()); return err },
				"readiness": func() error { _, err := d.CheckReadiness(ctx); return err },
				"public":    func() error { return d.public(ctx, "/fapi/v1/time", &struct{}{}) },
				"endpoint":  func() error { _, err := d.Endpoint(); return err },
				"entry": func() error {
					_, err := x.SubmitPostOnly(ctx, "ent-x", guard.Order{Direction: 1, Lots: 1, Entry: 700000, Stop: 690000, Leverage: 2, Kind: "post_only"})
					return err
				},
				"supervise": func() error { _, err := x.Supervise(ctx, true); return err },
			}
			for name, call := range calls {
				if name == "supervise" && host != "https://fapi.binance.com" {
					continue // it retries for a while; one host is enough
				}
				// A failed supervision halts, and a halt would hide the host error.
				if _, err := j.db.ExecContext(ctx, `DELETE FROM demo_halt`); err != nil {
					t.Fatal(err)
				}
				if err := call(); err == nil || !strings.Contains(err.Error(), "refusing a host") {
					t.Errorf("%s to %q: %v", name, host, err)
				}
			}
			x.CloseJournal()
		}
	}
}
