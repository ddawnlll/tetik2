package binance

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDemoFillsAfterRejectsNonadvancingPage(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	fill := func(id int) string {
		return fmt.Sprintf(`{"id":%d,"orderId":25,"time":%d,"symbol":"BTCUSDT","side":"SELL","positionSide":"BOTH","qty":"0.002","price":"70000.10","commission":"0.005","commissionAsset":"USDT","realizedPnl":"-0.000001","maker":false}`, id, now.UnixMilli())
	}
	for _, tc := range []struct {
		name, body string
		wantErr    bool
	}{
		{"full", "[" + fill(12) + "," + fill(13) + "]", false},
		{"duplicate", "[" + fill(12) + "," + fill(12) + "]", true},
		{"stale cursor", "[" + fill(11) + "]", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				payload, sig, ok := strings.Cut(r.URL.RawQuery, "&signature=")
				if !ok || sig != signature(payload, "fixture-secret") || r.Method != http.MethodGet || r.URL.Path != "/fapi/v1/userTrades" || q.Get("fromId") != "12" || q.Get("limit") != "2" || q.Get("symbol") != "BTCUSDT" {
					t.Error("invalid signed fill query")
				}
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			d := &Demo{endpoint: server.URL, loopback: true, client: server.Client(), now: func() time.Time { return now }, key: "fixture-key", secret: "fixture-secret"}
			got, more, err := d.FillsAfter(t.Context(), 11, 2)
			if tc.wantErr {
				if err == nil || len(got) != 0 || more {
					t.Fatalf("unexpected partial result: %+v %v %v", got, more, err)
				}
				return
			}
			if err != nil || len(got) != 2 || !more || got[1].ID != 13 || got[1].Side != -1 || got[1].Lots != 2 || got[1].PriceTicks != 700001 || got[1].RealizedMicroUSDT != -1 {
				t.Fatalf("unexpected page: %+v %v %v", got, more, err)
			}
		})
	}
}

func TestMicroUSDTRoundsAgainstTheAccount(t *testing.T) {
	for _, tc := range []struct {
		text string
		cost bool
		want int64
	}{{"0.05600008", true, 56001}, {"-0.05600008", true, -56000}, {"0.05600008", false, 56000}, {"-0.05600008", false, -56001}, {"0.01", true, 10000}, {"-0.00000001", false, -1}, {"0", false, 0}} {
		if got, err := microUSDT(tc.text, tc.cost); err != nil || got != tc.want {
			t.Errorf("%s cost %v: %d, %v; want %d", tc.text, tc.cost, got, err, tc.want)
		}
	}
	if _, err := microUSDT("0.000000001", true); err == nil {
		t.Error("nine decimals accepted")
	}
}
