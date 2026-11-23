package radar

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PublicREST is the public USD-M futures REST base. It is never used for a
// signed call.
const PublicREST = "https://fapi.binance.com"

// Live scan defaults and limits.
const (
	liveContextAgeMS int64 = 10 * 60 * 1_000
	liveNewsAgeMS    int64 = 24 * 60 * 60 * 1_000
)

// LiveCfg configures a public-market live scan.
type LiveCfg struct {
	BaseURL           string `json:"base_url"`
	MinQuoteVolume24h int64  `json:"min_quote_volume_24h"`
	Top               int    `json:"top"`
	KlineLimit        int    `json:"kline_limit"`
	TimeoutMS         int64  `json:"timeout_ms"`
	MaxStaleMS        int64  `json:"max_stale_ms"`
	IncludeBTC        bool   `json:"include_btc"`
	NewsInbox         string `json:"news_inbox"`
}

// DefaultLiveCfg is the conservative public live scan policy.
func DefaultLiveCfg() LiveCfg {
	return LiveCfg{
		BaseURL:           PublicREST,
		MinQuoteVolume24h: 500_000_000_000_000,
		Top:               120,
		KlineLimit:        1_000,
		TimeoutMS:         10_000,
		MaxStaleMS:        10 * 60 * 1_000,
	}
}

// Ticker is one ranked public symbol.
type Ticker struct {
	Symbol      string `json:"symbol"`
	LastPriceE8 int64  `json:"last_price_e8"`
	QuoteE8     int64  `json:"quote_volume_e8"`
}

// LiveCandidate is one scored live symbol and its optional paper plan.
type LiveCandidate struct {
	Candidate Candidate  `json:"candidate"`
	Plan      *TradePlan `json:"plan,omitempty"`
}

// LiveReport is one public live scan.
type LiveReport struct {
	AtMS          int64            `json:"at_ms"`
	Tickers       int              `json:"tickers"`
	Scanned       int              `json:"scanned"`
	StaleSymbols  int              `json:"stale_symbols"`
	FailedSymbols int              `json:"failed_symbols"`
	Prices        map[string]int64 `json:"prices"`
	Candidates    []LiveCandidate  `json:"candidates"`
}

// ScanLive runs one public-market scan.
//
// Only GET requests to the configured public REST base are made. The function
// never reads credentials, signs a request or places an order. archivePath is
// optional; a missing or unreadable archive only removes funding/OI/taker
// context, it never stops the scan.
func ScanLive(ctx context.Context, cfg LiveCfg, planCfg PlanCfg, nowMS int64, archivePath string) (*LiveReport, error) {
	if cfg.BaseURL == "" {
		cfg.BaseURL = PublicREST
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.TimeoutMS < 1_000 {
		cfg.TimeoutMS = 1_000
	}
	if cfg.Top <= 0 {
		cfg.Top = 120
	}
	if cfg.KlineLimit <= 0 {
		cfg.KlineLimit = 1_000
	}
	if nowMS <= 0 {
		nowMS = NowMS()
	}
	client := &http.Client{Timeout: time.Duration(cfg.TimeoutMS) * time.Millisecond}
	decisionMS := nowMS - positiveMod(nowMS, M5MS)

	tickers, err := fetchTickers(ctx, client, cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	filtered := tickers[:0]
	for _, ticker := range tickers {
		if !strings.HasSuffix(ticker.Symbol, "USDT") || IsStableBase(ticker.Symbol) {
			continue
		}
		if ticker.QuoteE8 < cfg.MinQuoteVolume24h {
			continue
		}
		filtered = append(filtered, ticker)
	}
	tickers = filtered
	sort.SliceStable(tickers, func(i, j int) bool { return tickers[i].QuoteE8 > tickers[j].QuoteE8 })
	if len(tickers) > cfg.Top {
		tickers = tickers[:cfg.Top]
	}

	funding, _ := fetchFunding(ctx, client, cfg.BaseURL)
	archive := (*Archive)(nil)
	if archivePath != "" {
		if opened, err := OpenArchive(archivePath); err == nil {
			archive = opened
			defer archive.Close()
		}
	}
	news := loadNewsFlags(cfg.NewsInbox, nowMS, tickers)

	btcBars, err := fetchBars(ctx, client, cfg.BaseURL, "BTCUSDT", cfg.KlineLimit, nowMS)
	if err != nil {
		return nil, err
	}
	if len(btcBars) == 0 {
		return nil, errors.New("BTC has no closed bars")
	}
	btcLast := btcBars[len(btcBars)-1]
	if satSub(nowMS, satAdd(btcLast.OpenMS, M5MS)) > cfg.MaxStaleMS {
		return nil, errors.New("BTC bars are stale")
	}
	btc := Compute("BTCUSDT", btcBars, nil, MarketContext{})
	if btc == nil {
		return nil, errors.New("BTC bars are too short for a context")
	}

	candidates := make([]LiveCandidate, 0)
	scanned, staleSymbols, failedSymbols := 0, 0, 0
	for _, ticker := range tickers {
		if ticker.Symbol == "BTCUSDT" && !cfg.IncludeBTC {
			continue
		}
		bars, err := fetchBars(ctx, client, cfg.BaseURL, ticker.Symbol, cfg.KlineLimit, nowMS)
		if err != nil {
			failedSymbols++
			continue
		}
		if len(bars) < 60 {
			continue
		}
		last := bars[len(bars)-1]
		if satSub(nowMS, satAdd(last.OpenMS, M5MS)) > cfg.MaxStaleMS {
			staleSymbols++
			continue
		}
		scanned++
		context := liveContext(ctx, archive, funding, ticker.Symbol, decisionMS, news)
		snapshot := Compute(ticker.Symbol, bars, btc, context)
		if snapshot == nil || snapshot.QuoteVolume24h < cfg.MinQuoteVolume24h {
			continue
		}
		candidate := Evaluate(snapshot)
		if candidate == nil {
			continue
		}
		candidates = append(candidates, LiveCandidate{
			Candidate: *candidate,
			Plan:      BuildPlan(bars, candidate, planCfg),
		})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].Candidate.Total > candidates[j].Candidate.Total
	})
	prices := make(map[string]int64, len(tickers))
	for _, ticker := range tickers {
		prices[ticker.Symbol] = ticker.LastPriceE8
	}
	return &LiveReport{
		AtMS:          decisionMS,
		Tickers:       len(tickers),
		Scanned:       scanned,
		StaleSymbols:  staleSymbols,
		FailedSymbols: failedSymbols,
		Prices:        prices,
		Candidates:    candidates,
	}, nil
}

func liveContext(ctx context.Context, archive *Archive, funding map[string]int64, symbol string, atMS int64, news *newsFlags) MarketContext {
	context := MarketContext{NewsFlag: news != nil && news.contains(symbol)}
	if archive != nil {
		if rate, err := archive.FundingPPB(ctx, symbol, atMS, liveContextAgeMS); err == nil && rate != nil {
			context.FundingPPB = rate
		}
		if change, err := archive.OIChangePPM(ctx, symbol, atMS, H1MS, liveContextAgeMS); err == nil && change != nil {
			context.OIChangePPM = change
		}
		if ratio, err := archive.TakerRatioPPM(ctx, symbol, atMS, liveContextAgeMS); err == nil && ratio != nil {
			context.TakerRatioPPM = ratio
		}
	}
	if rate, ok := funding[symbol]; ok {
		value := rate
		context.FundingPPB = &value
	}
	return context
}

// newsFlags is the set of symbols mentioned by fresh X posts.
type newsFlags struct {
	symbols map[string]struct{}
}

func (n *newsFlags) contains(symbol string) bool {
	if n == nil {
		return false
	}
	_, ok := n.symbols[symbol]
	return ok
}

func loadNewsFlags(path string, atMS int64, tickers []Ticker) *newsFlags {
	if path == "" {
		return nil
	}
	file := path
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		file = filepath.Join(path, "x.ndjson")
	}
	handle, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer handle.Close()
	flags := &newsFlags{symbols: map[string]struct{}{}}
	scanner := bufio.NewScanner(handle)
	for scanner.Scan() {
		var row struct {
			Source   string `json:"source"`
			PostedMS int64  `json:"posted_ms"`
			Text     string `json:"text"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			continue
		}
		if !strings.HasPrefix(row.Source, "x:") || satSub(atMS, row.PostedMS) > liveNewsAgeMS {
			continue
		}
		tokens := map[string]struct{}{}
		for _, token := range strings.FieldsFunc(row.Text, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9')
		}) {
			tokens[strings.ToUpper(token)] = struct{}{}
		}
		for _, ticker := range tickers {
			base := strings.TrimSuffix(ticker.Symbol, "USDT")
			if base == ticker.Symbol {
				continue
			}
			if _, ok := tokens[base]; ok {
				flags.symbols[ticker.Symbol] = struct{}{}
				continue
			}
			for _, alias := range aliases(base) {
				if _, ok := tokens[alias]; ok {
					flags.symbols[ticker.Symbol] = struct{}{}
					break
				}
			}
		}
	}
	return flags
}

func aliases(base string) []string {
	switch base {
	case "BTC":
		return []string{"BITCOIN"}
	case "ETH":
		return []string{"ETHEREUM"}
	case "SOL":
		return []string{"SOLANA"}
	case "AVAX":
		return []string{"AVALANCHE"}
	default:
		return nil
	}
}

type tickerRow struct {
	Symbol      string `json:"symbol"`
	LastPrice   string `json:"lastPrice"`
	QuoteVolume string `json:"quoteVolume"`
}

func fetchTickers(ctx context.Context, client *http.Client, base string) ([]Ticker, error) {
	body, err := getText(ctx, client, base+"/fapi/v1/ticker/24hr")
	if err != nil {
		return nil, err
	}
	var rows []tickerRow
	if err := json.Unmarshal([]byte(body), &rows); err != nil {
		return nil, fmt.Errorf("ticker JSON: %w", err)
	}
	tickers := make([]Ticker, 0, len(rows))
	for _, row := range rows {
		last, ok := parseE8(row.LastPrice)
		if !ok {
			continue
		}
		quote, ok := parseE8(row.QuoteVolume)
		if !ok {
			continue
		}
		tickers = append(tickers, Ticker{Symbol: row.Symbol, LastPriceE8: last, QuoteE8: quote})
	}
	return tickers, nil
}

type premiumRow struct {
	Symbol          string `json:"symbol"`
	LastFundingRate string `json:"lastFundingRate"`
}

func fetchFunding(ctx context.Context, client *http.Client, base string) (map[string]int64, error) {
	body, err := getText(ctx, client, base+"/fapi/v1/premiumIndex")
	if err != nil {
		return nil, err
	}
	var rows []premiumRow
	if err := json.Unmarshal([]byte(body), &rows); err != nil {
		return nil, fmt.Errorf("premium JSON: %w", err)
	}
	funding := make(map[string]int64, len(rows))
	for _, row := range rows {
		rate, ok := parseE8(row.LastFundingRate)
		if !ok {
			continue
		}
		funding[row.Symbol] = satMul(rate, 10)
	}
	return funding, nil
}

func fetchBars(ctx context.Context, client *http.Client, base, symbol string, limit int, nowMS int64) ([]Bar, error) {
	if limit < 60 {
		limit = 60
	}
	if limit > 1_500 {
		limit = 1_500
	}
	endpoint := base + "/fapi/v1/klines?symbol=" + url.QueryEscape(symbol) +
		"&interval=5m&limit=" + strconv.Itoa(limit)
	body, err := getText(ctx, client, endpoint)
	if err != nil {
		return nil, err
	}
	var rows []json.RawMessage
	if err := json.Unmarshal([]byte(body), &rows); err != nil {
		return nil, fmt.Errorf("kline JSON: %w", err)
	}
	bars := make([]Bar, 0, len(rows))
	for _, raw := range rows {
		var fields []json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil || len(fields) < 10 {
			continue
		}
		openMS, ok := rawInt64(fields[0])
		if !ok || satAdd(openMS, M5MS) > nowMS {
			continue
		}
		bar, ok := barFromFields(fields)
		if !ok {
			continue
		}
		bars = append(bars, bar)
	}
	sort.SliceStable(bars, func(i, j int) bool { return bars[i].OpenMS < bars[j].OpenMS })
	return bars, nil
}

func barFromFields(fields []json.RawMessage) (Bar, bool) {
	openMS, ok := rawInt64(fields[0])
	if !ok {
		return Bar{}, false
	}
	text := func(index int) (string, bool) {
		if index >= len(fields) {
			return "", false
		}
		var value string
		if err := json.Unmarshal(fields[index], &value); err != nil {
			return "", false
		}
		return value, true
	}
	openText, ok1 := text(1)
	highText, ok2 := text(2)
	lowText, ok3 := text(3)
	closeText, ok4 := text(4)
	volumeText, ok5 := text(5)
	quoteText, ok6 := text(7)
	takerText, ok7 := text(9)
	if !(ok1 && ok2 && ok3 && ok4 && ok5 && ok6 && ok7) {
		return Bar{}, false
	}
	open, ok1 := parseE8(openText)
	high, ok2 := parseE8(highText)
	low, ok3 := parseE8(lowText)
	closePrice, ok4 := parseE8(closeText)
	volume, ok5 := parseE8(volumeText)
	quote, ok6 := parseE8(quoteText)
	taker, ok7 := parseE8(takerText)
	if !(ok1 && ok2 && ok3 && ok4 && ok5 && ok6 && ok7) {
		return Bar{}, false
	}
	trades, _ := rawInt64(fields[8])
	return Bar{
		OpenMS: openMS, Open: open, High: high, Low: low, Close: closePrice,
		Volume: volume, QuoteVolume: quote, TakerBuy: taker, Trades: trades,
	}, true
}

func rawInt64(raw json.RawMessage) (int64, bool) {
	var number json.Number
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(&number); err != nil {
		return 0, false
	}
	value, err := number.Int64()
	if err != nil {
		return 0, false
	}
	return value, true
}

// getText performs one GET with the client's timeout and one retry.
func getText(ctx context.Context, client *http.Client, endpoint string) (string, error) {
	var last string
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return "", err
		}
		response, err := client.Do(request)
		if err != nil {
			last = err.Error()
		} else {
			body, readErr := io.ReadAll(io.LimitReader(response.Body, 8<<20))
			response.Body.Close()
			if response.StatusCode >= 200 && response.StatusCode < 300 {
				if readErr != nil {
					last = readErr.Error()
				} else {
					return string(body), nil
				}
			} else {
				last = "HTTP " + response.Status
			}
		}
		if attempt == 0 {
			timer := time.NewTimer(400 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return "", ctx.Err()
			case <-timer.C:
			}
		}
	}
	return "", fmt.Errorf("GET %s: %s", endpoint, last)
}

// ParseE8 parses a non-negative decimal string into e8 units without floats.
func ParseE8(text string) (int64, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, false
	}
	negative := false
	if strings.HasPrefix(text, "-") {
		negative = true
		text = text[1:]
	}
	integer, fraction, hasDot := strings.Cut(text, ".")
	if !hasDot {
		fraction = ""
	}
	if integer == "" && fraction == "" {
		return 0, false
	}
	if integer == "" {
		integer = "0"
	}
	for _, character := range integer {
		if character < '0' || character > '9' {
			return 0, false
		}
	}
	if len(fraction) > 8 {
		if strings.Trim(fraction[8:], "0") != "" {
			return 0, false
		}
		fraction = fraction[:8]
	}
	for _, character := range fraction {
		if character < '0' || character > '9' {
			return 0, false
		}
	}
	fraction += strings.Repeat("0", 8-len(fraction))
	whole, err := strconv.ParseInt(integer, 10, 64)
	if err != nil {
		return 0, false
	}
	value := satMul(whole, 100_000_000)
	if value == int64(^uint64(0)>>1) && whole > 0 {
		return 0, false
	}
	part, err := strconv.ParseInt(fraction, 10, 64)
	if err != nil {
		return 0, false
	}
	value = satAdd(value, part)
	if negative {
		value = -value
	}
	return value, true
}

func parseE8(text string) (int64, bool) { return ParseE8(text) }
