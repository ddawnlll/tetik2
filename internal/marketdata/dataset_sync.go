package marketdata

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
)

type syncOptions struct {
	interval string
	from     month
	to       month
	symbols  []string
	limit    *int
	keepRaw  bool
	dryRun   bool
	funding  bool
}

type plannedJob struct {
	kind   datasetKind
	symbol string
	value  month
}

type syncReport struct {
	plan            []plannedJob
	skipped         int
	fetched         int
	failed          int
	rows            int
	bytes           int64
	deferred        int
	stoppedOnBudget bool
	dryRun          bool
}

type syncEvent struct {
	event  string
	kind   datasetKind
	symbol string
	value  month
	rows   int
	bytes  int64
	reason string
	used   int64
	limit  int64
}

func validateSync(options *syncOptions) error {
	if options.interval == "" {
		return fmt.Errorf("interval must be alphanumeric such as 5m, got %q", options.interval)
	}
	for index := 0; index < len(options.interval); index++ {
		char := options.interval[index]
		if !(char >= '0' && char <= '9' || char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z') {
			return fmt.Errorf("interval must be alphanumeric such as 5m, got %q", options.interval)
		}
	}
	if options.to.before(options.from) {
		return fmt.Errorf("from %s is after to %s", options.from, options.to)
	}
	if options.limit != nil && *options.limit == 0 {
		return fmt.Errorf("limit must be at least 1")
	}
	return nil
}

func explicitSymbols(symbols []string, quote string) ([]string, error) {
	kept := make([]string, 0, len(symbols))
	for _, symbol := range symbols {
		if symbol == "" {
			return nil, fmt.Errorf("not a symbol: %q", symbol)
		}
		for index := 0; index < len(symbol); index++ {
			char := symbol[index]
			if !(char >= 'A' && char <= 'Z' || char >= '0' && char <= '9') {
				return nil, fmt.Errorf("not a symbol: %q", symbol)
			}
		}
		if !hasSuffix(symbol, quote) {
			return nil, fmt.Errorf("%s is not quoted in %s", symbol, quote)
		}
		kept = append(kept, symbol)
	}
	sort.Strings(kept)
	deduped := kept[:0]
	for _, symbol := range kept {
		if len(deduped) == 0 || deduped[len(deduped)-1] != symbol {
			deduped = append(deduped, symbol)
		}
	}
	return deduped, nil
}

func runSync(ctx context.Context, cfg *datasetConfig, store *datasetStore, bucket bucketAPI, options *syncOptions, nowMS int64, onEvent func(syncEvent)) (syncReport, error) {
	if err := validateSync(options); err != nil {
		return syncReport{}, err
	}
	report := syncReport{dryRun: options.dryRun}
	months := monthsBetween(options.from, options.to)
	if len(months) == 0 {
		return report, nil
	}
	var symbols []string
	var err error
	if len(options.symbols) == 0 {
		listed, err := bucket.symbols(ctx)
		if err != nil {
			return syncReport{}, err
		}
		symbols = filterQuote(listed, cfg.quote)
	} else {
		symbols, err = explicitSymbols(options.symbols, cfg.quote)
		if err != nil {
			return syncReport{}, err
		}
	}
	if len(symbols) == 0 {
		return syncReport{}, fmt.Errorf("the bucket listed no %s symbol", cfg.quote)
	}

	for _, symbol := range symbols {
		if err := planKind(ctx, store, bucket, kindKlines, symbol, options.interval, months, &report); err != nil {
			return syncReport{}, err
		}
		if options.funding {
			if err := planKind(ctx, store, bucket, kindFunding, symbol, "", months, &report); err != nil {
				return syncReport{}, err
			}
		}
	}
	sort.SliceStable(report.plan, func(left, right int) bool {
		a, b := report.plan[left], report.plan[right]
		if a.symbol != b.symbol {
			return a.symbol < b.symbol
		}
		if a.value != b.value {
			return a.value.before(b.value)
		}
		return string(a.kind) < string(b.kind)
	})

	executed := len(report.plan)
	if options.limit != nil && *options.limit < executed {
		executed = *options.limit
	}
	report.deferred = len(report.plan) - executed
	if options.dryRun {
		return report, nil
	}

	used := store.diskBytes() + directoryBytes(cfg.rawDir)
	for _, job := range report.plan[:executed] {
		if used >= cfg.maxDiskBytes() {
			report.stoppedOnBudget = true
			if onEvent != nil {
				onEvent(syncEvent{event: "budget", used: used, limit: cfg.maxDiskBytes()})
			}
			break
		}
		interval := intervalFor(job, options.interval)
		archive, err := bucket.archive(ctx, job.kind, job.symbol, options.interval, job.value)
		if err == nil {
			err = verifyChecksum(archive.bytes, archive.checksumHex)
		}
		var text string
		if err == nil {
			text, err = extractCSV(archive, cfg.maxUncompressedBytes())
		}
		if err == nil && options.keepRaw {
			err = writeRaw(cfg, job, options.interval, archive)
		}
		var written int
		if err == nil {
			written, err = ingestArchive(store, job, interval, text, archive, nowMS)
		}
		if err != nil {
			if recordErr := recordSyncFailure(store, job, interval, err, cfg.retryAttempts, nowMS, &report, onEvent); recordErr != nil {
				return syncReport{}, recordErr
			}
			continue
		}
		report.fetched++
		report.rows += written
		report.bytes += int64(len(archive.bytes))
		if onEvent != nil {
			onEvent(syncEvent{
				event: "fetched", kind: job.kind, symbol: job.symbol, value: job.value,
				rows: written, bytes: int64(len(archive.bytes)),
			})
		}
		used = store.diskBytes() + directoryBytes(cfg.rawDir)
	}
	return report, nil
}

func planKind(ctx context.Context, store *datasetStore, bucket bucketAPI, kind datasetKind, symbol, interval string, months []month, report *syncReport) error {
	available, err := bucket.months(ctx, kind, symbol, interval)
	if err != nil {
		return err
	}
	usable := make(map[string]bool, len(available))
	for _, value := range available {
		usable[value.String()] = true
	}
	for _, value := range months {
		if !usable[value.String()] {
			continue
		}
		present, err := store.hasMonth(kind, symbol, interval, value)
		if err != nil {
			return err
		}
		if present {
			report.skipped++
			continue
		}
		report.plan = append(report.plan, plannedJob{kind: kind, symbol: symbol, value: value})
	}
	return nil
}

func ingestArchive(store *datasetStore, job plannedJob, interval, text string, archive datasetArchive, nowMS int64) (int, error) {
	if job.kind == kindFunding {
		rows, err := parseFundingCSV(text)
		if err != nil {
			return 0, err
		}
		return store.writeFunding(job.symbol, job.value, rows, int64(len(archive.bytes)), nowMS)
	}
	rows, err := parseKlineCSV(text)
	if err != nil {
		return 0, err
	}
	return store.writeKlines(job.symbol, interval, job.value, rows, int64(len(archive.bytes)), nowMS)
}

func recordSyncFailure(store *datasetStore, job plannedJob, interval string, cause error, attempts int, nowMS int64, report *syncReport, onEvent func(syncEvent)) error {
	reason := cause.Error()
	if err := store.recordFailure(job.kind, job.symbol, interval, job.value, reason, int64(attempts), nowMS); err != nil {
		return err
	}
	report.failed++
	if onEvent != nil {
		onEvent(syncEvent{
			event: "failed", kind: job.kind, symbol: job.symbol, value: job.value, reason: reason,
		})
	}
	return nil
}

func intervalFor(job plannedJob, interval string) string {
	if job.kind == kindFunding {
		return ""
	}
	return interval
}

func writeRaw(cfg *datasetConfig, job plannedJob, interval string, archive datasetArchive) error {
	key := job.kind.key(job.symbol, interval, job.value)
	file := filepath.Base(key)
	directory := filepath.Join(cfg.rawDir, string(job.kind), job.symbol)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(directory, file), archive.bytes, 0o644)
}

func directoryBytes(path string) int64 {
	var total int64
	_ = filepath.WalkDir(path, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		total += info.Size()
		return nil
	})
	return total
}

func hasSuffix(text, suffix string) bool {
	return len(text) >= len(suffix) && text[len(text)-len(suffix):] == suffix
}
