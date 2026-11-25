package operator

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type configGoldenFile struct {
	Cases []struct {
		Name      string            `json:"name"`
		Overrides map[string]string `json:"overrides"`
		OK        bool              `json:"ok"`
		Error     string            `json:"error"`
		Envelope  *struct {
			Symbol                   string   `json:"symbol"`
			MarginMode               string   `json:"margin_mode"`
			PositionMode             string   `json:"position_mode"`
			MaxLeverage              uint32   `json:"max_leverage"`
			CrashStopFractionOfLiq   float64  `json:"crash_stop_fraction_of_liq"`
			DailyLossBreakerPct      float64  `json:"daily_loss_breaker_pct"`
			MaintenanceMarginRate    *float64 `json:"maintenance_margin_rate"`
			MaxPriceAgeMS            uint64   `json:"max_price_age_ms"`
			PolicyChangeRequiresFlat bool     `json:"policy_change_requires_flat"`
		} `json:"envelope"`
	} `json:"cases"`
}

func TestRustGoldenConfigCases(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "rust", "config_cases.json"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var g configGoldenFile
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatalf("unmarshal golden: %v", err)
	}
	shippedDir := filepath.Join("..", "..", "config")

	for _, tc := range g.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range shipped {
				data, err := os.ReadFile(filepath.Join(shippedDir, name))
				if err != nil {
					t.Fatalf("read shipped %s: %v", name, err)
				}
				if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
					t.Fatalf("write %s: %v", name, err)
				}
			}
			for name, content := range tc.Overrides {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
					t.Fatalf("write override %s: %v", name, err)
				}
			}
			_, err := validateConfig(dir)
			if tc.OK && err != nil {
				t.Errorf("validateConfig failed unexpectedly: %v", err)
			}
			if !tc.OK && err == nil {
				t.Errorf("validateConfig succeeded, want rejection (Rust error: %s)", tc.Error)
			}
		})
	}
}
