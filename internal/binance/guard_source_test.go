package binance

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestDemoReconstructReadsCompleteRiskEvidence(t *testing.T) {
	now := time.Date(2026, 2, 6, 0, 0, 0, 3_000_000, time.UTC)
	for _, tc := range []struct {
		name, amount, position, wallet, unrealized string
		overfill                                   bool
		want                                       int64 // 0 = error
	}{
		{"complete split pages", "-1.50000000", "0.001", "18.50000000", "0", false, 20_000_000},
		{"sub-micro income", "-1.50000001", "0.001", "18.50000000", "0", false, 20_000_001},
		{"sub-micro wallet", "-1.50000000", "0.001", "18.50000001", "0", false, 20_000_000},
		{"sub-micro unrealized", "-1.50000000", "0.001", "18.50000000", "0.00000001", false, 20_000_000},
		{"not flat at midnight", "-1.50000000", "0.002", "18.50000000", "0", false, 0},
		{"unprovable same millisecond", "-1.50000000", "0.001", "18.50000000", "0", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := now.UnixMilli() - 3
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("risk command sent %s", r.Method)
				}
				q := r.URL.Query()
				lo, _ := strconv.ParseInt(q.Get("startTime"), 10, 64)
				hi, _ := strconv.ParseInt(q.Get("endTime"), 10, 64)
				switch r.URL.Path {
				case "/fapi/v1/time":
					fmt.Fprintf(w, `{"serverTime":%d}`, now.UnixMilli())
				case "/fapi/v2/account":
					fmt.Fprintf(w, `{"multiAssetsMargin":false,"assets":[{"asset":"USDT","walletBalance":%q,"unrealizedProfit":%q,"updateTime":%d}],"positions":[{"symbol":"BTCUSDT","positionSide":"BOTH","positionAmt":%q,"updateTime":%d}]}`, tc.wallet, tc.unrealized, start, tc.position, start)
				case "/fapi/v1/income":
					if lo == start && hi == now.UnixMilli() || tc.overfill {
						_ = json.NewEncoder(w).Encode(make([]struct{}, 1000))
					} else if lo == start && hi == start+1 {
						fmt.Fprintf(w, `[{"incomeType":"COMMISSION","income":%q,"asset":"USDT","time":%d,"tranId":1}]`, tc.amount, start)
					} else if lo == start+2 && hi == now.UnixMilli() {
						fmt.Fprint(w, `[]`)
					} else {
						t.Errorf("pagination used wrong boundaries: %d %d", lo, hi)
						http.NotFound(w, r)
					}
				case "/fapi/v1/userTrades":
					if q.Get("symbol") != "BTCUSDT" || lo != start || hi != now.UnixMilli() {
						t.Error("trade evidence query incorrect")
					}
					fmt.Fprintf(w, `[{"symbol":"BTCUSDT","id":1,"time":%d,"side":"BUY","positionSide":"BOTH","qty":"0.001"}]`, start)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			d := &Demo{endpoint: srv.URL, loopback: true, client: srv.Client(), key: "fixture", secret: "fixture", now: func() time.Time { return now }}
			result, err := d.Reconstruct(t.Context())
			if tc.want > 0 && (err != nil || result != tc.want) || tc.want == 0 && (err == nil || result != 0) {
				t.Fatalf("result %d error %v", result, err)
			}
		})
	}
}
