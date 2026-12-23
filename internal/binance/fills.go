package binance

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"tetik/internal/fixed"
	"tetik/internal/guard"
)

// DemoFill is an exact BTCUSDT USDT-settled exchange fill. IDs are exchange IDs,
// not client IDs: reconciliation must resolve the order before importing it.
type DemoFill struct {
	ID, OrderID, TimeMS             int64
	Side, Lots, PriceTicks          int64
	FeeMicroUSDT, RealizedMicroUSDT int64
	Maker                           bool
}

// microUSDT reads an amount with up to eight decimals. It rounds to whole
// micro-USDT against the account: a cost up, a result down.
func microUSDT(text string, cost bool) (int64, error) {
	n, err := fixed.Parse(text, 8)
	if err != nil {
		return 0, err
	}
	micro, rest := n/100, n%100
	if cost && rest > 0 {
		micro++
	}
	if !cost && rest < 0 {
		micro--
	}
	return micro, nil
}

// FillsAfter returns at most one validated page. A full page is not evidence
// that the exchange cursor has caught up. The caller owns durable checkpointing.
func (d *Demo) FillsAfter(ctx context.Context, after int64, limit int) ([]DemoFill, bool, error) {
	if after < 0 || after == math.MaxInt64 || limit < 1 || limit > 1000 {
		return nil, false, errors.New("invalid demo trade cursor")
	}
	v := symbolValues()
	v.Set("fromId", strconv.FormatInt(after+1, 10))
	v.Set("limit", strconv.Itoa(limit))
	var rows []struct {
		ID           int64  `json:"id"`
		OrderID      int64  `json:"orderId"`
		Time         int64  `json:"time"`
		Symbol       string `json:"symbol"`
		Side         string `json:"side"`
		PositionSide string `json:"positionSide"`
		Qty          string `json:"qty"`
		Price        string `json:"price"`
		Fee          string `json:"commission"`
		FeeAsset     string `json:"commissionAsset"`
		Realized     string `json:"realizedPnl"`
		Maker        *bool  `json:"maker"`
	}
	if err := d.signed(ctx, http.MethodGet, "/fapi/v1/userTrades", v, &rows); err != nil {
		return nil, false, err
	}
	if rows == nil || len(rows) > limit {
		return nil, false, errors.New("invalid demo fill page")
	}
	fills := make([]DemoFill, 0, len(rows))
	last := after
	for _, r := range rows {
		if r.ID <= last || r.OrderID <= 0 || r.Time <= 0 || r.Time > d.now().Add(time.Second).UnixMilli() || r.Symbol != guard.Symbol || r.PositionSide != "BOTH" || r.FeeAsset != "USDT" || r.Maker == nil {
			return nil, false, errors.New("inconsistent demo fill page")
		}
		side := modelSide(r.Side)
		q, e1 := fixed.Parse(r.Qty, 3)
		price, e2 := fixed.Parse(r.Price, 1)
		fee, e3 := microUSDT(r.Fee, true)
		pnl, e4 := microUSDT(r.Realized, false)
		if side == 0 || q <= 0 || price <= 0 || e1 != nil || e2 != nil || e3 != nil || e4 != nil {
			return nil, false, errors.New("invalid demo fill units")
		}
		fills = append(fills, DemoFill{ID: r.ID, OrderID: r.OrderID, TimeMS: r.Time, Side: side, Lots: q, PriceTicks: price, FeeMicroUSDT: fee, RealizedMicroUSDT: pnl, Maker: *r.Maker})
		last = r.ID
	}
	return fills, len(rows) == limit, nil
}
