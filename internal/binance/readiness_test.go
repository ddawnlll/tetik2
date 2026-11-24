package binance

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDemoReadinessUsesOnlyGETAndDoesNotAuthorizeProduction(t *testing.T) {
	for _, tc := range []struct {
		name, tick, want string
		skew             int64
	}{
		{name: "healthy", tick: "0.100", skew: 100},
		{name: "clock skew", tick: "0.100", skew: 2000, want: "clock check failed"},
		{name: "filter drift", tick: "0.200", want: "price tick drift"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("BINANCE_API_KEY", "fixture-key")
			t.Setenv("BINANCE_API_SECRET", "fixture-secret")
			now := time.UnixMilli(1_800_000_000_000)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Error("readiness made a write request")
					w.WriteHeader(400)
					return
				}
				public := r.URL.Path == "/fapi/v1/time" || r.URL.Path == "/fapi/v1/exchangeInfo"
				if public && r.Header.Get("X-MBX-APIKEY") != "" || !public && r.Header.Get("X-MBX-APIKEY") != "fixture-key" {
					t.Error("unexpected auth header")
				}
				switch r.URL.Path {
				case "/fapi/v1/time":
					fmt.Fprintf(w, `{"serverTime":%d}`, now.UnixMilli()+tc.skew)
				case "/fapi/v1/exchangeInfo":
					fmt.Fprintf(w, `{"symbols":[{"symbol":"BTCUSDT","status":"TRADING","contractType":"PERPETUAL","quoteAsset":"USDT","filters":[{"filterType":"PRICE_FILTER","tickSize":%q},{"filterType":"LOT_SIZE","stepSize":"0.0010"}]}]}`, tc.tick)
				case "/fapi/v2/positionRisk":
					fmt.Fprint(w, `[{"symbol":"BTCUSDT","positionSide":"BOTH","positionAmt":"0.000"}]`)
				case "/fapi/v1/openOrders", "/fapi/v1/openAlgoOrders":
					fmt.Fprint(w, `[]`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			d := &Demo{endpoint: server.URL, client: server.Client(), now: func() time.Time { return now }}
			got, err := d.CheckReadiness(t.Context())
			if got.ProductionReady {
				t.Fatal("demo authorized production")
			}
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("got %v", err)
				}
				return
			}
			if err != nil || !got.ClockOK || !got.FiltersOK || !got.AccountReadable || !got.Flat {
				t.Fatalf("got %+v: %v", got, err)
			}
		})
	}
}
