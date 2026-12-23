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
	"tetik/internal/signals"
)

type candle struct {
	Open   int64 `json:"open_ticks"`
	High   int64 `json:"high_ticks"`
	Low    int64 `json:"low_ticks"`
	Close  int64 `json:"close_ticks"`
	Volume int64 `json:"volume_1e8"`
	At     int64 `json:"closed_at_ms"`
}

type publicFeed struct {
	base string
	http *http.Client
}

// feedError marks a retryable public-data failure: transport error, timeout,
// HTTP 429 or 5xx, or a stale newest candle.
type feedError struct{ err error }

func (e feedError) Error() string { return e.err.Error() }
func (e feedError) Unwrap() error { return e.err }

// backoff returns base * 2^(n-1), capped at max, for the n-th consecutive failure.
func backoff(n int, base, max time.Duration) time.Duration {
	d := min(base, max)
	for ; n > 1 && d < max; n-- {
		if d > max/2 {
			return max
		}
		d *= 2
	}
	return d
}

func (f publicFeed) get(ctx context.Context, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.base+path, nil)
	if err != nil {
		return err
	}
	response, err := f.http.Do(req)
	if err != nil {
		return feedError{err}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		err := fmt.Errorf("public market HTTP %d", response.StatusCode)
		if response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500 {
			return feedError{err}
		}
		return err
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return feedError{err}
	}
	if len(data) > limit {
		return errors.New("market response too large")
	}
	return json.Unmarshal(data, dst)
}

// klineWindow is the usual request size: 60 closed candles and the open one.
const klineWindow = 61

func (f publicFeed) klines(ctx context.Context, interval string, now time.Time) ([]candle, error) {
	return f.lastKlines(ctx, interval, now, klineWindow)
}

func (f publicFeed) lastKlines(ctx context.Context, interval string, now time.Time, limit int) ([]candle, error) {
	var rows [][]json.RawMessage
	if err := f.get(ctx, "/fapi/v1/klines?symbol=BTCUSDT&interval="+interval+"&limit="+strconv.Itoa(limit), &rows); err != nil {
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
		volume, err := candleVolume(row[5])
		if err != nil {
			return nil, err
		}
		c.Volume = volume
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

// candleVolume accepts the exchange's decimal string and the numeric zero used
// by offline fixtures. Weights stay exact and non-negative.
func candleVolume(raw json.RawMessage) (int64, error) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		n, err := fixed.Parse(text, 8)
		if err != nil || n < 0 {
			return 0, errors.New("invalid candle volume")
		}
		return n, nil
	}
	var n int64
	if json.Unmarshal(raw, &n) != nil || n < 0 {
		return 0, errors.New("invalid candle volume")
	}
	return n, nil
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

func (f publicFeed) derivatives(ctx context.Context, at int64) (*signals.Funding, *signals.Interest) {
	var funding *signals.Funding
	var interest *signals.Interest
	const fundingWindow = int64(9 * time.Hour / time.Millisecond)
	if at <= fundingWindow {
		return nil, nil
	}
	end := strconv.FormatInt(at, 10)
	start := strconv.FormatInt(at-fundingWindow, 10)
	var settled []struct {
		Symbol string `json:"symbol"`
		Rate   string `json:"fundingRate"`
		At     int64  `json:"fundingTime"`
	}
	if err := f.get(ctx, "/fapi/v1/fundingRate?symbol=BTCUSDT&limit=16&startTime="+start+"&endTime="+end, &settled); err == nil && len(settled) < 16 {
		var previous int64
		for _, x := range settled {
			rate, err := fixed.Parse(x.Rate, 8)
			if err != nil || x.Symbol != guard.Symbol || x.At <= previous || x.At > at || x.At < at-fundingWindow || rate < -100_000_000 || rate > 100_000_000 {
				funding = nil
				break
			}
			previous = x.At
			funding = &signals.Funding{RateE8: rate, At: x.At}
		}
	}
	var oi []struct {
		Symbol string `json:"symbol"`
		Total  string `json:"sumOpenInterest"`
		At     int64  `json:"timestamp"`
	}
	if err := f.get(ctx, "/futures/data/openInterestHist?symbol=BTCUSDT&period=5m&limit=2&endTime="+end, &oi); err == nil && len(oi) == 2 {
		prev, last := oi[0], oi[1]
		if prev.At > last.At {
			prev, last = last, prev
		}
		old, e1 := fixed.Parse(prev.Total, 3)
		cur, e2 := fixed.Parse(last.Total, 3)
		if e1 == nil && e2 == nil && old > 0 && cur > 0 && prev.Symbol == guard.Symbol && last.Symbol == guard.Symbol && prev.At > 0 && last.At-prev.At == 300_000 && last.At <= at && at-last.At < 600_000 {
			interest = &signals.Interest{At: last.At, Lots: cur, Delta5mLots: cur - old}
		}
	}
	return funding, interest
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
