package replay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"tetik/internal/ledger"
)

const usageText = `replay commands:
  backtest <recording-dir> [--twice] [--out report.json]
                                                  strict replay of one recording
  gym <recordings-root> [--parallel N] [--out report.md]
                                                  replay every recording
  report <recordings-root> [--parallel N] [--out report.md]
                                                  graduation report (never live-ready)
  ledger <ledger.sqlite> [--out report.json]      replay events stored in a ledger
  verify <ledger.sqlite>                          validate ledger schema read-only
  help                                            this text
`

// Run dispatches the replay/gym command line. It never starts a trading path.
func Run(ctx context.Context, command string, args []string, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	if ctx == nil {
		ctx = context.Background()
	}
	switch command {
	case "", "help", "--help", "-h":
		_, err := io.WriteString(out, usageText)
		return err
	case "replay":
		if len(args) > 0 {
			switch args[0] {
			case "backtest", "play", "gym", "report", "graduation", "ledger", "verify":
				return Run(ctx, args[0], args[1:], out)
			}
		}
		return runBacktest(ctx, args, out)
	case "backtest", "play":
		return runBacktest(ctx, args, out)
	case "gym":
		return runGym(ctx, args, out, false)
	case "report", "graduation":
		return runGym(ctx, args, out, true)
	case "ledger":
		return runLedger(ctx, args, out)
	case "verify":
		return runVerify(ctx, args, out)
	default:
		return fmt.Errorf("unknown replay command %q", command)
	}
}

func runBacktest(ctx context.Context, args []string, out io.Writer) error {
	positional, flags, err := parseFlags(args)
	if err != nil {
		return err
	}
	if len(positional) == 0 && flags["root"] != "" {
		positional = append(positional, flags["root"])
	}
	if len(positional) == 2 && flags["out"] == "" {
		flags["out"] = positional[1]
		positional = positional[:1]
	}
	if len(positional) != 1 {
		return errors.New("backtest needs exactly one recording directory")
	}
	recording := positional[0]
	destination := flags["out"]
	if destination == "" {
		destination = flags["o"]
	}
	report, err := Backtest(ctx, recording, "")
	if err != nil {
		return err
	}
	if raw, exists := flags["twice"]; exists {
		twice, err := strconv.ParseBool(raw)
		if err != nil {
			return errors.New("--twice expects a boolean")
		}
		if twice {
			again, err := Backtest(ctx, recording, "")
			if err != nil {
				return err
			}
			if report.LedgerHash != again.LedgerHash || report.Events != again.Events || report.Decisions != again.Decisions || report.NetMicroUSD != again.NetMicroUSD {
				return errors.New("determinism check failed: replay results differ")
			}
		}
	}
	encoded, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if destination != "" {
		if err := writeFile(destination, append(encoded, '\n')); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "backtest %s: events=%d decisions=%d net=%d hash=%s\n",
			recording, report.Events, report.Decisions, report.NetMicroUSD, report.LedgerHash)
		return err
	}
	_, err = out.Write(append(encoded, '\n'))
	return err
}

func runGym(ctx context.Context, args []string, out io.Writer, reportOnly bool) error {
	positional, flags, err := parseFlags(args)
	if err != nil {
		return err
	}
	if len(positional) == 0 && flags["root"] != "" {
		positional = append(positional, flags["root"])
	}
	if len(positional) == 2 && flags["out"] == "" {
		flags["out"] = positional[1]
		positional = positional[:1]
	}
	if len(positional) != 1 {
		return errors.New("gym needs exactly one recordings root")
	}
	parallel := 1
	if raw := flags["parallel"]; raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 {
			return fmt.Errorf("parallel must be a positive integer, got %q", raw)
		}
		parallel = value
	}
	runs, err := Gym(ctx, positional[0], parallel)
	if err != nil {
		return err
	}
	destination := flags["out"]
	if destination == "" {
		destination = flags["o"]
	}
	report := BuildGraduationReport(time.Now().UnixMilli(), nil, runs)
	if reportOnly || destination != "" {
		if destination != "" {
			if err := report.WriteMarkdown(destination); err != nil {
				return err
			}
			_, err := fmt.Fprintf(out, "report %s: runs=%d blockers=%d\n",
				destination, len(runs), len(report.Blockers))
			return err
		}
		_, err := io.WriteString(out, report.RenderMarkdown())
		return err
	}
	for _, run := range runs {
		if _, err := fmt.Fprintf(out, "%s\tevents=%d\tdecisions=%d\tnet=%d\thash=%s\n",
			run.Recording, run.Events, run.Decisions, run.NetMicroUSD, run.LedgerHash); err != nil {
			return err
		}
	}
	return nil
}

func runLedger(ctx context.Context, args []string, out io.Writer) error {
	positional, flags, err := parseFlags(args)
	if err != nil {
		return err
	}
	if len(positional) == 2 && flags["out"] == "" {
		flags["out"] = positional[1]
		positional = positional[:1]
	}
	if len(positional) != 1 {
		return errors.New("ledger replay needs exactly one database path")
	}
	db, err := ledger.OpenReadOnly(ctx, positional[0])
	if err != nil {
		return err
	}
	defer db.Close()
	report, err := PlayLedger(ctx, db)
	if err != nil {
		return err
	}
	destination := flags["out"]
	if destination == "" {
		destination = flags["o"]
	}
	encoded, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if destination != "" {
		if err := writeFile(destination, append(encoded, '\n')); err != nil {
			return err
		}
		_, err := fmt.Fprintf(out, "ledger %s: events=%d net=%d hash=%s\n",
			positional[0], report.Events, report.NetMicroUSD, report.LedgerHash)
		return err
	}
	_, err = out.Write(append(encoded, '\n'))
	return err
}

func runVerify(ctx context.Context, args []string, out io.Writer) error {
	positional, _, err := parseFlags(args)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return errors.New("verify needs exactly one database path")
	}
	version, err := ledger.Validate(ctx, positional[0])
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "ledger %s: schema %s ok\n", positional[0], version)
	return err
}

// parseFlags accepts `--name value`, `--name=value`, `-o value` and bare
// positionals. Short names are expanded before lookup.
func parseFlags(args []string) ([]string, map[string]string, error) {
	flags := map[string]string{}
	var positional []string
	aliases := map[string]string{
		"o": "out", "p": "parallel", "max-parallel": "parallel",
		"recordings": "root", "recording": "root", "recording-dir": "root",
		"report": "out",
	}
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if argument == "--" {
			positional = append(positional, args[index+1:]...)
			break
		}
		if !strings.HasPrefix(argument, "-") || argument == "-" {
			positional = append(positional, argument)
			continue
		}
		name := strings.TrimLeft(argument, "-")
		value := ""
		if cut := strings.IndexByte(name, '='); cut >= 0 {
			name, value = name[:cut], name[cut+1:]
		} else if name == "twice" {
			value = "true"
		} else {
			if index+1 >= len(args) {
				return nil, nil, fmt.Errorf("flag %s needs a value", argument)
			}
			index++
			value = args[index]
		}
		if expanded, ok := aliases[name]; ok {
			name = expanded
		}
		switch name {
		case "out", "root", "parallel", "twice":
		default:
			return nil, nil, fmt.Errorf("unknown replay flag %s", argument)
		}
		flags[name] = value
	}
	return positional, flags, nil
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
