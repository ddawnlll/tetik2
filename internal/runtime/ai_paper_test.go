package runtime

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"testing"
	"time"

	"tetik/internal/arena"
	"tetik/internal/memory"
	"tetik/internal/moe"
)

func TestPaperGapProtectionOnlyAndStaleRefusal(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	mem, err := memory.Open(ctx, filepath.Join(dir, "paper.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer mem.Close()
	cfg := arena.DefaultConfig()
	cfg.StepHours = 1
	cfg.EnableDeepSeek = false
	cfg.EnableCouncil = false
	cfg.EnableMuse = false
	a := arena.New(cfg, mem, nil)
	const hour = 3600000
	now := time.Now().UTC().Truncate(time.Hour).UnixMilli()
	s := moe.MultiSymbolSnapshot{AsOfMS: now, FuturesFilters: map[string]moe.ExchangeSymbolFilter{}}
	for i := range 14 {
		sym := fmt.Sprintf("ASSET%dUSDT", i)
		if i == 0 {
			sym = "BTCUSDT"
		}
		bars := make([]moe.HourlyFlowBar, 730)
		for k := range bars {
			bars[k] = moe.HourlyFlowBar{OpenMS: now - int64(len(bars)-k)*hour, Open: 10, High: 11, Low: 9, Close: 10, QuoteVol: 1e7, TakerBuyQV: 5e6, HasTakerBuy: true}
		}
		s.Assets = append(s.Assets, moe.AssetFlowSnapshot{Symbol: sym, Bars: bars})
		s.FuturesFilters[sym] = moe.ExchangeSymbolFilter{MinNotionalUSD: 5, MinQty: .1, StepSize: .1}
	}
	s.AsOfMS -= hour
	if err := applyPaper(ctx, dir, a, nil, mem, s, io.Discard); err == nil {
		t.Fatal("stale feed")
	}
	s.AsOfMS = now
	a.LastAsOfMS = now - 2*hour
	a.RegistrySnap = a.Registry().Snapshot()
	arm := a.Arms[arena.ArmAlgoOptSlow]
	arm.Positions["BTCUSDT"] = moe.Micro100Position{Symbol: "BTCUSDT", Qty: 1, EntryPrice: 10, LastMarkPrice: 10, NotionalUSD: 10}
	arm.Stops = map[string]float64{"BTCUSDT": 8}
	s.Assets[0].Bars[728].Low = 7
	if err := mem.CommitPaper(ctx, 0, a.LastAsOfMS, func(*memory.Store) (any, any, error) { return a, paperReport(a), nil }); err != nil {
		t.Fatal(err)
	}
	if err := applyPaper(ctx, dir, a, nil, mem, s, io.Discard); err != nil {
		t.Fatal(err)
	}
	if a.StepsCompleted != 2 || arm.StopOutsCount != 1 || a.LastAsOfMS != now {
		t.Fatal("missed gap stop")
	}
	if err := applyPaper(ctx, dir, a, nil, mem, s, io.Discard); err == nil {
		t.Fatal("duplicate snapshot accepted")
	}
}
