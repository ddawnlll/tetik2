package binance

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
	t.Setenv("BINANCE_API_KEY", "fixture-key")
	t.Setenv("BINANCE_API_SECRET", "fixture-secret")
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
	d := &Demo{endpoint: server.URL, client: server.Client(), now: func() time.Time { return time.UnixMilli(1234) }}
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
