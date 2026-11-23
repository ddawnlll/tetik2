package radar

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// DefaultExecutionIntentPath is the append-only dry-run intent log.
const DefaultExecutionIntentPath = "var/radar/execution-intents.jsonl"

// ErrExecutionDisabled is returned for every live execution attempt.
var ErrExecutionDisabled = errors.New("live order execution is disabled: the radar bridge is dry-run only and no verified live guard source exists")

// ExecCfg configures the safe radar-exec dry run.
type ExecCfg struct {
	DatasetPath  string  `json:"dataset"`
	StorePath    string  `json:"store"`
	IntentsPath  string  `json:"intents"`
	AtMS         int64   `json:"at_ms"`
	Symbol       string  `json:"symbol"`
	Scan         ScanCfg `json:"scan"`
	Plan         PlanCfg `json:"plan"`
	Max          int     `json:"max"`
	WriteIntents bool    `json:"write_intents"`
}

// DefaultExecCfg is the BTCUSDT-only dry-run bridge policy.
func DefaultExecCfg() ExecCfg {
	return ExecCfg{
		DatasetPath:  "var/dataset/market.sqlite",
		StorePath:    "var/radar/radar.sqlite",
		IntentsPath:  DefaultExecutionIntentPath,
		Symbol:       "BTCUSDT",
		Scan:         DefaultScanCfg(),
		Plan:         DefaultPlanCfg(),
		Max:          20,
		WriteIntents: true,
	}
}

// ExecIntent is one order intent. It is never an order.
type ExecIntent struct {
	Symbol     string   `json:"symbol"`
	Side       Side     `json:"side"`
	Strategy   Strategy `json:"strategy"`
	AtMS       int64    `json:"at_ms"`
	EntryE8    int64    `json:"entry_e8"`
	StopE8     int64    `json:"stop_e8"`
	TargetE8   int64    `json:"target_e8"`
	QtyE8      int64    `json:"qty_e8"`
	RiskMicro  int64    `json:"risk_micro_usdt"`
	NetRPPM    int64    `json:"net_r_ppm"`
	Verdict    string   `json:"verdict"`
	DryRun     bool     `json:"dry_run"`
	Executable bool     `json:"executable"`
	Reason     string   `json:"reason,omitempty"`
}

// ExecReport is the dry-run bridge output.
type ExecReport struct {
	AtMS       int64        `json:"at_ms"`
	Symbol     string       `json:"symbol"`
	Candidates int          `json:"candidates"`
	Ready      int          `json:"ready"`
	Intents    []ExecIntent `json:"intents"`
	WrittenTo  string       `json:"written_to,omitempty"`
	Note       string       `json:"note"`
}

// IntentFromPlan converts a plan to a non-executable intent.
func IntentFromPlan(plan TradePlan) ExecIntent {
	return ExecIntent{
		Symbol:     plan.Symbol,
		Side:       plan.Side,
		Strategy:   plan.Strategy,
		AtMS:       plan.AtMS,
		EntryE8:    plan.Entry,
		StopE8:     plan.Stop,
		TargetE8:   plan.Target,
		QtyE8:      plan.QtyE8,
		RiskMicro:  plan.RiskMicro,
		NetRPPM:    plan.NetRPPM,
		Verdict:    "dry_run",
		DryRun:     true,
		Executable: false,
	}
}

// DryRunExec scans history, plans the approved symbol and writes intents only.
//
// It never opens a network connection and never calls an exchange. Any caller
// asking for live execution gets ErrExecutionDisabled before a scan begins.
func DryRunExec(ctx context.Context, dataset *Dataset, cfg ExecCfg) (*ExecReport, error) {
	cfg.Scan.IncludeBTC = true
	if cfg.AtMS <= 0 {
		newest, ok, err := dataset.NewestBarMS(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("dataset has no candles")
		}
		cfg.AtMS = satAdd(newest, 1)
	}
	from := satSub(cfg.AtMS, cfg.Scan.WarmupMS)
	symbols, err := dataset.SymbolsWithData(ctx, from, cfg.AtMS)
	if err != nil {
		return nil, err
	}
	candidates, err := ScanAt(ctx, dataset, cfg.AtMS, symbols, cfg.Scan)
	if err != nil {
		return nil, err
	}
	report := &ExecReport{
		AtMS:       cfg.AtMS,
		Symbol:     cfg.Symbol,
		Candidates: len(candidates),
		Intents:    make([]ExecIntent, 0),
		Note:       "Dry run only. Intents are evidence, not orders. Live execution is disabled.",
	}
	limit := cfg.Max
	if limit <= 0 {
		limit = 1
	}
	for index := range candidates {
		candidate := &candidates[index]
		if candidate.State != StateReady {
			continue
		}
		report.Ready++
		if cfg.Symbol != "" && candidate.Symbol != cfg.Symbol {
			continue
		}
		if len(report.Intents) >= limit {
			continue
		}
		bars, err := dataset.Bars(ctx, candidate.Symbol, from, cfg.AtMS)
		if err != nil {
			return nil, err
		}
		plan := BuildPlan(bars, candidate, cfg.Plan)
		if plan == nil {
			continue
		}
		report.Intents = append(report.Intents, IntentFromPlan(*plan))
	}
	if cfg.WriteIntents && len(report.Intents) > 0 {
		path := cfg.IntentsPath
		if path == "" {
			path = DefaultExecutionIntentPath
		}
		if err := appendIntents(path, report.Intents); err != nil {
			return nil, err
		}
		report.WrittenTo = path
	}
	return report, nil
}

func appendIntents(path string, intents []ExecIntent) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create intent dir: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open intent log: %w", err)
	}
	defer file.Close()
	writer := bufio.NewWriter(file)
	encoder := json.NewEncoder(writer)
	for _, intent := range intents {
		if err := encoder.Encode(intent); err != nil {
			return err
		}
	}
	if err := writer.Flush(); err != nil {
		return err
	}
	return file.Sync()
}

// GuardExecutionRequest fails closed for every requested execution.
func GuardExecutionRequest(execute bool) error {
	if execute {
		return ErrExecutionDisabled
	}
	return nil
}
