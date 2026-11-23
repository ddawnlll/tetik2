package marketdata

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

const (
	archiveBaseURL  = "https://fapi.binance.com"
	cellSettleMS    = int64(5_000)
	archiveExitDisk = 2
	archiveExitBan  = 3
)

// These hooks exist so tests can avoid the network and the wall clock. They are
// package variables rather than parameters only because Run is the single
// production entry point.
var (
	nowFunc              = time.Now
	archiveSourceFactory = func(cfg *archiveConfig) marketSource {
		return newBinanceRest(archiveBaseURL, cfg.retryPolicy(), time.Duration(cfg.requestTimeoutMS)*time.Millisecond)
	}
)

func archiveCollect(ctx context.Context, args []string, out io.Writer) error {
	common, rest, err := splitCommon(args)
	if err != nil {
		return err
	}
	once := false
	var cells *int64
	for index := 0; index < len(rest); index++ {
		switch rest[index] {
		case "--once":
			once = true
		case "--cells":
			value, err := valueAt(rest, &index, "--cells")
			if err != nil {
				return err
			}
			parsed, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return fmt.Errorf("--cells value: %w", err)
			}
			cells = &parsed
		default:
			return fmt.Errorf("unknown option: %s", rest[index])
		}
	}
	cfg, err := loadArchiveConfig(common.configDir)
	if err != nil {
		return err
	}
	if common.dbPath != "" {
		cfg.dbPath = common.dbPath
	}
	store, err := openArchiveStore(cfg.dbPath)
	if err != nil {
		return fmt.Errorf("open archive %s: %w", cfg.dbPath, err)
	}
	defer store.Close()
	source := archiveSourceFactory(cfg)

	fmt.Fprintf(out, "archive: %s cell_ms=%d max_symbols=%d max_disk_mib=%d db=%s\n",
		archiveBaseURL, cfg.cellMS, cfg.maxSymbols, cfg.maxDiskMiB, cfg.dbPath)

	var collected int64
	for {
		collector := newCollector(source, store, cfg, nowFunc)
		outcome, err := collector.cycle(ctx)
		if err != nil {
			return fmt.Errorf("collection cycle: %w", err)
		}
		if outcome.diskFull {
			return exitError(archiveExitDisk, "archive: disk budget spent (%d MiB of %d MiB); stopping",
				outcome.usedMiB, outcome.limitMiB)
		}
		report := outcome.report
		reason := ""
		if report.reason != nil {
			reason = " (" + *report.reason + ")"
		}
		fmt.Fprintf(out, "archive: cell=%d outcome=%s symbols=%d written=%d missing=%d requests=%d%s\n",
			report.cellMS, report.outcome, report.symbols, report.written, report.missing, report.requests, reason)
		collected++
		if report.outcome == "partial" && report.reason != nil && strings.Contains(*report.reason, "banned") {
			return exitError(archiveExitBan, "archive: stopping because the exchange banned this ip")
		}
		if once || cells != nil && collected >= *cells {
			return nil
		}
		if err := sleepUntilNextCell(ctx, out); err != nil {
			return err
		}
	}
}

func sleepUntilNextCell(ctx context.Context, out io.Writer) error {
	current := nowFunc().UnixMilli()
	next := cellOf(current) + archiveCellMS + cellSettleMS
	wait := next - current
	if wait < 0 {
		wait = 0
	}
	fmt.Fprintf(out, "archive: next cycle in %d ms\n", wait)
	timer := time.NewTimer(time.Duration(wait) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func archiveReportCmd(args []string, out io.Writer) error {
	common, rest, err := splitCommon(args)
	if err != nil {
		return err
	}
	hours := int64(24)
	asJSON := false
	for index := 0; index < len(rest); index++ {
		switch rest[index] {
		case "--json":
			asJSON = true
		case "--hours":
			value, err := valueAt(rest, &index, "--hours")
			if err != nil {
				return err
			}
			parsed, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return fmt.Errorf("--hours value: %w", err)
			}
			hours = parsed
		default:
			return fmt.Errorf("unknown option: %s", rest[index])
		}
	}
	cfg, err := loadArchiveConfig(common.configDir)
	if err != nil {
		return err
	}
	dbPath := cfg.dbPath
	if common.dbPath != "" {
		dbPath = common.dbPath
	}
	store, err := openArchiveStoreReadOnly(dbPath)
	if err != nil {
		return fmt.Errorf("open archive %s: %w", dbPath, err)
	}
	defer store.Close()
	from, to := windowOfHours(nowFunc().UnixMilli(), hours)
	report, err := buildArchiveReport(store, from, to, archiveCellMS)
	if err != nil {
		return fmt.Errorf("build report: %w", err)
	}
	if asJSON {
		return writeJSON(out, report.toJSON())
	}
	_, err = io.WriteString(out, report.toText())
	return err
}
