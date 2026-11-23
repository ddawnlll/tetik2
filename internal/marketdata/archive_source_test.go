package marketdata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const exchangeInfoBody = `{"timezone":"UTC","serverTime":1794823329053,"futuresType":"U_MARGINED","rateLimits":[{"rateLimitType":"REQUEST_WEIGHT","interval":"MINUTE","intervalNum":1,"limit":2400}],"symbols":[{"symbol":"BTCUSDT","quoteAsset":"USDT","contractType":"PERPETUAL","status":"TRADING","filters":[{"filterType":"PRICE_FILTER","tickSize":"0.10"},{"filterType":"LOT_SIZE","stepSize":"0.001"}]}]}`
const premiumBody = `[{"symbol":"GALAUSDT","markPrice":"0.00139900","indexPrice":"0.00140049","lastFundingRate":"0.00003850","nextFundingTime":1794873600000,"time":1794858887000}]`
const tickersBody = `[{"symbol":"BTCUSDT","quoteVolume":"308029.69480","lastPrice":"892.22"}]`
const oiBody = `[{"symbol":"BTCUSDT","sumOpenInterest":"92982.07900000","sumOpenInterestValue":"6029148207.98293700","timestamp":1794858600000}]`
const takerBody = `[{"buySellRatio":"1.7580","sellVol":"117.5870","buyVol":"206.7170","timestamp":1794858300000}]`

func TestDecodeExchangeInfo(t *testing.T) {
	info, err := decodeExchangeInfo(exchangeInfoBody)
	if err != nil {
		t.Fatal(err)
	}
	if info.weightLimit == nil || *info.weightLimit != 2400 || len(info.symbols) != 1 {
		t.Fatalf("info = %+v", info)
	}
	if info.symbols[0].tickSizeE8 != 10_000_000 || info.symbols[0].stepSizeE8 != 100_000 {
		t.Fatalf("sizes = %+v", info.symbols[0])
	}
	if info.symbols[0].contractType != "PERPETUAL" || info.serverTimeMS != 1_794_823_329_053 {
		t.Fatalf("symbol = %+v time=%d", info.symbols[0], info.serverTimeMS)
	}
	if _, err := decodeExchangeInfo(`{"serverTime":1}`); err == nil {
		t.Fatal("a listing without symbols must fail")
	}
}

func TestDecodePremiumTickersAndFlows(t *testing.T) {
	premiums, err := decodePremium(premiumBody)
	if err != nil {
		t.Fatal(err)
	}
	if premiums[0].markPriceE8 != 139_900 || premiums[0].fundingPPB != 38_500 ||
		premiums[0].nextFundingMS != 1_794_873_600_000 {
		t.Fatalf("premium = %+v", premiums[0])
	}
	tickers, err := decodeTickers(tickersBody)
	if err != nil || tickers[0].quoteVolumeE8 != 30_802_969_480_000 {
		t.Fatalf("tickers = %+v, %v", tickers, err)
	}
	points, err := decodeOpenInterest(oiBody)
	if err != nil {
		t.Fatal(err)
	}
	if points[0].oiE8 != 9_298_207_900_000 || points[0].oiValueE8 != 602_914_820_798_293_700 {
		t.Fatalf("oi = %+v", points[0])
	}
	taker, err := decodeTakerFlow(takerBody)
	if err != nil {
		t.Fatal(err)
	}
	if taker[0].buyE8 != 20_671_700_000 || taker[0].sellE8 != 11_758_700_000 || taker[0].cellMS != 1_794_858_300_000 {
		t.Fatalf("taker = %+v", taker[0])
	}
	if _, err := decodePremium(`[{"symbol":"BTCUSDT","markPrice":"1.0"}]`); err == nil {
		t.Fatal("a premium without funding must fail")
	}
	if _, err := decodeTickers(`[{"symbol":"BTCUSDT","quoteVolume":"abc"}]`); err == nil ||
		!strings.Contains(err.Error(), "BTCUSDT") {
		t.Fatalf("error = %v", err)
	}
}

func TestArchiveHTTPSourceReportsStatusWithoutRetry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/rate":
			writer.Header().Set("Retry-After", "2")
			writer.WriteHeader(http.StatusTooManyRequests)
		case "/ban":
			writer.WriteHeader(http.StatusTeapot)
		default:
			writer.WriteHeader(http.StatusInternalServerError)
			_, _ = writer.Write([]byte("down"))
		}
	}))
	defer server.Close()
	source := newBinanceRest(server.URL, retryPolicy{attempts: 3, baseMS: 1, maxMS: 1}, time.Second)
	if _, err := source.getText(context.Background(), "/rate"); err == nil {
		t.Fatal("429 must fail")
	} else if limited, ok := err.(*rateLimitedError); !ok || limited.retryAfterMS != 2000 {
		t.Fatalf("error = %#v", err)
	}
	if _, err := source.getText(context.Background(), "/ban"); err == nil || !isBanned(err) {
		t.Fatalf("error = %v", err)
	}
	if _, err := source.getText(context.Background(), "/down"); err == nil {
		t.Fatal("5xx must fail after the retries")
	} else if status, ok := err.(*httpStatusError); !ok || status.status != 500 {
		t.Fatalf("error = %#v", err)
	}
}
