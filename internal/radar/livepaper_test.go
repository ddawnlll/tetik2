package radar

import (
	"context"
	"path/filepath"
	"testing"
)

const livePaperT0 int64 = 1_700_000_100_000 // aligned to five minutes

func livePaperPlan(nowMS int64) *TradePlan {
	plan := bookPlan(10_000_000_000, 9_500_000_000, 11_000_000_000)
	plan.EntryKind = EntryMarket
	plan.EntryValidMS = 0
	plan.AtMS = nowMS
	return &plan
}

func livePaperCandidate() Candidate {
	return Candidate{Symbol: "AAAUSDT", Side: Long, State: StateReady, Total: 70}
}

func livePaperReport(nowMS int64, price int64) *LiveReport {
	plan := livePaperPlan(nowMS)
	return &LiveReport{
		AtMS:   nowMS,
		Prices: map[string]int64{"AAAUSDT": price},
		Candidates: []LiveCandidate{{
			Candidate: livePaperCandidate(),
			Plan:      plan,
		}},
	}
}

func livePaperPosition() LivePaperPosition {
	return LivePaperPosition{
		ID: 1, Symbol: "AAAUSDT", Side: Long, Strategy: StrategyEarlyMove,
		EntryMS: 0, Entry: 10_000_000_000, QtyE8: 100_000_000,
		Stop: 9_500_000_000, Target: 11_000_000_000, RiskMicro: 5_000_000,
		CostPPM: 900, HoldMS: 8 * H1MS, LastBarMS: 0, Status: "open",
	}
}

func livePaperOrder() LivePaperOrder {
	return LivePaperOrder{
		ID: 1, Symbol: "AAAUSDT", Side: Long, Strategy: StrategyEarlyMove,
		CreatedMS: 0, ExpireMS: H1MS, Entry: 10_000_000_000, QtyE8: 100_000_000,
		Stop: 9_500_000_000, Target: 11_000_000_000, RiskMicro: 5_000_000,
		CostPPM: 900, HoldMS: 8 * H1MS,
	}
}

func TestLivePaperStopWinsInsideOneBar(t *testing.T) {
	bars := []Bar{
		bookBarRange(0, 10_000_000_000, 10_000_000_000, 9_900_000_000, 10_000_000_000),
		bookBarRange(M5MS, 10_100_000_000, 10_300_000_000, 9_400_000_000, 9_500_000_000),
		bookBarRange(2*M5MS, 9_500_000_000, 11_100_000_000, 9_500_000_000, 11_100_000_000),
	}
	position := livePaperPosition()
	exit, _ := walkLivePosition(&position, bars, 3*M5MS)
	if exit == nil || exit.reason != ExitStop || exit.price != 9_500_000_000 {
		t.Fatalf("exit = %+v", exit)
	}
}

func TestLivePaperTargetWhenStopIsNotTouched(t *testing.T) {
	bars := []Bar{
		bookBarRange(0, 10_000_000_000, 10_000_000_000, 9_900_000_000, 10_000_000_000),
		bookBarRange(M5MS, 10_100_000_000, 11_100_000_000, 10_000_000_000, 11_000_000_000),
	}
	position := livePaperPosition()
	exit, _ := walkLivePosition(&position, bars, 2*M5MS)
	if exit == nil || exit.reason != ExitTarget || exit.price != 11_000_000_000 {
		t.Fatalf("exit = %+v", exit)
	}
}

func TestLivePaperTimeExitUsesTheOpen(t *testing.T) {
	bars := []Bar{bookBarRange(3*H1MS, 10_200_000_000, 10_300_000_000, 10_100_000_000, 10_200_000_000)}
	position := livePaperPosition()
	position.HoldMS = H1MS
	position.LastBarMS = 3 * H1MS
	position.EntryMS = 0
	exit, _ := walkLivePosition(&position, bars, 3*H1MS+M5MS)
	if exit == nil || exit.reason != ExitTime || exit.price != 10_200_000_000 {
		t.Fatalf("exit = %+v", exit)
	}
}

func TestLivePaperLimitOrderFillsOnlyOnTouch(t *testing.T) {
	bars := []Bar{
		bookBarRange(M5MS, 10_100_000_000, 10_200_000_000, 10_050_000_000, 10_100_000_000),
		bookBarRange(2*M5MS, 10_000_000_000, 10_050_000_000, 9_950_000_000, 10_000_000_000),
	}
	order := livePaperOrder()
	price, fillMS, ok := fillLiveOrder(&order, bars, 3*M5MS)
	if !ok || price != 10_000_000_000 || fillMS != 2*M5MS {
		t.Fatalf("fill = %d %d %t", price, fillMS, ok)
	}
}

func TestLivePaperEntryBetweenRefusesGapThroughStop(t *testing.T) {
	if !entryBetween(Long, 95, 110, 100) {
		t.Fatal("a normal long entry must be accepted")
	}
	if entryBetween(Long, 95, 110, 94) || entryBetween(Long, 95, 110, 110) {
		t.Fatal("an entry outside the stop/target must be refused")
	}
	if !entryBetween(Short, 105, 90, 100) {
		t.Fatal("a normal short entry must be accepted")
	}
	if entryBetween(Short, 105, 90, 106) || entryBetween(Short, 105, 90, 90) {
		t.Fatal("an entry outside the short stop/target must be refused")
	}
}

func TestLivePaperSizingRespectsTheBudgetAtAWorseFill(t *testing.T) {
	plan := livePaperPlan(0)
	plan.EntryKind = EntryMarket
	qty, ok := liveSizedQty(plan, 10_500_000_000, DefaultLivePaperCfg(), 1_000_000)
	if !ok || qty <= 0 {
		t.Fatalf("qty = %d ok=%t", qty, ok)
	}
	risk := mulDiv(qty, 10_500_000_000-9_500_000_000, 10_000_000_000)
	budget := mulDiv(5_000_000, DefaultLivePaperCfg().RiskPPM, 5_000)
	if risk > budget {
		t.Fatalf("risk = %d budget = %d", risk, budget)
	}
}

func TestLivePaperSizingRefusesAFillBeyondTarget(t *testing.T) {
	plan := livePaperPlan(0)
	plan.EntryKind = EntryMarket
	if _, ok := liveSizedQty(plan, 11_100_000_000, DefaultLivePaperCfg(), 1_000_000); ok {
		t.Fatal("a fill beyond the target must not be opened")
	}
}

func TestLivePaperDailyHaltIsStickyAndCancelsPending(t *testing.T) {
	book, err := OpenMemoryLivePaper(DefaultLivePaperCfg())
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	if err := book.insertOrder(livePaperPlan(0), 100_000_000, 70, 0); err != nil {
		t.Fatal(err)
	}
	orders, err := book.Orders()
	if err != nil || len(orders) != 1 {
		t.Fatalf("orders = %d err=%v", len(orders), err)
	}
	state, err := book.State()
	if err != nil {
		t.Fatal(err)
	}
	state.DayPnLMicroUSDT = -21_000_000
	if err := book.updateHalt(&state); err != nil {
		t.Fatal(err)
	}
	if !state.Halted {
		t.Fatal("halt did not trip")
	}
	if orders, _ := book.Orders(); len(orders) != 0 {
		t.Fatalf("pending orders survived the halt: %d", len(orders))
	}
	state.DayPnLMicroUSDT = 5_000_000
	if err := book.updateHalt(&state); err != nil {
		t.Fatal(err)
	}
	if !state.Halted {
		t.Fatal("a later win re-enabled entries in the same day")
	}
}

func TestLivePaperPositionSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "paper.sqlite")
	first, err := OpenLivePaper(path, DefaultLivePaperCfg())
	if err != nil {
		t.Fatal(err)
	}
	if err := first.insertPlanPosition(livePaperPlan(0), 100_000_000, 10_000_000_000, 0, 70); err != nil {
		first.Close()
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := OpenLivePaper(path, DefaultLivePaperCfg())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	positions, err := second.Positions()
	if err != nil || len(positions) != 1 {
		t.Fatalf("positions = %d err=%v", len(positions), err)
	}
}

func TestLivePaperRefusesASecondWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "paper.sqlite")
	first, err := OpenLivePaper(path, DefaultLivePaperCfg())
	if err != nil {
		t.Fatal(err)
	}
	if second, err := OpenLivePaper(path, DefaultLivePaperCfg()); err == nil {
		second.Close()
		first.Close()
		t.Fatal("two live loops shared one paper database")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenLivePaper(path, DefaultLivePaperCfg())
	if err != nil {
		t.Fatalf("reopen after close: %v", err)
	}
	reopened.Close()
}

func TestLivePaperReconcileCountsOnlyTheCurrentDay(t *testing.T) {
	cfg := DefaultLivePaperCfg()
	book, err := OpenMemoryLivePaper(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	day := int64(20_774)
	dayStart := day * DayMS

	first := livePaperPlan(0)
	first.Symbol = "AAAUSDT"
	if err := book.insertPlanPosition(first, 100_000_000, 10_000_000_000, dayStart-2*H1MS, 70); err != nil {
		t.Fatal(err)
	}
	positions, _ := book.Positions()
	if err := book.closePosition(positions[0].ID, 10_000_000_000, dayStart-H1MS, ExitTime, -1_000_000, -200_000); err != nil {
		t.Fatal(err)
	}

	second := livePaperPlan(0)
	second.Symbol = "BBBUSDT"
	if err := book.insertPlanPosition(second, 100_000_000, 10_000_000_000, dayStart+H1MS, 70); err != nil {
		t.Fatal(err)
	}
	positions, _ = book.Positions()
	if err := book.closePosition(positions[0].ID, 10_000_000_000, dayStart+2*H1MS, ExitTime, 2_000_000, 400_000); err != nil {
		t.Fatal(err)
	}

	state, _ := book.State()
	state.DayMS = day
	if err := book.saveState(state); err != nil {
		t.Fatal(err)
	}
	if err := book.Reconcile(); err != nil {
		t.Fatal(err)
	}
	state, _ = book.State()
	if state.DayPnLMicroUSDT != 2_000_000 {
		t.Fatalf("day pnl = %d", state.DayPnLMicroUSDT)
	}
	if state.EquityMicroUSDT != cfg.StartEquityMicroUSDT+1_000_000 {
		t.Fatalf("equity = %d", state.EquityMicroUSDT)
	}
}

func TestLivePaperStepRefusesAStaleScan(t *testing.T) {
	book, err := OpenMemoryLivePaper(DefaultLivePaperCfg())
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	now := livePaperT0 + H1MS
	report := livePaperReport(now-DefaultLivePaperCfg().StaleMS-1, 10_000_000_000)
	source := func(ctx context.Context, symbol string, limit int, nowMS int64) ([]Bar, error) {
		return []Bar{bookBar(now-M5MS, 10_000_000_000)}, nil
	}
	cycle, err := book.Step(context.Background(), report, now, source)
	if err != nil {
		t.Fatal(err)
	}
	if !cycle.Stale || cycle.Opened != 0 {
		t.Fatalf("cycle = %+v", cycle)
	}
	if positions, _ := book.Positions(); len(positions) != 0 {
		t.Fatalf("a stale scan opened %d positions", len(positions))
	}
}

func TestLivePaperStepHonoursTheKillSwitch(t *testing.T) {
	t.Setenv("TETIK_RADAR_NO_NEW", "1")
	book, err := OpenMemoryLivePaper(DefaultLivePaperCfg())
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	now := livePaperT0 + H1MS
	report := livePaperReport(now-M5MS, 10_000_000_000)
	source := func(ctx context.Context, symbol string, limit int, nowMS int64) ([]Bar, error) {
		return []Bar{bookBar(now-M5MS, 10_000_000_000)}, nil
	}
	cycle, err := book.Step(context.Background(), report, now, source)
	if err != nil {
		t.Fatal(err)
	}
	if !cycle.KillSwitch || cycle.Opened != 0 {
		t.Fatalf("cycle = %+v", cycle)
	}
}

func TestLivePaperRestartsThenClosesAnOpenPosition(t *testing.T) {
	path := filepath.Join(t.TempDir(), "paper.sqlite")
	source := func(ctx context.Context, symbol string, limit int, nowMS int64) ([]Bar, error) {
		return []Bar{
			bookBarRange(livePaperT0, 10_000_000_000, 10_000_000_000, 9_900_000_000, 10_000_000_000),
			bookBarRange(livePaperT0+M5MS, 11_000_000_000, 11_100_000_000, 11_000_000_000, 11_000_000_000),
		}, nil
	}

	first, err := OpenLivePaper(path, DefaultLivePaperCfg())
	if err != nil {
		t.Fatal(err)
	}
	cycle, err := first.Step(context.Background(), livePaperReport(livePaperT0, 10_000_000_000), livePaperT0+M5MS, source)
	if err != nil {
		first.Close()
		t.Fatal(err)
	}
	if cycle.Opened != 1 || cycle.OpenPositions != 1 {
		first.Close()
		t.Fatalf("first cycle = %+v", cycle)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second, err := OpenLivePaper(path, DefaultLivePaperCfg())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	cycle, err = second.Step(context.Background(), livePaperReport(livePaperT0+M5MS, 11_000_000_000), livePaperT0+2*M5MS, source)
	if err != nil {
		t.Fatal(err)
	}
	if cycle.Closed != 1 || cycle.OpenPositions != 0 {
		t.Fatalf("second cycle = %+v", cycle)
	}
	state, _ := second.State()
	if state.EquityMicroUSDT <= DefaultLivePaperCfg().StartEquityMicroUSDT {
		t.Fatalf("equity = %d", state.EquityMicroUSDT)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	third, err := OpenLivePaper(path, DefaultLivePaperCfg())
	if err != nil {
		t.Fatalf("paper lock did not release on close: %v", err)
	}
	defer third.Close()
}
