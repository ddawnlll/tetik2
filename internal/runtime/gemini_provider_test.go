package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tetik/internal/ledger"
	"tetik/internal/llm"
)

func TestGeminiProviderNeedsCallLimitsAndCountsCalls(t *testing.T) {
	t.Setenv("GEMINI_GATEWAY_KEY", "fixture-key")
	dir := filepath.Join("..", "..", "config")
	for role, want := range map[string]string{"trader": "gemini-neon", "structure": "gemini-helium"} {
		model, _, _, _, budget, _, err := modelFromConfigForRole(dir, role)
		if err != nil || model != want || budget.Provider != "gemini-app" || !budget.CountCalls {
			t.Fatalf("%s: model=%s budget=%+v err=%v", role, model, budget, err)
		}
	}
	blob, err := os.ReadFile(filepath.Join(dir, "models.toml"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(blob), "max_calls", "ignored")
	broken := t.TempDir()
	if err := os.WriteFile(filepath.Join(broken, "models.toml"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, _, _, err := modelFromConfigForRole(broken, "trader"); err == nil {
		t.Fatal("started without call limits")
	}
	text = strings.Replace(string(blob), `provider = "gemini-app"`, `provider = "cliproxy"`, 1)
	if err := os.WriteFile(filepath.Join(broken, "models.toml"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, _, _, err := modelFromConfigForRole(broken, "trader"); err == nil {
		t.Fatal("accepted a provider without a budget")
	}

	db, err := ledger.Open(t.Context(), filepath.Join(t.TempDir(), "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	budget, err := llm.CallBudget("gemini-app", 1, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	s := &shadow{db: db, budget: budget}
	now := time.UnixMilli(1_800_000_000_000)
	reply := llm.Reply{Model: "gemini-neon"}
	if reason, err := s.recordUsage(t.Context(), now, reply, "sys"); err != nil || reason != "unavailable_usage" {
		t.Fatalf("unmeasured reply: reason=%q err=%v", reason, err)
	}
	reply.Usage.Input, reply.Usage.Output = 50_000, 900
	if reason, err := s.recordUsage(t.Context(), now, reply, "sys"); err != nil || reason != "" {
		t.Fatalf("reason=%q err=%v", reason, err)
	}
	var provider string
	var cost int64
	if err := db.SQL().QueryRow(`SELECT b.provider,b.cost_micro_usd+l.cost_micro_usd FROM budget b JOIN llm_steps l ON l.provider=b.provider`).Scan(&provider, &cost); err != nil || provider != "gemini-app" || cost != 0 {
		t.Fatalf("provider=%s cost=%d err=%v", provider, cost, err)
	}
	if level, err := budget.Level(t.Context(), db.SQL(), now); err != nil || level != llm.BudgetExhausted {
		t.Fatalf("level=%s err=%v", level, err)
	}
}

func TestPaperToolSchemasListRequiredFields(t *testing.T) {
	for _, raw := range paperTools() {
		if strings.Contains(string(raw), `"required":null`) {
			t.Errorf("a strict provider refuses this schema: %s", raw)
		}
	}
}
