package marketdata

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	defaultInterval = "5m"
	defaultMonths   = 24
	datasetExitDisk = 2
	datasetExitFail = 1
)

var datasetBucketFactory = func(cfg *datasetConfig) bucketAPI {
	return newHTTPBucket(cfg)
}

func defaultSyncOptions(nowMS int64) (syncOptions, error) {
	current, err := monthFromUnixMilli(nowMS)
	if err != nil {
		return syncOptions{}, err
	}
	to, ok := current.previous()
	if !ok {
		to = current
	}
	from, ok := to.minusMonths(defaultMonths - 1)
	if !ok {
		from, err = parseMonth("2020-01")
		if err != nil {
			return syncOptions{}, err
		}
	}
	return syncOptions{interval: defaultInterval, from: from, to: to, funding: true}, nil
}

func datasetSync(ctx context.Context, args []string, out io.Writer) error {
	common, rest, err := splitCommon(args)
	if err != nil {
		return err
	}
	options, err := defaultSyncOptions(nowFunc().UnixMilli())
	if err != nil {
		return err
	}
	from, to := options.from, options.to
	for index := 0; index < len(rest); index++ {
		switch rest[index] {
		case "--interval":
			value, err := valueAt(rest, &index, "--interval")
			if err != nil {
				return err
			}
			options.interval = value
		case "--from":
			value, err := valueAt(rest, &index, "--from")
			if err != nil {
				return err
			}
			from, err = parseMonth(value)
			if err != nil {
				return err
			}
		case "--to":
			value, err := valueAt(rest, &index, "--to")
			if err != nil {
				return err
			}
			to, err = parseMonth(value)
			if err != nil {
				return err
			}
		case "--symbols":
			value, err := valueAt(rest, &index, "--symbols")
			if err != nil {
				return err
			}
			for _, symbol := range strings.Split(value, ",") {
				if symbol != "" {
					options.symbols = append(options.symbols, symbol)
				}
			}
		case "--limit":
			value, err := valueAt(rest, &index, "--limit")
			if err != nil {
				return err
			}
			parsed, err := strconv.Atoi(value)
			if err != nil {
				return fmt.Errorf("--limit must be a number")
			}
			options.limit = &parsed
		case "--keep-raw":
			options.keepRaw = true
		case "--dry-run":
			options.dryRun = true
		case "--no-funding":
			options.funding = false
		default:
			return fmt.Errorf("unknown option: %s", rest[index])
		}
	}
	options.from, options.to = from, to
	if options.to.before(options.from) {
		return fmt.Errorf("--from %s is after --to %s", options.from, options.to)
	}
	cfg, err := loadDatasetConfig(common.configDir)
	if err != nil {
		return err
	}
	if common.dbPath != "" {
		cfg.dbPath = common.dbPath
	}
	store, err := openDatasetStore(cfg.dbPath)
	if err != nil {
		return err
	}
	defer store.Close()
	bucket := datasetBucketFactory(cfg)
	report, err := runSync(ctx, cfg, store, bucket, &options, nowFunc().UnixMilli(), func(event syncEvent) {
		switch event.event {
		case "fetched":
			fmt.Fprintf(out, "fetched: %s %s %s rows=%d bytes=%d\n",
				event.kind, event.symbol, event.value, event.rows, event.bytes)
		case "failed":
			fmt.Fprintf(out, "failed: %s %s %s: %s\n", event.kind, event.symbol, event.value, event.reason)
		case "budget":
			fmt.Fprintf(out, "budget: %d bytes used of %d; stopping without deleting anything\n", event.used, event.limit)
		}
	})
	if err != nil {
		return err
	}
	if report.dryRun {
		for _, job := range report.plan {
			fmt.Fprintf(out, "plan: %s %s %s\n", job.kind, job.symbol, job.value)
		}
		fmt.Fprintf(out, "sync: dry-run planned=%d skipped=%d deferred=%d\n",
			len(report.plan), report.skipped, report.deferred)
		return nil
	}
	fmt.Fprintf(out, "sync: planned=%d skipped=%d fetched=%d failed=%d deferred=%d rows=%d bytes=%d\n",
		len(report.plan), report.skipped, report.fetched, report.failed, report.deferred,
		report.rows, report.bytes)
	if report.stoppedOnBudget {
		return exitError(datasetExitDisk, "sync: disk budget reached; stopping")
	}
	if report.failed > 0 {
		return exitError(datasetExitFail, "sync: %d symbol-month(s) failed", report.failed)
	}
	return nil
}

func datasetReport(args []string, out io.Writer) error {
	common, rest, err := splitCommon(args)
	if err != nil {
		return err
	}
	options, err := defaultSyncOptions(nowFunc().UnixMilli())
	if err != nil {
		return err
	}
	kind := kindKlines
	interval := defaultInterval
	from, to := options.from, options.to
	asJSON := false
	for index := 0; index < len(rest); index++ {
		switch rest[index] {
		case "--dataset":
			value, err := valueAt(rest, &index, "--dataset")
			if err != nil {
				return err
			}
			switch value {
			case "klines":
				kind = kindKlines
			case "funding":
				kind = kindFunding
			default:
				return fmt.Errorf("unknown dataset: %s", value)
			}
		case "--interval":
			value, err := valueAt(rest, &index, "--interval")
			if err != nil {
				return err
			}
			interval = value
		case "--from":
			value, err := valueAt(rest, &index, "--from")
			if err != nil {
				return err
			}
			from, err = parseMonth(value)
			if err != nil {
				return err
			}
		case "--to":
			value, err := valueAt(rest, &index, "--to")
			if err != nil {
				return err
			}
			to, err = parseMonth(value)
			if err != nil {
				return err
			}
		case "--json":
			asJSON = true
		default:
			return fmt.Errorf("unknown option: %s", rest[index])
		}
	}
	if to.before(from) {
		return fmt.Errorf("--from %s is after --to %s", from, to)
	}
	storedInterval := interval
	if kind == kindFunding {
		storedInterval = ""
	}
	cfg, err := loadDatasetConfig(common.configDir)
	if err != nil {
		return err
	}
	if common.dbPath != "" {
		cfg.dbPath = common.dbPath
	}
	store, err := openDatasetStore(cfg.dbPath)
	if err != nil {
		return err
	}
	defer store.Close()
	report, err := buildDatasetCoverage(store, kind, storedInterval, monthsBetween(from, to))
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(out, report)
	}
	first, last := "-", "-"
	if len(report.Months) > 0 {
		first = report.Months[0].Month
		last = report.Months[len(report.Months)-1].Month
	}
	fmt.Fprintf(out, "%s %s: %d month(s), %s..=%s\n",
		report.Dataset, report.Interval, len(report.Months), first, last)
	for _, entry := range report.Months {
		missing := ""
		if len(entry.Missing) > 0 {
			missing = " missing=" + strings.Join(entry.Missing, ",")
		}
		fmt.Fprintf(out, "%s  expected %4d  present %4d  rows %9d  failures %3d%s\n",
			entry.Month, entry.Expected, entry.Present, entry.Rows, entry.Failures, missing)
	}
	expected, present, rows, failures := report.totals()
	fmt.Fprintf(out, "totals: expected=%d present=%d rows=%d failures=%d\n",
		expected, present, rows, failures)
	return nil
}

func datasetAggregate(args []string, out io.Writer) error {
	common, rest, err := splitCommon(args)
	if err != nil {
		return err
	}
	interval, err := intervalFlag(rest)
	if err != nil {
		return err
	}
	cfg, err := loadDatasetConfig(common.configDir)
	if err != nil {
		return err
	}
	if common.dbPath != "" {
		cfg.dbPath = common.dbPath
	}
	store, err := openDatasetStore(cfg.dbPath)
	if err != nil {
		return err
	}
	defer store.Close()
	days, err := aggregateDays(store, interval)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "aggregate: interval=%s days=%d\n", interval, days)
	return err
}

func datasetLabel(args []string, out io.Writer) error {
	common, rest, err := splitCommon(args)
	if err != nil {
		return err
	}
	interval, err := intervalFlag(rest)
	if err != nil {
		return err
	}
	cfg, err := loadDatasetConfig(common.configDir)
	if err != nil {
		return err
	}
	if common.dbPath != "" {
		cfg.dbPath = common.dbPath
	}
	store, err := openDatasetStore(cfg.dbPath)
	if err != nil {
		return err
	}
	defer store.Close()
	labels, err := buildLabels(store, interval, cfg.label)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "label: interval=%s labels=%d up_bp=%d big_bp=%d\n",
		interval, labels, cfg.label.upBP, cfg.label.bigBP)
	return err
}

func datasetBaseRate(args []string, out io.Writer) error {
	common, rest, err := splitCommon(args)
	if err != nil {
		return err
	}
	interval := defaultInterval
	asJSON := false
	for index := 0; index < len(rest); index++ {
		switch rest[index] {
		case "--interval":
			value, err := valueAt(rest, &index, "--interval")
			if err != nil {
				return err
			}
			interval = value
		case "--json":
			asJSON = true
		default:
			return fmt.Errorf("unknown option: %s", rest[index])
		}
	}
	cfg, err := loadDatasetConfig(common.configDir)
	if err != nil {
		return err
	}
	if common.dbPath != "" {
		cfg.dbPath = common.dbPath
	}
	store, err := openDatasetStore(cfg.dbPath)
	if err != nil {
		return err
	}
	defer store.Close()
	report, err := readBaseRate(store, interval)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(out, report)
	}
	fmt.Fprintf(out, "baserate %s: days=%d complete=%d up20=%d (%d ppm) up40=%d (%d ppm)\n",
		interval, report.Days, report.CompleteDays, report.Up20, report.Up20PPM,
		report.Up40, report.Up40PPM)
	for _, entry := range report.Months {
		fmt.Fprintf(out, "%s  days=%6d complete=%6d up20=%5d (%d ppm) up40=%5d (%d ppm)\n",
			entry.Month, entry.Days, entry.CompleteDays, entry.Up20, entry.Up20PPM,
			entry.Up40, entry.Up40PPM)
	}
	return nil
}

func intervalFlag(rest []string) (string, error) {
	interval := defaultInterval
	for index := 0; index < len(rest); index++ {
		switch rest[index] {
		case "--interval":
			value, err := valueAt(rest, &index, "--interval")
			if err != nil {
				return "", err
			}
			interval = value
		default:
			return "", fmt.Errorf("unknown option: %s", rest[index])
		}
	}
	return interval, nil
}
