package operator

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tetik/internal/config"
)

func TestModelChoiceAndStrategyPanels(t *testing.T) {
	root := t.TempDir()
	store, err := openCredentialStore(filepath.Join(root, "secrets"))
	if err != nil {
		t.Fatal(err)
	}
	i := 1 // gemini-app
	if err := store.set(credentialSpecs[i], testModelKey, ""); err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(root, "report.json")
	clock := func() time.Time { return time.UnixMilli(5_000) }
	h := consoleWithSetup(newConsoleAuth("tok", "", "", clock), "missing.json", clock, nil, nil, store, nil,
		(&modelPanel{config: "../../config", root: root, secrets: store}).serve, sweepPanel(report, report, clock))

	if w := callSetup(h, "GET", "/api/models", "", ""); w.Code != http.StatusUnauthorized {
		t.Fatal(w.Code)
	}
	w := callSetup(h, "GET", "/api/models", "tok", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "gemini-neon") || strings.Contains(w.Body.String(), "deepseek") || strings.Contains(w.Body.String(), testModelKey) {
		t.Fatal("only models with a stored key may be offered:", w.Code, w.Body)
	}
	for _, bad := range []string{`{"role":"trader","model":"deepseek-v4.1-flash","effort":"high"}`, `{"role":"core","model":"gemini-neon","effort":"high"}`, `{"role":"trader","model":"gemini-neon","effort":"x"}`, `{}`, `x`} {
		if w := callSetup(h, "POST", "/api/models", "tok", bad); w.Code != 400 {
			t.Fatal(bad, w.Code)
		}
	}
	if w := callSetup(h, "POST", "/api/models", "tok", `{"role":"trader","model":"gemini-helium","effort":"medium"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	got, err := config.ReadModelChoices(root)
	if err != nil || got["trader"] != (config.ModelChoice{Model: "gemini-helium", Effort: "medium"}) {
		t.Fatal(got, err)
	}

	if w := callSetup(h, "GET", "/api/strategy", "tok", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"available":false`) {
		t.Fatal(w.Code, w.Body)
	}
	if err := os.WriteFile(report, []byte(`{"updated_ms":4000,"wallet_micro_usdt":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := callSetup(h, "GET", "/api/strategy", "tok", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"age_ms":1000`) || !strings.Contains(w.Body.String(), `"trend":{`) {
		t.Fatal(w.Code, w.Body)
	}
}
