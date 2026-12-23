package binance

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"tetik/internal/fixed"
	"tetik/internal/guard"
	"tetik/internal/protection"
)

// Readiness describes demo observations only. It cannot authorize live trading.
type Readiness struct {
	ClockOK           bool  `json:"clock_ok"`
	ClockSkewMS       int64 `json:"clock_skew_ms"`
	FiltersOK         bool  `json:"filters_ok"`
	AccountReadable   bool  `json:"account_readable"`
	Flat              bool  `json:"flat"`
	OpenOrders        int   `json:"open_orders"`
	ConditionalOrders int   `json:"conditional_orders"`
	PositionProtected bool  `json:"position_protected"`
	ProductionReady   bool  `json:"production_ready"`
}

func (d *Demo) public(ctx context.Context, path string, dst any) error {
	if err := d.checkHost(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.endpoint+path, nil)
	if err != nil {
		return errors.New("invalid demo public request")
	}
	res, err := d.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("demo public transport failed")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return apiError{Status: res.StatusCode}
	}
	const limit = 4 << 20
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(body) > limit || json.Unmarshal(body, dst) != nil {
		return errors.New("invalid demo public response")
	}
	return nil
}

func (d *Demo) clockSkew(ctx context.Context) (int64, error) {
	var server struct {
		Millis int64 `json:"serverTime"`
	}
	before := d.now()
	if err := d.public(ctx, "/fapi/v1/time", &server); err != nil {
		return 0, err
	}
	after := d.now()
	if server.Millis <= 0 || after.Before(before) {
		return 0, errors.New("invalid demo clock evidence")
	}
	midpoint := before.Add(after.Sub(before) / 2).UnixMilli()
	skew := server.Millis - midpoint
	if skew < -1_000 || skew > 1_000 || after.Sub(before) > time.Second {
		return skew, errors.New("demo clock check failed")
	}
	return skew, nil
}

// CheckReadiness issues GET requests only. Missing permission or margin evidence
// cannot be interpreted as proof of production readiness.
func (d *Demo) CheckReadiness(ctx context.Context) (Readiness, error) {
	var out Readiness
	skew, err := d.clockSkew(ctx)
	out.ClockSkewMS, out.ClockOK = skew, err == nil
	if err != nil {
		return out, err
	}
	var exchange struct {
		Symbols []struct {
			Symbol   string `json:"symbol"`
			Status   string `json:"status"`
			Contract string `json:"contractType"`
			Quote    string `json:"quoteAsset"`
			Filters  []struct {
				Kind string `json:"filterType"`
				Tick string `json:"tickSize"`
				Step string `json:"stepSize"`
			} `json:"filters"`
		} `json:"symbols"`
	}
	if err := d.public(ctx, "/fapi/v1/exchangeInfo", &exchange); err != nil {
		return out, err
	}
	for _, s := range exchange.Symbols {
		if s.Symbol != guard.Symbol {
			continue
		}
		if s.Status != "TRADING" || s.Contract != "PERPETUAL" || s.Quote != "USDT" {
			break
		}
		price, lot := 0, 0
		for _, f := range s.Filters {
			switch f.Kind {
			case "PRICE_FILTER":
				v, err := fixed.Parse(f.Tick, 1)
				if err != nil || v != 1 {
					return out, errors.New("demo price tick drift")
				}
				price++
			case "LOT_SIZE":
				v, err := fixed.Parse(f.Step, 3)
				if err != nil || v != 1 {
					return out, errors.New("demo quantity step drift")
				}
				lot++
			}
		}
		out.FiltersOK = price == 1 && lot == 1
		break
	}
	if !out.FiltersOK {
		return out, errors.New("demo symbol filter evidence unavailable")
	}
	snap, err := d.Snapshot(ctx)
	if err != nil {
		return out, err
	}
	out.AccountReadable = true
	out.Flat = snap.Position.Lots == 0
	out.OpenOrders = len(snap.RegularIDs)
	out.ConditionalOrders = len(snap.Triggers)
	out.PositionProtected = protection.Protected(snap)
	if !out.PositionProtected {
		return out, errors.New("demo account has an unprotected position")
	}
	return out, nil
}
