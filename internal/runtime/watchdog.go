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

	"golang.org/x/sys/unix"

	"tetik/internal/binance"
	"tetik/internal/protection"
)

type auditedDemo struct {
	protection.Exchange
	record func(string, string, error) error
}

func (a auditedDemo) Cancel(ctx context.Context, id string) error {
	err := a.Exchange.Cancel(ctx, id)
	_ = a.record("cancel", id, err)
	return err
}
func (a auditedDemo) PlaceTrigger(ctx context.Context, t protection.Trigger) error {
	err := a.Exchange.PlaceTrigger(ctx, t)
	// A telemetry write failure cannot make a confirmed protective write appear
	// to have failed. Keep the exchange result distinct from the log result.
	_ = a.record("place_trigger", t.ID, err)
	return err
}
func (a auditedDemo) Close(ctx context.Context, id string, side, lots int64) error {
	err := a.Exchange.Close(ctx, id, side, lots)
	_ = a.record("close", id, err)
	return err
}

func runWatchdog(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("watchdog", flag.ContinueOnError)
	flags.SetOutput(out)
	demo := flags.Bool("demo", false, "enable demo-only, reduce-risk exchange actions")
	once := flags.Bool("once", false, "poll once")
	heartbeat := flags.String("heartbeat", "var/heartbeat", "heartbeat file")
	alarm := flags.String("alarm-file", "var/watchdog-demo-alarms.jsonl", "demo action audit log")
	grace := flags.Int("grace-seconds", 30, "heartbeat grace in seconds")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if flags.NArg() != 0 || *grace < 1 || *grace > 86400 {
		return errors.New("invalid watchdog arguments")
	}
	if !*demo {
		return errors.New("production watchdog is not enabled; explicitly select --demo for demo-only operation")
	}
	clock := time.Now
	demoExchange, err := binance.NewDemo(clock)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(*alarm), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(*alarm, os.O_WRONLY|os.O_CREATE|os.O_APPEND|unix.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return errors.New("demo watchdog audit path must be a regular file")
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("acquire demo watchdog audit lock: %w", err)
	}
	var logErr error
	audit := auditedDemo{Exchange: demoExchange, record: func(kind, id string, opErr error) error {
		row := map[string]any{"mode": "demo", "ts_ms": clock().UnixMilli(), "action": kind, "client_id": id, "ok": opErr == nil}
		if opErr != nil {
			row["error"] = opErr.Error()
		}
		err := json.NewEncoder(f).Encode(row)
		if err == nil {
			err = f.Sync()
		}
		if err != nil {
			logErr = err
		}
		return err
	}}
	var watchdog protection.Watchdog
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return nil
		}
		now := clock()
		var seen time.Time
		if info, statErr := os.Stat(*heartbeat); statErr == nil && info.Mode().IsRegular() {
			seen = info.ModTime()
		}
		logErr = nil
		step, cancel := context.WithTimeout(ctx, 6*time.Second)
		stepErr := watchdog.Poll(step, audit, now, seen, time.Duration(*grace)*time.Second, 5*time.Second)
		cancel()
		err = errors.Join(stepErr, logErr)
		if *once {
			return err
		}
		if err != nil && ctx.Err() == nil {
			_, _ = fmt.Fprintf(out, "demo watchdog poll failed: %v\n", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
