package demoloop

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"time"

	"tetik/internal/fixed"
	"tetik/internal/guard"
)

// FakeExchange is an in-process loopback HTTP server implementing the Binance
// USD-M Futures demo endpoints for offline tests and scripts/demo-rehearsal.sh.
type FakeExchange struct {
	Server *httptest.Server

	mu              sync.Mutex
	dualSide        bool
	marginType      string
	positionSide    string
	extraPosSymbol  string
	extraOrderSym   string
	positionLots    int64
	entryPriceTicks int64
	leverage        uint32

	nextOrderID int64
	nextAlgoID  int64
	orders      map[string]*fakeOrder
	stops       map[string]*StopOrder
	submits     int
	cancels     []string
	flattens    []string

	// Scriptable test behaviors:
	FillMode         string        // "full" (default), "partial", "resting"
	PartialLots      int64         // lots filled immediately when FillMode == "partial"
	RejectStop       bool          // return HTTP 400 on /fapi/v1/algoOrder
	StopDelay        time.Duration // artificial delay on /fapi/v1/algoOrder to trigger protection timeout
	DropStopReadback bool          // ack stop POST but omit from openAlgoOrders readback
}

type fakeOrder struct {
	OrderID    int64
	Symbol     string
	ClientID   string
	Side       string
	OrigLots   int64
	FilledLots int64
	PriceTicks int64
	Status     string
	ReduceOnly bool
}

// NewFakeExchange starts a loopback fake Binance demo HTTP server.
func NewFakeExchange() *FakeExchange {
	f := &FakeExchange{
		marginType:   "isolated",
		positionSide: "BOTH",
		leverage:     5,
		nextOrderID:  1000,
		nextAlgoID:   5000,
		orders:       make(map[string]*fakeOrder),
		stops:        make(map[string]*StopOrder),
		FillMode:     "full",
	}
	f.Server = httptest.NewServer(http.HandlerFunc(f.handle))
	return f
}

// Close shuts down the fake HTTP server.
func (f *FakeExchange) Close() {
	if f.Server != nil {
		f.Server.Close()
	}
}

// URL returns the loopback base URL for Client(..., allowLoopback=true).
func (f *FakeExchange) URL() string { return f.Server.URL }

// SetAccountMode configures account flags for startup verification tests.
func (f *FakeExchange) SetAccountMode(dualSide bool, marginType, posSide, extraPosSym, extraOrderSym string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dualSide = dualSide
	if marginType != "" {
		f.marginType = marginType
	}
	if posSide != "" {
		f.positionSide = posSide
	}
	f.extraPosSymbol = extraPosSym
	f.extraOrderSym = extraOrderSym
}

// SeedPosition sets an open BTCUSDT position directly (for restart reconciliation tests).
func (f *FakeExchange) SeedPosition(lots, entryTicks int64, lev uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.positionLots = lots
	f.entryPriceTicks = entryTicks
	f.leverage = lev
}

// SeedOpenOrder injects an open order (e.g. an unknown order for restart reconciliation tests).
func (f *FakeExchange) SeedOpenOrder(clientID string, side string, origLots, priceTicks int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextOrderID++
	f.orders[clientID] = &fakeOrder{
		OrderID:    f.nextOrderID,
		Symbol:     guard.Symbol,
		ClientID:   clientID,
		Side:       side,
		OrigLots:   origLots,
		FilledLots: 0,
		PriceTicks: priceTicks,
		Status:     "NEW",
	}
}

// SimulateStopTrigger simulates the protective stop filling and flattening the position.
func (f *FakeExchange) SimulateStopTrigger() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.positionLots = 0
	f.entryPriceTicks = 0
	f.stops = make(map[string]*StopOrder)
}

// Stats returns counts for assertions.
func (f *FakeExchange) Stats() (submits int, cancels []string, flattens []string, posLots int64, stopCount int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := append([]string(nil), f.cancels...)
	fl := append([]string(nil), f.flattens...)
	return f.submits, c, fl, f.positionLots, len(f.stops)
}

func (f *FakeExchange) handle(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-MBX-APIKEY") == "" || r.URL.Query().Get("signature") == "" {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":-2015,"msg":"missing api key or signature"}`))
		return
	}
	switch r.URL.Path {
	case "/fapi/v1/positionSide/dual":
		f.mu.Lock()
		dual := f.dualSide
		f.mu.Unlock()
		writeJSON(w, map[string]any{"dualSidePosition": dual})

	case "/fapi/v2/positionRisk":
		f.mu.Lock()
		rows := []map[string]any{
			{
				"symbol":       guard.Symbol,
				"positionSide": f.positionSide,
				"marginType":   f.marginType,
				"positionAmt":  fixed.Format(f.positionLots, 3),
				"entryPrice":   fixed.Format(f.entryPriceTicks, 1),
				"leverage":     strconv.FormatUint(uint64(f.leverage), 10),
			},
		}
		if f.extraPosSymbol != "" {
			rows = append(rows, map[string]any{
				"symbol":       f.extraPosSymbol,
				"positionSide": "BOTH",
				"marginType":   "isolated",
				"positionAmt":  "0.010",
				"entryPrice":   "3000.0",
				"leverage":     "5",
			})
		}
		f.mu.Unlock()
		writeJSON(w, rows)

	case "/fapi/v1/openOrders":
		f.mu.Lock()
		rows := make([]map[string]any, 0)
		for _, o := range f.orders {
			if o.Status == "NEW" || o.Status == "PARTIALLY_FILLED" {
				rows = append(rows, f.orderWireLocked(o))
			}
		}
		if f.extraOrderSym != "" {
			rows = append(rows, map[string]any{
				"symbol":        f.extraOrderSym,
				"clientOrderId": "other-sym-1",
				"orderId":       9999,
				"side":          "BUY",
				"origQty":       "0.010",
				"executedQty":   "0.000",
				"price":         "3000.0",
				"status":        "NEW",
				"reduceOnly":    false,
			})
		}
		f.mu.Unlock()
		writeJSON(w, rows)

	case "/fapi/v1/openAlgoOrders":
		f.mu.Lock()
		rows := make([]map[string]any, 0, len(f.stops))
		if !f.DropStopReadback {
			for _, s := range f.stops {
				rows = append(rows, map[string]any{
					"symbol":       s.Symbol,
					"clientAlgoId": s.ClientID,
					"algoId":       s.AlgoID,
					"side":         formatWireSide(s.Side),
					"orderType":    "STOP_MARKET",
					"type":         "STOP_MARKET",
					"quantity":     fixed.Format(s.Lots, 3),
					"triggerPrice": fixed.Format(s.StopTicks, 1),
					"reduceOnly":   s.ReduceOnly,
					"workingType":  s.Working,
				})
			}
		}
		f.mu.Unlock()
		writeJSON(w, rows)

	case "/fapi/v1/order":
		switch r.Method {
		case http.MethodPost:
			f.handlePostOrder(w, r)
		case http.MethodGet:
			f.handleGetOrder(w, r)
		case http.MethodDelete:
			f.handleDeleteOrder(w, r)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}

	case "/fapi/v1/algoOrder":
		if r.Method == http.MethodPost {
			f.handlePostAlgo(w, r)
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)

	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprintf(w, `{"code":-1,"msg":"unknown path %s"}`, r.URL.Path)
	}
}

func (f *FakeExchange) handlePostOrder(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cid := q.Get("newClientOrderId")
	side := q.Get("side")
	typ := q.Get("type")
	reduceOnly := q.Get("reduceOnly") == "true"
	lots, _ := fixed.Parse(q.Get("quantity"), 3)

	f.mu.Lock()
	defer f.mu.Unlock()

	// Reduce-only MARKET flatten.
	if typ == "MARKET" && reduceOnly {
		f.nextOrderID++
		f.flattens = append(f.flattens, cid)
		if side == "SELL" && f.positionLots > 0 {
			f.positionLots -= min(lots, f.positionLots)
		} else if side == "BUY" && f.positionLots < 0 {
			f.positionLots += min(lots, -f.positionLots)
		}
		if f.positionLots == 0 {
			f.entryPriceTicks = 0
		}
		writeJSON(w, map[string]any{
			"orderId":       f.nextOrderID,
			"symbol":        guard.Symbol,
			"clientOrderId": cid,
			"status":        "FILLED",
		})
		return
	}

	// Regular LIMIT/GTX entry order.
	f.submits++
	price, _ := fixed.Parse(q.Get("price"), 1)
	if existing, ok := f.orders[cid]; ok {
		writeJSON(w, f.orderWireLocked(existing))
		return
	}
	f.nextOrderID++
	o := &fakeOrder{
		OrderID:    f.nextOrderID,
		Symbol:     guard.Symbol,
		ClientID:   cid,
		Side:       side,
		OrigLots:   lots,
		PriceTicks: price,
		Status:     "NEW",
	}
	dir := parseWireSide(side)
	switch f.FillMode {
	case "resting":
		o.Status = "NEW"
		o.FilledLots = 0
	case "partial":
		fill := f.PartialLots
		if fill <= 0 || fill >= lots {
			fill = max(1, lots/2)
		}
		o.Status = "PARTIALLY_FILLED"
		o.FilledLots = fill
		f.positionLots += dir * fill
		f.entryPriceTicks = price
	default: // "full"
		o.Status = "FILLED"
		o.FilledLots = lots
		f.positionLots += dir * lots
		f.entryPriceTicks = price
	}
	f.orders[cid] = o
	writeJSON(w, f.orderWireLocked(o))
}

func (f *FakeExchange) handleGetOrder(w http.ResponseWriter, r *http.Request) {
	cid := r.URL.Query().Get("origClientOrderId")
	f.mu.Lock()
	o, ok := f.orders[cid]
	var wire map[string]any
	if ok {
		wire = f.orderWireLocked(o)
	}
	f.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":-2013,"msg":"Order does not exist."}`))
		return
	}
	writeJSON(w, wire)
}

func (f *FakeExchange) handleDeleteOrder(w http.ResponseWriter, r *http.Request) {
	cid := r.URL.Query().Get("origClientOrderId")
	f.mu.Lock()
	o, ok := f.orders[cid]
	if ok && (o.Status == "NEW" || o.Status == "PARTIALLY_FILLED") {
		o.Status = "CANCELED"
		f.cancels = append(f.cancels, cid)
	}
	f.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":-2011,"msg":"Unknown order sent."}`))
		return
	}
	writeJSON(w, map[string]any{
		"clientOrderId": cid,
		"status":        "CANCELED",
	})
}

func (f *FakeExchange) handlePostAlgo(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	delay := f.StopDelay
	reject := f.RejectStop
	f.mu.Unlock()

	if delay > 0 {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(delay):
		}
	}
	if reject {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":-2021,"msg":"Order would immediately trigger."}`))
		return
	}
	q := r.URL.Query()
	cid := q.Get("clientAlgoId")
	lots, _ := fixed.Parse(q.Get("quantity"), 3)
	trig, _ := fixed.Parse(q.Get("triggerPrice"), 1)
	side := parseWireSide(q.Get("side"))
	f.mu.Lock()
	f.nextAlgoID++
	algoID := f.nextAlgoID
	f.stops[cid] = &StopOrder{
		Symbol:     guard.Symbol,
		ClientID:   cid,
		AlgoID:     algoID,
		Side:       side,
		Lots:       lots,
		StopTicks:  trig,
		ReduceOnly: q.Get("reduceOnly") == "true",
		Working:    q.Get("workingType"),
	}
	f.mu.Unlock()
	writeJSON(w, map[string]any{
		"algoId":       algoID,
		"clientAlgoId": cid,
	})
}

func (f *FakeExchange) orderWireLocked(o *fakeOrder) map[string]any {
	return map[string]any{
		"orderId":       o.OrderID,
		"symbol":        o.Symbol,
		"clientOrderId": o.ClientID,
		"status":        o.Status,
		"origQty":       fixed.Format(o.OrigLots, 3),
		"executedQty":   fixed.Format(o.FilledLots, 3),
		"price":         fixed.Format(o.PriceTicks, 1),
		"side":          o.Side,
		"reduceOnly":    o.ReduceOnly,
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
