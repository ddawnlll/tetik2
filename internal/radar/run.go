package radar

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultDataset = "var/dataset/market.sqlite"
	defaultStore   = "var/radar/radar.sqlite"
)

// Run dispatches one radar command family.
//
// family is "radar", "paper", "opportunity" or "radar-exec". args are the
// remaining command-line arguments after the family. The function writes
// human-readable output to out and never exits the process.
func Run(ctx context.Context, family string, args []string, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	switch strings.ToLower(strings.TrimSpace(family)) {
	case "radar":
		return runRadar(ctx, args, out)
	case "paper":
		return runPaperFamily(ctx, args, out, "paper")
	case "opportunity":
		return runPaperFamily(ctx, args, out, "opportunity")
	case "radar-exec", "exec":
		return runRadarExec(ctx, args, out)
	case "help", "":
		writeUsage(out)
		return nil
	default:
		writeUsage(out)
		return fmt.Errorf("unknown radar family %q", family)
	}
}

func writeUsage(out io.Writer) {
	fmt.Fprintln(out, `radar families:
  radar       scan | replay | baseline | report
  paper       simulate | report | list
  opportunity simulate | report | list   (alias of paper)
  radar-exec  dry-run intent bridge (--execute is refused)

Radar is shadow-only. It reads public/historical data and writes candidates,
plans, paper trades and dry-run intents. It never signs an exchange request.`)
}

func splitSubcommand(args []string) (string, []string) {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return strings.ToLower(args[0]), args[1:]
	}
	return "", args
}

// ---------------------------------------------------------------------------
// radar family

func runRadar(ctx context.Context, args []string, out io.Writer) error {
	command, rest := splitSubcommand(args)
	switch command {
	case "help", "h":
		writeRadarUsage(out)
		return nil
	case "scan":
		return radarScan(ctx, rest, out)
	case "replay":
		return radarReplay(ctx, rest, out)
	case "baseline":
		return radarBaseline(ctx, rest, out)
	case "live":
		return radarLive(ctx, rest, out)
	case "sweep-replay":
		return sweepReplay(ctx, rest, out)
	case "sweep-paper":
		return sweepPaper(ctx, rest, out)
	case "report":
		return radarReport(ctx, rest, out)
	case "paper":
		return runPaperFamily(ctx, rest, out, "paper")
	case "opportunity":
		return runPaperFamily(ctx, rest, out, "opportunity")
	case "":
		writeRadarUsage(out)
		return errors.New("radar requires a subcommand")
	default:
		writeRadarUsage(out)
		return fmt.Errorf("unknown radar subcommand %q", command)
	}
}

func writeRadarUsage(out io.Writer) {
	fmt.Fprintln(out, `usage:
  radar scan     --at <utc> [--symbols N] [--top N] [--dataset PATH] [--store PATH] [--report PATH] [--json]
  radar replay   [--from <utc>] [--to <utc>] [--symbols N] [--step-hours N] [--dataset PATH] [--breakeven-r PPM] [--unfunded-shorts] [--json]
  radar baseline [--from <utc>] [--to <utc>] [--symbols N] [--dataset PATH] [--json]
  radar live     [--once] [--loop-secs N] [--top N] [--include-btc] [--news-inbox PATH] [--paper] [--paper-db PATH] [--json]
  radar sweep-replay --from <utc> --to <utc> [--symbols A,B] [--uncapped]
  radar sweep-paper  --dir PATH [--once]   (Strategy B forward paper book)
  radar report   [--store PATH] [--json]
  radar paper    [simulate|report|list] ...   (same as the paper family)
  radar opportunity [simulate|report|list] ... (alias of paper)`)
}

func radarScan(ctx context.Context, args []string, out io.Writer) error {
	fs := newFlagSet("radar scan")
	at := fs.String("at", "", "UTC decision time")
	symbolsLimit := fs.Int("symbols", 150, "maximum symbols")
	top := fs.Int("top", 25, "candidates to print")
	datasetPath := fs.String("dataset", defaultDataset, "dataset path")
	storePath := fs.String("store", defaultStore, "radar store path")
	reportPath := fs.String("report", "var/radar/scan-latest.json", "report path, empty to skip")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *at == "" {
		return errors.New("radar scan requires --at <YYYY-MM-DD or RFC3339>")
	}
	atMS, err := ParseTimestamp(*at)
	if err != nil {
		return err
	}
	cfg := DefaultScanCfg()
	cfg.MaxSymbols = *symbolsLimit
	dataset, err := OpenDataset(*datasetPath)
	if err != nil {
		return err
	}
	defer dataset.Close()
	symbols, err := dataset.SymbolsWithData(ctx, satSub(atMS, cfg.WarmupMS), atMS)
	if err != nil {
		return err
	}
	found, err := ScanAt(ctx, dataset, atMS, symbols, cfg)
	if err != nil {
		return err
	}
	store, err := OpenStore(*storePath)
	if err != nil {
		return err
	}
	defer store.Close()
	if _, err := store.Expire(ctx, atMS); err != nil {
		return err
	}
	if _, err := store.RecordScan(ctx, atMS, found, WatchTTLMS, ReadyTTLMS); err != nil {
		return err
	}
	shown := found
	if *top >= 0 && len(shown) > *top {
		shown = shown[:*top]
	}
	ready := 0
	for _, candidate := range found {
		if candidate.State == StateReady {
			ready++
		}
	}
	payload := map[string]any{
		"at_ms":      atMS,
		"symbols":    len(symbols),
		"candidates": len(found),
		"ready":      ready,
		"top":        shown,
	}
	if *reportPath != "" {
		if err := writeJSONFile(*reportPath, payload); err != nil {
			return err
		}
	}
	if *asJSON {
		return printJSON(out, payload)
	}
	fmt.Fprintf(out, "scan at %s symbols=%d candidates=%d ready=%d\n", *at, len(symbols), len(found), ready)
	for _, candidate := range shown {
		fmt.Fprintf(out, "  %-14s %-5s %-12s %-12s total=%d p=%d d=%d e=%d x=%d trap=%d\n",
			candidate.Symbol, candidate.Side, candidate.Kind, candidate.Phase, candidate.Total,
			candidate.Axes.Probability, candidate.Axes.Direction, candidate.Axes.Entry,
			candidate.Axes.Executability, candidate.Axes.Trap)
	}
	return nil
}

func radarReplay(ctx context.Context, args []string, out io.Writer) error {
	fs := newFlagSet("radar replay")
	fromText := fs.String("from", "", "window start")
	toText := fs.String("to", "", "window end")
	symbolsLimit := fs.Int("symbols", 150, "maximum symbols")
	stepHours := fs.Int64("step-hours", 1, "hours between decisions")
	datasetPath := fs.String("dataset", defaultDataset, "dataset path")
	breakevenR := fs.Int64("breakeven-r", 0, "breakeven stop after this many ppm of R, zero disables")
	unfundedShorts := fs.Bool("unfunded-shorts", false, "research only: allow unfunded short breakdowns")
	reportPath := fs.String("report", "", "report path, empty for an automatic name")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dataset, err := OpenDataset(*datasetPath)
	if err != nil {
		return err
	}
	defer dataset.Close()
	fromMS, toMS, err := resolveWindow(ctx, dataset, *fromText, *toText)
	if err != nil {
		return err
	}
	cfg := DefaultScanCfg()
	cfg.MaxSymbols = *symbolsLimit
	cfg.StepHours = *stepHours
	bookCfg := DefaultBookCfg()
	bookCfg.BreakevenAfterRPPM = *breakevenR
	planCfg := DefaultPlanCfg()
	planCfg.AllowUnfundedShorts = *unfundedShorts

	report, err := RunReplay(ctx, dataset, fromMS, toMS, cfg, bookCfg, planCfg)
	if err != nil {
		return err
	}
	baseline, err := RunBaseline(ctx, dataset, fromMS, toMS, cfg, 1_400)
	if err != nil {
		return err
	}
	summary := map[string]any{"replay": report, "baseline": baseline}
	path := *reportPath
	if path == "" {
		path = fmt.Sprintf("var/radar/replay-%d-%d.json", fromMS, toMS)
	}
	if path != "" {
		if err := writeJSONFile(path, summary); err != nil {
			return err
		}
	}
	if *asJSON {
		return printJSON(out, summary)
	}
	metrics := report.Book.Metrics
	fmt.Fprintf(out, "replay %s..%s symbols=%d scanned=%d candidates=%d ready=%d alerts=%d\n",
		formatTime(fromMS), formatTime(toMS), report.Symbols, report.Scanned, report.Candidates,
		report.Ready, report.Alerts)
	fmt.Fprintf(out, "book   trades=%d wins=%d losses=%d win=%s%% netR=%sR expectancy=%sR pf=%s maxDD=%s%% final=%s USDT skips=%d\n",
		metrics.Trades, metrics.Wins, metrics.Losses, pct(metrics.WinRatePPM), rMultiple(metrics.NetRPPM),
		rMultiple(metrics.ExpectancyR), ratio(metrics.ProfitFactor), pct(metrics.MaxDrawdown),
		usdt(metrics.FinalEquity), report.Book.Skips.Total())
	fmt.Fprintf(out, "report %s\n", path)
	return nil
}

func radarBaseline(ctx context.Context, args []string, out io.Writer) error {
	fs := newFlagSet("radar baseline")
	fromText := fs.String("from", "", "window start")
	toText := fs.String("to", "", "window end")
	symbolsLimit := fs.Int("symbols", 150, "maximum symbols")
	datasetPath := fs.String("dataset", defaultDataset, "dataset path")
	reportPath := fs.String("report", "var/radar/baseline-latest.json", "report path, empty to skip")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dataset, err := OpenDataset(*datasetPath)
	if err != nil {
		return err
	}
	defer dataset.Close()
	fromMS, toMS, err := resolveWindow(ctx, dataset, *fromText, *toText)
	if err != nil {
		return err
	}
	cfg := DefaultScanCfg()
	cfg.MaxSymbols = *symbolsLimit
	report, err := RunBaseline(ctx, dataset, fromMS, toMS, cfg, 1_400)
	if err != nil {
		return err
	}
	if *reportPath != "" {
		if err := writeJSONFile(*reportPath, report); err != nil {
			return err
		}
	}
	if *asJSON {
		return printJSON(out, report)
	}
	fmt.Fprintf(out, "baseline %s..%s symbols=%d samples=%d signals=%d base_hit=%s%% signal_hit=%s%% base_mean=%dbps signal_mean=%dbps edge=%dbps\n",
		formatTime(fromMS), formatTime(toMS), report.Symbols, report.Samples, report.Signals,
		pct(report.BaseHitPPM), pct(report.SignalHitPPM), report.BaseMeanNetPPM/100,
		report.SignalMeanNetPPM/100, report.EdgeMeanPPM/100)
	return nil
}

func radarLive(ctx context.Context, args []string, out io.Writer) error {
	fs := newFlagSet("radar live")
	once := fs.Bool("once", false, "run one scan and exit")
	loopSecs := fs.Int("loop-secs", 900, "seconds between scans")
	top := fs.Int("top", 100, "symbols that receive a kline request")
	includeBTC := fs.Bool("include-btc", false, "score BTCUSDT as a candidate")
	newsInbox := fs.String("news-inbox", "", "X ingest NDJSON file or directory")
	fs.Bool("desk", false, "unsupported: the model desk is not implemented")
	paperEnabled := fs.Bool("paper", false, "run the persistent shadow paper book")
	paperDB := fs.String("paper-db", "var/radar/paper.sqlite", "live paper database path")
	paperEquity := fs.Int64("paper-equity", 1_000, "paper starting equity in USDT")
	paperRiskPPM := fs.Int64("paper-risk-ppm", 2_500, "paper risk per trade in ppm of equity")
	paperMaxConcurrent := fs.Int("paper-max-concurrent", 2, "paper positions plus pending orders")
	paperMaxSameSide := fs.Int("paper-max-same-side", 1, "paper position and order limit per side")
	baseURL := fs.String("base-url", PublicREST, "public USD-M REST base")
	storePath := fs.String("store", defaultStore, "radar store path")
	reportPath := fs.String("report", "var/radar/live-latest.json", "latest report path, empty to skip")
	logPath := fs.String("log", "var/radar/live.jsonl", "JSONL scan log, empty to skip")
	archivePath := fs.String("archive", "var/archive/market.sqlite", "optional live context archive")
	klineLimit := fs.Int("kline-limit", 1000, "five-minute candles per symbol")
	timeoutMS := fs.Int64("timeout", 10000, "request timeout in milliseconds")
	maxStaleMS := fs.Int64("max-stale", 10*60*1000, "maximum newest-bar age in milliseconds")
	minQuote := fs.Int64("min-quote", 500_000_000_000_000, "minimum 24h quote volume in e8 USDT")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var unsupported []string
	fs.Visit(func(value *flag.Flag) {
		switch value.Name {
		case "desk":
			unsupported = append(unsupported, "--"+value.Name)
		}
	})
	if len(unsupported) > 0 {
		return fmt.Errorf("radar live does not implement %s; the model desk is not silently disabled",
			strings.Join(unsupported, ", "))
	}
	if *loopSecs < 60 {
		*loopSecs = 60
	}
	cfg := LiveCfg{
		BaseURL:           *baseURL,
		MinQuoteVolume24h: *minQuote,
		Top:               *top,
		KlineLimit:        *klineLimit,
		TimeoutMS:         *timeoutMS,
		MaxStaleMS:        *maxStaleMS,
		IncludeBTC:        *includeBTC,
		NewsInbox:         *newsInbox,
	}
	store, err := OpenStore(*storePath)
	if err != nil {
		return err
	}
	defer store.Close()
	var book *LivePaper
	if *paperEnabled {
		paperCfg := DefaultLivePaperCfg()
		paperCfg.StartEquityMicroUSDT = satMul(*paperEquity, 1_000_000)
		paperCfg.RiskPPM = *paperRiskPPM
		paperCfg.MaxConcurrent = *paperMaxConcurrent
		paperCfg.MaxSameSide = *paperMaxSameSide
		book, err = OpenLivePaper(*paperDB, paperCfg)
		if err != nil {
			return err
		}
		defer book.Close()
	}
	barSource := PublicBarSource(*baseURL, *timeoutMS)
	rescuePaper := func(cause error) error {
		if book == nil {
			return cause
		}
		// An incomplete scan may not open new simulated positions, but
		// existing positions still need stops, targets and time exits.
		if _, err := book.Step(ctx, &LiveReport{}, NowMS(), barSource); err != nil {
			return errors.Join(cause, fmt.Errorf("manage existing paper positions: %w", err))
		}
		return cause
	}

	runOnce := func() error {
		report, err := ScanLive(ctx, cfg, DefaultPlanCfg(), NowMS(), *archivePath)
		if err != nil {
			return rescuePaper(err)
		}
		if _, err := store.Expire(ctx, report.AtMS); err != nil {
			return rescuePaper(err)
		}
		candidates := make([]Candidate, 0, len(report.Candidates))
		for _, value := range report.Candidates {
			candidates = append(candidates, value.Candidate)
		}
		if _, err := store.RecordScan(ctx, report.AtMS, candidates, WatchTTLMS, ReadyTTLMS); err != nil {
			return rescuePaper(err)
		}
		for _, value := range report.Candidates {
			if value.Plan != nil {
				if err := store.InsertPlan(ctx, *value.Plan); err != nil {
					return rescuePaper(err)
				}
			}
		}
		var paperReport *LivePaperReport
		if book != nil {
			now := NowMS()
			if paperReport, err = book.Step(ctx, report, now, barSource); err != nil {
				return fmt.Errorf("paper book: %w", err)
			}
		}
		payload := map[string]any{
			"at_ms":          report.AtMS,
			"tickers":        report.Tickers,
			"scanned":        report.Scanned,
			"stale_symbols":  report.StaleSymbols,
			"failed_symbols": report.FailedSymbols,
			"candidates":     report.Candidates,
			"decisions":      []any{},
			"paper":          paperReport,
		}
		if *reportPath != "" {
			if err := writeJSONFile(*reportPath, payload); err != nil {
				return err
			}
		}
		if *logPath != "" {
			if err := appendJSONL(*logPath, payload); err != nil {
				return err
			}
		}
		if *asJSON {
			return printJSON(out, payload)
		}
		ready := 0
		for _, value := range report.Candidates {
			if value.Candidate.State == StateReady {
				ready++
			}
		}
		fmt.Fprintf(out, "live   at=%s tickers=%d scanned=%d candidates=%d ready=%d stale=%d failed=%d\n",
			formatTime(report.AtMS), report.Tickers, report.Scanned, len(report.Candidates), ready,
			report.StaleSymbols, report.FailedSymbols)
		for index, value := range report.Candidates {
			if index >= 25 {
				break
			}
			planText := ""
			if value.Plan != nil {
				planText = fmt.Sprintf(" %s netR=%sR entry=%s stop=%s target=%s",
					value.Plan.Strategy, rMultiple(value.Plan.NetRPPM), e8(value.Plan.Entry),
					e8(value.Plan.Stop), e8(value.Plan.Target))
			}
			fmt.Fprintf(out, "  %-14s %-5s %-12s %-12s total=%d%s\n",
				value.Candidate.Symbol, value.Candidate.Side, value.Candidate.Kind,
				value.Candidate.Phase, value.Candidate.Total, planText)
		}
		if paperReport != nil {
			fmt.Fprintf(out, "paper  equity=%s USDT day=%s USDT open=%d pending=%d opened=%d closed=%d stale=%t halt=%t\n",
				usdt(paperReport.EquityMicroUSDT), usdt(paperReport.DayPnLMicroUSDT),
				paperReport.OpenPositions, paperReport.PendingOrders, paperReport.Opened,
				paperReport.Closed, paperReport.Stale, paperReport.Halted)
		}
		return nil
	}

	if *once {
		return runOnce()
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := runOnce(); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if *asJSON {
				if writeErr := printJSON(out, map[string]string{"error": err.Error()}); writeErr != nil {
					return errors.Join(err, writeErr)
				}
			} else {
				fmt.Fprintf(out, "live scan failed: %v\n", err)
			}
		}
		timer := time.NewTimer(time.Duration(*loopSecs) * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func radarReport(ctx context.Context, args []string, out io.Writer) error {
	return reportStoreCommand(ctx, "radar report", args, out)
}

func reportStoreCommand(ctx context.Context, name string, args []string, out io.Writer) error {
	fs := newFlagSet(name)
	storePath := fs.String("store", defaultStore, "radar store path")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	store, err := OpenStore(*storePath)
	if err != nil {
		return err
	}
	defer store.Close()
	tables := map[string]int64{}
	for _, table := range []string{"candidates", "events", "plans", "decisions", "paper_trades"} {
		value, err := store.TableCount(ctx, table)
		if err != nil {
			return err
		}
		tables[table] = value
	}
	counts := map[string]any{}
	for _, column := range []string{"state", "kind", "phase"} {
		rows, err := store.Counts(ctx, column)
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			counts[column] = rows
		}
	}
	active, err := ListOpportunities(ctx, store)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"store":  store.Path(),
		"tables": tables,
		"counts": counts,
		"active": active,
	}
	if *asJSON {
		return printJSON(out, payload)
	}
	fmt.Fprintf(out, "store %s\n", store.Path())
	for _, table := range []string{"candidates", "events", "plans", "decisions", "paper_trades"} {
		fmt.Fprintf(out, "  %-14s %d\n", table, tables[table])
	}
	for _, column := range []string{"state", "kind", "phase"} {
		rows, _ := store.Counts(ctx, column)
		if len(rows) == 0 {
			continue
		}
		fmt.Fprintf(out, "  by %s:\n", column)
		for _, row := range rows {
			fmt.Fprintf(out, "    %-14s %d\n", row.Key, row.Count)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// paper and opportunity families

func runPaperFamily(ctx context.Context, args []string, out io.Writer, label string) error {
	command, rest := splitSubcommand(args)
	switch command {
	case "help", "h":
		writePaperUsage(out, label)
		return nil
	case "", "simulate", "run", "paper":
		return paperSimulate(ctx, rest, out, label)
	case "report":
		return reportStoreCommand(ctx, label+" report", rest, out)
	case "list":
		return paperList(ctx, rest, out)
	default:
		writePaperUsage(out, label)
		return fmt.Errorf("unknown %s subcommand %q", label, command)
	}
}

func writePaperUsage(out io.Writer, label string) {
	fmt.Fprintf(out, `usage:
  %s [simulate] [--from <utc>] [--to <utc>] [--symbols N] [--step-hours N] [--dataset PATH] [--store PATH] [--report PATH] [--json]
  %s report   [--store PATH] [--json]
  %s list     [--store PATH] [--json]

The paper book is a shadow simulator. It never signs or sends an order.
`, label, label, label)
}

func paperSimulate(ctx context.Context, args []string, out io.Writer, label string) error {
	fs := newFlagSet(label + " simulate")
	fromText := fs.String("from", "", "window start")
	toText := fs.String("to", "", "window end")
	symbolsLimit := fs.Int("symbols", 150, "maximum symbols")
	stepHours := fs.Int64("step-hours", 1, "hours between decisions")
	datasetPath := fs.String("dataset", defaultDataset, "dataset path")
	storePath := fs.String("store", defaultStore, "radar store path")
	reportPath := fs.String("report", "", "report path, empty for the default")
	top := fs.Int("top", 25, "top opportunities to include")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dataset, err := OpenDataset(*datasetPath)
	if err != nil {
		return err
	}
	defer dataset.Close()
	fromMS, toMS, err := resolveWindow(ctx, dataset, *fromText, *toText)
	if err != nil {
		return err
	}
	cfg := DefaultPaperCfg()
	cfg.Label = label
	cfg.Scan.MaxSymbols = *symbolsLimit
	cfg.Scan.StepHours = *stepHours
	cfg.Top = *top
	report, err := RunPaper(ctx, dataset, fromMS, toMS, cfg)
	if err != nil {
		return err
	}
	store, err := OpenStore(*storePath)
	if err != nil {
		return err
	}
	if err := store.InsertPaperTrades(ctx, report.TradesDetail); err != nil {
		store.Close()
		return err
	}
	if err := store.Close(); err != nil {
		return err
	}
	path := *reportPath
	if path == "" {
		path = "var/radar/" + label + "-report.json"
	}
	if path != "" {
		if err := writeJSONFile(path, report); err != nil {
			return err
		}
	}
	if *asJSON {
		return printJSON(out, report)
	}
	fmt.Fprintf(out, "%s %s..%s symbols=%d scanned=%d candidates=%d ready=%d alerts=%d\n",
		label, formatTime(fromMS), formatTime(toMS), report.Symbols, report.Scanned,
		report.Candidates, report.Ready, report.Alerts)
	fmt.Fprintf(out, "book  trades=%d wins=%d losses=%d win=%s%% netR=%sR expectancy=%sR pf=%s maxDD=%s%% final=%s USDT skips=%d\n",
		report.Trades, report.Wins, report.Losses, pct(report.WinRatePPM), rMultiple(report.NetRPPM),
		rMultiple(report.ExpectancyR), ratio(report.ProfitFactorPPM), pct(report.MaxDrawdownPPM),
		usdt(report.FinalEquity), report.Skips.Total())
	fmt.Fprintf(out, "report %s\n", path)
	return nil
}

func paperList(ctx context.Context, args []string, out io.Writer) error {
	fs := newFlagSet("paper list")
	storePath := fs.String("store", defaultStore, "radar store path")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	store, err := OpenStore(*storePath)
	if err != nil {
		return err
	}
	defer store.Close()
	rows, err := ListOpportunities(ctx, store)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(out, rows)
	}
	for _, row := range rows {
		fmt.Fprintf(out, "%-14s %-5s %-12s %-12s score=%d state=%s first=%s last=%s\n",
			row.Symbol, row.Side, row.Kind, row.Phase, row.Score, row.State,
			formatTime(row.FirstMS), formatTime(row.LastMS))
	}
	return nil
}

// ---------------------------------------------------------------------------
// radar-exec family

func runRadarExec(ctx context.Context, args []string, out io.Writer) error {
	fs := newFlagSet("radar-exec")
	once := fs.Bool("once", true, "accepted for compatibility; the Go bridge is always one cycle")
	execute := fs.Bool("execute", false, "refused: live execution is not verified")
	noDesk := fs.Bool("no-desk", false, "accepted for compatibility; no model desk is called")
	top := fs.Int("top", 20, "maximum ready candidates considered")
	max := fs.Int("max", 1, "maximum dry-run intents written")
	datasetPath := fs.String("dataset", defaultDataset, "dataset path")
	storePath := fs.String("store", defaultStore, "radar store path")
	intentsPath := fs.String("intents", DefaultExecutionIntentPath, "dry-run intent log")
	atText := fs.String("at", "", "decision time, default newest candle")
	symbol := fs.String("symbol", "BTCUSDT", "approved symbol for the bridge")
	noWrite := fs.Bool("no-write", false, "do not append intents")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	_ = once
	_ = noDesk
	if err := GuardExecutionRequest(*execute); err != nil {
		return err
	}
	dataset, err := OpenDataset(*datasetPath)
	if err != nil {
		return err
	}
	defer dataset.Close()
	cfg := DefaultExecCfg()
	cfg.DatasetPath = *datasetPath
	cfg.StorePath = *storePath
	cfg.IntentsPath = *intentsPath
	cfg.Symbol = *symbol
	cfg.Scan.MaxSymbols = *top
	cfg.Max = *max
	cfg.WriteIntents = !*noWrite
	if *atText != "" {
		cfg.AtMS, err = ParseTimestamp(*atText)
		if err != nil {
			return err
		}
	}
	report, err := DryRunExec(ctx, dataset, cfg)
	if err != nil {
		return err
	}
	store, err := OpenStore(*storePath)
	if err != nil {
		return err
	}
	_ = store.Close()
	if *asJSON {
		return printJSON(out, report)
	}
	fmt.Fprintf(out, "radar-exec at=%s symbol=%s candidates=%d ready=%d intents=%d dry_run=true\n",
		formatTime(report.AtMS), report.Symbol, report.Candidates, report.Ready, len(report.Intents))
	for _, intent := range report.Intents {
		fmt.Fprintf(out, "  %-14s %-5s %-12s entry=%s stop=%s target=%s qty=%s verdict=%s executable=%t\n",
			intent.Symbol, intent.Side, intent.Strategy, e8(intent.EntryE8), e8(intent.StopE8),
			e8(intent.TargetE8), e8(intent.QtyE8), intent.Verdict, intent.Executable)
	}
	if report.WrittenTo != "" {
		fmt.Fprintf(out, "intents %s\n", report.WrittenTo)
	}
	return nil
}

// ---------------------------------------------------------------------------
// helpers

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func resolveWindow(ctx context.Context, dataset *Dataset, fromText, toText string) (int64, int64, error) {
	var toMS int64
	if toText != "" {
		parsed, err := ParseTimestamp(toText)
		if err != nil {
			return 0, 0, err
		}
		toMS = parsed
	} else {
		newest, ok, err := dataset.NewestBarMS(ctx)
		if err != nil {
			return 0, 0, err
		}
		if !ok {
			return 0, 0, errors.New("dataset has no candles")
		}
		toMS = satAdd(newest, 1)
	}
	fromMS := satSub(toMS, 120*DayMS)
	if fromText != "" {
		parsed, err := ParseTimestamp(fromText)
		if err != nil {
			return 0, 0, err
		}
		fromMS = parsed
	}
	if fromMS >= toMS {
		return 0, 0, errors.New("window is empty: --from must be before --to")
	}
	return fromMS, toMS, nil
}

func writeJSONFile(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(path, raw, 0o644)
}

func appendJSONL(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()
	encoder := json.NewEncoder(file)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

func printJSON(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func formatTime(ms int64) string {
	if ms == 0 {
		return "-"
	}
	return fmt.Sprintf("%s", timeFromMS(ms))
}
