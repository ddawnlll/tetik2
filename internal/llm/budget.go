package llm

import (
	"context"
	"database/sql"
	"errors"
	"math/big"
	"time"
)

// Prices are denominated in micro-USD per million tokens.
type Prices struct {
	Input, Cache, Output uint64
	PeakMultiplier       uint64
}

// Cost calculates one call's cost without float arithmetic, rounding to nearest.
func (p Prices) Cost(input, cache, output uint64, peak bool) (int64, error) {
	if cache > input {
		return 0, errors.New("cached tokens exceed input tokens")
	}
	n := new(big.Int)
	for _, part := range [][2]uint64{{input - cache, p.Input}, {cache, p.Cache}, {output, p.Output}} {
		n.Add(n, new(big.Int).Mul(new(big.Int).SetUint64(part[0]), new(big.Int).SetUint64(part[1])))
	}
	if peak {
		n.Mul(n, new(big.Int).SetUint64(max(p.PeakMultiplier, 1)))
	}
	n.Add(n, big.NewInt(500_000))
	n.Quo(n, big.NewInt(1_000_000))
	if !n.IsInt64() {
		return 0, errors.New("model cost overflow")
	}
	return n.Int64(), nil
}

// Pressure is the highest consumption level of any rolling provider window.
type Pressure string

const (
	BudgetOK        Pressure = "ok"
	BudgetWarn      Pressure = "warn"
	BudgetSlow      Pressure = "slow"
	BudgetMin       Pressure = "min"
	BudgetExhausted Pressure = "exhausted"
)

// Window caps spending over its trailing interval in micro-USD.
type Window struct {
	Span  time.Duration
	Limit int64
}

// Budget reads durable usage, so a restart cannot clear pressure.
type Budget struct {
	Provider                 string
	Windows                  [3]Window
	WarnPct, SlowPct, MinPct int64
}

// DefaultBudget represents the reference $100 monthly provider allowance.
func DefaultBudget() Budget {
	return Budget{"opencode-go", [3]Window{{5 * time.Hour, 20_000_000}, {7 * 24 * time.Hour, 50_000_000}, {30 * 24 * time.Hour, 100_000_000}}, 70, 85, 95}
}

// Level reads one consistent snapshot and returns exhausted on unreadable usage.
func (b Budget) Level(ctx context.Context, db *sql.DB, now time.Time) (Pressure, error) {
	if db == nil || b.Provider == "" || b.WarnPct <= 0 || b.WarnPct >= b.SlowPct || b.SlowPct >= b.MinPct || b.MinPct >= 100 {
		return BudgetExhausted, errors.New("invalid budget")
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return BudgetExhausted, err
	}
	defer tx.Rollback()
	highest := 0
	for _, w := range b.Windows {
		if w.Span <= 0 || w.Limit <= 0 {
			return BudgetExhausted, errors.New("invalid budget window")
		}
		var spent int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(cost_micro_usd),0) FROM budget WHERE provider=? AND ts_ms>?`, b.Provider, now.Add(-w.Span).UnixMilli()).Scan(&spent); err != nil || spent < 0 {
			if err == nil {
				err = errors.New("invalid model usage")
			}
			return BudgetExhausted, err
		}
		if spent >= w.Limit {
			return BudgetExhausted, nil
		}
		pct := new(big.Int).Mul(big.NewInt(spent), big.NewInt(100))
		pct.Quo(pct, big.NewInt(w.Limit))
		switch p := pct.Int64(); {
		case p >= b.MinPct:
			highest = max(highest, 3)
		case p >= b.SlowPct:
			highest = max(highest, 2)
		case p >= b.WarnPct:
			highest = max(highest, 1)
		}
	}
	return [...]Pressure{BudgetOK, BudgetWarn, BudgetSlow, BudgetMin}[highest], nil
}
