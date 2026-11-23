package radar

import "context"

// PaperCfg configures a deterministic paper opportunity run over history.
type PaperCfg struct {
	Scan  ScanCfg `json:"scan"`
	Book  BookCfg `json:"book"`
	Plan  PlanCfg `json:"plan"`
	Top   int     `json:"top"`
	Label string  `json:"label"`
}

// DefaultPaperCfg is the conservative paper policy.
func DefaultPaperCfg() PaperCfg {
	return PaperCfg{Scan: DefaultScanCfg(), Book: DefaultBookCfg(), Plan: DefaultPlanCfg(), Top: 25, Label: "paper"}
}

// PaperReport is the paper/opportunity book result for one window.
type PaperReport struct {
	GeneratedMS     int64       `json:"generated_ms"`
	Label           string      `json:"label"`
	FromMS          int64       `json:"from_ms"`
	ToMS            int64       `json:"to_ms"`
	Symbols         int         `json:"symbols"`
	Scanned         uint64      `json:"scanned"`
	Candidates      uint64      `json:"candidates"`
	Ready           uint64      `json:"ready"`
	Alerts          int         `json:"alerts"`
	Trades          int         `json:"trades"`
	Wins            uint32      `json:"wins"`
	Losses          uint32      `json:"losses"`
	WinRatePPM      int64       `json:"win_rate_ppm"`
	NetPnLMicro     int64       `json:"net_pnl_micro_usdt"`
	NetRPPM         int64       `json:"net_r_ppm_sum"`
	ExpectancyR     int64       `json:"expectancy_r_ppm"`
	ProfitFactorPPM int64       `json:"profit_factor_ppm"`
	MaxDrawdownPPM  int64       `json:"max_drawdown_ppm"`
	StartEquity     int64       `json:"start_equity_micro_usdt"`
	FinalEquity     int64       `json:"final_equity_micro_usdt"`
	MaxConcurrent   int         `json:"max_concurrent"`
	AvgHoldMS       int64       `json:"avg_hold_ms"`
	MedianHoldMS    int64       `json:"median_hold_ms"`
	Skips           Skips       `json:"skips"`
	TradesDetail    []BookTrade `json:"trade_rows"`
	TopOpportunity  []Candidate `json:"top_opportunities"`
	Note            string      `json:"note"`
}

// RunPaper runs the scanner and the opportunity book on a historical window.
func RunPaper(ctx context.Context, dataset *Dataset, fromMS, toMS int64, cfg PaperCfg) (*PaperReport, error) {
	replay, err := RunReplay(ctx, dataset, fromMS, toMS, cfg.Scan, cfg.Book, cfg.Plan)
	if err != nil {
		return nil, err
	}
	metrics := replay.Book.Metrics
	top := replay.Top
	if cfg.Top > 0 && len(top) > cfg.Top {
		top = top[:cfg.Top]
	}
	label := cfg.Label
	if label == "" {
		label = "paper"
	}
	return &PaperReport{
		GeneratedMS:     NowMS(),
		Label:           label,
		FromMS:          replay.FromMS,
		ToMS:            replay.ToMS,
		Symbols:         replay.Symbols,
		Scanned:         replay.Scanned,
		Candidates:      replay.Candidates,
		Ready:           replay.Ready,
		Alerts:          replay.Alerts,
		Trades:          int(metrics.Trades),
		Wins:            metrics.Wins,
		Losses:          metrics.Losses,
		WinRatePPM:      metrics.WinRatePPM,
		NetPnLMicro:     metrics.NetPnLMicro,
		NetRPPM:         metrics.NetRPPM,
		ExpectancyR:     metrics.ExpectancyR,
		ProfitFactorPPM: metrics.ProfitFactor,
		MaxDrawdownPPM:  metrics.MaxDrawdown,
		StartEquity:     cfg.Book.StartEquityMicro,
		FinalEquity:     metrics.FinalEquity,
		MaxConcurrent:   metrics.MaxConcurrent,
		AvgHoldMS:       metrics.AvgHoldMS,
		MedianHoldMS:    MedianHold(replay.Book.Trades),
		Skips:           replay.Book.Skips,
		TradesDetail:    replay.Book.Trades,
		TopOpportunity:  top,
		Note:            "Shadow paper book only. No order was signed, sent or enabled. Historical funding is not charged.",
	}, nil
}

// OpportunityRow is one active opportunity for operator reports.
type OpportunityRow struct {
	Symbol   string `json:"symbol"`
	Side     string `json:"side"`
	Kind     string `json:"kind"`
	Phase    string `json:"phase"`
	State    State  `json:"state"`
	Score    int64  `json:"score"`
	FirstMS  int64  `json:"first_ms"`
	LastMS   int64  `json:"last_ms"`
	ExpireMS int64  `json:"expire_ms"`
}

// ListOpportunities returns the active rows from a store.
func ListOpportunities(ctx context.Context, store *Store) ([]OpportunityRow, error) {
	active, err := store.Active(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]OpportunityRow, 0, len(active))
	for _, row := range active {
		rows = append(rows, OpportunityRow{
			Symbol: row.Symbol, Side: row.Side, Kind: row.Kind, Phase: row.Phase,
			State: row.State, Score: row.Score, FirstMS: row.FirstMS, LastMS: row.LastMS, ExpireMS: row.ExpireMS,
		})
	}
	return rows, nil
}
