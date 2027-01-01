package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"tetik/internal/marketdata"
	"tetik/internal/operator"
	"tetik/internal/radar"
	"tetik/internal/replay"
	"tetik/internal/runtime"
)

const usage = `Usage: tetik COMMAND [ARGS]

  archive, dataset           Public market collection and historical studies
  replay, backtest, gym       Deterministic recording and research tools
  radar, radar-exec           Opportunity research and execution intents
  doctor, migrate, guard      Operator checks and ledger administration
  console, telegram, lessons  Paper owner controls and lesson evidence
  prompts-check, sources-sync, x-inbox
  news-sync                   Archive public RSS headlines as untrusted context
  desk                        Advisory analyst desk on 4h closes (no order authority)
  shadow                      Public observation and offline paper scenarios
  moe-paper                   Read-only multi-symbol forward paper comparator
  micro100-paper              Read-only exact $100.00 USDT forward paper validator
  ai-arena                    Event-driven historical $100 USDT AI vs MoE arena (opt-in real LLM)
  ai-watch                    Supervise one isolated read-only AI paper process
  ai-paper                    Read-only real-time $100 USDT AI vs MoE forward paper arena
  ai-dashboard                Read-only local monitoring dashboard (loopback only)
  core                        Production signed mode (disabled)
  watchdog                    Demo-only protective watchdog (explicit opt-in)
`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, filepath.Base(os.Args[0]), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(marketdata.ExitCode(err))
	}
}

func run(ctx context.Context, prog string, args []string, out io.Writer) error {
	switch prog {
	case "tetik-core", "tetik-watchdog", "tetik-shadow", "tetik-archive", "tetik-dataset", "tetik-radar", "tetik-radar-exec":
		args = append([]string{prog[len("tetik-"):]}, args...)
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, err := io.WriteString(out, usage)
		return err
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "archive", "dataset":
		return marketdata.Run(ctx, cmd, rest, out)
	case "radar", "radar-exec":
		return radar.Run(ctx, cmd, rest, out)
	case "replay", "backtest", "gym":
		return replay.Run(ctx, cmd, rest, out)
	case "core", "shadow", "desk", "watchdog", "moe-paper", "micro100-paper", "ai-arena", "ai-paper", "ai-watch", "ai-dashboard":
		return runtime.Run(ctx, cmd, rest, out)
	case "doctor", "migrate", "guard", "prompts-check", "sources-sync", "x-inbox", "news-sync", "console", "lessons", "telegram":
		return operator.Run(ctx, cmd, rest, out)
	default:
		return errors.New("unknown tetik command: " + cmd)
	}
}
