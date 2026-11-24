package operator

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"time"

	"tetik/internal/fixed"
	"tetik/internal/ledger"
)

// ledgerStateView mirrors the reference top strip. Fields the Go process cannot
// observe are returned as their documented defaults, and `unavailable` names
// them so a dashboard never presents an absent measurement as a real one.
type ledgerStateView struct {
	Mode             string        `json:"mode"`
	Halted           bool          `json:"halted"`
	Agent            agentView     `json:"agent"`
	Position         *positionView `json:"position"`
	BalanceMicroUSDT int64         `json:"balance_micro_usdt"`
	OpenEpisodes     int64         `json:"open_episodes"`
	Unavailable      []string      `json:"unavailable"`
}

type agentView struct {
	ThreadTokens int    `json:"thread_tokens"`
	CompactAt    int    `json:"compact_at"`
	BudgetLevel  string `json:"budget_level"`
	Condition    string `json:"condition"`
	LastWake     string `json:"last_wake"`
	Halted       bool   `json:"halted"`
}

type positionView struct {
	Side                *string `json:"side"`
	Lots                int64   `json:"lots"`
	Entry               *string `json:"entry"`
	Stop                *string `json:"stop"`
	Target              *string `json:"target"`
	UnrealizedMicroUSDT int64   `json:"unrealized_micro_usdt"`
}

type systemView struct {
	Feed        string   `json:"feed"`
	LedgerBytes int64    `json:"ledger_bytes"`
	LLM         string   `json:"llm"`
	ClockSkewMS int64    `json:"clock_skew_ms"`
	EventCount  int64    `json:"event_count"`
	LastEvent   *string  `json:"last_event"`
	Unavailable []string `json:"unavailable"`
}

type shadowSnapshot struct {
	Mode    string `json:"mode"`
	Account struct {
		Wallet int64 `json:"wallet_micro_usdt"`
	} `json:"account"`
	Position *struct {
		Side       string `json:"side"`
		Lots       int64  `json:"qty_lots"`
		EntryTicks int64  `json:"entry_ticks"`
		Unrealized int64  `json:"unrealized_micro_usdt"`
	} `json:"position"`
	Guard struct {
		Halted bool `json:"halted"`
	} `json:"guard"`
	Feed struct {
		Stale bool   `json:"stale"`
		Gaps  uint64 `json:"gaps"`
	} `json:"feed"`
}

func readShadowSnapshot(view shadowView) (shadowSnapshot, bool) {
	var snap shadowSnapshot
	if !view.Available || json.Unmarshal(view.State, &snap) != nil {
		return snap, false
	}
	return snap, true
}

func statePanel(ctx context.Context, read *ledger.DB, shadow shadowView) (ledgerStateView, error) {
	out := ledgerStateView{Mode: "paper", Unavailable: []string{"agent.thread_tokens", "agent.compact_at", "agent.budget_level", "agent.condition", "agent.last_wake", "position.stop", "position.target"}}
	snap, hasShadow := readShadowSnapshot(shadow)
	if hasShadow && snap.Mode != "" {
		out.Mode = snap.Mode
	}
	if hasShadow {
		out.BalanceMicroUSDT = snap.Account.Wallet
		out.Halted = snap.Guard.Halted
		if p := snap.Position; p != nil {
			side := p.Side
			entry := fixed.Format(p.EntryTicks, 1)
			out.Position = &positionView{Side: &side, Lots: p.Lots, Entry: &entry, UnrealizedMicroUSDT: p.Unrealized}
		}
		if !shadow.Fresh {
			out.Unavailable = append(out.Unavailable, "shadow_state_stale")
		}
	} else {
		var balance sql.NullInt64
		if err := read.SQL().QueryRowContext(ctx, `SELECT close_micro_usd FROM daily_balances ORDER BY day DESC LIMIT 1`).Scan(&balance); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
		if balance.Valid && balance.Int64 > 0 {
			out.BalanceMicroUSDT = balance.Int64
		}
	}
	halt, err := read.OwnerHalt(ctx)
	if err != nil {
		return out, err
	}
	out.Halted = out.Halted || halt == ledger.OwnerHaltHalted
	out.Agent.Halted = out.Halted
	if err := read.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM episodes WHERE closed_ms IS NULL`).Scan(&out.OpenEpisodes); err != nil {
		return out, err
	}
	return out, nil
}

func systemPanel(ctx context.Context, read *ledger.DB, shadow shadowView) (systemView, error) {
	out := systemView{Feed: "missing", LLM: "not_measured", Unavailable: []string{"clock_skew_ms", "llm"}}
	if info, err := os.Stat(read.Path()); err == nil && info.Mode().IsRegular() {
		out.LedgerBytes = info.Size()
	}
	if err := read.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM events`).Scan(&out.EventCount); err != nil {
		return out, err
	}
	var kind string
	err := read.SQL().QueryRowContext(ctx, `SELECT kind FROM events ORDER BY id DESC LIMIT 1`).Scan(&kind)
	if err == nil {
		out.LastEvent = &kind
	} else if !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	if snap, ok := readShadowSnapshot(shadow); ok {
		switch {
		case snap.Feed.Stale:
			out.Feed = "stale"
		case snap.Feed.Gaps != 0:
			out.Feed = "degraded"
		default:
			out.Feed = "live"
		}
	}
	return out, nil
}

func shadowFor(path string, now time.Time) shadowView {
	if path == "" {
		return shadowView{}
	}
	view, _ := shadowStatus(path, now.UnixMilli())
	return view
}
