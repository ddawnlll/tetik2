package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"tetik/internal/moe"
)

const (
	defaultBinanceFAPIBase = "https://fapi.binance.com"
	defaultBinanceSpotBase = "https://api.binance.com"
)

// multiSymbolPublicFeed reads ONLY public unauthenticated Binance Futures and
// Spot REST market endpoints. It never reads API secrets, never signs requests,
// and never performs exchange writes.
type multiSymbolPublicFeed struct {
	fapiBase string
	spotBase string
	client   *http.Client
	strict   bool
	held     []string
}

func newMultiSymbolPublicFeed(fapiBase, spotBase string) *multiSymbolPublicFeed {
	if fapiBase == "" {
		fapiBase = defaultBinanceFAPIBase
	}
	if spotBase == "" {
		spotBase = defaultBinanceSpotBase
	}
	return &multiSymbolPublicFeed{
		fapiBase: fapiBase,
		spotBase: spotBase,
		client:   &http.Client{Timeout: 15 * time.Second},
	}
}

func (f *multiSymbolPublicFeed) getJSON(ctx context.Context, fullURL string, dst any) error {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", "tetik2-paper-comparator/0.1")
		resp, err := f.client.Do(req)
		if err != nil {
			lastErr = err
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff(attempt+1, 400*time.Millisecond, 2*time.Second)):
			}
			continue
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("public market HTTP %d for %s", resp.StatusCode, fullURL)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff(attempt+1, 800*time.Millisecond, 4*time.Second)):
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("public market HTTP %d for %s", resp.StatusCode, fullURL)
		}
		if rerr != nil {
			return rerr
		}
		return json.Unmarshal(body, dst)
	}
	return lastErr
}

type binanceExchangeWire struct {
	Symbols []struct {
		Symbol       string           `json:"symbol"`
		Status       string           `json:"status"`
		ContractType string           `json:"contractType"`
		QuoteAsset   string           `json:"quoteAsset"`
		Filters      []map[string]any `json:"filters"`
	} `json:"symbols"`
}

func parseExchangeFilters(wire binanceExchangeWire, requirePerp bool) map[string]moe.ExchangeSymbolFilter {
	out := make(map[string]moe.ExchangeSymbolFilter, len(wire.Symbols))
	for _, s := range wire.Symbols {
		if s.Status != "TRADING" || s.QuoteAsset != "USDT" || moe.NonCryptoExcluded[s.Symbol] {
			continue
		}
		if requirePerp && s.ContractType != "PERPETUAL" {
			continue
		}
		var f moe.ExchangeSymbolFilter
		for _, fl := range s.Filters {
			ft, _ := fl["filterType"].(string)
			switch ft {
			case "MIN_NOTIONAL", "NOTIONAL":
				if v, ok := fl["notional"].(string); ok {
					f.MinNotionalUSD, _ = strconv.ParseFloat(v, 64)
				} else if v, ok := fl["minNotional"].(string); ok {
					f.MinNotionalUSD, _ = strconv.ParseFloat(v, 64)
				}
			case "LOT_SIZE":
				if v, ok := fl["minQty"].(string); ok {
					f.MinQty, _ = strconv.ParseFloat(v, 64)
				}
				if v, ok := fl["stepSize"].(string); ok {
					f.StepSize, _ = strconv.ParseFloat(v, 64)
				}
			}
		}
		out[s.Symbol] = f
	}
	return out
}

// FetchSnapshot pulls strictly closed 1h perpetual + spot bars, funding history,
// premium index, and live exchange filters for the top-K liquid crypto perps.
func (f *multiSymbolPublicFeed) FetchSnapshot(ctx context.Context, topK int, now time.Time) (moe.MultiSymbolSnapshot, error) {
	var snap moe.MultiSymbolSnapshot
	if topK < 12 {
		topK = 12
	}
	if topK > 80 {
		topK = 80
	}

	// 1. Fetch exchangeInfo (Futures + Spot) and 24h ticker volume ranks.
	var fapiInfo, spotInfo binanceExchangeWire
	if err := f.getJSON(ctx, f.fapiBase+"/fapi/v1/exchangeInfo", &fapiInfo); err != nil {
		return snap, fmt.Errorf("fetch fapi exchangeInfo: %w", err)
	}
	futFilters := parseExchangeFilters(fapiInfo, true)
	spotFilters := make(map[string]moe.ExchangeSymbolFilter)
	if err := f.getJSON(ctx, f.spotBase+"/api/v3/exchangeInfo", &spotInfo); err == nil {
		spotFilters = parseExchangeFilters(spotInfo, false)
	}

	var tickers []struct {
		Symbol      string `json:"symbol"`
		QuoteVolume string `json:"quoteVolume"`
	}
	if err := f.getJSON(ctx, f.fapiBase+"/fapi/v1/ticker/24hr", &tickers); err != nil {
		return snap, fmt.Errorf("fetch 24h tickers: %w", err)
	}
	type rankedSym struct {
		sym string
		qv  float64
	}
	ranked := make([]rankedSym, 0, len(tickers))
	for _, tk := range tickers {
		if _, ok := futFilters[tk.Symbol]; !ok || moe.NonCryptoExcluded[tk.Symbol] {
			continue
		}
		qv, err := strconv.ParseFloat(tk.QuoteVolume, 64)
		if err != nil || qv < 1_000_000 {
			continue
		}
		ranked = append(ranked, rankedSym{sym: tk.Symbol, qv: qv})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].qv != ranked[j].qv {
			return ranked[i].qv > ranked[j].qv
		}
		return ranked[i].sym < ranked[j].sym
	})

	selected := make([]string, 0, topK+2)
	seen := make(map[string]bool)
	for _, must := range []string{"BTCUSDT", "ETHUSDT"} {
		if _, ok := futFilters[must]; ok {
			selected = append(selected, must)
			seen[must] = true
		}
	}
	for _, r := range ranked {
		if len(selected) >= topK {
			break
		}
		if !seen[r.sym] {
			selected = append(selected, r.sym)
			seen[r.sym] = true
		}
	}
	for _, sym := range f.held {
		if _, ok := futFilters[sym]; !ok {
			return snap, fmt.Errorf("missing held symbol %s", sym)
		}
		if !seen[sym] {
			selected = append(selected, sym)
			seen[sym] = true
		}
	}
	if !seen["BTCUSDT"] {
		return snap, errors.New("BTCUSDT unavailable in public futures exchangeInfo")
	}

	// 2. Fetch closed 1h bars, funding, premium, and spot klines with bounded concurrency (6 workers).
	type symResult struct {
		sym  string
		bars []moe.HourlyFlowBar
		err  error
	}
	results := make([]symResult, len(selected))
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	nowMS := now.UnixMilli()

	for idx, sym := range selected {
		wg.Add(1)
		go func(i int, symbol string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[i] = symResult{sym: symbol, err: ctx.Err()}
				return
			}
			_, hasSpot := spotFilters[symbol]
			bars, err := f.fetchSymbolBars(ctx, symbol, hasSpot, nowMS)
			results[i] = symResult{sym: symbol, bars: bars, err: err}
		}(idx, sym)
	}
	wg.Wait()

	// Find BTCUSDT closed return map for strictly causal 14d BTC beta estimation.
	var btcBars []moe.HourlyFlowBar
	for _, r := range results {
		if r.sym == "BTCUSDT" && r.err == nil && len(r.bars) >= 725 {
			btcBars = r.bars
			break
		}
	}
	if len(btcBars) < 725 {
		return snap, errors.New("insufficient closed BTCUSDT hourly history (< 725 bars)")
	}
	lastBarOpenMS := btcBars[len(btcBars)-1].OpenMS
	// Exact close timestamp of the latest strictly closed 1h candle.
	asOfMS := lastBarOpenMS + 3600_000
	btcRetByTS := make(map[int64]float64, len(btcBars))
	for i := 1; i < len(btcBars); i++ {
		if btcBars[i-1].Close > 0 {
			btcRetByTS[btcBars[i].OpenMS] = btcBars[i].Close/btcBars[i-1].Close - 1.0
		}
	}

	assets := make([]moe.AssetFlowSnapshot, 0, len(results))
	for _, r := range results {
		if f.strict && r.err != nil {
			return snap, fmt.Errorf("public history %s: %w", r.sym, r.err)
		}
		if r.err != nil || len(r.bars) < 725 {
			continue
		}
		// Align strictly up to lastBarOpenMS (never include newer open/partial bars).
		bars := r.bars
		for len(bars) > 0 && bars[len(bars)-1].OpenMS > lastBarOpenMS {
			bars = bars[:len(bars)-1]
		}
		if len(bars) < 725 {
			continue
		}
		vol7d := computeTrailingVol7d(bars)
		beta14d := computeTrailingBeta14d(bars, btcRetByTS)
		if r.sym == "BTCUSDT" {
			beta14d = 1.0
		}
		assets = append(assets, moe.AssetFlowSnapshot{
			Symbol:        r.sym,
			Bars:          bars,
			TrailingBeta:  beta14d,
			TrailingVol7d: vol7d,
		})
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i].Symbol < assets[j].Symbol })

	snap = moe.MultiSymbolSnapshot{
		AsOfMS:         asOfMS,
		Assets:         assets,
		FuturesFilters: futFilters,
		SpotFilters:    spotFilters,
	}
	return snap, nil
}

func (f *multiSymbolPublicFeed) fetchSymbolBars(ctx context.Context, symbol string, hasSpot bool, nowMS int64) ([]moe.HourlyFlowBar, error) {
	// Fetch 750 hourly perp klines (~31 days, guarantees >=725 strictly closed bars).
	var kRows [][]json.RawMessage
	if err := f.getJSON(ctx, fmt.Sprintf("%s/fapi/v1/klines?symbol=%s&interval=1h&limit=750", f.fapiBase, symbol), &kRows); err != nil {
		return nil, err
	}
	bars := make([]moe.HourlyFlowBar, 0, len(kRows))
	idxByOpen := make(map[int64]int, len(kRows))
	for _, row := range kRows {
		if len(row) < 11 {
			continue
		}
		var openMS, closeMS int64
		if json.Unmarshal(row[0], &openMS) != nil || json.Unmarshal(row[6], &closeMS) != nil {
			continue
		}
		// Strictly closed candles only!
		if closeMS > nowMS {
			continue
		}
		var oStr, hStr, lStr, cStr, qvStr, tbqvStr string
		if json.Unmarshal(row[1], &oStr) != nil || json.Unmarshal(row[2], &hStr) != nil || json.Unmarshal(row[3], &lStr) != nil ||
			json.Unmarshal(row[4], &cStr) != nil || json.Unmarshal(row[7], &qvStr) != nil || json.Unmarshal(row[10], &tbqvStr) != nil {
			continue
		}
		op, eo := strconv.ParseFloat(oStr, 64)
		hi, eh := strconv.ParseFloat(hStr, 64)
		lo, el := strconv.ParseFloat(lStr, 64)
		cl, e1 := strconv.ParseFloat(cStr, 64)
		qv, e2 := strconv.ParseFloat(qvStr, 64)
		tbqv, e3 := strconv.ParseFloat(tbqvStr, 64)
		if eo != nil || eh != nil || el != nil || e1 != nil || e2 != nil || e3 != nil || cl <= 0 || hi < lo || qv < 0 || tbqv < 0 || tbqv > qv*1.001 {
			continue
		}
		idxByOpen[openMS] = len(bars)
		bars = append(bars, moe.HourlyFlowBar{
			OpenMS:      openMS,
			Open:        op,
			High:        hi,
			Low:         lo,
			Close:       cl,
			QuoteVol:    qv,
			TakerBuyQV:  tbqv,
			HasTakerBuy: true,
		})
	}
	if len(bars) < 725 {
		if f.strict && len(kRows) < 725 && len(bars) >= len(kRows)-1 {
			return nil, nil
		}
		return nil, errors.New("too few closed hourly klines")
	}

	// Optional funding rate history (last 30 settlements ~ 10 days).
	var fundRows []struct {
		FundingRate string `json:"fundingRate"`
		FundingTime int64  `json:"fundingTime"`
	}
	fundErr := f.getJSON(ctx, fmt.Sprintf("%s/fapi/v1/fundingRate?symbol=%s&limit=35", f.fapiBase, symbol), &fundRows)
	if f.strict && (fundErr != nil || len(fundRows) == 0) {
		return nil, errors.New("missing funding history")
	}
	var latest int64
	if fundErr == nil {
		for _, fr := range fundRows {
			rate, err := strconv.ParseFloat(fr.FundingRate, 64)
			if err != nil || math.IsNaN(rate) || math.IsInf(rate, 0) || fr.FundingTime <= 0 {
				if f.strict {
					return nil, errors.New("invalid funding history")
				}
				continue
			}
			latest = max(latest, fr.FundingTime)
			hrMS := ((fr.FundingTime + 1800_000) / 3600_000) * 3600_000
			if idx, ok := idxByOpen[hrMS]; ok {
				bars[idx].FundingRate = rate
			}
		}
	}

	if f.strict && (latest > nowMS || nowMS-latest > 8*3600000) {
		return nil, errors.New("stale funding history")
	}
	// Optional premium index klines (last 48 hours for carry filter).
	var premRows [][]json.RawMessage
	if err := f.getJSON(ctx, fmt.Sprintf("%s/fapi/v1/premiumIndexKlines?symbol=%s&interval=1h&limit=48", f.fapiBase, symbol), &premRows); err == nil {
		for _, row := range premRows {
			if len(row) < 5 {
				continue
			}
			var openMS int64
			var cStr string
			if json.Unmarshal(row[0], &openMS) == nil && json.Unmarshal(row[4], &cStr) == nil {
				if pv, err := strconv.ParseFloat(cStr, 64); err == nil {
					if idx, ok := idxByOpen[openMS]; ok {
						bars[idx].PremClose = pv
						bars[idx].HasPrem = true
					}
				}
			}
		}
	}

	// Optional Binance Spot klines (750h for Total-Market Kyle Flow + Cash-and-Carry eligibility).
	if hasSpot {
		var sRows [][]json.RawMessage
		if err := f.getJSON(ctx, fmt.Sprintf("%s/api/v3/klines?symbol=%s&interval=1h&limit=750", f.spotBase, symbol), &sRows); err == nil {
			for _, row := range sRows {
				if len(row) < 11 {
					continue
				}
				var openMS, closeMS int64
				if json.Unmarshal(row[0], &openMS) != nil || json.Unmarshal(row[6], &closeMS) != nil || closeMS > nowMS {
					continue
				}
				var qvStr, tbqvStr string
				if json.Unmarshal(row[7], &qvStr) != nil || json.Unmarshal(row[10], &tbqvStr) != nil {
					continue
				}
				sqv, e1 := strconv.ParseFloat(qvStr, 64)
				stqv, e2 := strconv.ParseFloat(tbqvStr, 64)
				if e1 == nil && e2 == nil && sqv >= 0 && stqv >= 0 && stqv <= sqv*1.001 {
					if idx, ok := idxByOpen[openMS]; ok {
						bars[idx].SpotQV = sqv
						bars[idx].SpotTakerQV = stqv
						bars[idx].HasSpot = true
					}
				}
			}
		}
	}
	return bars, nil
}

func computeTrailingVol7d(bars []moe.HourlyFlowBar) float64 {
	n := len(bars)
	if n < 24 {
		return 0.50
	}
	start := n - 168
	if start < 1 {
		start = 1
	}
	var sumSq float64
	cnt := 0
	for i := start; i < n; i++ {
		if bars[i-1].Close > 0 {
			r := bars[i].Close/bars[i-1].Close - 1.0
			sumSq += r * r
			cnt++
		}
	}
	if cnt < 12 {
		return 0.50
	}
	return math.Max(0.10, math.Sqrt(sumSq/float64(cnt))*math.Sqrt(8760.0))
}

func computeTrailingBeta14d(bars []moe.HourlyFlowBar, btcRetByTS map[int64]float64) float64 {
	n := len(bars)
	start := n - 336
	if start < 1 {
		start = 1
	}
	var xs, ys []float64
	for i := start; i < n; i++ {
		rb, ok := btcRetByTS[bars[i].OpenMS]
		if !ok || bars[i-1].Close <= 0 {
			continue
		}
		ra := bars[i].Close/bars[i-1].Close - 1.0
		xs = append(xs, rb)
		ys = append(ys, ra)
	}
	if len(xs) < 48 {
		return 1.0
	}
	var mx, my float64
	for i := range xs {
		mx += xs[i]
		my += ys[i]
	}
	mx /= float64(len(xs))
	my /= float64(len(ys))
	var cov, varX float64
	for i := range xs {
		dx := xs[i] - mx
		cov += dx * (ys[i] - my)
		varX += dx * dx
	}
	if varX <= 1e-12 {
		return 1.0
	}
	beta := cov / varX
	if beta < -0.5 {
		return -0.5
	}
	if beta > 3.5 {
		return 3.5
	}
	return beta
}

// runMoEPaper executes the read-only multi-symbol forward paper trading comparator
// comparing Perp-Only MoE, Unified Growth MoE, and Standalone Kyle Flow side by side.
func runMoEPaper(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("moe-paper", flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("dir", "var/moe-paper", "persistent state directory for forward paper comparator")
	capital := fs.Float64("capital-usd", 1000.0, "starting paper capital USD for each arm (e.g. 20, 100, 500, 1000)")
	topK := fs.Int("top-k", 40, "number of top liquid crypto perpetuals to ingest (12..80)")
	costBPS := fs.Float64("cost-bps", 10.0, "conservative one-way trading cost + slippage in bps")
	quantize := fs.Bool("quantize", true, "enforce live Binance MIN_NOTIONAL and LOT_SIZE quantization")
	once := fs.Bool("once", false, "run a single public read-only forward step and exit")
	interval := fs.Duration("interval", time.Hour, "polling interval between forward steps when --once is false")
	fapiBase := fs.String("fapi-base", defaultBinanceFAPIBase, "public Binance Futures REST base URL")
	spotBase := fs.String("spot-base", defaultBinanceSpotBase, "public Binance Spot REST base URL")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if *dir == "" {
		return errors.New("moe-paper requires non-empty --dir")
	}
	if *interval < time.Minute && !*once {
		return errors.New("--interval must be >= 1m")
	}
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		return err
	}

	statePath := filepath.Join(*dir, "state.json")
	reportPath := filepath.Join(*dir, "comparison.json")
	logPath := filepath.Join(*dir, "steps.jsonl")

	state, err := loadOrInitMoEPaperState(statePath, *capital, *costBPS, *quantize)
	if err != nil {
		return err
	}
	feed := newMultiSymbolPublicFeed(*fapiBase, *spotBase)

	runOne := func() error {
		now := time.Now().UTC()
		snap, err := feed.FetchSnapshot(ctx, *topK, now)
		if err != nil {
			return err
		}
		// Skip cleanly without error if polling faster than the hourly candle close.
		if state.LastSnapshotMS > 0 && snap.AsOfMS == state.LastSnapshotMS {
			return nil
		}
		rep, err := state.Step(snap, now)
		if err != nil {
			return err
		}
		if err := atomicJSON(statePath, state); err != nil {
			return err
		}
		if err := atomicJSON(reportPath, rep); err != nil {
			return err
		}
		if err := appendJSONLine(logPath, rep); err != nil {
			return err
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}

	if *once {
		return runOne()
	}

	if err := runOne(); err != nil {
		return err
	}
	ticker := time.NewTicker(*interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := runOne(); err != nil {
				fmt.Fprintf(out, "{\"warning\":%q}\n", err.Error())
			}
		}
	}
}

func loadOrInitMoEPaperState(path string, capitalUSD, costBPS float64, quantize bool) (*moe.PaperComparatorState, error) {
	raw, err := os.ReadFile(path)
	if err == nil {
		var st moe.PaperComparatorState
		if err := json.Unmarshal(raw, &st); err != nil {
			return nil, fmt.Errorf("corrupt moe-paper state %s: %w", path, err)
		}
		if st.ExchangeWrites != 0 {
			return nil, errors.New("refusing state with non-zero exchange_writes")
		}
		return &st, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	cfg := moe.DefaultPaperComparatorConfig()
	cfg.InitialCapitalUSD = capitalUSD
	cfg.CostPerSideBPS = costBPS
	cfg.SpotCostPerSideBP = costBPS
	cfg.QuantizeOrders = quantize
	return moe.NewPaperComparatorState(cfg)
}

func appendJSONLine(path string, v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		return err
	}
	return f.Sync()
}
