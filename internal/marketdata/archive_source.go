package marketdata

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Request weights from the exchange's own documentation.
const (
	weightExchangeInfo = 1
	weightTickers      = 40
	weightPremium      = 1
	weightData         = 1
)

type symbolInfo struct {
	symbol       string
	quote        string
	contractType string
	status       string
	tickSizeE8   int64
	stepSizeE8   int64
}

type exchangeInfo struct {
	serverTimeMS int64
	weightLimit  *int
	symbols      []symbolInfo
}

type ticker struct {
	symbol        string
	quoteVolumeE8 int64
}

type premium struct {
	symbol        string
	markPriceE8   int64
	fundingPPB    int64
	nextFundingMS int64
	sourceMS      int64
}

type oiPoint struct {
	symbol    string
	cellMS    int64
	oiE8      int64
	oiValueE8 int64
}

type takerPoint struct {
	symbol string
	cellMS int64
	buyE8  int64
	sellE8 int64
}

// sourceError kinds. A caller distinguishes banned (stop) and rate limited
// (do not hammer) from ordinary decode or transport failures.
type httpStatusError struct {
	status int
	body   string
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("http status %d: %s", e.status, e.body)
}

type rateLimitedError struct{ retryAfterMS int64 }

func (e *rateLimitedError) Error() string {
	return fmt.Sprintf("rate limited, retry after %d ms", e.retryAfterMS)
}

type bannedError struct{}

func (e *bannedError) Error() string { return "ip banned by the exchange" }

type transportError struct{ message string }

func (e *transportError) Error() string { return "transport: " + e.message }

type decodeError struct{ message string }

func (e *decodeError) Error() string { return "decode: " + e.message }

func isBanned(err error) bool {
	_, ok := err.(*bannedError)
	return ok
}

// marketSource is everything one collection cycle needs. Tests provide a fake.
type marketSource interface {
	exchangeInfo(ctx context.Context) (exchangeInfo, error)
	tickers(ctx context.Context) ([]ticker, error)
	premium(ctx context.Context) ([]premium, error)
	openInterest(ctx context.Context, symbol string) ([]oiPoint, error)
	takerFlow(ctx context.Context, symbol string) ([]takerPoint, error)
}

type binanceRest struct {
	client *http.Client
	base   string
	policy retryPolicy
}

func newBinanceRest(baseURL string, policy retryPolicy, timeout time.Duration) *binanceRest {
	return &binanceRest{
		client: &http.Client{Timeout: timeout},
		base:   strings.TrimSuffix(baseURL, "/"),
		policy: policy,
	}
}

func (c *binanceRest) exchangeInfo(ctx context.Context) (exchangeInfo, error) {
	body, err := c.getText(ctx, "/fapi/v1/exchangeInfo")
	if err != nil {
		return exchangeInfo{}, err
	}
	return decodeExchangeInfo(body)
}

func (c *binanceRest) tickers(ctx context.Context) ([]ticker, error) {
	body, err := c.getText(ctx, "/fapi/v1/ticker/24hr")
	if err != nil {
		return nil, err
	}
	return decodeTickers(body)
}

func (c *binanceRest) premium(ctx context.Context) ([]premium, error) {
	body, err := c.getText(ctx, "/fapi/v1/premiumIndex")
	if err != nil {
		return nil, err
	}
	return decodePremium(body)
}

func (c *binanceRest) openInterest(ctx context.Context, symbol string) ([]oiPoint, error) {
	body, err := c.getText(ctx, "/futures/data/openInterestHist?symbol="+symbol+"&period=5m&limit=2")
	if err != nil {
		return nil, err
	}
	return decodeOpenInterest(body)
}

func (c *binanceRest) takerFlow(ctx context.Context, symbol string) ([]takerPoint, error) {
	body, err := c.getText(ctx, "/futures/data/takerlongshortRatio?symbol="+symbol+"&period=5m&limit=2")
	if err != nil {
		return nil, err
	}
	points, err := decodeTakerFlow(body)
	if err != nil {
		return nil, err
	}
	for index := range points {
		points[index].symbol = symbol
	}
	return points, nil
}

func (c *binanceRest) getText(ctx context.Context, path string) (string, error) {
	attempt := 0
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
		if err != nil {
			return "", &transportError{message: err.Error()}
		}
		response, err := c.client.Do(request)
		if err != nil {
			failure := &transportError{message: err.Error()}
			if !retryAllowed(c.policy, &attempt) {
				return "", failure
			}
			sleepFor(ctx, c.policy.delayBeforeRetry(attempt-1))
			continue
		}
		status := response.StatusCode
		if status == http.StatusTooManyRequests {
			wait := retryAfterMilliseconds(response.Header)
			response.Body.Close()
			return "", &rateLimitedError{retryAfterMS: wait}
		}
		if status == http.StatusTeapot {
			response.Body.Close()
			return "", &bannedError{}
		}
		body, _ := io.ReadAll(io.LimitReader(response.Body, 32<<20))
		response.Body.Close()
		if status >= 200 && status < 300 {
			return string(body), nil
		}
		excerpt := body
		if len(excerpt) > 200 {
			excerpt = excerpt[:200]
		}
		failure := &httpStatusError{status: status, body: string(excerpt)}
		if status < 500 || !retryAllowed(c.policy, &attempt) {
			return "", failure
		}
		sleepFor(ctx, c.policy.delayBeforeRetry(attempt-1))
	}
}

func retryAfterMilliseconds(header http.Header) int64 {
	text := strings.TrimSpace(header.Get("Retry-After"))
	if seconds, err := strconv.ParseUint(text, 10, 64); err == nil {
		return int64(seconds) * 1000
	}
	return 1000
}

func sleepFor(ctx context.Context, delay time.Duration) {
	if delay <= 0 {
		return
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

type rawExchangeInfo struct {
	ServerTime *int64         `json:"serverTime"`
	RateLimits []rawRateLimit `json:"rateLimits"`
	Symbols    *[]rawSymbol   `json:"symbols"`
}

type rawRateLimit struct {
	Kind  string `json:"rateLimitType"`
	Limit int    `json:"limit"`
}

type rawSymbol struct {
	Symbol       *string     `json:"symbol"`
	QuoteAsset   *string     `json:"quoteAsset"`
	ContractType *string     `json:"contractType"`
	Status       *string     `json:"status"`
	Filters      []rawFilter `json:"filters"`
}

type rawFilter struct {
	Kind     string  `json:"filterType"`
	TickSize *string `json:"tickSize"`
	StepSize *string `json:"stepSize"`
}

type rawPremium struct {
	Symbol          *string `json:"symbol"`
	MarkPrice       *string `json:"markPrice"`
	FundingRate     *string `json:"lastFundingRate"`
	NextFundingTime *int64  `json:"nextFundingTime"`
	Time            *int64  `json:"time"`
}

type rawTicker struct {
	Symbol      *string `json:"symbol"`
	QuoteVolume *string `json:"quoteVolume"`
}

type rawOI struct {
	Symbol    *string `json:"symbol"`
	OI        *string `json:"sumOpenInterest"`
	OIValue   *string `json:"sumOpenInterestValue"`
	Timestamp *int64  `json:"timestamp"`
}

type rawTaker struct {
	Buy       *string `json:"buyVol"`
	Sell      *string `json:"sellVol"`
	Timestamp *int64  `json:"timestamp"`
}

func decodeExchangeInfo(body string) (exchangeInfo, error) {
	var raw rawExchangeInfo
	if err := unmarshalJSON(body, &raw); err != nil {
		return exchangeInfo{}, err
	}
	if raw.ServerTime == nil {
		return exchangeInfo{}, &decodeError{message: "serverTime"}
	}
	if raw.Symbols == nil {
		return exchangeInfo{}, &decodeError{message: "symbols"}
	}
	info := exchangeInfo{serverTimeMS: *raw.ServerTime}
	for _, limit := range raw.RateLimits {
		if limit.Kind == "REQUEST_WEIGHT" {
			value := limit.Limit
			info.weightLimit = &value
			break
		}
	}
	for _, symbol := range *raw.Symbols {
		if symbol.Symbol == nil {
			return exchangeInfo{}, &decodeError{message: "symbol"}
		}
		var tick, step int64
		for _, filter := range symbol.Filters {
			switch filter.Kind {
			case "PRICE_FILTER":
				if filter.TickSize != nil {
					tick, _ = archiveParseFixed(*filter.TickSize, scale8)
				}
			case "LOT_SIZE":
				if filter.StepSize != nil {
					step, _ = archiveParseFixed(*filter.StepSize, scale8)
				}
			}
		}
		info.symbols = append(info.symbols, symbolInfo{
			symbol:       *symbol.Symbol,
			quote:        valueOrEmpty(symbol.QuoteAsset),
			contractType: valueOrEmpty(symbol.ContractType),
			status:       valueOrEmpty(symbol.Status),
			tickSizeE8:   tick,
			stepSizeE8:   step,
		})
	}
	return info, nil
}

func decodeTickers(body string) ([]ticker, error) {
	var raw []rawTicker
	if err := unmarshalJSON(body, &raw); err != nil {
		return nil, err
	}
	result := make([]ticker, 0, len(raw))
	for _, item := range raw {
		if item.Symbol == nil {
			return nil, &decodeError{message: "ticker symbol"}
		}
		name := *item.Symbol
		if item.QuoteVolume == nil {
			return nil, &decodeError{message: name + " quoteVolume"}
		}
		volume, ok := archiveParseFixed(*item.QuoteVolume, scale8)
		if !ok {
			return nil, &decodeError{message: name + " quoteVolume"}
		}
		result = append(result, ticker{symbol: name, quoteVolumeE8: volume})
	}
	return result, nil
}

func decodePremium(body string) ([]premium, error) {
	var raw []rawPremium
	if err := unmarshalJSON(body, &raw); err != nil {
		return nil, err
	}
	result := make([]premium, 0, len(raw))
	for _, item := range raw {
		if item.Symbol == nil {
			return nil, &decodeError{message: "premium symbol"}
		}
		name := *item.Symbol
		if item.NextFundingTime == nil {
			return nil, &decodeError{message: name + " nextFundingTime"}
		}
		if item.Time == nil {
			return nil, &decodeError{message: name + " time"}
		}
		if item.MarkPrice == nil {
			return nil, &decodeError{message: name + " markPrice"}
		}
		mark, ok := archiveParseFixed(*item.MarkPrice, scale8)
		if !ok {
			return nil, &decodeError{message: name + " markPrice"}
		}
		if item.FundingRate == nil {
			return nil, &decodeError{message: name + " lastFundingRate"}
		}
		funding, ok := archiveParseFixed(*item.FundingRate, scale9)
		if !ok {
			return nil, &decodeError{message: name + " lastFundingRate"}
		}
		result = append(result, premium{
			symbol: name, markPriceE8: mark, fundingPPB: funding,
			nextFundingMS: *item.NextFundingTime, sourceMS: *item.Time,
		})
	}
	return result, nil
}

func decodeOpenInterest(body string) ([]oiPoint, error) {
	var raw []rawOI
	if err := unmarshalJSON(body, &raw); err != nil {
		return nil, err
	}
	result := make([]oiPoint, 0, len(raw))
	for _, item := range raw {
		if item.Symbol == nil {
			return nil, &decodeError{message: "open interest symbol"}
		}
		name := *item.Symbol
		if item.Timestamp == nil {
			return nil, &decodeError{message: name + " timestamp"}
		}
		if item.OI == nil {
			return nil, &decodeError{message: name + " sumOpenInterest"}
		}
		oi, ok := archiveParseFixed(*item.OI, scale8)
		if !ok {
			return nil, &decodeError{message: name + " sumOpenInterest"}
		}
		if item.OIValue == nil {
			return nil, &decodeError{message: name + " sumOpenInterestValue"}
		}
		value, ok := archiveParseFixed(*item.OIValue, scale8)
		if !ok {
			return nil, &decodeError{message: name + " sumOpenInterestValue"}
		}
		result = append(result, oiPoint{symbol: name, cellMS: *item.Timestamp, oiE8: oi, oiValueE8: value})
	}
	return result, nil
}

func decodeTakerFlow(body string) ([]takerPoint, error) {
	var raw []rawTaker
	if err := unmarshalJSON(body, &raw); err != nil {
		return nil, err
	}
	result := make([]takerPoint, 0, len(raw))
	for _, item := range raw {
		if item.Timestamp == nil {
			return nil, &decodeError{message: "taker timestamp"}
		}
		if item.Buy == nil {
			return nil, &decodeError{message: "buyVol"}
		}
		buy, ok := archiveParseFixed(*item.Buy, scale8)
		if !ok {
			return nil, &decodeError{message: "buyVol"}
		}
		if item.Sell == nil {
			return nil, &decodeError{message: "sellVol"}
		}
		sell, ok := archiveParseFixed(*item.Sell, scale8)
		if !ok {
			return nil, &decodeError{message: "sellVol"}
		}
		result = append(result, takerPoint{cellMS: *item.Timestamp, buyE8: buy, sellE8: sell})
	}
	return result, nil
}

func valueOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
