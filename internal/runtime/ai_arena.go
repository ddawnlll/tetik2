package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"tetik/internal/aitrader"
	"tetik/internal/arena"
	"tetik/internal/experts"
	"tetik/internal/llm"
	"tetik/internal/memory"
	"tetik/internal/moe"
)

// runAIArena executes an event-driven, strictly causal $100.00 USDT multi-architecture
// historical comparison over real Binance archives in var/research/, optionally
// calling REAL DeepSeek V4.1 Flash and Muse Ember 1.1 Max APIs via OPENCODE_GO_API_KEY.
func runAIArena(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ai-arena", flag.ContinueOnError)
	fs.SetOutput(out)
	dataDir := fs.String("data-dir", "var/research", "research binary archive directory")
	outDir := fs.String("dir", "var/ai-arena", "output directory for arena results, logs, and persistent SQLite memory")
	startDate := fs.String("start", "2026-09-01", "inclusive UTC start date (YYYY-MM-DD)")
	endDate := fs.String("end", "2026-11-30", "inclusive UTC end date (YYYY-MM-DD)")
	maxSymbols := fs.Int("max-symbols", 60, "top liquid crypto symbols loaded from archive")
	stepHours := fs.Int("step-hours", 24, "rebalance simulation step in hours")
	wakeHours := fs.Int("wake-hours", 168, "scheduled LLM wake interval in hours")
	maxWakes := fs.Int("max-wakes", 12, "hard cap on real LLM wakes per AI arm")
	useLLM := fs.Bool("use-llm", false, "enable REAL DeepSeek & Muse API calls (requires OPENCODE_GO_API_KEY)")
	maker := fs.Bool("maker", false, "use VIP0 passive maker fee (+2bp) instead of ADV-tiered taker (7-25bp)")
	enableDS := fs.Bool("deepseek", true, "include DeepSeek V4.1 Flash arm")
	enableMuse := fs.Bool("muse", true, "include Muse Ember 1.1 Max arm")
	enableCouncil := fs.Bool("council", true, "include Hierarchical DeepSeek+Muse Council arm")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}

	sTime, err := time.Parse("2006-01-02", *startDate)
	if err != nil {
		return fmt.Errorf("invalid --start: %w", err)
	}
	eTime, err := time.Parse("2006-01-02", *endDate)
	if err != nil {
		return fmt.Errorf("invalid --end: %w", err)
	}
	if !eTime.After(sTime) {
		return errors.New("--end must be after --start")
	}
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		return err
	}

	var client *llm.Client
	if *useLLM {
		if os.Getenv("OPENCODE_GO_API_KEY") == "" {
			return errors.New("--use-llm requires OPENCODE_GO_API_KEY in environment")
		}
		client, err = llm.New("https://opencode.ai/inference/go/openai/v1", "OPENCODE_GO_API_KEY", 95*time.Second, 2)
		if err != nil {
			return err
		}
	}

	memPath := filepath.Join(*outDir, "memory.sqlite")
	_ = os.Remove(memPath) // fresh causal replay memory per arena run
	mem, err := memory.Open(ctx, memPath)
	if err != nil {
		return err
	}
	defer mem.Close()

	ds, err := arena.LoadResearchDataset(*dataDir, *maxSymbols, sTime.UnixMilli(), eTime.Add(23*time.Hour).UnixMilli())
	if err != nil {
		return fmt.Errorf("load research dataset: %w", err)
	}

	cfg := arena.DefaultConfig()
	cfg.StepHours = *stepHours
	cfg.ScheduledWakeHours = *wakeHours
	cfg.MaxLLMWakesPerArm = *maxWakes
	cfg.UseLLM = *useLLM
	cfg.UseMakerMode = *maker
	cfg.EnableDeepSeek = *enableDS
	cfg.EnableMuse = *enableMuse
	cfg.EnableCouncil = *enableCouncil

	ar := arena.New(cfg, mem, client)
	fmt.Fprintf(out, "Starting Tetik2 AI Arena (%s..%s, %d symbols, start=$100.00, use_llm=%v, maker=%v)\n",
		*startDate, *endDate, len(ds.Symbols), *useLLM, *maker)

	for i := 0; i < len(ds.Times); i += *stepHours {
		ts := ds.Times[i]
		view, highs, lows, fundDelta, ok := ds.BuildCausalView(ts, *stepHours)
		if !ok {
			continue
		}
		err := ar.Step(ctx, view, highs, lows, fundDelta, func(armID, trigger string, tr aitrader.TurnResult) {
			fmt.Fprintf(out, "  [WAKE] %s | %s | trigger=%s | calls=%d | cost=$%.5f | fallback=%v | cash=%.0f%%\n",
				time.UnixMilli(ts).UTC().Format("2006-01-02"), armID, trigger, len(tr.Calls), tr.TotalCostUSD, tr.Decision.UsedFallback, tr.Decision.CashPct)
		})
		if err != nil {
			return err
		}
	}

	sums := ar.Summaries()
	hyps, _ := mem.ListHypotheses(ctx, "", time.Now().Add(3650*24*time.Hour).UnixMilli(), 30)
	report := map[string]any{
		"mode":            "ai_arena_historical_event_driven",
		"real_llm_used":   *useLLM,
		"exchange_writes": 0,
		"window_start":    *startDate,
		"window_end":      *endDate,
		"symbols_loaded":  len(ds.Symbols),
		"steps_completed": ar.StepsCompleted,
		"config":          cfg,
		"summaries":       sums,
		"arms":            ar.Arms,
		"experts":         ar.Registry().Snapshot(),
		"hypotheses":      hyps,
	}
	if err := atomicJSON(filepath.Join(*outDir, "arena_report.json"), report); err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(map[string]any{
		"real_llm_used":   *useLLM,
		"exchange_writes": 0,
		"steps_completed": ar.StepsCompleted,
		"summaries":       sums,
		"hypotheses":      len(hyps),
	})
}

// runAIPaper executes the real-time read-only public Binance $100.00 USDT forward
// paper arena across algo_optslow_baseline, dynamic_math_moe, DeepSeek, Muse, and Council.
func runAIPaper(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ai-paper", flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("dir", "var/ai-paper", "persistent state directory for forward AI paper arena")
	topK := fs.Int("top-k", 40, "number of top liquid crypto perps to scan")
	useLLM := fs.Bool("use-llm", false, "enable REAL DeepSeek & Muse API calls (requires OPENCODE_GO_API_KEY)")
	maker := fs.Bool("maker", false, "simulate VIP0 passive maker fee (+2bp)")
	wakeHours := fs.Int("wake-hours", 24, "scheduled AI review interval in hours")
	once := fs.Bool("once", false, "run one read-only forward step and exit")
	interval := fs.Duration("interval", time.Hour, "polling interval when --once is false")
	fapiBase := fs.String("fapi-base", defaultBinanceFAPIBase, "public Binance Futures REST base URL")
	spotBase := fs.String("spot-base", defaultBinanceSpotBase, "public Binance Spot REST base URL")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		return err
	}

	var client *llm.Client
	var err error
	if *useLLM {
		if os.Getenv("OPENCODE_GO_API_KEY") == "" {
			return errors.New("--use-llm requires OPENCODE_GO_API_KEY in environment")
		}
		client, err = llm.New("https://opencode.ai/inference/go/openai/v1", "OPENCODE_GO_API_KEY", 95*time.Second, 2)
		if err != nil {
			return err
		}
	}

	mem, err := memory.Open(ctx, filepath.Join(*dir, "memory.sqlite"))
	if err != nil {
		return err
	}
	defer mem.Close()

	statePath := filepath.Join(*dir, "state.json")
	var ar *arena.Arena
	if raw, err := os.ReadFile(statePath); err == nil {
		var loaded arena.Arena
		if err := json.Unmarshal(raw, &loaded); err != nil {
			return fmt.Errorf("corrupt ai-paper state: %w", err)
		}
		if loaded.ExchangeWrites != 0 {
			return errors.New("refusing state with non-zero exchange_writes")
		}
		loaded.RestoreRuntime(mem, client)
		ar = &loaded
	} else {
		cfg := arena.DefaultConfig()
		cfg.UseLLM = *useLLM
		cfg.UseMakerMode = *maker
		cfg.ScheduledWakeHours = *wakeHours
		cfg.StepHours = 1
		cfg.MaxLLMWakesPerArm = 1000
		ar = arena.New(cfg, mem, client)
	}

	feed := newMultiSymbolPublicFeed(*fapiBase, *spotBase)
	runOne := func() error {
		now := time.Now().UTC()
		snap, err := feed.FetchSnapshot(ctx, *topK, now)
		if err != nil {
			return err
		}
		if ar.LastAsOfMS > 0 && snap.AsOfMS == ar.LastAsOfMS {
			return nil
		}
		prices, highs, lows, betas, vols, adv, fundLast, fundDelta := map[string]float64{}, map[string]float64{}, map[string]float64{}, map[string]float64{}, map[string]float64{}, map[string]float64{}, map[string]float64{}, map[string]float64{}
		var btcBars []moe.HourlyFlowBar
		for _, a := range snap.Assets {
			if len(a.Bars) < 725 {
				continue
			}
			last := a.Bars[len(a.Bars)-1]
			prices[a.Symbol] = last.Close
			highs[a.Symbol] = max(last.High, last.Close)
			lows[a.Symbol] = last.Low
			if lows[a.Symbol] <= 0 {
				lows[a.Symbol] = last.Close
			}
			betas[a.Symbol] = a.TrailingBeta
			vols[a.Symbol] = a.TrailingVol7d
			var sqv float64
			for i := len(a.Bars) - 720; i < len(a.Bars); i++ {
				sqv += a.Bars[i].QuoteVol
			}
			adv[a.Symbol] = sqv / 30.0
			fundLast[a.Symbol] = last.FundingRate
			if ar.LastAsOfMS > 0 {
				for i := len(a.Bars) - 1; i >= 0; i-- {
					if a.Bars[i].OpenMS <= ar.LastAsOfMS {
						break
					}
					fundDelta[a.Symbol] += a.Bars[i].FundingRate
				}
			}
			if a.Symbol == "BTCUSDT" {
				btcBars = a.Bars
			}
		}
		reg := "range_chop"
		if len(btcBars) >= 720 {
			reg = classifyPaperBTCRegime(btcBars)
		}
		view := experts.MarketView{
			AsOfMS: snap.AsOfMS, BTCRegime: reg, EquityUSD: 100.0,
			Assets: snap.Assets, Prices: prices, Betas: betas, Vols7d: vols, ADV30: adv, FundingLast: fundLast, FuturesFilters: snap.FuturesFilters,
		}
		if err := ar.Step(ctx, view, highs, lows, fundDelta, nil); err != nil {
			return err
		}
		if err := atomicJSON(statePath, ar); err != nil {
			return err
		}
		rep := map[string]any{
			"as_of_utc":       time.UnixMilli(snap.AsOfMS).UTC().Format(time.RFC3339),
			"exchange_writes": 0,
			"real_llm_used":   *useLLM,
			"btc_regime":      reg,
			"steps_completed": ar.StepsCompleted,
			"summaries":       ar.Summaries(),
		}
		if err := atomicJSON(filepath.Join(*dir, "report.json"), rep); err != nil {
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
	tkr := time.NewTicker(*interval)
	defer tkr.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tkr.C:
			if err := runOne(); err != nil {
				fmt.Fprintf(out, "{\"warning\":%q}\n", err.Error())
			}
		}
	}
}

func classifyPaperBTCRegime(bars []moe.HourlyFlowBar) string {
	n := len(bars)
	if n < 720 {
		return "range_chop"
	}
	cNow := bars[n-1].Close
	var sNow, sPrev float64
	for i := n - 200; i < n; i++ {
		sNow += bars[i].Close
	}
	sNow /= 200
	for i := n - 272; i < n-72; i++ {
		sPrev += bars[i].Close
	}
	sPrev /= 200
	if cNow > sNow*1.02 && sNow > sPrev {
		return "bull_trend"
	}
	if cNow < sNow*0.98 && sNow < sPrev {
		return "bear_trend"
	}
	return "range_chop"
}
