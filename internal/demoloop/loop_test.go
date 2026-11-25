package demoloop

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cfgpkg "tetik/internal/config"
	"tetik/internal/guard"
	"tetik/internal/ledger"
)

type testEvidence struct {
	wallet int64
	at     time.Time
}

func (e testEvidence) Balance(context.Context) (guard.Balance, error) {
	return guard.Balance{Wallet: e.wallet, Observed: e.at}, nil
}
func (e testEvidence) Reconstruct(context.Context) (int64, error) { return e.wallet, nil }

func setupTestLoop(t *testing.T, fake *FakeExchange, demoCfg cfgpkg.DemoLoopConfig, confirmer Confirmer) (*Loop, *Journal, time.Time) {
	t.Helper()
	now := time.UnixMilli(1_760_000_000_000)
	dir := t.TempDir()
	l, err := ledger.Open(t.Context(), filepath.Join(dir, "ledger.sqlite"))
	if err != nil {
		t.Fatalf("ledger.Open: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	// Seed valid 360m sleep so normal-day condition is Good.
	endMS := now.UnixMilli() - 60_000
	startMS := endMS - 360*60_000
	if _, err := l.SQL().Exec(`INSERT INTO sessions (started_ms, ended_ms, reason) VALUES (?, ?, 'sleep')`, startMS, endMS); err != nil {
		t.Fatalf("seed sleep: %v", err)
	}
	j, err := AttachJournal(t.Context(), l.SQL())
	if err != nil {
		t.Fatalf("AttachJournal: %v", err)
	}
	client, err := NewClient(fake.URL(), true, "fake-demo-key", "fake-demo-secret", func() time.Time { return now }, fake.Server.Client())
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	gate := guard.New(l.SQL(), testEvidence{wallet: 100_000_000, at: now}, func() time.Time { return now }).
		EnableConditionGate(cfgpkg.DefaultConditionConfig(), cfgpkg.DefaultTiltConfig())
	var pf guard.Preflight
	loop, err := NewLoop(Options{
		Exchange:           client,
		Journal:            j,
		Gate:               gate,
		Preflight:          &pf,
		DemoCfg:            demoCfg,
		Confirmer:          confirmer,
		Now:                func() time.Time { return now },
		PollInterval:       10 * time.Millisecond,
		ProtectionDeadline: 150 * time.Millisecond,
		MakerTimeout:       80 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewLoop: %v", err)
	}
	return loop, j, now
}

func sampleDecision(tradeID string, lots int64, now time.Time) Decision {
	return Decision{
		TradeID:      tradeID,
		Reason:       "fake-exchange rehearsal",
		StateVersion: 1,
		Order: guard.Order{
			Direction: 1,
			Lots:      lots,
			Entry:     700_000,
			Stop:      697_000,
			Target:    710_000,
			Leverage:  5,
			Kind:      "post_only",
		},
		Account: guard.Account{Balance: 100_000_000},
		Market:  guard.Market{Last: 700_005, Mark: 700_005, Bid: 700_000, Ask: 700_010, At: now},
		Policy:  guard.DefaultPolicy(),
		PreflightView: guard.PreflightView{
			Version:    1,
			ATR15Ticks: 1000,
			Fees:       cfgpkg.DefaultFees(),
		},
	}
}

func TestDemoHostEnforcementStartupAndPerRequest(t *testing.T) {
	for _, bad := range []string{
		"https://fapi.binance.com",
		"https://api.binance.com",
		"https://testnet.binancefuture.com",
		"http://demo-fapi.binance.com",
		"https://demo-fapi.binance.com.evil.com",
		"http://127.0.0.1:9999", // loopback rejected when allowLoopback=false
	} {
		if _, err := NewClient(bad, false, "k", "s", nil, nil); err == nil {
			t.Errorf("startup allowed non-demo host %q", bad)
		}
	}
	// Production demo URL passes startup validation (makes no network call).
	c, err := NewClient(DemoBaseURL, false, "k", "s", nil, nil)
	if err != nil {
		t.Fatalf("NewClient(DemoBaseURL): %v", err)
	}
	// Per-request enforcement: mutating endpoint after startup must still be refused before any network I/O.
	c.endpoint = "https://fapi.binance.com"
	if err := c.VerifyAccount(t.Context()); err == nil || !strings.Contains(err.Error(), "refusing non-demo exchange host") {
		t.Fatalf("per-request host check = %v, want refusing non-demo exchange host", err)
	}
}

func TestDemoCredentialsOnlyFromTetikDemoEnv(t *testing.T) {
	// Even if live/legacy BINANCE_API_KEY/SECRET are set, missing TETIK_DEMO_* must fail closed.
	t.Setenv("BINANCE_API_KEY", "should-never-be-read")
	t.Setenv("BINANCE_API_SECRET", "should-never-be-read")
	t.Setenv(DemoKeyEnv, "")
	t.Setenv(DemoSecretEnv, "")
	if _, err := NewDemoClientFromEnv(nil); err == nil {
		t.Fatal("expected refusal when TETIK_DEMO_API_KEY/SECRET are missing")
	}

	t.Setenv(DemoKeyEnv, "demo-key-only")
	t.Setenv(DemoSecretEnv, "")
	if _, err := NewDemoClientFromEnv(nil); err == nil {
		t.Fatal("expected refusal when TETIK_DEMO_API_SECRET is missing")
	}

	t.Setenv(DemoKeyEnv, "demo-key-only")
	t.Setenv(DemoSecretEnv, "demo-secret-only")
	c, err := NewDemoClientFromEnv(nil)
	if err != nil {
		t.Fatalf("NewDemoClientFromEnv: %v", err)
	}
	if c.key != "demo-key-only" || c.secret != "demo-secret-only" || c.endpoint != DemoBaseURL {
		t.Fatalf("unexpected client config: endpoint=%q", c.endpoint)
	}
}

func TestDemoStartupAccountVerification(t *testing.T) {
	cases := []struct {
		name          string
		dual          bool
		margin        string
		posSide       string
		extraPosSym   string
		extraOrderSym string
	}{
		{"hedge_mode_rejected", true, "isolated", "BOTH", "", ""},
		{"cross_margin_rejected", false, "cross", "BOTH", "", ""},
		{"non_both_pos_side_rejected", false, "isolated", "LONG", "", ""},
		{"non_btcusdt_position_rejected", false, "isolated", "BOTH", "ETHUSDT", ""},
		{"non_btcusdt_order_rejected", false, "isolated", "BOTH", "", "ETHUSDT"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := NewFakeExchange()
			defer fake.Close()
			fake.SetAccountMode(tc.dual, tc.margin, tc.posSide, tc.extraPosSym, tc.extraOrderSym)
			loop, _, _ := setupTestLoop(t, fake, cfgpkg.DefaultDemoLoopConfig(), nil)
			if err := loop.Startup(t.Context()); err == nil {
				t.Fatalf("Startup unexpectedly succeeded for %s", tc.name)
			}
		})
	}
}

func TestDemoEntryLoop_FullFillAndStopConfirmed(t *testing.T) {
	fake := NewFakeExchange()
	defer fake.Close()
	fake.FillMode = "full"

	var prompt bytes.Buffer
	confirmer := CLIConfirmer{In: strings.NewReader("y\n"), Out: &prompt}
	loop, j, now := setupTestLoop(t, fake, cfgpkg.DefaultDemoLoopConfig(), confirmer)
	if err := loop.Startup(t.Context()); err != nil {
		t.Fatalf("Startup: %v", err)
	}
	rec, err := loop.Enter(t.Context(), sampleDecision("trade-1", 2, now))
	if err != nil {
		t.Fatalf("Enter: %v", err)
	}
	if rec.Status != "PROTECTED" || !rec.StopConfirmed || rec.FilledLots != 2 {
		t.Fatalf("unexpected trade record: %+v", rec)
	}
	if !strings.Contains(prompt.String(), "CONFIRM DEMO ENTRY?") {
		t.Fatalf("expected CLI confirmation prompt, got %q", prompt.String())
	}

	// Simulate stop exit and record exit.
	fake.SimulateStopTrigger()
	if err := loop.RecordExit(t.Context(), "trade-1", "stop_hit"); err != nil {
		t.Fatalf("RecordExit: %v", err)
	}
	completed, err := j.CompletedTrades(t.Context())
	if err != nil || completed != 1 {
		t.Fatalf("completed_trades = %d, err=%v, want 1", completed, err)
	}

	// Verify exact journal step order.
	entries, err := j.Entries(t.Context())
	if err != nil {
		t.Fatalf("Entries: %v", err)
	}
	wantOrder := []string{
		"startup_verified",
		"decision",
		"guard_admit",
		"preflight",
		"risk_reservation",
		"confirm_each",
		"entry_submit",
		"entry_fill",
		"stop_submit",
		"stop_confirmed",
		"exit_confirmed",
	}
	gotSteps := make([]string, 0, len(entries))
	for _, e := range entries {
		gotSteps = append(gotSteps, e.Step)
	}
	if strings.Join(gotSteps, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("journal steps = %v, want %v", gotSteps, wantOrder)
	}
}

func TestDemoEntryLoop_PartialFillProtectImmediatelyCancelRestOnTimeout(t *testing.T) {
	fake := NewFakeExchange()
	defer fake.Close()
	fake.FillMode = "partial"
	fake.PartialLots = 1

	cfg := cfgpkg.DefaultDemoLoopConfig()
	cfg.ConfirmEach = false
	cfg.ConfirmEachExplicitly = true
	loop, j, now := setupTestLoop(t, fake, cfg, nil)
	if err := loop.Startup(t.Context()); err != nil {
		t.Fatalf("Startup: %v", err)
	}
	rec, err := loop.Enter(t.Context(), sampleDecision("trade-partial", 3, now))
	if err != nil {
		t.Fatalf("Enter: %v", err)
	}
	if rec.Status != "PROTECTED" || !rec.StopConfirmed || rec.FilledLots != 1 {
		t.Fatalf("unexpected partial trade record: %+v", rec)
	}
	_, cancels, _, posLots, stopCount := fake.Stats()
	if len(cancels) != 1 || cancels[0] != rec.ClientOrderID {
		t.Fatalf("expected remaining entry cancelled on timeout, cancels=%v", cancels)
	}
	if posLots != 1 || stopCount != 1 {
		t.Fatalf("posLots=%d stopCount=%d, want 1 and 1", posLots, stopCount)
	}
	// Verify stop_confirmed was journaled BEFORE maker_timeout_cancel (protected immediately!).
	entries, _ := j.Entries(t.Context())
	stopIdx, cancelIdx := -1, -1
	for i, e := range entries {
		if e.Step == "stop_confirmed" {
			stopIdx = i
		}
		if e.Step == "maker_timeout_cancel" {
			cancelIdx = i
		}
	}
	if stopIdx < 0 || cancelIdx < 0 || stopIdx >= cancelIdx {
		t.Fatalf("expected stop_confirmed (%d) before maker_timeout_cancel (%d)", stopIdx, cancelIdx)
	}
}

func TestDemoEntryLoop_RejectedStopFlattensAndHalts(t *testing.T) {
	fake := NewFakeExchange()
	defer fake.Close()
	fake.FillMode = "full"
	fake.RejectStop = true

	cfg := cfgpkg.DefaultDemoLoopConfig()
	cfg.ConfirmEach = false
	cfg.ConfirmEachExplicitly = true
	loop, j, now := setupTestLoop(t, fake, cfg, nil)
	if err := loop.Startup(t.Context()); err != nil {
		t.Fatalf("Startup: %v", err)
	}
	rec, err := loop.Enter(t.Context(), sampleDecision("trade-rej-stop", 2, now))
	if err == nil {
		t.Fatal("expected error when protective stop is rejected")
	}
	if rec.Status != "FLATTENED" {
		t.Fatalf("status = %q, want FLATTENED", rec.Status)
	}
	_, _, flattens, posLots, _ := fake.Stats()
	if len(flattens) != 1 || posLots != 0 {
		t.Fatalf("expected reduce-only flatten and flat position: flattens=%v posLots=%d", flattens, posLots)
	}
	if halted, _, _ := j.Halted(t.Context()); !halted {
		t.Fatal("expected loop to be halted after stop rejection")
	}
}

func TestDemoEntryLoop_StopTimeoutFlattensAndHalts(t *testing.T) {
	fake := NewFakeExchange()
	defer fake.Close()
	fake.FillMode = "full"
	fake.StopDelay = 400 * time.Millisecond // exceeds 150ms ProtectionDeadline

	cfg := cfgpkg.DefaultDemoLoopConfig()
	cfg.ConfirmEach = false
	cfg.ConfirmEachExplicitly = true
	loop, j, now := setupTestLoop(t, fake, cfg, nil)
	if err := loop.Startup(t.Context()); err != nil {
		t.Fatalf("Startup: %v", err)
	}
	rec, err := loop.Enter(t.Context(), sampleDecision("trade-stop-timeout", 2, now))
	if err == nil {
		t.Fatal("expected error when protective stop times out past deadline")
	}
	if rec.Status != "FLATTENED" {
		t.Fatalf("status = %q, want FLATTENED", rec.Status)
	}
	_, _, flattens, posLots, _ := fake.Stats()
	if len(flattens) != 1 || posLots != 0 {
		t.Fatalf("expected reduce-only flatten on stop timeout: flattens=%v posLots=%d", flattens, posLots)
	}
	if halted, _, _ := j.Halted(t.Context()); !halted {
		t.Fatal("expected loop to be halted after stop timeout")
	}
}

func TestDemoEntryLoop_RestartMidSequence(t *testing.T) {
	t.Run("unprotected_position_places_stop_first", func(t *testing.T) {
		fake := NewFakeExchange()
		defer fake.Close()
		fake.SeedPosition(2, 700_000, 5) // open long with NO stop

		loop, j, _ := setupTestLoop(t, fake, cfgpkg.DefaultDemoLoopConfig(), nil)
		if err := loop.Startup(t.Context()); err != nil {
			t.Fatalf("Startup reconcile: %v", err)
		}
		_, _, _, posLots, stopCount := fake.Stats()
		if posLots != 2 || stopCount != 1 {
			t.Fatalf("expected reconcile to place stop for open position: posLots=%d stopCount=%d", posLots, stopCount)
		}
		entries, _ := j.Entries(t.Context())
		found := false
		for _, e := range entries {
			if e.Step == "reconcile_stop_confirmed" {
				found = true
			}
		}
		if !found {
			t.Fatal("expected reconcile_stop_confirmed in journal")
		}
	})

	t.Run("unknown_order_cancels_and_halts", func(t *testing.T) {
		fake := NewFakeExchange()
		defer fake.Close()
		fake.SeedOpenOrder("rogue-order-99", "BUY", 1, 690_000)

		loop, j, _ := setupTestLoop(t, fake, cfgpkg.DefaultDemoLoopConfig(), nil)
		if err := loop.Startup(t.Context()); err == nil {
			t.Fatal("expected Startup reconcile to fail and halt on unknown order")
		}
		_, cancels, _, _, _ := fake.Stats()
		if len(cancels) != 1 || cancels[0] != "rogue-order-99" {
			t.Fatalf("expected unknown order cancelled, cancels=%v", cancels)
		}
		if halted, _, _ := j.Halted(t.Context()); !halted {
			t.Fatal("expected loop halted after cancelling unknown order")
		}
	})
}

func TestDemoEntryLoop_DuplicateSubmitPrevented(t *testing.T) {
	fake := NewFakeExchange()
	defer fake.Close()
	fake.FillMode = "full"

	cfg := cfgpkg.DefaultDemoLoopConfig()
	cfg.ConfirmEach = false
	cfg.ConfirmEachExplicitly = true
	loop, _, now := setupTestLoop(t, fake, cfg, nil)
	if err := loop.Startup(t.Context()); err != nil {
		t.Fatalf("Startup: %v", err)
	}
	d := sampleDecision("trade-dup", 2, now)
	if _, err := loop.Enter(t.Context(), d); err != nil {
		t.Fatalf("first Enter: %v", err)
	}
	// Close position and retry the EXACT same decision/trade ID -> must NEVER submit a second order!
	fake.SimulateStopTrigger()
	if err := loop.RecordExit(t.Context(), "trade-dup", "manual"); err != nil {
		t.Fatalf("RecordExit: %v", err)
	}
	if _, err := loop.Enter(t.Context(), d); err == nil || !strings.Contains(err.Error(), "duplicate_submit") {
		t.Fatalf("retry err = %v, want duplicate_submit", err)
	}
	submits, _, _, _, _ := fake.Stats()
	if submits != 1 {
		t.Fatalf("exchange received %d submits, want exactly 1", submits)
	}
}

func TestDemoEntryLoop_HaltDuringPendingEntry(t *testing.T) {
	fake := NewFakeExchange()
	defer fake.Close()
	fake.FillMode = "resting" // stays NEW until cancelled

	cfg := cfgpkg.DefaultDemoLoopConfig()
	cfg.ConfirmEach = false
	cfg.ConfirmEachExplicitly = true
	loop, j, now := setupTestLoop(t, fake, cfg, nil)
	loop.makerTimeout = 2 * time.Second
	if err := loop.Startup(t.Context()); err != nil {
		t.Fatalf("Startup: %v", err)
	}

	// Also place a pre-existing stop on the fake exchange to prove Halt leaves stops in place.
	fake.mu.Lock()
	fake.stops["sl-existing"] = &StopOrder{
		Symbol: guard.Symbol, ClientID: "sl-existing", AlgoID: 777, Side: -1, Lots: 1, StopTicks: 695_000, ReduceOnly: true, Working: "MARK_PRICE",
	}
	fake.mu.Unlock()

	done := make(chan error, 1)
	go func() {
		_, err := loop.Enter(t.Context(), sampleDecision("trade-pending", 1, now))
		done <- err
	}()

	// Wait briefly for the entry to be submitted and resting, then Halt!
	time.Sleep(50 * time.Millisecond)
	if err := loop.Halt(t.Context(), "owner_emergency"); err != nil {
		t.Fatalf("Halt: %v", err)
	}
	if err := <-done; err == nil {
		t.Fatal("expected Enter to stop when halted during pending entry")
	}
	_, cancels, _, _, stopCount := fake.Stats()
	if len(cancels) == 0 {
		t.Fatal("expected pending entry order to be cancelled on Halt")
	}
	if stopCount != 1 {
		t.Fatalf("expected existing protective stop to remain in place on Halt, stopCount=%d", stopCount)
	}
	if halted, _, _ := j.Halted(t.Context()); !halted {
		t.Fatal("expected durable halt state")
	}
	// New entries must be blocked immediately after Halt.
	if _, err := loop.Enter(t.Context(), sampleDecision("trade-after-halt", 1, now)); err == nil || !strings.Contains(err.Error(), "halted") {
		t.Fatalf("post-halt Enter err = %v, want halted", err)
	}
}

func TestDemoEntryLoop_ConfirmEachDefaultAndConfigOverride(t *testing.T) {
	fake := NewFakeExchange()
	defer fake.Close()

	// Default config: --confirm-each is ON for first 10 trades; owner rejection aborts BEFORE exchange submit.
	var out bytes.Buffer
	rejecter := CLIConfirmer{In: strings.NewReader("n\n"), Out: &out}
	loop, _, now := setupTestLoop(t, fake, cfgpkg.DefaultDemoLoopConfig(), rejecter)
	if err := loop.Startup(t.Context()); err != nil {
		t.Fatalf("Startup: %v", err)
	}
	if req, err := loop.RequiresConfirm(t.Context()); err != nil || !req {
		t.Fatalf("RequiresConfirm = (%v, %v), want (true, nil)", req, err)
	}
	if _, err := loop.Enter(t.Context(), sampleDecision("trade-denied-by-owner", 1, now)); err == nil || !strings.Contains(err.Error(), "confirm_each_rejected_by_owner") {
		t.Fatalf("Enter err = %v, want confirm_each_rejected_by_owner", err)
	}
	if submits, _, _, _, _ := fake.Stats(); submits != 0 {
		t.Fatalf("rejected confirmation still submitted %d orders to exchange", submits)
	}

	// TelegramConfirmer works identically.
	tgCalled := false
	tgLoop, _, now2 := setupTestLoop(t, fake, cfgpkg.DefaultDemoLoopConfig(), TelegramConfirmer{
		Ask: func(_ context.Context, summary string) (bool, error) {
			tgCalled = strings.Contains(summary, "trade=trade-tg")
			return true, nil
		},
	})
	if err := tgLoop.Startup(t.Context()); err != nil {
		t.Fatalf("tgLoop.Startup: %v", err)
	}
	if _, err := tgLoop.Enter(t.Context(), sampleDecision("trade-tg", 1, now2)); err != nil {
		t.Fatalf("tgLoop.Enter: %v", err)
	}
	if !tgCalled {
		t.Fatal("expected TelegramConfirmer callback to be invoked")
	}
}
