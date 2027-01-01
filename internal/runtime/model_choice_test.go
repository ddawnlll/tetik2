package runtime

import (
	"testing"
	"time"

	cfg "tetik/internal/config"
	"tetik/internal/llm"
)

func TestTraderAppliesTheOwnersModelChoice(t *testing.T) {
	t.Setenv("GEMINI_GATEWAY_KEY", "test")
	t.Setenv("OPENCODE_GO_API_KEY", "")
	root := t.TempDir()
	s := &shadow{role: "trader", model: "gemini-neon", reasoningEffort: "high", now: time.Now, modelFailures: 2, modelRetryAt: time.Now().Add(time.Hour),
		thread: []llm.Message{{Role: "system"}, {Role: "user"}}, choice: &modelSwitch{config: "../../config", root: root, id: "trader"}}
	s.refreshModel()
	if s.model != "gemini-neon" || s.client != nil {
		t.Fatal("changed without a choice")
	}
	pick := func(model, effort string) {
		t.Helper()
		if err := cfg.WriteModelChoices(root, map[string]cfg.ModelChoice{"trader": {Model: model, Effort: effort}}); err != nil {
			t.Fatal(err)
		}
		s.refreshModel()
	}
	pick("gemini-helium", "low")
	if s.model != "gemini-helium" || s.reasoningEffort != "low" || s.client == nil || s.budget.Provider != "gemini-app" || !s.modelRetryAt.IsZero() || len(s.thread) != 1 {
		t.Fatalf("not applied: %s %s %+v", s.model, s.reasoningEffort, s.budget)
	}
	pick("unknown", "low")
	if s.model != "gemini-helium" || s.choice.refused == "" {
		t.Fatal("an unknown model must be refused")
	}
	pick("deepseek-v4.1-flash", "high") // no key in this process
	if s.model != "gemini-helium" || s.choice.refused == "" {
		t.Fatal("a model without a key must be refused")
	}
}
