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

	"tetik/internal/moe"
)

// runMicro100Paper runs the strictly read-only $100.00 USDT-native real-time
// forward paper validator across all three Micro-100 arms using ONLY public
// Binance Futures and Spot REST endpoints (exchange_writes = 0 guaranteed).
func runMicro100Paper(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("micro100-paper", flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("dir", "var/micro100-paper", "persistent state directory for $100.00 USDT forward paper validation")
	startUSD := fs.Float64("start-usd", 100.0, "starting paper capital in USDT (default exact 100.00)")
	topK := fs.Int("top-k", 60, "number of top liquid crypto perpetuals to scan (12..80)")
	maker := fs.Bool("maker", false, "simulate Binance VIP0 passive maker fee (+2 bps) instead of conservative ADV-tiered taker (7-25 bps)")
	llmCostDay := fs.Float64("llm-cost-day-usd", 0.0, "optional daily USD LLM API cost drag deducted on UTC day rollover (default 0.00)")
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
		return errors.New("micro100-paper requires non-empty --dir")
	}
	if *startUSD <= 0 {
		return errors.New("--start-usd must be positive")
	}
	if *llmCostDay < 0 {
		return errors.New("--llm-cost-day-usd cannot be negative")
	}
	if *interval < time.Minute && !*once {
		return errors.New("--interval must be >= 1m")
	}
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		return err
	}

	statePath := filepath.Join(*dir, "state.json")
	reportPath := filepath.Join(*dir, "report.json")
	logPath := filepath.Join(*dir, "steps.jsonl")

	state, err := loadOrInitMicro100PaperState(statePath, *startUSD, *maker, *llmCostDay)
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

func loadOrInitMicro100PaperState(path string, startUSD float64, maker bool, llmCostDayUSD float64) (*moe.Micro100PaperState, error) {
	raw, err := os.ReadFile(path)
	if err == nil {
		var st moe.Micro100PaperState
		if err := json.Unmarshal(raw, &st); err != nil {
			return nil, fmt.Errorf("corrupt micro100-paper state %s: %w", path, err)
		}
		if st.ExchangeWrites != 0 {
			return nil, errors.New("refusing state with non-zero exchange_writes")
		}
		return &st, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	cfg := moe.DefaultMicro100PaperConfig()
	cfg.StartUSD = startUSD
	cfg.UseMakerMode = maker
	cfg.LLMCostPerDayUSD = llmCostDayUSD
	return moe.NewMicro100PaperState(cfg)
}
