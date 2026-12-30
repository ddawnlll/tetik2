package runtime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCandleVolumeAcceptsExchangeAndFixtureShapes(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int64
		ok   bool
	}{
		{`"1.50000000"`, 150_000_000, true},
		{`"0.00000001"`, 1, true},
		{`0`, 0, true},
		{`"0.000000001"`, 0, false},
		{`"-1.0"`, 0, false},
		{`"abc"`, 0, false},
		{`1.5`, 0, false},
	} {
		got, err := candleVolume(json.RawMessage(tc.raw))
		if tc.ok != (err == nil) || got != tc.want {
			t.Errorf("%s: got %d, %v", tc.raw, got, err)
		}
	}
}

func TestFeedParsesTakerBuyVolumeAndRejectsExceedingTotal(t *testing.T) {
	now := time.UnixMilli(1_800_000_060_000)
	body := fmt.Sprintf(`[[0,"70000.0","70010.0","69990.0","70005.0","2.50000000",%d,"175000.0",10,"1.75000000","122500.0","0"]]`, now.UnixMilli()-1_000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, body)
	}))
	defer srv.Close()

	feed := publicFeed{base: srv.URL, http: srv.Client()}
	rows, err := feed.klines(t.Context(), "1m", now)
	if err != nil || len(rows) != 1 || !rows[0].HasTakerBuy || rows[0].Volume != 250_000_000 || rows[0].TakerBuyVolume != 175_000_000 {
		t.Fatalf("taker buy volume not parsed: %+v err=%v", rows, err)
	}

	// takerBuy > total volume must fail closed.
	body = fmt.Sprintf(`[[0,"70000.0","70010.0","69990.0","70005.0","2.50000000",%d,"175000.0",10,"2.60000000","122500.0","0"]]`, now.UnixMilli()-1_000)
	if _, err := feed.klines(t.Context(), "1m", now); err == nil {
		t.Fatal("accepted takerBuy > total volume")
	}
}

func TestFeedBookQuoteParsesOptionalDepthAndRejectsMalformedQty(t *testing.T) {
	now := int64(1_800_000_000_000)
	body := fmt.Sprintf(`{"symbol":"BTCUSDT","bidPrice":"70000.0","askPrice":"70007.0","bidQty":"3.00000000","askQty":"1.00000000","time":%d}`, now)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, body)
	}))
	defer srv.Close()

	feed := publicFeed{base: srv.URL, http: srv.Client()}
	bq, err := feed.bookQuote(t.Context())
	if err != nil || bq.Book == nil || !bq.Book.HasDepth || bq.Book.SpreadBPS != 1 || bq.Book.ImbalancePPM != 500_000 {
		t.Fatalf("bookQuote with depth wrong: %+v err=%v", bq, err)
	}

	// Backward compatibility: fixture without bidQty/askQty succeeds with HasDepth=false.
	body = fmt.Sprintf(`{"symbol":"BTCUSDT","bidPrice":"70000.0","askPrice":"70007.0","time":%d}`, now)
	bq, err = feed.bookQuote(t.Context())
	if err != nil || bq.Book == nil || bq.Book.HasDepth || bq.Book.SpreadBPS != 1 {
		t.Fatalf("bookQuote without depth wrong: %+v err=%v", bq, err)
	}

	// Negative or partial qty fails closed.
	body = fmt.Sprintf(`{"symbol":"BTCUSDT","bidPrice":"70000.0","askPrice":"70007.0","bidQty":"-1.0","askQty":"1.0","time":%d}`, now)
	if _, err := feed.bookQuote(t.Context()); err == nil {
		t.Fatal("accepted negative bidQty")
	}
	body = fmt.Sprintf(`{"symbol":"BTCUSDT","bidPrice":"70000.0","askPrice":"70007.0","bidQty":"1.0","time":%d}`, now)
	if _, err := feed.bookQuote(t.Context()); err == nil {
		t.Fatal("accepted incomplete bidQty without askQty")
	}
}
