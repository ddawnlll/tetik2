package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// The supervisor owns exactly one paper process. It cannot route demo or
// signed commands. A failed child is never restarted over an unresolved fault.
func runAIWatch(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ai-watch", flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("dir", "var/ai-paper-v1", "paper directory")
	status := fs.Bool("status", false, "inspect locks, halt and hourly report without starting a worker")
	real := fs.Bool("use-llm", false, "enable DeepSeek and event-driven Muse review")
	maxLLMUSD := fs.Float64("max-llm-usd", 0, "optional hard USD budget cap for the AI arm (0 = wake cap only)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected paper supervisor arguments")
	}
	if *status {
		return paperStatus(*dir, time.Now(), out)
	}
	if err := paperRunning(*dir); err != nil {
		return err
	}
	if err := os.MkdirAll(*dir, 0700); err != nil {
		return err
	}
	lock, err := acquirePaperLock(*dir, "watch.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if *maxLLMUSD < 0 {
		return errors.New("max-llm-usd cannot be negative")
	}
	cmd := exec.Command(exe, "ai-paper", "--dir", *dir, fmt.Sprintf("--use-llm=%t", *real), fmt.Sprintf("--max-llm-usd=%.6f", *maxLLMUSD))
	// EOF on the inherited pipe cancels the paper worker even on supervisor SIGKILL.
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	defer writer.Close()
	cmd.Stdin = reader
	cmd.Env = []string{"TETIK_PAPER_SUPERVISED=1"}
	if *real {
		key := os.Getenv("OPENCODE_GO_API_KEY")
		if key == "" {
			return errors.New("OPENCODE_GO_API_KEY required")
		}
		cmd.Env = append(cmd.Env, "OPENCODE_GO_API_KEY="+key)
	}
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	started := time.Now()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var fault error
	for fault == nil {
		select {
		case err := <-done:
			if err == nil {
				return errors.New("paper child exited unexpectedly")
			}
			return fmt.Errorf("paper child stopped: %w", err)
		case <-ctx.Done():
			fault = ctx.Err()
		case now := <-tick.C:
			fault = paperRunning(*dir)
			if fault == nil && now.Sub(started) > 20*time.Minute {
				fault = checkPaperHealth(*dir, now)
				if fault != nil {
					if err := atomicJSON(filepath.Join(*dir, "HALT"), map[string]any{"reason": "watchdog", "utc": now.UTC()}); err != nil {
						fault = errors.Join(fault, err)
					}
				}
			}
		}
	}
	_ = cmd.Process.Signal(os.Interrupt)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		<-done
	}
	if errors.Is(fault, context.Canceled) {
		return nil
	}
	return fault
}

func checkPaperHealth(dir string, now time.Time) error {
	raw, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		return err
	}
	return validatePaperReport(raw, now)
}

func validatePaperReport(raw []byte, now time.Time) error {
	var report struct {
		AsOf   time.Time `json:"as_of_utc"`
		Writes *int      `json:"exchange_writes"`
		Steps  int       `json:"steps_completed"`
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		return err
	}
	if report.Writes == nil || *report.Writes != 0 || report.Steps < 1 || report.AsOf.After(now) || now.Sub(report.AsOf) > 80*time.Minute {
		return errors.New("stale or invalid paper report")
	}
	return nil
}

func acquirePaperLock(dir, name string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("paper writer lock %s: %w", name, err)
	}
	return f, nil
}

// Shared probes cannot mistake another status reader for an exclusive owner.
func paperLockHeld(dir, name string) (bool, error) {
	f, err := os.Open(filepath.Join(dir, name))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	err = unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}

func paperStatus(dir string, now time.Time, out io.Writer) error {
	watch, err := paperLockHeld(dir, "watch.lock")
	if err != nil {
		return err
	}
	worker, err := paperLockHeld(dir, "paper.lock")
	if err != nil {
		return err
	}
	halt := paperRunning(dir) != nil
	raw, readErr := os.ReadFile(filepath.Join(dir, "report.json"))
	valid := readErr == nil && validatePaperReport(raw, now) == nil
	if !json.Valid(raw) {
		raw = nil
	}
	ready := watch && worker && valid && !halt
	if err := json.NewEncoder(out).Encode(map[string]any{
		"supervisor_lock": watch, "worker_lock": worker, "halt_or_unreadable": halt,
		"report_valid": valid, "ready": ready, "report": json.RawMessage(raw),
	}); err != nil {
		return err
	}
	if !ready {
		return errors.New("supervised paper is not ready")
	}
	return nil
}
