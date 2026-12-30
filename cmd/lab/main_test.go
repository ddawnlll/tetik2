package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tetik/internal/guard"
	"tetik/internal/moe"
	"tetik/internal/radar"
	"tetik/internal/runtime"
	"tetik/internal/sim"
)

func runJSONCmd(t *testing.T, subcmd string, payload any) (int, string, string) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	code := run([]string{subcmd}, bytes.NewReader(raw), &out, &errBuf)
	return code, out.String(), errBuf.String()
}

func TestLabCLIFeasibilitySingleBatchAndFileIO(t *testing.T) {
	in := guard.FeasibilityInput{
		BalanceMicroUSDT: 20_000_000,
		RiskPct:          3_000_000,
		Leverage:         20,
		EntryTicks:       1_000_000,
		StopTicks:        995_500, // 45 bps stop -> feasible on 20 USDT @ 100k BTC
		ATR15Ticks:       3_000,
		Kind:             "post_only",
		Fees:             guard.FeeSchedule{MakerBPS: 2, TakerBPS: 5},
		StopSlippageBPS:  2,
	}
	code, out, errStr := runJSONCmd(t, "feasibility", in)
	if code != 0 {
		t.Fatalf("feasibility failed (%d): %s", code, errStr)
	}
	var rep guard.FeasibilityReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("decode feasibility report: %v\n%s", err, out)
	}
	if !rep.Feasible || rep.MaxLots != 1 || rep.CanPartialThird {
		t.Fatalf("unexpected feasibility report: %+v", rep)
	}

	// File --in / --out batch mode + determinism.
	dir := t.TempDir()
	inPath := filepath.Join(dir, "in.json")
	outPath := filepath.Join(dir, "out.json")
	batchRaw, _ := json.Marshal(feasibilityInput{Cases: []guard.FeasibilityInput{in}})
	if err := os.WriteFile(inPath, batchRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if rc := run([]string{"feasibility", "--in", inPath, "--out", outPath}, strings.NewReader(""), &bytes.Buffer{}, &stderr); rc != 0 {
		t.Fatalf("file mode failed (%d): %s", rc, stderr.String())
	}
	got1, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got1), `"feasible": true`) {
		t.Fatalf("unexpected batch file output: %s", string(got1))
	}

	// Unknown JSON field must fail closed.
	var errBuf bytes.Buffer
	if rc := run([]string{"feasibility"}, strings.NewReader(`{"unknown_field":1}`), &bytes.Buffer{}, &errBuf); rc == 0 {
		t.Fatal("accepted unknown field in feasibility JSON")
	}
}

func TestLabCLIExp005Exp006Exp007CalibrateAndABCompare(t *testing.T) {
	// 1. exp005 (fill quality & pre-fill adverse flow cancel)
	t0 := int64(1_800_000_000_000)
	bars005 := []sim.Bar{
		{OpenMS: t0, CloseMS: t0 + 60_000, Open: 702_000, High: 703_000, Low: 701_000, Close: 701_500, VolumeE8: 1000, TakerBuyVolE8: 100, HasTakerBuyVol: true},
		{OpenMS: t0 + 60_000, CloseMS: t0 + 120_000, Open: 701_000, High: 701_500, Low: 699_000, Close: 699_500, VolumeE8: 1000, TakerBuyVolE8: 200, HasTakerBuyVol: true},
		{OpenMS: t0 + 120_000, CloseMS: t0 + 180_000, Open: 699_500, High: 700_000, Low: 694_000, Close: 694_500, VolumeE8: 1000, TakerBuyVolE8: 200, HasTakerBuyVol: true},
	}
	ord005 := sim.Order{Side: sim.Long, Kind: sim.KindPostOnly, Lots: 1, Entry: 700_000, Stop: 695_000, Target: 710_000, SignalMS: t0}
	code, out, errStr := runJSONCmd(t, "exp005", exp005Input{
		Orders:       []sim.Order{ord005},
		BarSeries:    [][]sim.Bar{bars005},
		CancelPolicy: sim.CancelPolicy{MinAgeMS: 60_000, MaxAdverseFlowImbPPM: -500_000},
	})
	if code != 0 {
		t.Fatalf("exp005 failed (%d): %s", code, errStr)
	}
	var rep005 sim.FillQualityReport
	if err := json.Unmarshal([]byte(out), &rep005); err != nil {
		t.Fatal(err)
	}
	if rep005.EligibleSignals != 1 || rep005.BaselineFilled != 1 || rep005.PolicyCanceled != 1 || rep005.IncrementalNetPerSignalMicro <= 0 {
		t.Fatalf("unexpected exp005 report: %+v", rep005)
	}

	// 2. exp006 (RS + volatility compression breakout; empty/insufficient universe returns empty array cleanly)
	code, out, errStr = runJSONCmd(t, "exp006", exp006Input{
		AltHourly: map[string][]radar.Bar{},
		BTCHourly: []radar.Bar{},
	})
	if code != 0 || !strings.Contains(out, `"candidates": []`) {
		t.Fatalf("exp006 failed (%d): out=%s err=%s", code, out, errStr)
	}

	// 3. exp007 (exit policy comparison: fixed_2r vs atr_trailing)
	bars007 := make([]sim.Bar, 0, 30)
	for i := 0; i < 30; i++ {
		px := int64(700_000 + i*1_500)
		bars007 = append(bars007, sim.Bar{
			OpenMS:  t0 + int64(i)*60_000,
			CloseMS: t0 + int64(i+1)*60_000,
			Open:    px,
			High:    px + 2_000,
			Low:     px - 1_000,
			Close:   px + 1_500,
		})
	}
	// Final drop to trigger ATR trailing stop.
	bars007 = append(bars007, sim.Bar{
		OpenMS:  t0 + 30*60_000,
		CloseMS: t0 + 31*60_000,
		Open:    745_000,
		High:    745_000,
		Low:     700_000,
		Close:   700_000,
	})
	ord007 := sim.Order{Side: sim.Long, Kind: sim.KindMarket, Lots: 3, Entry: 700_000, Stop: 695_000, SignalMS: t0}
	code, out, errStr = runJSONCmd(t, "exp007", exp007Input{
		Orders:    []sim.Order{ord007},
		BarSeries: [][]sim.Bar{bars007},
		Policies: []sim.TrailingConfig{
			{Policy: sim.ExitFixed2R},
			{Policy: sim.ExitATRTrailing, ATRPeriod: 5, ATRMultPPM: 2_000_000},
		},
	})
	if code != 0 {
		t.Fatalf("exp007 failed (%d): %s", code, errStr)
	}
	var wrap007 struct {
		Reports []sim.PolicyComparisonReport `json:"reports"`
	}
	if err := json.Unmarshal([]byte(out), &wrap007); err != nil || len(wrap007.Reports) != 2 || wrap007.Reports[0].Trades != 1 || wrap007.Reports[1].Trades != 1 {
		t.Fatalf("unexpected exp007 output: %s err=%v", out, err)
	}

	// 4. calibrate (empirical + logistic regression)
	code, out, errStr = runJSONCmd(t, "calibrate", calibrateInput{
		History: []radar.HistoricalOutcome{
			{Filled: true, OutcomeKind: "target", NetRPPM: 2_500_000, HoldMS: 3_600_000},
			{Filled: true, OutcomeKind: "stop", NetRPPM: -1_000_000, HoldMS: 1_800_000},
			{Filled: false},
		},
		PriorAlpha:         1.0,
		RiskMicroUSDT:      600_000,
		ModelCostMicroUSDT: 2_000,
		TrainFeatures:      [][]float64{{0.1}, {0.2}, {0.8}, {0.9}},
		TrainLabels:        []bool{false, false, true, true},
		EvalFeatures:       [][]float64{{0.15}, {0.85}},
		L2:                 0.01,
		Epochs:             100,
		LR:                 0.2,
	})
	if code != 0 {
		t.Fatalf("calibrate failed (%d): %s", code, errStr)
	}
	var calOut struct {
		Empirical   radar.EmpiricalEstimate `json:"empirical"`
		EV          int64                   `json:"expected_value_micro_usdt"`
		Predictions []float64               `json:"predictions"`
	}
	if err := json.Unmarshal([]byte(out), &calOut); err != nil || calOut.Empirical.SampleSize != 3 || len(calOut.Predictions) != 2 || calOut.Predictions[1] <= calOut.Predictions[0] {
		t.Fatalf("unexpected calibrate output: %s err=%v", out, err)
	}

	// 5. ab-compare (with stress section)
	stress := runtime.DefaultStressConfig()
	code, out, errStr = runJSONCmd(t, "ab-compare", abCompareInput{
		Candidates: []runtime.ComparisonCandidate{
			{
				ID: "c1", Symbol: "ETHUSDT", DayUTC: 1000,
				Order: sim.Order{Side: sim.Long, Kind: sim.KindMarket, Lots: 1, Entry: 700_000, Stop: 695_000, Target: 710_000, SignalMS: t0},
				Bars: []sim.Bar{
					{OpenMS: t0, CloseMS: t0 + 60_000, Open: 700_000, High: 701_000, Low: 699_500, Close: 700_500},
					{OpenMS: t0 + 60_000, CloseMS: t0 + 120_000, Open: 700_500, High: 711_000, Low: 700_000, Close: 710_500},
				},
			},
		},
		Decisions: map[runtime.PaperArm][]runtime.ArmDecision{
			runtime.ArmMechanical: {{Action: "approve", LatencyMS: 10}},
			runtime.ArmDeepSeek:   {{Action: "approve", ModelCostMicro: 2_000, LatencyMS: 120}},
		},
		Config: runtime.ABComparisonConfig{
			InitialEquityMicro: 20_000_000,
			Contract:           sim.DefaultContract(),
		},
		Stress: &stress,
	})
	if code != 0 {
		t.Fatalf("ab-compare failed (%d): %s", code, errStr)
	}
	var abOut struct {
		Arms         map[runtime.PaperArm]runtime.ArmReport `json:"arms"`
		StressedArms map[runtime.PaperArm]runtime.ArmReport `json:"stressed_arms"`
	}
	if err := json.Unmarshal([]byte(out), &abOut); err != nil || abOut.Arms[runtime.ArmMechanical].Filled != 1 || len(abOut.StressedArms) != 2 {
		t.Fatalf("unexpected ab-compare output: %s err=%v", out, err)
	}

	// 6. moe-parity offline risk-parity allocator
	code, out, errStr = runJSONCmd(t, "moe-parity", moeParityInput{
		Sleeves: []moe.RiskParitySleeve{
			{ID: "kyle_flow_mn", RealizedVolPPM: 180_000, BaseGrossPPM: 2_000_000},
			{ID: "broad_trend", RealizedVolPPM: 220_000, BaseGrossPPM: 2_000_000},
		},
		PortfolioRealizedVolPPM: 150_000,
		EquityMicro:             1_000_000_000,
		PeakEquityMicro:         1_000_000_000,
	})
	if code != 0 {
		t.Fatalf("moe-parity failed (%d): %s", code, errStr)
	}
	var mpOut moe.RiskParityAllocation
	if err := json.Unmarshal([]byte(out), &mpOut); err != nil || !mpOut.Approved || mpOut.ExpectedGrossPPM > 2_500_000 {
		t.Fatalf("unexpected moe-parity output: %s err=%v", out, err)
	}

	// 7. moe-paper-replay offline multi-symbol 3-arm paper comparator
	code, _, errStr = runJSONCmd(t, "moe-paper-replay", moePaperReplayInput{})
	if code == 0 {
		t.Fatalf("expected empty moe-paper-replay snapshots to fail closed")
	}
	if !strings.Contains(errStr, "at least one snapshot") {
		t.Fatalf("unexpected moe-paper-replay error: %s", errStr)
	}

	// 8. micro100-replay offline exact $100.00 USDT paper validator
	code, _, errStr = runJSONCmd(t, "micro100-replay", micro100ReplayInput{})
	if code == 0 {
		t.Fatalf("expected empty micro100-replay snapshots to fail closed")
	}
	if !strings.Contains(errStr, "at least one snapshot") {
		t.Fatalf("unexpected micro100-replay error: %s", errStr)
	}
}
