package config_test

import (
	"path/filepath"
	"testing"
	"time"

	"tetik/internal/config"
	"tetik/internal/guard"
)

func TestLoadFeesFromShippedConfig(t *testing.T) {
	fees, err := config.LoadFees(filepath.Join("..", "..", "config"))
	if err != nil {
		t.Fatalf("LoadFees(config): %v", err)
	}
	if fees.MakerBPS != 2 || fees.TakerBPS != 5 {
		t.Fatalf("shipped fees = %+v, want {MakerBPS:2 TakerBPS:5}", fees)
	}
}

func TestParseFeesDefaultsCustomAndValidation(t *testing.T) {
	def, err := config.ParseFees([]byte("symbol = \"BTCUSDT\"\n"))
	if err != nil {
		t.Fatalf("ParseFees defaults: %v", err)
	}
	if def.MakerBPS != 2 || def.TakerBPS != 5 {
		t.Fatalf("defaults = %+v, want {MakerBPS:2 TakerBPS:5}", def)
	}

	custom, err := config.ParseFees([]byte("[fees]\nmaker_bps = 4\ntaker_bps = 8\n"))
	if err != nil {
		t.Fatalf("ParseFees custom: %v", err)
	}
	if custom.MakerBPS != 4 || custom.TakerBPS != 8 {
		t.Fatalf("custom = %+v, want {MakerBPS:4 TakerBPS:8}", custom)
	}

	// Non-default schedule changes the preflight fee_to_risk decision for a 3,000-tick stop
	// (risk = 300_000 micro-USDT, notional = 70_000_000 micro-USDT):
	// at default 2+5=7 bps -> fee 49_000 / 300_000 = 16.3% <= 20% (allow);
	// at custom 4+8=12 bps -> fee 84_000 / 300_000 = 28.0% > 20% (deny).
	now := time.UnixMilli(1_760_000_000_000)
	order := guard.Order{Direction: 1, Lots: 1, Entry: 700_000, Stop: 697_000, Leverage: 5, Kind: "limit"}
	var pfDef, pfCustom guard.Preflight
	if v := pfDef.Grant(order, guard.PreflightView{Version: 1, ATR15Ticks: 1, Fees: def}, now); !v.Allowed() {
		t.Fatalf("default fees unexpectedly denied: %+v", v)
	}
	if v := pfCustom.Grant(order, guard.PreflightView{Version: 1, ATR15Ticks: 1, Fees: custom}, now); v.Clause != "fee_to_risk_high" {
		t.Fatalf("custom 4/8 bps fees verdict = %+v, want fee_to_risk_high", v)
	}

	if _, err := config.ParseFees([]byte("[fees]\nmaker_bps = -1\n")); err == nil {
		t.Fatal("expected error for negative maker_bps")
	}
	if _, err := config.ParseFees([]byte("[fees]\ntaker_bps = 10001\n")); err == nil {
		t.Fatal("expected error for out-of-range taker_bps")
	}
}
