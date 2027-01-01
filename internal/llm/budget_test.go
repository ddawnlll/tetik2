package llm

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestPlanCostModelSeparatesQuotaFromCashWithoutDoubleCharging(t *testing.T) {
	// OpenCode Go style subscription: $20/month verified, shared 25% with Tetik,
	// $100 nominal included quota.
	model := PlanCostModel{
		PlanName:                    "opencode-go",
		MonthlySubscriptionMicroUSD: 20_000_000,
		SubscriptionVerified:        true,
		IncludedQuotaMicroUSD:       100_000_000,
		SharedWorkloadSharePPM:      250_000, // 25% fair share -> $5/month = 5_000_000 micro-USD
		OverageRatePPM:              1_000_000,
	}

	// Case 1: Nominal usage ($15) strictly inside included quota ($100) over 30/30 days.
	// Marginal cash cost MUST be 0 (never double-charged as $15 token spend + $5 subscription!).
	b1, err := model.Account(15_000_000, 30, 30)
	if err != nil {
		t.Fatal(err)
	}
	if b1.NominalQuotaUsedMicroUSD != 15_000_000 || b1.IncludedQuotaUsedMicroUSD != 15_000_000 || b1.OverageQuotaMicroUSD != 0 {
		t.Fatalf("unexpected quota split: %+v", b1)
	}
	if b1.QuotaUtilizationPPM != 150_000 {
		t.Fatalf("utilization = %d, want 150000 (15%%)", b1.QuotaUtilizationPPM)
	}
	if b1.MarginalCashCostMicroUSD != 0 {
		t.Fatalf("included usage double-charged as marginal cash: %d", b1.MarginalCashCostMicroUSD)
	}
	if b1.AmortizedPlanCostMicroUSD != 5_000_000 || b1.FullAttributedCashMicroUSD != 5_000_000 || !b1.SubscriptionVerified {
		t.Fatalf("amortized/full cash wrong: %+v", b1)
	}

	// Case 2: Nominal usage ($112) exceeds included quota by $12 over 15/30 days.
	// Marginal cash = $12; amortized fair share = $2.50; full attributed = $14.50.
	b2, err := model.Account(112_000_000, 15, 30)
	if err != nil {
		t.Fatal(err)
	}
	if b2.IncludedQuotaUsedMicroUSD != 100_000_000 || b2.OverageQuotaMicroUSD != 12_000_000 {
		t.Fatalf("overage quota split wrong: %+v", b2)
	}
	if b2.MarginalCashCostMicroUSD != 12_000_000 || b2.AmortizedPlanCostMicroUSD != 2_500_000 || b2.FullAttributedCashMicroUSD != 14_500_000 {
		t.Fatalf("overage cash breakdown wrong: %+v", b2)
	}

	// Case 3: Pay-as-you-go direct API (no subscription, 0 included quota): all usage is marginal cash.
	direct := PlanCostModel{PlanName: "deepseek-direct", IncludedQuotaMicroUSD: 0}
	b3, err := direct.Account(1_512_000, 30, 30)
	if err != nil {
		t.Fatal(err)
	}
	if b3.MarginalCashCostMicroUSD != 1_512_000 || b3.AmortizedPlanCostMicroUSD != 0 || b3.FullAttributedCashMicroUSD != 1_512_000 {
		t.Fatalf("direct payg wrong: %+v", b3)
	}

	// Case 4: Reject invalid inputs fail-closed.
	if _, err := model.Account(-1, 30, 30); err == nil {
		t.Fatal("accepted negative usage")
	}
	if _, err := model.Account(100, 30, 0); err == nil {
		t.Fatal("accepted zero billing cycle")
	}
	badShare := model
	badShare.SharedWorkloadSharePPM = 1_000_001
	if _, err := badShare.Account(100, 30, 30); err == nil {
		t.Fatal("accepted workload share > 100%")
	}
}

func TestPlanCostModelAccountFromDB(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE budget (ts_ms INTEGER NOT NULL, provider TEXT NOT NULL, model TEXT NOT NULL, cost_micro_usd INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if _, err := db.Exec(`INSERT INTO budget VALUES (?,?,?,?),(?,?,?,?)`,
		t0.Add(time.Hour).UnixMilli(), "opencode-go", "deepseek-v4.1-flash", 4_000_000,
		t0.Add(24*time.Hour).UnixMilli(), "opencode-go", "muse-ember-1.1", 6_000_000,
	); err != nil {
		t.Fatal(err)
	}
	m := PlanCostModel{
		PlanName:                    "opencode-go",
		MonthlySubscriptionMicroUSD: 0,
		SubscriptionVerified:        false,
		IncludedQuotaMicroUSD:       100_000_000,
	}
	got, err := m.AccountFromDB(t.Context(), db, "opencode-go", t0, t0.Add(10*24*time.Hour), 30)
	if err != nil {
		t.Fatal(err)
	}
	if got.NominalQuotaUsedMicroUSD != 10_000_000 || got.MarginalCashCostMicroUSD != 0 || got.SubscriptionVerified {
		t.Fatalf("unexpected DB cost breakdown: %+v", got)
	}
}

func TestCallBudgetCountsCalls(t *testing.T) {
	for _, bad := range [][3]int64{{0, 10, 10}, {10, 5, 20}, {10, 20, 5}, {-1, 10, 10}} {
		if _, err := CallBudget("p", bad[0], bad[1], bad[2]); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "calls.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE budget (ts_ms INTEGER, provider TEXT, model TEXT, cost_micro_usd INTEGER)`); err != nil {
		t.Fatal(err)
	}
	b, err := CallBudget("p", 10, 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	now := time.UnixMilli(1_800_000_000_000)
	add := func(provider string, n int) {
		for range n {
			if _, err := db.Exec(`INSERT INTO budget VALUES(?,?,'m',0)`, now.UnixMilli(), provider); err != nil {
				t.Fatal(err)
			}
		}
	}
	add("other", 50)
	for _, step := range []struct {
		calls int
		want  Pressure
	}{{6, BudgetOK}, {1, BudgetWarn}, {2, BudgetSlow}, {1, BudgetExhausted}} {
		add("p", step.calls)
		if got, err := b.Level(t.Context(), db, now); err != nil || got != step.want {
			t.Fatalf("level=%s err=%v, want %s", got, err, step.want)
		}
	}
}
