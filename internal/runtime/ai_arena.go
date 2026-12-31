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
	maxLLMUSD := fs.Float64("max-llm-usd", 0.50, "explicit hard USD budget cap per AI arm (0 = wake cap only)")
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

	if *stepHours < 1 || *stepHours > 24 || *maxWakes < 0 || *maxLLMUSD < 0 || *wakeHours < 1 || *wakeHours > 8760 {
		return errors.New("invalid arena schedule")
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

	runDir, err := os.MkdirTemp(*outDir, "replay-")
	if err != nil {
		return err
	}
	memPath := filepath.Join(runDir, "memory.sqlite")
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
	cfg.MaxLLMBudgetUSDPerArm = *maxLLMUSD
	cfg.UseLLM = *useLLM
	cfg.UseMakerMode = *maker
	cfg.EnableDeepSeek = *enableDS
	cfg.EnableMuse = *enableMuse
	cfg.EnableCouncil = *enableCouncil
	cfg.DeepSeekCouncilEscalation = false

	ar := arena.New(cfg, mem, client)
	fmt.Fprintf(out, "Starting Tetik2 AI Arena (%s..%s, %d symbols, start=$100.00, use_llm=%v, maker=%v)\n",
		*startDate, *endDate, len(ds.Symbols), *useLLM, *maker)

	for i := 0; i < len(ds.Times); i += *stepHours {
		ts := ds.Times[i]
		view, highs, lows, fundDelta, ok := ds.BuildCausalView(ts, *stepHours)
		if !ok {
			return fmt.Errorf("incomplete historical view at %d", ts)
		}
		err := ar.Step(ctx, view, highs, lows, fundDelta, func(armID, trigger string, tr aitrader.TurnResult) {
			fmt.Fprintf(out, "  [WAKE] %s | %s | trigger=%s | calls=%d | list_cost=$%.5f | fallback=%v | cash=%.0f%%\n",
				time.UnixMilli(ts).UTC().Format("2006-01-02"), armID, trigger, len(tr.Calls), tr.TotalCostUSD, tr.Decision.UsedFallback, tr.Decision.CashPct)
		})
		if err != nil {
			return err
		}
	}

	sums := ar.Summaries()
	if ar.StepsCompleted == 0 {
		return errors.New("no usable replay steps")
	}
	hyps, err := mem.ListHypotheses(ctx, "", ar.LastAsOfMS, 30)
	if err != nil {
		return err
	}
	report := map[string]any{
		"mode":            "ai_arena_historical_event_driven",
		"real_llm_used":   *useLLM,
		"exchange_writes": 0,
		"window_start":    *startDate,
		"window_end":      *endDate,
		"symbols_loaded":  len(ds.Symbols),
		"steps_completed": ar.StepsCompleted,
		"config":          cfg,
		"budget":          arenaBudgetSummary(ar),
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
	maker := fs.Bool("maker", false, "reserved, maker fills unavailable for forward paper")
	wakeHours := fs.Int("wake-hours", 24, "scheduled AI review interval in hours")
	maxLLMUSD := fs.Float64("max-llm-usd", 0, "optional hard USD budget cap for the AI arm (0 = wake cap only)")
	once := fs.Bool("once", false, "run one read-only forward step and exit")
	interval := fs.Duration("interval", time.Minute, "polling interval when --once is false")
	fapiBase := fs.String("fapi-base", defaultBinanceFAPIBase, "public Binance Futures REST base URL")
	spotBase := fs.String("spot-base", defaultBinanceSpotBase, "public Binance Spot REST base URL")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if *maker || *wakeHours < 1 || *wakeHours > 336 || *maxLLMUSD < 0 || *interval < time.Second || *interval > time.Hour || *topK < 12 || *topK > 80 || fs.NArg() != 0 {
		return errors.New("invalid ai-paper flags (taker only, top-k 12..80, wake 1..336h, interval 1s..1h)")
	}
	if err := paperRunning(*dir); err != nil {
		return err
	}
	if os.Getenv("TETIK_PAPER_SUPERVISED") == "1" {
		supervised, cancel := context.WithCancel(ctx)
		defer cancel()
		ctx = supervised
		go func() { var b [1]byte; _, _ = os.Stdin.Read(b[:]); cancel() }()
	}
	if err := os.MkdirAll(*dir, 0700); err != nil {
		return err
	}
	lock, err := acquirePaperLock(*dir, "paper.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	if _, err = os.Stat(filepath.Join(*dir, "state.json")); !os.IsNotExist(err) {
		return errors.New("legacy JSON state requires separate review; use a fresh paper directory")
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

	mem, err := memory.Open(ctx, filepath.Join(*dir, "memory.sqlite"))
	if err != nil {
		return err
	}
	defer mem.Close()

	cfg := arena.DefaultConfig()
	cfg.EnableDeepSeek = *useLLM
	cfg.EnableMuse = false
	cfg.EnableCouncil = false
	cfg.DeepSeekCouncilEscalation = *useLLM
	cfg.UseLLM = *useLLM
	cfg.ScheduledWakeHours = *wakeHours
	cfg.StepHours = 1
	cfg.MaxLLMWakesPerArm = 1000
	cfg.MaxLLMBudgetUSDPerArm = *maxLLMUSD
	cfg.TopK = *topK
	ms, raw, err := mem.PaperState(ctx)
	if err != nil {
		return err
	}
	ar := arena.New(cfg, mem, client)
	reportPath := filepath.Join(*dir, "report.json")
	if ms != 0 {
		ar = &arena.Arena{}
		if err = json.Unmarshal(raw, ar); err != nil {
			return err
		}
		if err = ar.ValidateCheckpoint(cfg, ms); err != nil {
			return err
		}
	}
	if _, err = ar.ReviewRegimes(ctx, mem); err != nil {
		return err
	}
	if err = checkPaperReview(*dir, ar); err != nil {
		return err
	}
	if ms != 0 {
		if err = atomicJSON(reportPath, paperReport(ar)); err != nil {
			return err
		}
		if err = atomicJSON(filepath.Join(*dir, "dashboard_state.json"), paperDashboardState(ar)); err != nil {
			return err
		}
	} else if _, err = os.Stat(reportPath); !os.IsNotExist(err) {
		return errors.New("missing paper checkpoint")
	}
	feed := newMultiSymbolPublicFeed(*fapiBase, *spotBase)
	feed.strict = true
	for {
		if err := paperRunning(*dir); err != nil {
			return err
		}
		now := time.Now().UTC()
		next := now.Truncate(time.Hour)
		if ar.LastAsOfMS > next.UnixMilli() {
			return errors.New("clock behind checkpoint")
		}
		if ar.LastAsOfMS < next.UnixMilli() {
			feed.held = nil
			for _, arm := range ar.Arms {
				for sym := range arm.Positions {
					feed.held = append(feed.held, sym)
				}
			}
			fetchCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
			snap, fetchErr := feed.FetchSnapshot(fetchCtx, *topK, now)
			cancel()
			if fetchErr != nil {
				if *once {
					return fetchErr
				}
				fmt.Fprintf(out, "public feed unavailable: %v\n", fetchErr)
			} else {
				stepCtx, stop := context.WithTimeout(ctx, 15*time.Minute)
				err := applyPaper(stepCtx, *dir, ar, client, mem, snap, out)
				stop()
				if err != nil {
					return err
				}
			}
		} else if *once {
			return json.NewEncoder(out).Encode(paperReport(ar))
		}
		if *once {
			return nil
		}
		delay := min(*interval, time.Until(next.Add(time.Hour+5*time.Second)))
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(max(delay, time.Second)):
		}
	}
}

func paperRunning(dir string) error {
	if _, err := os.Lstat(filepath.Join(dir, "HALT")); !os.IsNotExist(err) {
		return errors.New("paper halt active or unreadable")
	}
	return nil
}

func paperReport(ar *arena.Arena) map[string]any {
	cash := make(map[string]arena.CashAudit, len(ar.Audit))
	for id, book := range ar.Audit {
		cash[id] = book.Cash
	}
	used := false
	for _, arm := range ar.Arms {
		used = used || arm.LLMCalls > 0
	}
	return map[string]any{
		"as_of_utc":       time.UnixMilli(ar.LastAsOfMS).UTC(),
		"cash_audit_v1":   cash,
		"exchange_writes": ar.ExchangeWrites,
		"real_llm_used":   used,
		"btc_regime":      ar.LastRegime,
		"steps_completed": ar.StepsCompleted,
		"budget":          arenaBudgetSummary(ar),
		"summaries":       ar.Summaries(),
	}
}

func arenaBudgetSummary(ar *arena.Arena) map[string]any {
	var totalList, totalCash, totalAllow float64
	var totalCalls, totalWakes int
	for _, arm := range ar.Arms {
		totalList += arm.LLMListUSD
		totalCash += arm.LLMCostUSD
		totalAllow += arm.LLMAllowanceUSD
		totalCalls += arm.LLMCalls
		totalWakes += arm.WakeEvents
	}
	return map[string]any{
		"max_llm_wakes_per_arm":      ar.Config.MaxLLMWakesPerArm,
		"max_llm_budget_usd_per_arm": ar.Config.MaxLLMBudgetUSDPerArm,
		"total_wakes":                totalWakes,
		"total_calls":                totalCalls,
		"total_list_cost_usd":        totalList,
		"total_cash_cost_usd":        totalCash,
		"total_allowance_usd":        totalAllow,
	}
}

func paperDashboardState(ar *arena.Arena) map[string]any {
	rep := paperReport(ar)
	rep["mode"] = "ai_paper_forward"
	rep["config"] = ar.Config
	rep["arms"] = ar.Arms
	rep["experts"] = ar.RegistrySnap
	return rep
}

func applyPaper(ctx context.Context, dir string, ar *arena.Arena, client *llm.Client, mem *memory.Store, snap moe.MultiSymbolSnapshot, out io.Writer) error {
	const hour = 3600000
	if snap.AsOfMS != time.Now().UTC().Truncate(time.Hour).UnixMilli() || len(snap.Assets) < 10 {
		return errors.New("stale or insufficient market")
	}
	start := snap.AsOfMS
	if ar.LastAsOfMS != 0 {
		start = ar.LastAsOfMS + hour
	}
	if start > snap.AsOfMS || snap.AsOfMS-start > 23*hour {
		return errors.New("out of order or excessive market gap")
	}
	for ts := start; ts <= snap.AsOfMS; ts += hour {
		if err := paperRunning(dir); err != nil {
			return err
		}
		v := experts.MarketView{AsOfMS: ts, EquityUSD: 100, Prices: map[string]float64{}, Betas: map[string]float64{}, Vols7d: map[string]float64{}, ADV30: map[string]float64{}, FundingLast: map[string]float64{}, FuturesFilters: snap.FuturesFilters}
		hi, lo, fund := map[string]float64{}, map[string]float64{}, map[string]float64{}
		for _, a := range snap.Assets {
			sym := a.Symbol
			n := len(a.Bars) - int((snap.AsOfMS-ts)/hour)
			f := snap.FuturesFilters[sym]
			if n < 725 || !(f.MinQty > 0 && f.MinNotionalUSD > 0 && f.StepSize > 0) || v.Prices[sym] != 0 {
				return fmt.Errorf("missing history, duplicate or invalid filter %s", sym)
			}
			a.Bars = a.Bars[:n]
			for i, b := range a.Bars[n-725:] {
				if b.OpenMS != ts-int64(725-i)*hour || !(b.Low > 0 && b.High >= max(b.Open, b.Close) && b.Low <= min(b.Open, b.Close) && b.HasTakerBuy) {
					return fmt.Errorf("invalid closed history %s", sym)
				}
				if i >= 5 {
					v.ADV30[sym] += b.QuoteVol / 30
				}
				if b.FundingRate != 0 {
					v.FundingLast[sym] = b.FundingRate
				}
			}
			b := a.Bars[n-1]
			v.Prices[sym], hi[sym], lo[sym], fund[sym] = b.Close, b.High, b.Low, b.FundingRate
			v.Betas[sym], v.Vols7d[sym] = a.TrailingBeta, a.TrailingVol7d
			if sym == "BTCUSDT" {
				v.BTCRegime = arena.ClassifyBTCRegime(a.Bars)
			}
			v.Assets = append(v.Assets, a)
		}
		if v.BTCRegime == "" {
			return errors.New("missing BTC")
		}
		err := mem.CommitPaper(ctx, ar.LastAsOfMS, ts, func(tx *memory.Store) (any, any, error) {
			ar.RestoreRuntime(tx, client)
			if err := ar.Advance(ctx, v, hi, lo, fund, ts < snap.AsOfMS, func() error {
				if err := paperRunning(dir); err != nil {
					return err
				}
				return atomicJSON(filepath.Join(dir, "review-v1.json"), paperReview{AsOfMS: ts})
			}); err != nil {
				return nil, nil, err
			}
			if err := paperRunning(dir); err != nil {
				return nil, nil, err
			}
			if time.Now().UTC().Truncate(time.Hour).UnixMilli() != snap.AsOfMS {
				return nil, nil, errors.New("market changed during decision")
			}
			if err := ar.ValidateCheckpoint(ar.Config, ts); err != nil {
				return nil, nil, err
			}
			if _, err := ar.ReviewRegimes(ctx, tx); err != nil {
				return nil, nil, err
			}
			report := paperReport(ar)
			report["book_audit"] = ar.Audit
			return ar, report, nil
		})
		if err != nil {
			ar.RestoreRuntime(nil, client)
			return err
		}
		ar.RestoreRuntime(nil, client)
	}
	rep := paperReport(ar)
	if err := atomicJSON(filepath.Join(dir, "report.json"), rep); err != nil {
		return err
	}
	if err := atomicJSON(filepath.Join(dir, "dashboard_state.json"), paperDashboardState(ar)); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(rep)
}

// The forward configuration has one AI arm. A review includes all of its
// DeepSeek and optional Muse calls. Its intent survives a SQLite rollback.
type paperReview struct {
	AsOfMS int64 `json:"as_of_ms"`
}

func checkPaperReview(dir string, ar *arena.Arena) error {
	path := filepath.Join(dir, "review-v1.json")
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var intent paperReview
	arm := ar.Arms[arena.ArmDeepSeekAI]
	if json.Unmarshal(raw, &intent) != nil || intent.AsOfMS <= 0 || arm == nil || intent.AsOfMS != arm.LastWakeMS || intent.AsOfMS > ar.LastAsOfMS {
		return errors.New("unresolved paper model review; reconcile provider usage before recovery")
	}
	return nil
}
