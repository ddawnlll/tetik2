package runtime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"tetik/internal/fixed"
)

// fakeDemo is a local exchange with one BTCUSDT account. It is test code only.
type fakeDemo struct {
	t  *testing.T
	mu sync.Mutex

	lots, entry int64
	leverage    int
	wallet      string
	incomeRows  []map[string]any
	orders      map[string]*fakeOrder
	algos       map[string]url.Values
	fills       []map[string]any
	nextID      int64
	nextIncome  int64
	updatedMS   int64
	writes      []string // every POST and DELETE, in order

	fill        int64 // lots of a new entry that fill at once
	lostReply   bool  // the entry is stored, but the answer is an error
	rejectEntry bool  // the entry is refused and never stored
	rejectStop  bool
	hideStop    bool // the stop is acknowledged, but it is in no list
	hideFill    int  // position readings that still show a flat account
	accountDown bool
	hang        chan struct{} // every signed request waits until it is closed
	onEntry     func()
	onQuote     func() // runs before each quote
	keepEntry   bool   // every cancel of the entry fails
	rejectClose bool
	positionOut bool          // only the position reading fails
	hideReads   int           // trigger lists that miss the stop
	outOnShow   bool          // the position reading fails once the stop was shown
	downOnFill  bool          // no reading works after the entry has filled
	delay       time.Duration // before every answer
	otherOrders bool          // an open order in another symbol
	bid, ask    int64
	quoteAge    time.Duration
}

type fakeOrder struct {
	id                  int64
	client, side, state string
	lots, filled, price int64
}

func newFakeDemo(t *testing.T) (*fakeDemo, string) {
	t.Helper()
	f := &fakeDemo{t: t, leverage: 5, wallet: "2000", orders: map[string]*fakeOrder{}, algos: map[string]url.Values{}, nextID: 100, nextIncome: 1, updatedMS: time.Now().Add(-time.Minute).UnixMilli(), bid: 700_000, ask: 700_010}
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	return f, server.URL
}

func (f *fakeDemo) with(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

// trade moves the position and writes the exchange fill for it.
func (f *fakeDemo) trade(order int64, side string, lots, price int64, maker bool) {
	sign := int64(1)
	if side == "SELL" {
		sign = -1
	}
	realized := int64(0)
	if f.lots*sign < 0 {
		realized = -sign * (price - f.entry) * lots * 100
	}
	if f.lots += sign * lots; f.lots == 0 {
		f.entry = 0
	} else if f.entry == 0 {
		f.entry = price
	}
	const commission = int64(1_000_008) // 0.01000008 USDT in 1e-8 USDT
	realizedText := fixed.Format(realized*100+realized/max(realized, -realized, 1)*3, 8)
	wallet, err := fixed.Parse(f.wallet, 8)
	profit, parseErr := fixed.Parse(realizedText, 8)
	if err != nil || parseErr != nil {
		f.t.Errorf("fake wallet %q or realized %q: %v %v", f.wallet, realizedText, err, parseErr)
	} else {
		f.wallet = fixed.Format(wallet+profit-commission, 8)
	}
	at := time.Now().UnixMilli()
	f.updatedMS = at
	f.nextIncome++
	f.incomeRows = append(f.incomeRows, map[string]any{"incomeType": "COMMISSION", "income": fixed.Format(-commission, 8), "asset": "USDT", "time": at, "tranId": f.nextIncome})
	if realized != 0 {
		f.nextIncome++
		f.incomeRows = append(f.incomeRows, map[string]any{"incomeType": "REALIZED_PNL", "income": realizedText, "asset": "USDT", "time": at, "tranId": f.nextIncome})
	}
	f.nextID++
	f.fills = append(f.fills, map[string]any{"id": f.nextID, "orderId": order, "time": time.Now().UnixMilli(), "symbol": "BTCUSDT", "side": side, "positionSide": "BOTH",
		"qty": fixed.Format(lots, 3), "price": fixed.Format(price, 1), "commission": "0.01000008", "commissionAsset": "USDT", "realizedPnl": realizedText, "maker": maker})
}

// fillEntry fills lots of a resting entry later on.
func (f *fakeDemo) fillEntry(client string, lots int64) {
	o := f.orders[client]
	o.filled += lots
	if o.state = "PARTIALLY_FILLED"; o.filled == o.lots {
		o.state = "FILLED"
	}
	f.trade(o.id, o.side, lots, o.price, true)
}

// trigger executes the live stop. The target stays open, as a leftover.
func (f *fakeDemo) trigger() {
	for id, a := range f.algos {
		if a.Get("type") != "STOP_MARKET" {
			continue
		}
		delete(f.algos, id)
		price, _ := fixed.Parse(a.Get("triggerPrice"), 1)
		lots, _ := fixed.Parse(a.Get("quantity"), 3)
		f.market(id, a.Get("side"), lots, price)
		return
	}
	f.t.Error("no stop to trigger")
}

// market closes at most the open position, as reduce-only orders do.
func (f *fakeDemo) market(client, side string, lots, price int64) int64 {
	f.nextID++
	id := f.nextID
	lots = min(lots, max(f.lots, -f.lots))
	f.orders[client] = &fakeOrder{id: id, client: client, side: side, state: "REDUCE", lots: lots, filled: lots, price: price}
	f.trade(id, side, lots, price, false)
	return id
}

func (f *fakeDemo) stops() (n int, lots int64) {
	for _, a := range f.algos {
		if a.Get("type") == "STOP_MARKET" {
			q, _ := fixed.Parse(a.Get("quantity"), 3)
			n, lots = n+1, lots+q
		}
	}
	return n, lots
}

func (o *fakeOrder) wire() map[string]any {
	return map[string]any{"orderId": o.id, "symbol": "BTCUSDT", "clientOrderId": o.client, "status": o.state, "timeInForce": "GTX", "type": "LIMIT", "side": o.side, "positionSide": "BOTH",
		"executedQty": fixed.Format(o.filled, 3), "origQty": fixed.Format(o.lots, 3), "price": fixed.Format(o.price, 1), "reduceOnly": o.state == "REDUCE"}
}

func (f *fakeDemo) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	delay := f.delay
	f.mu.Unlock()
	time.Sleep(delay)
	f.mu.Lock()
	if hang := f.hang; hang != nil {
		f.mu.Unlock()
		select {
		case <-hang:
		case <-r.Context().Done():
			return
		}
		f.mu.Lock()
	}
	defer f.mu.Unlock()
	q := r.URL.Query()
	now := time.Now()
	reply := func(v any) {
		if err := json.NewEncoder(w).Encode(v); err != nil {
			f.t.Error(err)
		}
	}
	refuse := func(code int) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `{"code":%d}`, code)
	}
	switch r.URL.Path {
	case "/fapi/v1/time":
		reply(map[string]any{"serverTime": now.UnixMilli()})
		return
	case "/fapi/v1/exchangeInfo":
		fmt.Fprint(w, `{"symbols":[{"symbol":"BTCUSDT","status":"TRADING","contractType":"PERPETUAL","quoteAsset":"USDT","filters":[{"filterType":"PRICE_FILTER","tickSize":"0.1"},{"filterType":"LOT_SIZE","stepSize":"0.001"}]}]}`)
		return
	case "/fapi/v1/ticker/bookTicker":
		if f.onQuote != nil {
			f.onQuote()
		}
		reply(map[string]any{"symbol": "BTCUSDT", "bidPrice": fixed.Format(f.bid, 1), "askPrice": fixed.Format(f.ask, 1), "time": now.Add(-f.quoteAge).UnixMilli()})
		return
	case "/fapi/v1/klines":
		const step = int64(15 * time.Minute / time.Millisecond)
		open := now.UnixMilli() / step * step
		var rows [][]any
		for i := int64(60); i >= 0; i-- {
			at := open - i*step
			base := 700_000 + 40*(i%2) - i*30 // a steady trend, not a range
			rows = append(rows, []any{at, fixed.Format(base, 1), fixed.Format(base+300, 1), fixed.Format(base-300, 1), fixed.Format(base+30, 1), "1", at + step - 1})
		}
		reply(rows)
		return
	}
	// Programs that look for new local servers ask for "/". The demo client
	// never does, and these requests must not count as demo exchange requests.
	if r.URL.Path == "/" {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("X-MBX-APIKEY") != "fixture" || q.Get("signature") == "" {
		f.t.Errorf("unsigned or unknown request %s", r.URL.Path)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodGet {
		f.writes = append(f.writes, r.Method+" "+q.Get("newClientOrderId")+q.Get("origClientOrderId")+q.Get("clientAlgoId"))
	} else if f.accountDown {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /fapi/v2/positionRisk":
		if f.positionOut {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		lots, entry := f.lots, f.entry
		if lots != 0 && f.hideFill > 0 {
			f.hideFill--
			lots, entry = 0, 0
		}
		reply([]any{map[string]any{"symbol": "BTCUSDT", "positionSide": "BOTH", "marginType": "isolated", "positionAmt": fixed.Format(lots, 3), "entryPrice": fixed.Format(entry, 1), "leverage": strconv.Itoa(f.leverage)}})
	case "GET /fapi/v2/account":
		at := f.updatedMS
		reply(map[string]any{"canTrade": true, "multiAssetsMargin": false,
			"assets":    []any{map[string]any{"asset": "USDT", "walletBalance": f.wallet, "unrealizedProfit": "0", "availableBalance": f.wallet, "updateTime": at}},
			"positions": []any{map[string]any{"symbol": "BTCUSDT", "positionSide": "BOTH", "positionAmt": fixed.Format(f.lots, 3), "updateTime": at}}})
	case "GET /fapi/v1/openOrders":
		rows := []any{}
		for _, o := range f.orders {
			if o.state == "NEW" || o.state == "PARTIALLY_FILLED" {
				rows = append(rows, o.wire())
			}
		}
		if f.otherOrders && q.Get("symbol") == "" {
			rows = append(rows, map[string]any{"symbol": "ETHUSDT", "clientOrderId": "x"})
		}
		reply(rows)
	case "GET /fapi/v1/openAlgoOrders":
		rows := []any{}
		missing := f.hideReads > 0 && len(f.algos) > 0
		if missing {
			f.hideReads--
		} else if f.outOnShow && len(f.algos) > 0 {
			f.outOnShow, f.positionOut = false, true
		}
		for id, a := range f.algos {
			if (f.hideStop || missing) && a.Get("type") == "STOP_MARKET" {
				continue
			}
			rows = append(rows, map[string]any{"clientAlgoId": id, "symbol": "BTCUSDT", "side": a.Get("side"), "orderType": a.Get("type"), "triggerPrice": a.Get("triggerPrice"), "quantity": a.Get("quantity"), "reduceOnly": true, "workingType": a.Get("workingType")})
		}
		reply(rows)
	case "GET /fapi/v1/userTrades":
		rows := []any{}
		from, _ := strconv.ParseInt(q.Get("fromId"), 10, 64)
		for _, fill := range f.fills {
			if fill["id"].(int64) >= from {
				rows = append(rows, fill)
			}
		}
		reply(rows)
	case "GET /fapi/v1/income":
		lo, _ := strconv.ParseInt(q.Get("startTime"), 10, 64)
		hi, _ := strconv.ParseInt(q.Get("endTime"), 10, 64)
		rows := []any{}
		for _, row := range f.incomeRows {
			if at := row["time"].(int64); at >= lo && at <= hi {
				rows = append(rows, row)
			}
		}
		reply(rows)
	case "GET /fapi/v1/order":
		for _, o := range f.orders {
			if o.client == q.Get("origClientOrderId") || strconv.FormatInt(o.id, 10) == q.Get("orderId") {
				reply(o.wire())
				return
			}
		}
		refuse(-2013)
	case "POST /fapi/v1/order":
		lots, _ := fixed.Parse(q.Get("quantity"), 3)
		client := q.Get("newClientOrderId")
		if q.Get("type") == "MARKET" {
			if q.Get("reduceOnly") != "true" {
				f.t.Error("a market order that is not reduce-only")
			}
			if f.rejectClose || f.lots == 0 || (f.lots > 0) != (q.Get("side") == "SELL") {
				refuse(-2022)
				return
			}
			reply(map[string]any{"orderId": f.market(client, q.Get("side"), lots, f.bid), "clientOrderId": client})
			return
		}
		if q.Get("timeInForce") != "GTX" {
			f.t.Error("an entry that is not post-only")
		}
		if f.onEntry != nil {
			f.onEntry()
		}
		if f.rejectEntry {
			refuse(-5022)
			return
		}
		price, _ := fixed.Parse(q.Get("price"), 1)
		f.nextID++
		f.orders[client] = &fakeOrder{id: f.nextID, client: client, side: q.Get("side"), state: "NEW", lots: lots, price: price}
		if f.fill > 0 {
			f.fillEntry(client, min(f.fill, lots))
			f.accountDown = f.accountDown || f.downOnFill
		}
		if f.lostReply {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		reply(f.orders[client].wire())
	case "DELETE /fapi/v1/order":
		o := f.orders[q.Get("origClientOrderId")]
		if f.keepEntry || o == nil || o.state != "NEW" && o.state != "PARTIALLY_FILLED" {
			refuse(-2011)
			return
		}
		o.state = "CANCELED"
		reply(o.wire())
	case "POST /fapi/v1/algoOrder":
		if q.Get("reduceOnly") != "true" {
			f.t.Error("a trigger that is not reduce-only")
		}
		if f.rejectStop && q.Get("type") == "STOP_MARKET" {
			refuse(-2021)
			return
		}
		f.algos[q.Get("clientAlgoId")] = q
		reply(map[string]any{"algoId": 1, "clientAlgoId": q.Get("clientAlgoId")})
	case "DELETE /fapi/v1/algoOrder":
		if _, ok := f.algos[q.Get("clientAlgoId")]; !ok {
			refuse(-2011)
			return
		}
		delete(f.algos, q.Get("clientAlgoId"))
		reply(map[string]any{"clientAlgoId": q.Get("clientAlgoId"), "code": 200})
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}
