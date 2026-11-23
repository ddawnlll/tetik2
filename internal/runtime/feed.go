// Package runtime composes shadow market data, model calls and paper state.
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"tetik/internal/fixed"
	"tetik/internal/guard"
)

type candle struct {
	Open  int64 `json:"open_ticks"`
	High  int64 `json:"high_ticks"`
	Low   int64 `json:"low_ticks"`
	Close int64 `json:"close_ticks"`
	At    int64 `json:"closed_at_ms"`
}

type publicFeed struct {
	base string
	http *http.Client
}

func (f publicFeed) get(ctx context.Context, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.base+path, nil)
	if err != nil {
		return err
	}
	response, err := f.http.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("public market HTTP %d", response.StatusCode)
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit {
		return errors.New("market response too large")
	}
	return json.Unmarshal(data, dst)
}

func (f publicFeed) klines(ctx context.Context, interval string, now time.Time) ([]candle, error) {
	var rows [][]json.RawMessage
	if err := f.get(ctx, "/fapi/v1/klines?symbol=BTCUSDT&interval="+interval+"&limit=61", &rows); err != nil {
		return nil, err
	}
	result := make([]candle, 0, len(rows))
	for _, row := range rows {
		if len(row) < 7 {
			return nil, errors.New("market candle missing fields")
		}
		var c candle
		if err := json.Unmarshal(row[6], &c.At); err != nil || c.At <= 0 {
			return nil, errors.New("invalid candle timestamp")
		}
		if c.At > now.UnixMilli() {
			continue
		}
		for i, p := range []*int64{&c.Open, &c.High, &c.Low, &c.Close} {
			var s string
			if json.Unmarshal(row[i+1], &s) != nil {
				return nil, errors.New("invalid candle price")
			}
			n, err := fixed.Parse(s, 1)
			if err != nil || n <= 0 {
				return nil, errors.New("invalid candle price")
			}
			*p = n
		}
		if c.High < max(c.Open, c.Close) || c.Low > min(c.Open, c.Close) || len(result) > 0 && result[len(result)-1].At >= c.At {
			return nil, errors.New("invalid candle series")
		}
		result = append(result, c)
	}
	if len(result) == 0 {
		return nil, errors.New("no closed market candles")
	}
	return result, nil
}

func (f publicFeed) quote(ctx context.Context) (guard.Market, error) {
	var wire struct {
		Symbol string `json:"symbol"`
		Bid    string `json:"bidPrice"`
		Ask    string `json:"askPrice"`
		Time   int64  `json:"time"`
	}
	if err := f.get(ctx, "/fapi/v1/ticker/bookTicker?symbol=BTCUSDT", &wire); err != nil {
		return guard.Market{}, err
	}
	bid, e1 := fixed.Parse(wire.Bid, 1)
	ask, e2 := fixed.Parse(wire.Ask, 1)
	if wire.Symbol != guard.Symbol || e1 != nil || e2 != nil || bid <= 0 || ask < bid || wire.Time <= 0 {
		return guard.Market{}, errors.New("invalid market quote")
	}
	midpoint := bid + (ask-bid)/2
	return guard.Market{Last: midpoint, Mark: midpoint, Bid: bid, Ask: ask, At: time.UnixMilli(wire.Time)}, nil
}

func atr15(c []candle) int64 {
	if len(c) < 15 {
		return 0
	}
	var total int64
	for i := len(c) - 14; i < len(c); i++ {
		v := max(c[i].High, c[i-1].Close) - min(c[i].Low, c[i-1].Close)
		if v > (1<<63-1)-total {
			return 0
		}
		total += v
	}
	return total / 14
}

func candleKey(c candle) string { return strconv.FormatInt(c.At, 10) }
