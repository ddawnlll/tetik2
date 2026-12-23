// Package binance contains the demo-only, reduce-risk exchange adapter.
package binance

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
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"tetik/internal/fixed"
	"tetik/internal/guard"
	"tetik/internal/protection"
)

// demoEndpoint is the only remote host that may receive a request.
const demoEndpoint = "https://demo-fapi.binance.com"

// Environment names of the demo credentials. There is no fallback to other
// names, so a live key is never picked up.
const (
	demoKeyEnv    = "TETIK_DEMO_API_KEY"
	demoSecretEnv = "TETIK_DEMO_API_SECRET"
)

// Demo is deliberately pinned to a demo host. It has no opening-order method.
type Demo struct {
	endpoint    string
	loopback    bool // tests only: allows an address of this machine instead
	client      *http.Client
	now         func() time.Time
	key, secret string
}

var _ protection.Exchange = (*Demo)(nil)

// NewDemo checks credential presence without making an exchange request.
func NewDemo(now func() time.Time) (*Demo, error) {
	if now == nil || os.Getenv("BINANCE_ENV") != "demo" {
		return nil, errors.New("demo adapter requires BINANCE_ENV=demo")
	}
	key, secret := os.Getenv(demoKeyEnv), os.Getenv(demoSecretEnv)
	if key == "" || secret == "" {
		return nil, errors.New("demo exchange credentials missing: set " + demoKeyEnv + " and " + demoSecretEnv)
	}
	return &Demo{endpoint: demoEndpoint, client: demoClient(), now: now, key: key, secret: secret}, nil
}

func demoClient() *http.Client {
	return &http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// NewLoopback connects to a fake exchange on this machine, for offline tests. It
// signs with fixture credentials and refuses every other host.
func NewLoopback(endpoint string, now func() time.Time) (*Demo, error) {
	d := &Demo{endpoint: endpoint, loopback: true, client: demoClient(), now: now, key: "fixture", secret: "fixture"}
	if endpoint == demoEndpoint {
		return nil, errors.New("fixture credentials are for a local fake exchange only")
	}
	return d, d.checkHost()
}

// checkHost runs before every signed and public request.
func (d *Demo) checkHost() error {
	if d.endpoint == demoEndpoint {
		return nil
	}
	if d.loopback {
		u, err := url.Parse(d.endpoint)
		if err == nil && u.Scheme == "http" && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == "" {
			if ip := net.ParseIP(u.Hostname()); ip != nil && ip.IsLoopback() {
				return nil
			}
		}
	}
	return errors.New("refusing a host other than the Binance demo host")
}

// Endpoint returns the checked host, for public market data of the same exchange.
func (d *Demo) Endpoint() (string, error) { return d.endpoint, d.checkHost() }

func signature(payload, key string) string {
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

type apiError struct{ Status, Code int }

func (e apiError) Error() string {
	return fmt.Sprintf("demo exchange HTTP %d (code %d)", e.Status, e.Code)
}

func (d *Demo) signed(ctx context.Context, method, path string, fields url.Values, dst any) error {
	if err := d.checkHost(); err != nil {
		return err
	}
	key, secret := d.key, d.secret
	if key == "" || secret == "" {
		return errors.New("demo exchange credentials missing")
	}
	fields.Set("recvWindow", "2000")
	fields.Set("timestamp", strconv.FormatInt(d.now().UnixMilli(), 10))
	query := fields.Encode()
	query += "&signature=" + signature(query, secret)
	req, err := http.NewRequestWithContext(ctx, method, d.endpoint+path+"?"+query, nil)
	if err != nil {
		return errors.New("invalid demo exchange request")
	}
	req.Header.Set("X-MBX-APIKEY", key)
	response, err := d.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("demo exchange transport failed")
	}
	defer response.Body.Close()
	const limit = 2 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || len(data) > limit {
		return errors.New("invalid demo exchange response")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var problem struct {
			Code int `json:"code"`
		}
		_ = json.Unmarshal(data, &problem)
		return apiError{response.StatusCode, problem.Code}
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) || json.Unmarshal(data, dst) != nil {
		return errors.New("invalid demo exchange response")
	}
	return nil
}

func symbolValues() url.Values { return url.Values{"symbol": {guard.Symbol}} }

func wireSide(side int64) string {
	switch side {
	case 1:
		return "BUY"
	case -1:
		return "SELL"
	}
	return ""
}
func modelSide(side string) int64 {
	switch side {
	case "BUY":
		return 1
	case "SELL":
		return -1
	}
	return 0
}

func validateID(id string) bool {
	if len(id) == 0 || len(id) > 36 {
		return false
	}
	for _, c := range id {
		if c != '-' && c != '_' && c != '.' && c != ':' && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// Snapshot reads the demo position and its open orders for watchdog checks.
func (d *Demo) Snapshot(ctx context.Context) (protection.Snapshot, error) {
	return d.snapshot(ctx, false)
}

func (d *Demo) snapshot(ctx context.Context, strict bool) (protection.Snapshot, error) {
	var out protection.Snapshot
	var positions []struct {
		Symbol   string `json:"symbol"`
		Side     string `json:"positionSide"`
		Lots     string `json:"positionAmt"`
		Entry    string `json:"entryPrice"`
		Leverage string `json:"leverage"`
	}
	if err := d.signed(ctx, http.MethodGet, "/fapi/v2/positionRisk", symbolValues(), &positions); err != nil {
		return out, err
	}
	if len(positions) != 1 || positions[0].Symbol != guard.Symbol || positions[0].Side != "BOTH" {
		return out, errors.New("demo position must be BTCUSDT one-way mode")
	}
	p := positions[0]
	lots, err := fixed.Parse(p.Lots, 3)
	if err != nil || lots == math.MinInt64 {
		return out, errors.New("invalid demo position quantity")
	}
	if lots != 0 {
		entry, e1 := fixed.Parse(p.Entry, 1)
		lev, e2 := strconv.ParseUint(p.Leverage, 10, 32)
		if e1 != nil || e2 != nil || entry <= 0 || lev == 0 || lev > guard.MaxLeverage {
			return out, errors.New("invalid demo open position")
		}
		out.Position = protection.Position{Lots: lots, Entry: entry, Leverage: uint32(lev)}
	}
	var orders []struct {
		ID     string `json:"clientOrderId"`
		Symbol string `json:"symbol"`
	}
	if err := d.signed(ctx, http.MethodGet, "/fapi/v1/openOrders", symbolValues(), &orders); err != nil {
		return out, err
	}
	if orders == nil {
		return out, errors.New("invalid demo regular order list")
	}
	for _, o := range orders {
		if o.Symbol != guard.Symbol || !validateID(o.ID) {
			return out, errors.New("invalid demo open order")
		}
		out.RegularIDs = append(out.RegularIDs, o.ID)
	}
	var raw json.RawMessage
	if err := d.signed(ctx, http.MethodGet, "/fapi/v1/openAlgoOrders", symbolValues(), &raw); err != nil {
		return out, err
	}
	var triggers []struct {
		ID      string `json:"clientAlgoId"`
		Symbol  string `json:"symbol"`
		Side    string `json:"side"`
		Kind    string `json:"orderType"`
		Price   string `json:"triggerPrice"`
		Lots    string `json:"quantity"`
		Reduce  bool   `json:"reduceOnly"`
		Close   bool   `json:"closePosition"`
		Working string `json:"workingType"`
	}
	if len(raw) > 0 && raw[0] == '{' {
		var box struct {
			Orders json.RawMessage `json:"orders"`
		}
		if json.Unmarshal(raw, &box) != nil || len(box.Orders) == 0 {
			return out, errors.New("invalid demo trigger list")
		}
		raw = box.Orders
	}
	if json.Unmarshal(raw, &triggers) != nil || triggers == nil {
		return out, errors.New("invalid demo trigger list")
	}
	for _, o := range triggers {
		if o.Symbol != guard.Symbol || !validateID(o.ID) {
			return out, errors.New("invalid demo trigger identifier")
		}
		typ := o.Kind
		if typ != "STOP_MARKET" && typ != "TAKE_PROFIT_MARKET" {
			if strict {
				return out, errors.New("unrecognized demo conditional order")
			}
			continue
		}
		price, e1 := fixed.Parse(o.Price, 1)
		qty, e2 := fixed.Parse(o.Lots, 3)
		side := modelSide(o.Side)
		if o.Close && out.Position.Lots != 0 {
			qty = max(-out.Position.Lots, out.Position.Lots)
			e2 = nil
		}
		if e1 != nil || e2 != nil || price <= 0 || side == 0 || qty < 0 {
			return out, errors.New("invalid demo trigger fields")
		}
		out.Triggers = append(out.Triggers, protection.Trigger{ID: o.ID, Stop: typ == "STOP_MARKET" && o.Working == "MARK_PRICE", ReduceOnly: o.Reduce || o.Close, Price: price, Lots: qty, Side: side})
	}
	return out, nil
}

// PlaceTrigger accepts only exchange-enforced reduce-only mark-price triggers.
func (d *Demo) PlaceTrigger(ctx context.Context, t protection.Trigger) error {
	side := wireSide(t.Side)
	if side == "" || t.Lots <= 0 || t.Price <= 0 || !t.ReduceOnly || !validateID(t.ID) {
		return errors.New("invalid demo trigger")
	}
	kind := "TAKE_PROFIT_MARKET"
	if t.Stop {
		kind = "STOP_MARKET"
	}
	v := symbolValues()
	v.Set("algoType", "CONDITIONAL")
	v.Set("side", side)
	v.Set("type", kind)
	v.Set("workingType", "MARK_PRICE")
	v.Set("reduceOnly", "true")
	v.Set("quantity", fixed.Format(t.Lots, 3))
	v.Set("triggerPrice", fixed.Format(t.Price, 1))
	v.Set("clientAlgoId", t.ID)
	var ack struct {
		ID     int64  `json:"algoId"`
		Client string `json:"clientAlgoId"`
	}
	if err := d.signed(ctx, http.MethodPost, "/fapi/v1/algoOrder", v, &ack); err != nil {
		return err
	}
	if ack.ID <= 0 || ack.Client != t.ID {
		return errors.New("demo trigger not acknowledged")
	}
	snap, err := d.Snapshot(ctx)
	if err != nil {
		return err
	}
	for _, live := range snap.Triggers {
		if live == t {
			return nil
		}
	}
	return errors.New("demo trigger absent or different on readback")
}

// Cancel is restricted to Tetik-created entry or protection IDs.
func (d *Demo) Cancel(ctx context.Context, id string) error {
	if !validateID(id) {
		return errors.New("invalid demo order identifier")
	}
	v := symbolValues()
	path := ""
	switch {
	case strings.HasPrefix(id, "ent-"):
		path = "/fapi/v1/order"
		v.Set("origClientOrderId", id)
	case strings.HasPrefix(id, "sl-"), strings.HasPrefix(id, "tp-"):
		path = "/fapi/v1/algoOrder"
		v.Set("clientAlgoId", id)
	default:
		return errors.New("refusing to cancel unowned demo order")
	}
	var ack struct {
		Client string `json:"clientOrderId"`
		Algo   string `json:"clientAlgoId"`
		Status string `json:"status"`
		Code   int    `json:"code"`
	}
	if err := d.signed(ctx, http.MethodDelete, path, v, &ack); err != nil {
		return err
	}
	if ack.Client == id && ack.Status == "CANCELED" || ack.Algo == id && ack.Code == 200 {
		return nil
	}
	// Conditional cancellation formats differ. Absence in a fresh list is
	// sufficient for cancel confirmation, never for a newly submitted entry.
	snap, err := d.Snapshot(ctx)
	if err != nil {
		return err
	}
	for _, live := range snap.RegularIDs {
		if live == id {
			return errors.New("demo cancellation not acknowledged")
		}
	}
	for _, live := range snap.Triggers {
		if live.ID == id {
			return errors.New("demo cancellation not acknowledged")
		}
	}
	return nil
}

// Close places a reduce-only emergency market order without changing leverage.
func (d *Demo) Close(ctx context.Context, id string, side, lots int64) error {
	if !validateID(id) || wireSide(side) == "" || lots <= 0 {
		return errors.New("invalid demo emergency close")
	}
	v := symbolValues()
	v.Set("side", wireSide(side))
	v.Set("type", "MARKET")
	v.Set("quantity", fixed.Format(lots, 3))
	v.Set("reduceOnly", "true")
	v.Set("newClientOrderId", id)
	var ack struct {
		ID     int64  `json:"orderId"`
		Client string `json:"clientOrderId"`
	}
	if err := d.signed(ctx, http.MethodPost, "/fapi/v1/order", v, &ack); err != nil {
		return err
	}
	if ack.ID <= 0 || ack.Client != id {
		return errors.New("demo close not acknowledged")
	}
	return nil
}
