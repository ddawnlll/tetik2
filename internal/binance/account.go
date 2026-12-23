package binance

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/url"

	"tetik/internal/fixed"
	"tetik/internal/guard"
)

func (d *DemoExecution) checkEntryAccount(ctx context.Context, o guard.Order) error {
	var wire struct {
		CanTrade   *bool `json:"canTrade"`
		MultiAsset *bool `json:"multiAssetsMargin"`
		Assets     []struct {
			Asset     string `json:"asset"`
			Available string `json:"availableBalance"`
		} `json:"assets"`
		Positions []struct {
			Symbol string `json:"symbol"`
			Side   string `json:"positionSide"`
			Amount string `json:"positionAmt"`
		} `json:"positions"`
	}
	if err := d.signed(ctx, http.MethodGet, "/fapi/v2/account", url.Values{}, &wire); err != nil {
		return err
	}
	if wire.CanTrade == nil || !*wire.CanTrade || wire.MultiAsset == nil || *wire.MultiAsset {
		return errors.New("demo entry requires explicit trading permission and single-asset margin")
	}
	var funds int64
	count := 0
	for _, asset := range wire.Assets {
		if asset.Asset != "USDT" {
			continue
		}
		var err error
		funds, err = microUSDT(asset.Available, false)
		if err != nil || funds <= 0 {
			return errors.New("demo entry requires exact positive available USDT")
		}
		count++
	}
	if count != 1 || wire.Positions == nil {
		return errors.New("missing or duplicate demo margin evidence")
	}
	for _, pos := range wire.Positions {
		if pos.Side != "BOTH" || !equalsUnits(pos.Amount, 8, 0) {
			return errors.New("demo entry requires an otherwise flat dedicated account")
		}
	}
	// Without a symbol the list covers the whole account.
	var orders []json.RawMessage
	if err := d.signed(ctx, http.MethodGet, "/fapi/v1/openOrders", url.Values{}, &orders); err != nil {
		return err
	}
	if orders == nil || len(orders) != 0 {
		return errors.New("demo entry requires an account without open orders in any symbol")
	}
	// Require initial margin rounded up plus a one-percent fee/slippage reserve.
	notional := new(big.Int).Mul(big.NewInt(o.Entry), big.NewInt(o.Lots)) // ticks * lots
	required := new(big.Int).Mul(notional, big.NewInt(100))               // micro-USDT
	lev := big.NewInt(int64(o.Leverage))
	required.Add(required, big.NewInt(int64(o.Leverage)-1))
	required.Quo(required, lev).Add(required, notional)
	if required.Cmp(big.NewInt(funds)) > 0 {
		return errors.New("insufficient demo entry margin")
	}
	return nil
}

func (d *DemoExecution) checkMakerQuote(ctx context.Context, o guard.Order) error {
	var wire struct {
		Symbol string `json:"symbol"`
		Bid    string `json:"bidPrice"`
		Ask    string `json:"askPrice"`
		At     int64  `json:"time"`
	}
	if err := d.public(ctx, "/fapi/v1/ticker/bookTicker?symbol=BTCUSDT", &wire); err != nil {
		return err
	}
	bid, e1 := fixed.Parse(wire.Bid, 1)
	ask, e2 := fixed.Parse(wire.Ask, 1)
	now := d.now().UnixMilli()
	if wire.Symbol != guard.Symbol || e1 != nil || e2 != nil || bid <= 0 || ask <= bid || wire.At <= 0 || wire.At > now || now-wire.At > guard.MaxAge.Milliseconds() {
		return errors.New("fresh demo maker quote unavailable")
	}
	if o.Direction == 1 && o.Entry >= ask || o.Direction == -1 && o.Entry <= bid {
		return errors.New("demo entry would take liquidity")
	}
	return nil
}
