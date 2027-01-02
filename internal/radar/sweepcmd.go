package radar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// SweepSymbols is the last quarterly universe of docs/lab/004-counts.md
// (2026-10-01). It is frozen, so the forward test cannot pick its own symbols.
var SweepSymbols = strings.Split("BTCUSDT,ETHUSDT,SOLUSDT,ZECUSDT,XRPUSDT,HYPEUSDT,DOGEUSDT,BNBUSDT,1000PEPEUSDT,ADAUSDT,SUIUSDT,NEARUSDT,WLDUSDT,TAOUSDT,LINKUSDT,ENAUSDT,AVAXUSDT,AAVEUSDT,FILUSDT,PUMPUSDT", ",")

const (
	sweepHistory = 168 // closed bars per live request; more than the 96h hold
	trendSymbol  = "BTCUSDT"
	sweepSettle  = 15 * time.Second // lets the hourly candle publish its close
	sweepMaxLate = 10 * time.Minute // an older signal is not entered
	sweepPoll    = 30 * time.Second
)

// sweepFeed reads public market data with unsigned GET requests.
type sweepFeed struct {
	base   string
	client *http.Client
}

func newSweepFeed(base string) sweepFeed {
	return sweepFeed{base: strings.TrimRight(base, "/"), client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// klines returns 1h bars in order. The last one may still be open.
func (f sweepFeed) klines(ctx context.Context, symbol string, startMS int64, limit int) ([]Bar, error) {
	q := url.Values{"symbol": {symbol}, "interval": {"1h"}, "limit": {strconv.Itoa(limit)}}
	if startMS > 0 {
		q.Set("startTime", strconv.FormatInt(startMS, 10))
	}
	body, err := getText(ctx, f.client, f.base+"/fapi/v1/klines?"+q.Encode())
	if err != nil {
		return nil, err
	}
	var rows [][]json.RawMessage
	if err := json.Unmarshal([]byte(body), &rows); err != nil {
		return nil, errors.New("invalid kline reply")
	}
	bars := make([]Bar, 0, len(rows))
	for _, row := range rows {
		if len(row) < 10 {
			return nil, errors.New("invalid kline row")
		}
		b, ok := barFromFields(row)
		if !ok || len(bars) > 0 && b.OpenMS <= bars[len(bars)-1].OpenMS {
			return nil, errors.New("invalid kline row")
		}
		bars = append(bars, b)
	}
	return bars, nil
}

func (f sweepFeed) funding(ctx context.Context, symbol string, startMS int64) ([]SweepFunding, error) {
	q := url.Values{"symbol": {symbol}, "startTime": {strconv.FormatInt(startMS, 10)}, "limit": {"1000"}}
	body, err := getText(ctx, f.client, f.base+"/fapi/v1/fundingRate?"+q.Encode())
	if err != nil {
		return nil, err
	}
	var rows []struct {
		At   int64  `json:"fundingTime"`
		Rate string `json:"fundingRate"`
	}
	if err := json.Unmarshal([]byte(body), &rows); err != nil {
		return nil, errors.New("invalid funding reply")
	}
	out := make([]SweepFunding, 0, len(rows))
	for _, r := range rows {
		rate, ok := ParseE8(r.Rate)
		if !ok || r.At < startMS {
			return nil, errors.New("invalid funding row")
		}
		// Binance stamps some events a few milliseconds after the hour.
		out = append(out, SweepFunding{AtMS: r.At - positiveMod(r.At, 60_000), RateE8: rate})
	}
	return out, nil
}

func (f sweepFeed) mark(ctx context.Context, symbol string) (int64, error) {
	body, err := getText(ctx, f.client, f.base+"/fapi/v1/premiumIndex?symbol="+url.QueryEscape(symbol))
	if err != nil {
		return 0, err
	}
	var row struct {
		Mark string `json:"markPrice"`
	}
	if json.Unmarshal([]byte(body), &row) != nil {
		return 0, errors.New("invalid mark price reply")
	}
	price, ok := ParseE8(row.Mark)
	if !ok || price <= 0 {
		return 0, errors.New("invalid mark price")
	}
	return price, nil
}

func (f sweepFeed) rules(ctx context.Context) (map[string]SymbolRules, error) {
	body, err := getText(ctx, f.client, f.base+"/fapi/v1/exchangeInfo")
	if err != nil {
		return nil, err
	}
	var info struct {
		Symbols []struct {
			Symbol  string `json:"symbol"`
			Status  string `json:"status"`
			Filters []struct {
				Type     string `json:"filterType"`
				Step     string `json:"stepSize"`
				Min      string `json:"minQty"`
				Notional string `json:"notional"`
			} `json:"filters"`
		} `json:"symbols"`
	}
	if err := json.Unmarshal([]byte(body), &info); err != nil {
		return nil, errors.New("invalid exchange info")
	}
	out := map[string]SymbolRules{}
	for _, s := range info.Symbols {
		if s.Status != "TRADING" {
			continue
		}
		var r SymbolRules
		for _, x := range s.Filters {
			switch x.Type {
			case "LOT_SIZE", "MARKET_LOT_SIZE":
				step, _ := ParseE8(x.Step)
				minimum, _ := ParseE8(x.Min)
				r.StepE8, r.MinQtyE8 = max(r.StepE8, step), max(r.MinQtyE8, minimum)
			case "MIN_NOTIONAL":
				n, _ := ParseE8(x.Notional)
				r.MinNotionalE6 = n / 100
			}
		}
		out[s.Symbol] = r
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// history

// sweepPolicy names the two frozen policies.
func sweepPolicy(name string) (SweepBookCfg, error) {
	switch name {
	case "base":
		return DefaultSweepBookCfg(), nil
	case "trend":
		return TrendSweepBookCfg(), nil
	}
	return SweepBookCfg{}, errors.New("--policy must be base or trend")
}

func sweepReplay(ctx context.Context, args []string, out io.Writer) error {
	fs := newFlagSet("radar sweep-replay")
	from := fs.String("from", "", "first signal time")
	to := fs.String("to", "", "end of the data")
	list := fs.String("symbols", strings.Join(SweepSymbols, ","), "comma separated contracts")
	split := fs.String("split", "", "optional time that separates the two reported halves")
	policy := fs.String("policy", "base", "base or trend")
	uncapped := fs.Bool("uncapped", false, "count every signal: no position limit and no minimum size")
	base := fs.String("base-url", PublicREST, "public REST endpoint")
	if err := fs.Parse(args); err != nil {
		return err
	}
	fromMS, err := ParseTimestamp(*from)
	if err != nil {
		return err
	}
	toMS, err := ParseTimestamp(*to)
	if err != nil {
		return err
	}
	toMS -= positiveMod(toMS, H1MS)
	if toMS <= fromMS || toMS > NowMS() {
		return errors.New("invalid replay window")
	}
	splitMS := int64(0)
	if *split != "" {
		if splitMS, err = ParseTimestamp(*split); err != nil {
			return err
		}
	}
	feed := newSweepFeed(*base)
	rules, err := feed.rules(ctx)
	if err != nil {
		return err
	}
	symbols := strings.Split(*list, ",")
	cfg, err := sweepPolicy(*policy)
	if err != nil {
		return err
	}
	if cfg.TrendBars > 0 && !slices.Contains(symbols, trendSymbol) {
		return errors.New("the trend policy needs " + trendSymbol + " in --symbols")
	}
	if *uncapped {
		cfg.StartMicro, cfg.MaxOpen, cfg.MaxLeverage = 1_000_000_000_000, len(symbols), 10_000
	}
	bars, rates := map[string][]Bar{}, map[string][]SweepFunding{}
	for _, symbol := range symbols {
		for start := fromMS - int64(max(30, cfg.TrendBars+1))*H1MS; start < toMS; {
			page, err := feed.klines(ctx, symbol, start, 1_500)
			if err != nil {
				return err
			}
			for _, b := range page {
				if b.OpenMS+H1MS <= toMS {
					bars[symbol] = append(bars[symbol], b)
				}
			}
			if len(page) < 1_500 {
				break
			}
			start = page[len(page)-1].OpenMS + H1MS
			sleepCtx(ctx, 350*time.Millisecond) // stay far below the shared request limit
		}
		for start := fromMS; start < toMS; {
			page, err := feed.funding(ctx, symbol, start)
			if err != nil {
				return err
			}
			rates[symbol] = append(rates[symbol], page...)
			if len(page) < 1_000 {
				break
			}
			start = page[len(page)-1].AtMS + 60_000
			sleepCtx(ctx, 350*time.Millisecond)
		}
		if *uncapped {
			r := rules[symbol]
			r.MinQtyE8, r.MinNotionalE6, r.StepE8 = 1, 1, 1
			rules[symbol] = r
		}
	}
	state, err := ReplaySweep(cfg, symbols, bars, rates, rules, fromMS, toMS)
	if err != nil {
		return err
	}
	side := func(want Side) func(SweepTrade) bool { return func(t SweepTrade) bool { return t.Side == want } }
	show := func(name string, s SweepStats) {
		fmt.Fprintf(out, "%-14s n=%-4d wins=%-4d sum=%+8.2fR mean=%+.3fR t=%+.2f\n", name, s.Trades, s.Wins, s.SumR, s.MeanR, s.TStat)
	}
	show("all", StatsOf(state.Trades, nil))
	show("long", StatsOf(state.Trades, side(Long)))
	show("short", StatsOf(state.Trades, side(Short)))
	if splitMS > 0 {
		show("before split", StatsOf(state.Trades, func(t SweepTrade) bool { return t.EntryMS < splitMS }))
		show("after split", StatsOf(state.Trades, func(t SweepTrade) bool { return t.EntryMS >= splitMS }))
	}
	months := map[string][]SweepTrade{}
	for _, t := range state.Trades {
		key := time.UnixMilli(t.EntryMS).UTC().Format("2006-01")
		months[key] = append(months[key], t)
	}
	for _, key := range sortedKeys(months) {
		show(key, StatsOf(months[key], nil))
	}
	fmt.Fprintf(out, "wallet %s -> %s USDT, max drawdown %s, signals %d, skipped %v, still open %d\n",
		usdt(cfg.StartMicro), usdt(state.WalletMicro), usdt(state.MaxDrawdownMicro), state.Signals, state.Skipped, len(state.Positions))
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func sleepCtx(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

// ReplaySweep runs the book over history. At each hour it sees only closed bars
// and the open of the next one, which is the earliest price it could trade.
func ReplaySweep(cfg SweepBookCfg, symbols []string, bars map[string][]Bar, rates map[string][]SweepFunding, rules map[string]SymbolRules, fromMS, toMS int64) (*SweepState, error) {
	state := NewSweepState(cfg, symbols, fromMS)
	next := map[string]int{}
	trend := 0
	for closed := fromMS - positiveMod(fromMS, cfg.FrameMS); closed+2*cfg.FrameMS <= toMS; closed += cfg.FrameMS {
		trend = 0 // never carried over a missing hour
		for _, pass := range []bool{true, false} {
			for _, symbol := range symbols {
				all := bars[symbol]
				i := next[symbol]
				for i < len(all) && all[i].OpenMS < closed {
					i++
				}
				next[symbol] = i
				if i >= len(all) || all[i].OpenMS != closed {
					continue
				}
				window := all[max(0, i-59) : i+1]
				if cfg.TrendBars > 0 && pass && symbol == trendSymbol {
					trend = SweepTrend(all[:i+1], cfg.TrendBars, cfg.FrameMS)
				}
				if pass {
					if state.position(symbol) >= 0 {
						if err := state.Manage(symbol, window, rates[symbol]); err != nil {
							return nil, err
						}
					}
					continue
				}
				if i+1 >= len(all) || all[i+1].OpenMS != closed+cfg.FrameMS || len(window) < 25 {
					continue
				}
				if err := state.Search(symbol, window, all[i+1].Open, closed+cfg.FrameMS, rules[symbol], trend); err != nil {
					return nil, err
				}
			}
		}
	}
	return state, nil
}

// ---------------------------------------------------------------------------
// forward

// SweepReport is what the console shows. It adds no information to the state.
type SweepReport struct {
	*SweepState
	UpdatedMS       int64            `json:"updated_ms"`
	LastError       string           `json:"last_error,omitempty"`
	Marks           map[string]int64 `json:"marks_e8"`
	UnrealizedMicro *int64           `json:"unrealized_micro_usdt"` // null when a mark is missing
	Stats           SweepStats       `json:"stats"`
}

type sweepRunner struct {
	feed  sweepFeed
	state *SweepState
	rules map[string]SymbolRules
	now   func() time.Time
	save  func(*SweepState) error
}

func sweepPaper(ctx context.Context, args []string, out io.Writer) error {
	fs := newFlagSet("radar sweep-paper")
	dir := fs.String("dir", "", "state directory")
	policy := fs.String("policy", "base", "base or trend; a book keeps the policy it started with")
	once := fs.Bool("once", false, "run one pass and exit")
	base := fs.String("base-url", PublicREST, "public REST endpoint")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" || fs.NArg() != 0 {
		return errors.New("radar sweep-paper requires --dir and no other arguments")
	}
	cfg, err := sweepPolicy(*policy)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(*dir, "state.json")
	lock, err := acquirePaperLock(path)
	if err != nil {
		return err
	}
	defer lock.Release()
	state, err := loadSweepState(path, cfg, SweepSymbols, NowMS())
	if err != nil {
		return err
	}
	r := &sweepRunner{feed: newSweepFeed(*base), state: state, now: time.Now, save: func(s *SweepState) error { return writeJSONAtomic(path, s) }}
	if err := r.save(state); err != nil {
		return err
	}
	for {
		passErr := r.pass(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(passErr, errSweepStore) {
			return passErr
		}
		if passErr != nil {
			fmt.Fprintf(out, "sweep-paper: %v\n", passErr)
		}
		if err := writeJSONAtomic(filepath.Join(*dir, "report.json"), r.report(ctx, passErr)); err != nil {
			return err
		}
		if *once {
			return passErr
		}
		sleepCtx(ctx, sweepPoll)
	}
}

var errSweepStore = errors.New("cannot save the paper book")

// loadSweepState refuses a book made with another policy: mixed results would
// prove nothing.
func loadSweepState(path string, cfg SweepBookCfg, symbols []string, nowMS int64) (*SweepState, error) {
	blob, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return NewSweepState(cfg, symbols, nowMS), nil
	}
	if err != nil {
		return nil, err
	}
	var s SweepState
	if err := json.Unmarshal(blob, &s); err != nil {
		return nil, fmt.Errorf("read the paper book: %w", err)
	}
	if s.Version != 1 || !reflect.DeepEqual(s.Cfg, cfg) || !slices.Equal(s.Symbols, symbols) || s.Scanned == nil || s.Skipped == nil {
		return nil, errors.New("the paper book was made with another policy; use a new directory")
	}
	wallet := cfg.StartMicro
	for _, t := range s.Trades {
		wallet = satAdd(wallet, t.PnLMicro)
	}
	if wallet != s.WalletMicro {
		return nil, errors.New("the paper book does not add up")
	}
	return &s, nil
}

// pass brings every symbol up to the newest closed hour. Positions come first;
// while one of them cannot be checked, nothing new is opened.
func (r *sweepRunner) pass(ctx context.Context) error {
	now := r.now()
	hour := now.UnixMilli() - positiveMod(now.UnixMilli(), H1MS)
	newest := hour - H1MS
	if now.Sub(time.UnixMilli(hour)) < sweepSettle {
		return nil
	}
	type data struct {
		closed []Bar
		price  int64
	}
	read := func(symbol string) (data, error) {
		bars, err := r.feed.klines(ctx, symbol, 0, sweepHistory)
		if err != nil {
			return data{}, err
		}
		n := len(bars)
		if n < 27 || bars[n-1].OpenMS != hour || bars[n-2].OpenMS != newest {
			return data{}, errors.New(symbol + ": the newest closed hour is not available yet")
		}
		return data{bars[:n-1], bars[n-1].Close}, nil
	}
	cache := map[string]data{}
	for _, p := range slices.Clone(r.state.Positions) {
		if p.NextBarMS > newest {
			continue
		}
		d, err := read(p.Symbol)
		if err != nil {
			return err
		}
		rates, err := r.feed.funding(ctx, p.Symbol, p.FundedToMS+1)
		if err != nil {
			return err
		}
		if err := r.state.Manage(p.Symbol, d.closed, rates); err != nil {
			return err
		}
		if err := r.save(r.state); err != nil {
			return fmt.Errorf("%w: %w", errSweepStore, err)
		}
		cache[p.Symbol] = d
	}
	var failed []error
	trend := 0
	if due := slices.ContainsFunc(r.state.Symbols, func(s string) bool { return r.state.Scanned[s] < newest }); due && r.state.Cfg.TrendBars > 0 && now.Sub(time.UnixMilli(hour)) <= sweepMaxLate {
		bars, err := r.feed.klines(ctx, trendSymbol, 0, r.state.Cfg.TrendBars+1)
		if err != nil {
			return err
		}
		if n := len(bars); n > 1 && bars[n-1].OpenMS == hour {
			trend = SweepTrend(bars[:n-1], r.state.Cfg.TrendBars, r.state.Cfg.FrameMS)
		}
		if trend == 0 {
			return errors.New("the trend of " + trendSymbol + " is not available yet")
		}
	}
	for _, symbol := range r.state.Symbols {
		if r.state.Scanned[symbol] >= newest {
			continue
		}
		if r.now().Sub(time.UnixMilli(hour)) > sweepMaxLate {
			// A late entry would use a price the signal never saw.
			r.state.Scanned[symbol] = newest
			r.state.Skipped["hour_missed"]++
			continue
		}
		d, ok := cache[symbol]
		var err error
		if !ok {
			d, err = read(symbol)
		}
		if err == nil && r.rules == nil {
			r.rules, err = r.feed.rules(ctx)
		}
		if err == nil {
			err = r.state.Search(symbol, d.closed, d.price, r.now().UnixMilli(), r.rules[symbol], trend)
		}
		if err != nil {
			failed = append(failed, err)
			continue
		}
		if err := r.save(r.state); err != nil {
			return fmt.Errorf("%w: %w", errSweepStore, err)
		}
	}
	if err := r.save(r.state); err != nil {
		return fmt.Errorf("%w: %w", errSweepStore, err)
	}
	return errors.Join(failed...)
}

func (r *sweepRunner) report(ctx context.Context, passErr error) SweepReport {
	rep := SweepReport{SweepState: r.state, UpdatedMS: r.now().UnixMilli(), Marks: map[string]int64{}, Stats: StatsOf(r.state.Trades, nil)}
	if passErr != nil {
		rep.LastError = "market data unavailable"
	}
	total := int64(0)
	for _, p := range r.state.Positions {
		mark, err := r.feed.mark(ctx, p.Symbol)
		if err != nil {
			return rep
		}
		rep.Marks[p.Symbol] = mark
		moved := satSub(mark, p.Entry)
		if p.Side == Short {
			moved = -moved
		}
		total = satAdd(total, satAdd(notionalMicro(moved, p.QtyE8), p.FundingMicro))
	}
	rep.UnrealizedMicro = &total
	return rep
}

func writeJSONAtomic(path string, v any) error {
	blob, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".sweep-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(blob); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
