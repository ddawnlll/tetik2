// Package demoloop implements the fail-closed, journaled signed demo entry loop.
package demoloop

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"tetik/internal/fixed"
	"tetik/internal/guard"
)

// DemoBaseURL is the only non-loopback host ever permitted for signed demo requests.
const DemoBaseURL = "https://demo-fapi.binance.com"

// DemoKeyEnv and DemoSecretEnv are the ONLY environment variables read for demo credentials.
const (
	DemoKeyEnv    = "TETIK_DEMO_API_KEY"
	DemoSecretEnv = "TETIK_DEMO_API_SECRET"
)

// ValidateDemoEndpoint enforces that signed requests go ONLY to DemoBaseURL
// (or loopback 127.0.0.1/localhost when allowLoopback is explicitly enabled for offline fake-exchange tests).
func ValidateDemoEndpoint(rawURL string, allowLoopback bool) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid demo endpoint URL %q", rawURL)
	}
	if u.Scheme == "https" && strings.EqualFold(u.Host, "demo-fapi.binance.com") && (u.Path == "" || u.Path == "/") && u.RawQuery == "" {
		return nil
	}
	if allowLoopback {
		host := u.Hostname()
		if (u.Scheme == "http" || u.Scheme == "https") && (host == "127.0.0.1" || host == "localhost" || host == "::1") {
			if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() || host == "localhost" {
				return nil
			}
		}
	}
	return fmt.Errorf("refusing non-demo exchange host %q: signed demo requests are restricted to %s", rawURL, DemoBaseURL)
}

// LoadDemoCredentialsFromEnv loads credentials strictly from TETIK_DEMO_API_KEY and TETIK_DEMO_API_SECRET.
// It never reads BINANCE_API_KEY, BINANCE_API_SECRET, or any live key env var.
func LoadDemoCredentialsFromEnv() (key, secret string, err error) {
	key = strings.TrimSpace(os.Getenv(DemoKeyEnv))
	secret = strings.TrimSpace(os.Getenv(DemoSecretEnv))
	if key == "" || secret == "" {
		return "", "", fmt.Errorf("demo credentials missing: both %s and %s must be set", DemoKeyEnv, DemoSecretEnv)
	}
	return key, secret, nil
}

// Position is an open BTCUSDT position reported by the exchange.
type Position struct {
	Symbol     string
	Lots       int64 // signed: >0 long, <0 short
	EntryTicks int64
	Leverage   uint32
	MarginType string
	PosSide    string
}

// OpenOrder is a resting regular order reported by the exchange.
type OpenOrder struct {
	Symbol     string
	ClientID   string
	ExchangeID int64
	Side       int64
	OrigLots   int64
	FilledLots int64
	PriceTicks int64
	Status     string
	ReduceOnly bool
}

// StopOrder is a conditional STOP_MARKET order reported by the exchange.
type StopOrder struct {
	Symbol     string
	ClientID   string
	AlgoID     int64
	Side       int64
	Lots       int64
	StopTicks  int64
	ReduceOnly bool
	Working    string
}

// ExchangeSnapshot is one consistent view of positions, open orders, and stops.
type ExchangeSnapshot struct {
	Positions  []Position
	OpenOrders []OpenOrder
	Stops      []StopOrder
}

// OrderAck is the exchange acknowledgment for a limit/post-only entry submission or lookup.
type OrderAck struct {
	ExchangeID int64
	ClientID   string
	Status     string // NEW, PARTIALLY_FILLED, FILLED, CANCELED, EXPIRED, REJECTED
	OrigLots   int64
	FilledLots int64
	PriceTicks int64
}

// Exchange abstracts signed demo exchange calls for both the HTTP client and fake-exchange tests.
type Exchange interface {
	VerifyAccount(ctx context.Context) error
	Snapshot(ctx context.Context) (ExchangeSnapshot, error)
	SubmitEntry(ctx context.Context, clientID string, o guard.Order) (OrderAck, error)
	LookupEntry(ctx context.Context, clientID string) (OrderAck, bool, error)
	PlaceStopMarket(ctx context.Context, clientID string, closeSide, lots, stopTicks int64) (StopOrder, error)
	CancelOrder(ctx context.Context, clientID string) error
	FlattenReduceOnly(ctx context.Context, clientID string, closeSide, lots int64) error
}

// Client is the signed demo HTTP exchange client pinned to DemoBaseURL (or loopback in fake-exchange tests).
type Client struct {
	endpoint      string
	allowLoopback bool
	key, secret   string
	http          *http.Client
	now           func() time.Time
}

var _ Exchange = (*Client)(nil)

// NewClient validates endpoint and credentials at startup without making a network request.
func NewClient(endpoint string, allowLoopback bool, key, secret string, now func() time.Time, httpClient *http.Client) (*Client, error) {
	if endpoint == "" {
		endpoint = DemoBaseURL
	}
	if err := ValidateDemoEndpoint(endpoint, allowLoopback); err != nil {
		return nil, err
	}
	if strings.TrimSpace(key) == "" || strings.TrimSpace(secret) == "" {
		return nil, fmt.Errorf("demo credentials missing: both %s and %s must be set", DemoKeyEnv, DemoSecretEnv)
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: 3 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return &Client{
		endpoint:      strings.TrimRight(endpoint, "/"),
		allowLoopback: allowLoopback,
		key:           key,
		secret:        secret,
		http:          httpClient,
		now:           now,
	}, nil
}

// NewDemoClientFromEnv creates a production-restricted demo client pinned to DemoBaseURL
// using TETIK_DEMO_API_KEY and TETIK_DEMO_API_SECRET only.
func NewDemoClientFromEnv(now func() time.Time) (*Client, error) {
	key, secret, err := LoadDemoCredentialsFromEnv()
	if err != nil {
		return nil, err
	}
	return NewClient(DemoBaseURL, false, key, secret, now, nil)
}

func signQuery(payload, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

type apiError struct {
	Status int
	Code   int
	Msg    string
}

func (e apiError) Error() string {
	return fmt.Sprintf("demo exchange HTTP %d (code %d): %s", e.Status, e.Code, e.Msg)
}

func (c *Client) signed(ctx context.Context, method, path string, fields url.Values, dst any) error {
	// Enforce demo host on EVERY request, not only at startup.
	if err := ValidateDemoEndpoint(c.endpoint, c.allowLoopback); err != nil {
		return err
	}
	if c.key == "" || c.secret == "" {
		return fmt.Errorf("demo credentials missing")
	}
	if fields == nil {
		fields = url.Values{}
	}
	fields.Set("recvWindow", "2000")
	fields.Set("timestamp", strconv.FormatInt(c.now().UnixMilli(), 10))
	query := fields.Encode()
	query += "&signature=" + signQuery(query, c.secret)
	fullURL := c.endpoint + path + "?" + query
	req, err := http.NewRequestWithContext(ctx, method, fullURL, nil)
	if err != nil {
		return errors.New("invalid demo exchange request")
	}
	// Re-validate the parsed request URL host as defense in depth.
	if err := ValidateDemoEndpoint(req.URL.Scheme+"://"+req.URL.Host, c.allowLoopback); err != nil {
		return err
	}
	req.Header.Set("X-MBX-APIKEY", c.key)
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("demo exchange transport failed: %w", err)
	}
	defer resp.Body.Close()
	const limit = 2 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit {
		return errors.New("invalid demo exchange response")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var problem struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		}
		_ = json.Unmarshal(data, &problem)
		return apiError{Status: resp.StatusCode, Code: problem.Code, Msg: problem.Msg}
	}
	if dst == nil {
		return nil
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		return errors.New("empty demo exchange response")
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("decode demo exchange response: %w", err)
	}
	return nil
}

// VerifyAccount enforces BTCUSDT-only, isolated margin, one-way mode, and at most one position.
func (c *Client) VerifyAccount(ctx context.Context) error {
	var dual struct {
		DualSidePosition bool `json:"dualSidePosition"`
	}
	if err := c.signed(ctx, http.MethodGet, "/fapi/v1/positionSide/dual", nil, &dual); err != nil {
		return fmt.Errorf("verify one-way mode: %w", err)
	}
	if dual.DualSidePosition {
		return errors.New("demo account must be in one-way mode (dualSidePosition=false)")
	}

	var positions []struct {
		Symbol     string `json:"symbol"`
		PosSide    string `json:"positionSide"`
		MarginType string `json:"marginType"`
		Amount     string `json:"positionAmt"`
		Leverage   string `json:"leverage"`
	}
	if err := c.signed(ctx, http.MethodGet, "/fapi/v2/positionRisk", nil, &positions); err != nil {
		return fmt.Errorf("verify positions: %w", err)
	}
	btcSeen := false
	openCount := 0
	for _, p := range positions {
		lots, err := fixed.Parse(p.Amount, 3)
		if err != nil {
			return fmt.Errorf("invalid position amount for %s", p.Symbol)
		}
		if p.Symbol != guard.Symbol {
			if lots != 0 {
				return fmt.Errorf("non-BTCUSDT position open (%s): fail closed", p.Symbol)
			}
			continue
		}
		btcSeen = true
		if p.PosSide != "BOTH" {
			return fmt.Errorf("BTCUSDT positionSide=%q, want BOTH (one-way)", p.PosSide)
		}
		if !strings.EqualFold(p.MarginType, "isolated") {
			return fmt.Errorf("BTCUSDT marginType=%q, want isolated", p.MarginType)
		}
		if lots != 0 {
			openCount++
		}
	}
	if !btcSeen {
		return errors.New("BTCUSDT position entry absent from positionRisk")
	}
	if openCount > 1 {
		return errors.New("more than one BTCUSDT position open")
	}

	// Verify no open orders on non-BTCUSDT symbols.
	var orders []struct {
		Symbol string `json:"symbol"`
	}
	if err := c.signed(ctx, http.MethodGet, "/fapi/v1/openOrders", nil, &orders); err != nil {
		return fmt.Errorf("verify open orders: %w", err)
	}
	for _, o := range orders {
		if o.Symbol != guard.Symbol {
			return fmt.Errorf("non-BTCUSDT open order (%s): fail closed", o.Symbol)
		}
	}
	return nil
}

// Snapshot reads BTCUSDT position, open regular orders, and conditional stop orders.
func (c *Client) Snapshot(ctx context.Context) (ExchangeSnapshot, error) {
	var out ExchangeSnapshot

	var rawPos []struct {
		Symbol     string `json:"symbol"`
		PosSide    string `json:"positionSide"`
		MarginType string `json:"marginType"`
		Amount     string `json:"positionAmt"`
		Entry      string `json:"entryPrice"`
		Leverage   string `json:"leverage"`
	}
	if err := c.signed(ctx, http.MethodGet, "/fapi/v2/positionRisk", url.Values{"symbol": {guard.Symbol}}, &rawPos); err != nil {
		return out, err
	}
	for _, p := range rawPos {
		lots, err := fixed.Parse(p.Amount, 3)
		if err != nil {
			return out, errors.New("invalid positionAmt")
		}
		entry, err := fixed.Parse(p.Entry, 1)
		if err != nil && lots != 0 {
			return out, errors.New("invalid entryPrice")
		}
		lev, err := strconv.ParseUint(p.Leverage, 10, 32)
		if err != nil {
			return out, errors.New("invalid leverage")
		}
		if lots != 0 {
			out.Positions = append(out.Positions, Position{
				Symbol:     p.Symbol,
				Lots:       lots,
				EntryTicks: entry,
				Leverage:   uint32(lev),
				MarginType: p.MarginType,
				PosSide:    p.PosSide,
			})
		}
	}

	var rawOrders []struct {
		Symbol     string `json:"symbol"`
		ClientID   string `json:"clientOrderId"`
		OrderID    int64  `json:"orderId"`
		Side       string `json:"side"`
		OrigQty    string `json:"origQty"`
		ExecQty    string `json:"executedQty"`
		Price      string `json:"price"`
		Status     string `json:"status"`
		ReduceOnly bool   `json:"reduceOnly"`
	}
	if err := c.signed(ctx, http.MethodGet, "/fapi/v1/openOrders", url.Values{"symbol": {guard.Symbol}}, &rawOrders); err != nil {
		return out, err
	}
	for _, o := range rawOrders {
		orig, e1 := fixed.Parse(o.OrigQty, 3)
		filled, e2 := fixed.Parse(o.ExecQty, 3)
		price, e3 := fixed.Parse(o.Price, 1)
		if e1 != nil || e2 != nil || e3 != nil {
			return out, errors.New("invalid open order fields")
		}
		out.OpenOrders = append(out.OpenOrders, OpenOrder{
			Symbol:     o.Symbol,
			ClientID:   o.ClientID,
			ExchangeID: o.OrderID,
			Side:       parseWireSide(o.Side),
			OrigLots:   orig,
			FilledLots: filled,
			PriceTicks: price,
			Status:     o.Status,
			ReduceOnly: o.ReduceOnly,
		})
	}

	var rawAlgos []struct {
		Symbol       string `json:"symbol"`
		ClientAlgoID string `json:"clientAlgoId"`
		AlgoID       int64  `json:"algoId"`
		Side         string `json:"side"`
		OrderType    string `json:"orderType"`
		Type         string `json:"type"`
		Qty          string `json:"quantity"`
		TriggerPrice string `json:"triggerPrice"`
		ReduceOnly   bool   `json:"reduceOnly"`
		WorkingType  string `json:"workingType"`
	}
	if err := c.signed(ctx, http.MethodGet, "/fapi/v1/openAlgoOrders", url.Values{"symbol": {guard.Symbol}}, &rawAlgos); err != nil {
		return out, err
	}
	for _, a := range rawAlgos {
		typ := a.OrderType
		if typ == "" {
			typ = a.Type
		}
		if typ != "STOP_MARKET" {
			continue
		}
		qty, e1 := fixed.Parse(a.Qty, 3)
		trig, e2 := fixed.Parse(a.TriggerPrice, 1)
		if e1 != nil || e2 != nil {
			return out, errors.New("invalid algo order fields")
		}
		out.Stops = append(out.Stops, StopOrder{
			Symbol:     a.Symbol,
			ClientID:   a.ClientAlgoID,
			AlgoID:     a.AlgoID,
			Side:       parseWireSide(a.Side),
			Lots:       qty,
			StopTicks:  trig,
			ReduceOnly: a.ReduceOnly,
			Working:    a.WorkingType,
		})
	}
	return out, nil
}

// SubmitEntry places a single post-only/limit entry order with a deterministic client ID.
func (c *Client) SubmitEntry(ctx context.Context, clientID string, o guard.Order) (OrderAck, error) {
	side := formatWireSide(o.Direction)
	if side == "" || o.Lots <= 0 || o.Entry <= 0 || clientID == "" {
		return OrderAck{}, errors.New("invalid demo entry order")
	}
	v := url.Values{}
	v.Set("symbol", guard.Symbol)
	v.Set("side", side)
	v.Set("positionSide", "BOTH")
	v.Set("type", "LIMIT")
	tif := "GTX"
	if o.Kind == "limit" {
		tif = "GTC"
	}
	v.Set("timeInForce", tif)
	v.Set("newClientOrderId", clientID)
	v.Set("quantity", fixed.Format(o.Lots, 3))
	v.Set("price", fixed.Format(o.Entry, 1))
	return c.decodeOrderRequest(ctx, http.MethodPost, "/fapi/v1/order", v, clientID)
}

// LookupEntry queries an order by deterministic client ID.
func (c *Client) LookupEntry(ctx context.Context, clientID string) (OrderAck, bool, error) {
	v := url.Values{"symbol": {guard.Symbol}, "origClientOrderId": {clientID}}
	ack, err := c.decodeOrderRequest(ctx, http.MethodGet, "/fapi/v1/order", v, clientID)
	if err != nil {
		var ae apiError
		if errors.As(err, &ae) && ae.Code == -2013 {
			return OrderAck{}, false, nil
		}
		return OrderAck{}, false, err
	}
	return ack, true, nil
}

func (c *Client) decodeOrderRequest(ctx context.Context, method, path string, v url.Values, expectedID string) (OrderAck, error) {
	var w struct {
		OrderID    int64  `json:"orderId"`
		Symbol     string `json:"symbol"`
		ClientID   string `json:"clientOrderId"`
		Status     string `json:"status"`
		OrigQty    string `json:"origQty"`
		ExecQty    string `json:"executedQty"`
		Price      string `json:"price"`
		ReduceOnly bool   `json:"reduceOnly"`
	}
	if err := c.signed(ctx, method, path, v, &w); err != nil {
		return OrderAck{}, err
	}
	if w.OrderID <= 0 || w.Symbol != guard.Symbol || w.ClientID != expectedID || w.ReduceOnly {
		return OrderAck{}, errors.New("invalid demo entry ack")
	}
	orig, e1 := fixed.Parse(w.OrigQty, 3)
	filled, e2 := fixed.Parse(w.ExecQty, 3)
	price, e3 := fixed.Parse(w.Price, 1)
	if e1 != nil || e2 != nil || e3 != nil || orig <= 0 || filled < 0 || filled > orig {
		return OrderAck{}, errors.New("invalid demo entry ack quantities")
	}
	return OrderAck{
		ExchangeID: w.OrderID,
		ClientID:   w.ClientID,
		Status:     w.Status,
		OrigLots:   orig,
		FilledLots: filled,
		PriceTicks: price,
	}, nil
}

// PlaceStopMarket places a reduce-only STOP_MARKET order and confirms it via readback.
func (c *Client) PlaceStopMarket(ctx context.Context, clientID string, closeSide, lots, stopTicks int64) (StopOrder, error) {
	side := formatWireSide(closeSide)
	if side == "" || lots <= 0 || stopTicks <= 0 || clientID == "" {
		return StopOrder{}, errors.New("invalid stop market request")
	}
	v := url.Values{}
	v.Set("symbol", guard.Symbol)
	v.Set("algoType", "CONDITIONAL")
	v.Set("side", side)
	v.Set("type", "STOP_MARKET")
	v.Set("workingType", "MARK_PRICE")
	v.Set("reduceOnly", "true")
	v.Set("quantity", fixed.Format(lots, 3))
	v.Set("triggerPrice", fixed.Format(stopTicks, 1))
	v.Set("clientAlgoId", clientID)

	var ack struct {
		AlgoID       int64  `json:"algoId"`
		ClientAlgoID string `json:"clientAlgoId"`
	}
	if err := c.signed(ctx, http.MethodPost, "/fapi/v1/algoOrder", v, &ack); err != nil {
		return StopOrder{}, err
	}
	if ack.AlgoID <= 0 || ack.ClientAlgoID != clientID {
		return StopOrder{}, errors.New("stop order not acknowledged")
	}
	// Confirm via readback.
	snap, err := c.Snapshot(ctx)
	if err != nil {
		return StopOrder{}, err
	}
	for _, s := range snap.Stops {
		if s.ClientID == clientID && s.ReduceOnly && s.Side == closeSide && s.Lots >= lots && s.StopTicks == stopTicks {
			return s, nil
		}
	}
	return StopOrder{}, errors.New("stop order not confirmed on readback")
}

// CancelOrder cancels a regular order (by origClientOrderId).
func (c *Client) CancelOrder(ctx context.Context, clientID string) error {
	if clientID == "" {
		return errors.New("empty client order id")
	}
	v := url.Values{"symbol": {guard.Symbol}, "origClientOrderId": {clientID}}
	var ack struct {
		ClientID string `json:"clientOrderId"`
		Status   string `json:"status"`
	}
	if err := c.signed(ctx, http.MethodDelete, "/fapi/v1/order", v, &ack); err != nil {
		return err
	}
	if ack.ClientID != clientID {
		return errors.New("cancel ack mismatch")
	}
	return nil
}

// FlattenReduceOnly submits a reduce-only MARKET order to flatten an unprotected position.
func (c *Client) FlattenReduceOnly(ctx context.Context, clientID string, closeSide, lots int64) error {
	side := formatWireSide(closeSide)
	if side == "" || lots <= 0 || clientID == "" {
		return errors.New("invalid flatten request")
	}
	v := url.Values{}
	v.Set("symbol", guard.Symbol)
	v.Set("side", side)
	v.Set("type", "MARKET")
	v.Set("quantity", fixed.Format(lots, 3))
	v.Set("reduceOnly", "true")
	v.Set("newClientOrderId", clientID)
	var ack struct {
		OrderID  int64  `json:"orderId"`
		ClientID string `json:"clientOrderId"`
	}
	if err := c.signed(ctx, http.MethodPost, "/fapi/v1/order", v, &ack); err != nil {
		return err
	}
	if ack.OrderID <= 0 || ack.ClientID != clientID {
		return errors.New("flatten not acknowledged")
	}
	return nil
}

func formatWireSide(dir int64) string {
	switch dir {
	case 1:
		return "BUY"
	case -1:
		return "SELL"
	default:
		return ""
	}
}

func parseWireSide(side string) int64 {
	switch side {
	case "BUY":
		return 1
	case "SELL":
		return -1
	default:
		return 0
	}
}
