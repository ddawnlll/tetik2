// Package marketdata implements the archive and historical-dataset command
// families. Both are read-only with respect to the exchange: they use public
// USD-M market data, never an account key, and never place an order.
//
// Run is the only production entry point. The archive family collects
// five-minute cells into one SQLite file; the dataset family backfills monthly
// public archives and derives the study tables from them.
package marketdata

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ExitError carries the process exit status the original binaries used.
//
//	0  success
//	1  failure or a completed run with failed symbol-months
//	2  the disk budget was spent, nothing was deleted
//	3  the exchange banned this host
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("exit status %d", e.Code)
	}
	return e.Err.Error()
}

func (e *ExitError) Unwrap() error { return e.Err }

// ExitCode returns the status a caller should exit with for err.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exit *ExitError
	if errors.As(err, &exit) {
		return exit.Code
	}
	return 1
}

func exitError(code int, format string, args ...any) error {
	return &ExitError{Code: code, Err: fmt.Errorf(format, args...)}
}

// Run executes one command family.
//
// family is "archive" or "dataset". args are the family's subcommand and its
// flags, for example {"collect", "--once"} or {"sync", "--dry-run"}. Progress,
// reports and usage text go to out. Errors that represent a non-zero exit
// status are *ExitError; use ExitCode to map one to a process status.
func Run(ctx context.Context, family string, args []string, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	if ctx == nil {
		ctx = context.Background()
	}
	switch strings.ToLower(strings.TrimSpace(family)) {
	case "archive":
		return runArchive(ctx, args, out)
	case "dataset":
		return runDataset(ctx, args, out)
	default:
		return fmt.Errorf("unknown command family %q (want archive or dataset)", family)
	}
}

type commonOptions struct {
	configDir string
	dbPath    string
}

func splitCommon(args []string) (commonOptions, []string, error) {
	common := commonOptions{configDir: "config"}
	rest := make([]string, 0, len(args))
	for index := 0; index < len(args); index++ {
		switch args[index] {
		case "--config":
			index++
			if index >= len(args) {
				return common, nil, errors.New("--config needs a value")
			}
			common.configDir = args[index]
		case "--db":
			index++
			if index >= len(args) {
				return common, nil, errors.New("--db needs a value")
			}
			common.dbPath = args[index]
		default:
			rest = append(rest, args[index])
		}
	}
	return common, rest, nil
}

func valueAt(args []string, index *int, flag string) (string, error) {
	*index = *index + 1
	if *index >= len(args) {
		return "", fmt.Errorf("%s needs a value", flag)
	}
	return args[*index], nil
}

func runArchive(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		fmt.Fprintln(out, archiveUsage())
		return nil
	}
	switch args[0] {
	case "collect":
		return archiveCollect(ctx, args[1:], out)
	case "report":
		return archiveReportCmd(args[1:], out)
	case "--help", "-h", "help":
		fmt.Fprintln(out, archiveUsage())
		return nil
	default:
		return fmt.Errorf("unknown archive subcommand: %s", args[0])
	}
}

func archiveUsage() string {
	return "usage: archive (collect | report) [options]\n" +
		"\n" +
		"collect  --once            one cycle, then exit (smoke test)\n" +
		"         --cells N         stop after N cells\n" +
		"         --config DIR      directory holding archive.toml (default: config)\n" +
		"         --db PATH         override db_path from the config\n" +
		"\n" +
		"report   --hours N         window to report (default: 24)\n" +
		"         --json            machine-readable output\n" +
		"         --config DIR / --db PATH as above"
}

func runDataset(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		fmt.Fprintln(out, datasetUsage())
		return nil
	}
	switch args[0] {
	case "sync":
		return datasetSync(ctx, args[1:], out)
	case "report":
		return datasetReport(args[1:], out)
	case "aggregate":
		return datasetAggregate(args[1:], out)
	case "label":
		return datasetLabel(args[1:], out)
	case "baserate":
		return datasetBaseRate(args[1:], out)
	case "--help", "-h", "help":
		fmt.Fprintln(out, datasetUsage())
		return nil
	default:
		return fmt.Errorf("unknown dataset subcommand: %s", args[0])
	}
}

func datasetUsage() string {
	return "usage: dataset (sync | report | aggregate | label | baserate) [options]\n" +
		"\n" +
		"sync    --interval 5m      kline interval (default 5m)\n" +
		"        --from YYYY-MM     first month (default: 24 months before --to)\n" +
		"        --to YYYY-MM       last month (default: the previous month)\n" +
		"        --symbols A,B      fetch only these symbols\n" +
		"        --limit N          fetch at most N archives, defer the rest\n" +
		"        --keep-raw         keep the compressed zip under raw_dir\n" +
		"        --dry-run          print the plan and download nothing\n" +
		"        --no-funding       skip funding rates (default: fetch them too)\n" +
		"\n" +
		"report  --dataset klines|funding   which family to report (default klines)\n" +
		"        --interval 5m      kline interval\n" +
		"        --from / --to      month window (default: the same 24 months)\n" +
		"        --json             machine-readable output\n" +
		"\n" +
		"aggregate  --interval 5m   build UTC days from the stored candles\n" +
		"label      --interval 5m   label days against the previous close\n" +
		"baserate   --interval 5m   print the event base rate (--json too)\n" +
		"\n" +
		"Every subcommand accepts --config DIR (default: config) and --db PATH."
}
