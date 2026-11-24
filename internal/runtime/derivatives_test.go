package runtime

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestPaperDerivativeEvidenceUsesOnlyKnownRows(t *testing.T) {
	const now int64 = 1_800_000_000_000
	for _, valid := range []bool{true, false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.Header.Get("X-MBX-APIKEY") != "" || r.URL.Query().Has("signature") || r.URL.Query().Get("endTime") != strconv.FormatInt(now, 10) {
				t.Error("derivatives must use public point-in-time queries")
			}
			switch r.URL.Path {
			case "/fapi/v1/fundingRate":
				at := now - 180_000
				if !valid {
					at = now + 1
				}
				fmt.Fprintf(w, `[{"symbol":"BTCUSDT","fundingTime":%d,"fundingRate":"-0.00010000"}]`, at)
			case "/futures/data/openInterestHist":
				prev := now - 300_000
				if !valid {
					prev--
				}
				fmt.Fprintf(w, `[{"symbol":"BTCUSDT","timestamp":%d,"sumOpenInterest":"21.500"},{"symbol":"BTCUSDT","timestamp":%d,"sumOpenInterest":"22.000"}]`, now, prev)
			default:
				http.NotFound(w, r)
			}
		}))
		funding, oi := (publicFeed{srv.URL, srv.Client()}).derivatives(t.Context(), now)
		srv.Close()
		if valid && (funding == nil || funding.RateE8 != -10_000 || oi == nil || oi.Lots != 21_500 || oi.Delta5mLots != -500) {
			t.Fatalf("wrong derivative evidence: %+v %+v", funding, oi)
		}
		if !valid && (funding != nil || oi != nil) {
			t.Fatalf("accepted future or gapped derivative evidence: %+v %+v", funding, oi)
		}
	}
}
