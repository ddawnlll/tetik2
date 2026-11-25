package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	cfg "tetik/internal/config"
	"tetik/internal/demoloop"
	"tetik/internal/guard"
	"tetik/internal/ledger"
)

type rehearsalEvidence struct {
	wallet int64
	at     time.Time
}

func (e rehearsalEvidence) Balance(context.Context) (guard.Balance, error) {
	return guard.Balance{Wallet: e.wallet, Observed: e.at}, nil
}

func (e rehearsalEvidence) Reconstruct(context.Context) (int64, error) { return e.wallet, nil }

// runDemoRehearsal runs one complete trade (entry -> stop -> exit) against an
// in-process loopback fake exchange with --confirm-each and prints the journal.
// It never makes any external network call.
func runDemoRehearsal(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("core --demo-rehearsal", flag.ContinueOnError)
	fs.SetOutput(out)
	configDir := fs.String("config-dir", "config", "configuration directory")
	confirmEach := fs.Bool("confirm-each", true, "require owner confirmation before entry submission")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if !*confirmEach {
		return errors.New("demo rehearsal requires --confirm-each=true")
	}
	grc, err := cfg.LoadGuardRuntime(*configDir)
	if err != nil {
		grc = cfg.GuardRuntimeConfig{
			Fees:      cfg.DefaultFees(),
			Condition: cfg.DefaultConditionConfig(),
			Tilt:      cfg.DefaultTiltConfig(),
		}
	}
	demoCfg, err := cfg.LoadDemoLoopConfig(*configDir)
	if err != nil {
		demoCfg = cfg.DefaultDemoLoopConfig()
	}
	demoCfg.ConfirmEach = true

	fake := demoloop.NewFakeExchange()
	defer fake.Close()

	tmpDir, err := os.MkdirTemp("", "tetik-demo-rehearsal-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	now := time.Now().UTC()
	l, err := ledger.Open(ctx, filepath.Join(tmpDir, "rehearsal.sqlite"))
	if err != nil {
		return err
	}
	defer l.Close()

	// Seed a valid 360m sleep session so normal-day Condition is Good.
	endMS := now.UnixMilli() - 60_000
	startMS := endMS - 360*60_000
	if _, err := l.SQL().ExecContext(ctx, `INSERT INTO sessions (started_ms, ended_ms, reason) VALUES (?, ?, 'sleep')`, startMS, endMS); err != nil {
		return err
	}
	journal, err := demoloop.AttachJournal(ctx, l.SQL())
	if err != nil {
		return err
	}
	client, err := demoloop.NewClient(fake.URL(), true, "rehearsal-fake-key", "rehearsal-fake-secret", func() time.Time { return now }, fake.Server.Client())
	if err != nil {
		return err
	}
	gate := guard.New(l.SQL(), rehearsalEvidence{wallet: 100_000_000, at: now}, func() time.Time { return now }).
		EnableConditionGate(grc.Condition, grc.Tilt)
	var pf guard.Preflight
	if in == nil {
		in = os.Stdin
	}
	loop, err := demoloop.NewLoop(demoloop.Options{
		Exchange:           client,
		Journal:            journal,
		Gate:               gate,
		Preflight:          &pf,
		DemoCfg:            demoCfg,
		Confirmer:          demoloop.CLIConfirmer{In: in, Out: out},
		Now:                func() time.Time { return now },
		PollInterval:       10 * time.Millisecond,
		ProtectionDeadline: 2 * time.Second,
		MakerTimeout:       2 * time.Second,
	})
	if err != nil {
		return err
	}
	if err := loop.Startup(ctx); err != nil {
		return err
	}
	decision := demoloop.Decision{
		TradeID:      "rehearsal-trade-1",
		Reason:       "offline fake-exchange rehearsal (entry -> stop -> exit)",
		StateVersion: 1,
		Order: guard.Order{
			Direction: 1,
			Lots:      1,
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
			Fees:       grc.Fees,
		},
	}
	rec, err := loop.Enter(ctx, decision)
	if err != nil {
		return err
	}
	fake.SimulateStopTrigger()
	if err := loop.RecordExit(ctx, decision.TradeID, "stop_hit"); err != nil {
		return err
	}
	entries, err := journal.Entries(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "\n=== Demo Rehearsal Journal (trade=%s client_order_id=%s stop_id=%s) ===\n", rec.TradeID, rec.ClientOrderID, rec.StopClientID)
	enc := json.NewEncoder(out)
	for _, e := range entries {
		if err := enc.Encode(e); err != nil {
			return err
		}
	}
	return nil
}

// runDemoEntry is the owner-facing signed demo entry command.
// It refuses to start without TETIK_DEMO_API_KEY/TETIK_DEMO_API_SECRET, pins to
// https://demo-fapi.binance.com only, verifies BTCUSDT/isolated/one-way, reconciles
// exchange vs journal, and enforces --confirm-each for the first 10 trades.
func runDemoEntry(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("core --demo-entry", flag.ContinueOnError)
	fs.SetOutput(out)
	configDir := fs.String("config-dir", "config", "configuration directory")
	ledgerPath := fs.String("ledger", "var/demo-ledger.sqlite", "SQLite ledger and demo journal path")
	confirmEach := fs.Bool("confirm-each", true, "require owner confirmation before entry (owner can disable only in config/tetik.toml)")
	tradeID := fs.String("trade-id", "", "deterministic trade identifier")
	side := fs.String("side", "buy", "buy or sell")
	lots := fs.Int64("lots", 1, "order quantity in 0.001 BTC lots")
	entryTicks := fs.Int64("entry", 0, "limit entry price in 0.1 USDT ticks")
	stopTicks := fs.Int64("stop", 0, "stop-loss trigger price in 0.1 USDT ticks")
	leverage := fs.Uint("leverage", 5, "isolated leverage (1..20)")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	demoCfg, err := cfg.LoadDemoLoopConfig(*configDir)
	if err != nil {
		return err
	}
	// Only the owner can turn off --confirm-each, and only in config/tetik.toml.
	if !*confirmEach && !(demoCfg.ConfirmEachExplicitly && !demoCfg.ConfirmEach) {
		return errors.New("refusing --confirm-each=false: only the owner may disable confirm_each in config/tetik.toml")
	}
	grc, err := cfg.LoadGuardRuntime(*configDir)
	if err != nil {
		return err
	}
	// Credentials strictly from TETIK_DEMO_API_KEY / TETIK_DEMO_API_SECRET; host strictly DemoBaseURL.
	client, err := demoloop.NewDemoClientFromEnv(func() time.Time { return time.Now().UTC() })
	if err != nil {
		return err
	}
	if *tradeID == "" || *entryTicks <= 0 || *stopTicks <= 0 || *lots <= 0 {
		return errors.New("--trade-id, --lots, --entry, and --stop are required")
	}
	dir := int64(1)
	if *side == "sell" {
		dir = -1
	} else if *side != "buy" {
		return errors.New("--side must be buy or sell")
	}
	if err := os.MkdirAll(filepath.Dir(*ledgerPath), 0700); err != nil {
		return err
	}
	l, err := ledger.Open(ctx, *ledgerPath)
	if err != nil {
		return err
	}
	defer l.Close()
	journal, err := demoloop.AttachJournal(ctx, l.SQL())
	if err != nil {
		return err
	}
	now := func() time.Time { return time.Now().UTC() }
	gate := guard.New(l.SQL(), nil, now).EnableConditionGate(grc.Condition, grc.Tilt)
	var pf guard.Preflight
	if in == nil {
		in = os.Stdin
	}
	loop, err := demoloop.NewLoop(demoloop.Options{
		Exchange:           client,
		Journal:            journal,
		Gate:               gate,
		Preflight:          &pf,
		DemoCfg:            demoCfg,
		Confirmer:          demoloop.CLIConfirmer{In: in, Out: out},
		Now:                now,
		ProtectionDeadline: demoCfg.ProtectionDeadline,
		MakerTimeout:       demoCfg.MakerTimeout,
	})
	if err != nil {
		return err
	}
	if err := loop.Startup(ctx); err != nil {
		return err
	}
	d := demoloop.Decision{
		TradeID:      *tradeID,
		Reason:       "owner demo entry",
		StateVersion: 1,
		Order: guard.Order{
			Direction: dir,
			Lots:      *lots,
			Entry:     *entryTicks,
			Stop:      *stopTicks,
			Leverage:  uint32(*leverage),
			Kind:      "post_only",
		},
		Market: guard.Market{Last: *entryTicks, Mark: *entryTicks, Bid: *entryTicks - 1, Ask: *entryTicks + 1, At: now()},
		Policy: guard.DefaultPolicy(),
		PreflightView: guard.PreflightView{
			Version:    1,
			ATR15Ticks: 1000,
			Fees:       grc.Fees,
		},
	}
	rec, err := loop.Enter(ctx, d)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(rec)
}
