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

// Window caps use over its trailing interval: micro-USD, or calls for a budget
// with CountCalls.
type Window struct {
	Span  time.Duration
	Limit int64
}

// Budget reads durable usage, so a restart cannot clear pressure.
type Budget struct {
	Provider                 string
	Windows                  [3]Window
	WarnPct, SlowPct, MinPct int64
	// CountCalls limits recorded calls instead of money, for a flat subscription
	// whose reported tokens are only estimates.
	CountCalls bool
}

// DefaultBudget represents the reference $100 monthly provider allowance.
func DefaultBudget() Budget {
	return Budget{"opencode-go", [3]Window{{5 * time.Hour, 20_000_000}, {7 * 24 * time.Hour, 50_000_000}, {30 * 24 * time.Hour, 100_000_000}}, 70, 85, 95, false}
}

// CallBudget caps the number of recorded calls in the same three windows.
func CallBudget(provider string, fiveHours, week, month int64) (Budget, error) {
	if provider == "" || fiveHours <= 0 || week < fiveHours || month < week {
		return Budget{}, errors.New("invalid model call limits")
	}
	return Budget{provider, [3]Window{{5 * time.Hour, fiveHours}, {7 * 24 * time.Hour, week}, {30 * 24 * time.Hour, month}}, 70, 85, 95, true}, nil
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
	query := `SELECT COALESCE(SUM(cost_micro_usd),0) FROM budget WHERE provider=? AND ts_ms>?`
	if b.CountCalls {
		query = `SELECT COUNT(*) FROM budget WHERE provider=? AND ts_ms>?`
	}
	highest := 0
	for _, w := range b.Windows {
		if w.Span <= 0 || w.Limit <= 0 {
			return BudgetExhausted, errors.New("invalid budget window")
		}
		var spent int64
		if err := tx.QueryRowContext(ctx, query, b.Provider, now.Add(-w.Span).UnixMilli()).Scan(&spent); err != nil || spent < 0 {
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

// PlanCostModel separates provider quota consumption from actual cash cost
// (Section 5). Included subscription quota has zero marginal cash cost until
// overage begins; included usage must never be double-charged as marginal
// token spend. SubscriptionVerified must be set true only when backed by an
// actual invoice or explicit owner input, never from a hardcoded estimate.
type PlanCostModel struct {
	PlanName                    string `json:"plan_name"`
	MonthlySubscriptionMicroUSD int64  `json:"monthly_subscription_micro_usd"`
	SubscriptionVerified        bool   `json:"subscription_verified"`
	IncludedQuotaMicroUSD       int64  `json:"included_quota_micro_usd"`
	SharedWorkloadSharePPM      int64  `json:"shared_workload_share_ppm"` // 0..1_000_000 (e.g. 250_000 = 25% fair share)
	OverageRatePPM              int64  `json:"overage_rate_ppm"`          // default 1_000_000 (1.0x nominal overage)
}

// CostBreakdown reports nominal quota consumption separately from marginal cash
// overage and fair-share amortized subscription cost in exact micro-USD.
type CostBreakdown struct {
	PlanName                   string `json:"plan_name"`
	NominalQuotaUsedMicroUSD   int64  `json:"nominal_quota_used_micro_usd"`
	IncludedQuotaUsedMicroUSD  int64  `json:"included_quota_used_micro_usd"`
	OverageQuotaMicroUSD       int64  `json:"overage_quota_micro_usd"`
	QuotaUtilizationPPM        int64  `json:"quota_utilization_ppm"`
	MarginalCashCostMicroUSD   int64  `json:"marginal_cash_cost_micro_usd"`
	AmortizedPlanCostMicroUSD  int64  `json:"amortized_plan_cost_micro_usd"`
	FullAttributedCashMicroUSD int64  `json:"full_attributed_cash_micro_usd"`
	SubscriptionVerified       bool   `json:"subscription_verified"`
}

// Account computes quota utilization, marginal cash overage, and fair-share
// amortized subscription cost for nominalUsageMicroUSD over periodDays of a
// billingCycleDays cycle using exact big.Int integer arithmetic.
func (m PlanCostModel) Account(nominalUsageMicroUSD, periodDays, billingCycleDays int64) (CostBreakdown, error) {
	var out CostBreakdown
	if nominalUsageMicroUSD < 0 || m.MonthlySubscriptionMicroUSD < 0 || m.IncludedQuotaMicroUSD < 0 ||
		m.SharedWorkloadSharePPM < 0 || m.SharedWorkloadSharePPM > 1_000_000 ||
		m.OverageRatePPM < 0 || periodDays < 0 || billingCycleDays <= 0 {
		return out, errors.New("invalid plan cost model parameters")
	}
	overageRate := m.OverageRatePPM
	if overageRate == 0 {
		overageRate = 1_000_000
	}

	out.PlanName = m.PlanName
	out.NominalQuotaUsedMicroUSD = nominalUsageMicroUSD
	out.SubscriptionVerified = m.SubscriptionVerified

	if nominalUsageMicroUSD <= m.IncludedQuotaMicroUSD {
		out.IncludedQuotaUsedMicroUSD = nominalUsageMicroUSD
		out.OverageQuotaMicroUSD = 0
	} else {
		out.IncludedQuotaUsedMicroUSD = m.IncludedQuotaMicroUSD
		out.OverageQuotaMicroUSD = nominalUsageMicroUSD - m.IncludedQuotaMicroUSD
	}

	if m.IncludedQuotaMicroUSD > 0 {
		util := new(big.Int).Mul(big.NewInt(nominalUsageMicroUSD), big.NewInt(1_000_000))
		util.Quo(util, big.NewInt(m.IncludedQuotaMicroUSD))
		if !util.IsInt64() {
			return out, errors.New("quota utilization overflow")
		}
		out.QuotaUtilizationPPM = util.Int64()
	}

	// Marginal cash cost is strictly zero while inside included quota; only
	// overage above IncludedQuotaMicroUSD incurs marginal cash spend (rounded up).
	if out.OverageQuotaMicroUSD > 0 {
		marg := new(big.Int).Mul(big.NewInt(out.OverageQuotaMicroUSD), big.NewInt(overageRate))
		marg.Add(marg, big.NewInt(999_999))
		marg.Quo(marg, big.NewInt(1_000_000))
		if !marg.IsInt64() {
			return out, errors.New("marginal cash cost overflow")
		}
		out.MarginalCashCostMicroUSD = marg.Int64()
	}

	// Fair-share amortized subscription cost over periodDays / billingCycleDays.
	if m.MonthlySubscriptionMicroUSD > 0 && m.SharedWorkloadSharePPM > 0 && periodDays > 0 {
		num := new(big.Int).Mul(big.NewInt(m.MonthlySubscriptionMicroUSD), big.NewInt(m.SharedWorkloadSharePPM))
		num.Mul(num, big.NewInt(periodDays))
		den := new(big.Int).Mul(big.NewInt(1_000_000), big.NewInt(billingCycleDays))
		num.Add(num, new(big.Int).Sub(den, big.NewInt(1)))
		num.Quo(num, den)
		if !num.IsInt64() {
			return out, errors.New("amortized subscription cost overflow")
		}
		out.AmortizedPlanCostMicroUSD = num.Int64()
	}

	full := new(big.Int).Add(big.NewInt(out.AmortizedPlanCostMicroUSD), big.NewInt(out.MarginalCashCostMicroUSD))
	if !full.IsInt64() {
		return out, errors.New("full attributed cost overflow")
	}
	out.FullAttributedCashMicroUSD = full.Int64()
	return out, nil
}

// AccountFromDB reads nominal provider spend from the budget table in [since, until]
// and returns the separated quota and cash cost breakdown.
func (m PlanCostModel) AccountFromDB(ctx context.Context, db *sql.DB, provider string, since, until time.Time, billingCycleDays int64) (CostBreakdown, error) {
	if db == nil || provider == "" || until.Before(since) || billingCycleDays <= 0 {
		return CostBreakdown{}, errors.New("invalid database cost accounting query")
	}
	var spent int64
	if err := db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(cost_micro_usd),0) FROM budget WHERE provider=? AND ts_ms>=? AND ts_ms<=?`,
		provider, since.UnixMilli(), until.UnixMilli(),
	).Scan(&spent); err != nil || spent < 0 {
		if err == nil {
			err = errors.New("invalid recorded model usage")
		}
		return CostBreakdown{}, err
	}
	days := int64(until.Sub(since) / (24 * time.Hour))
	if days == 0 && until.After(since) {
		days = 1
	}
	return m.Account(spent, days, billingCycleDays)
}
