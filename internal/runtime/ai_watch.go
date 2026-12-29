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
)

// The supervisor owns exactly one paper process. It cannot route demo or
// signed commands. A failed child is never restarted over an unresolved fault.
func runAIWatch(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ai-watch", flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("dir", "var/ai-paper-v1", "paper directory")
	real := fs.Bool("use-llm", false, "enable DeepSeek and event-driven Muse review")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected paper supervisor arguments")
	}
	if err := paperRunning(*dir); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "ai-paper", "--dir", *dir, fmt.Sprintf("--use-llm=%t", *real))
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
	var report struct {
		AsOf   time.Time `json:"as_of_utc"`
		Writes *int      `json:"exchange_writes"`
		Steps  int       `json:"steps_completed"`
	}
	if err = json.Unmarshal(raw, &report); err != nil {
		return err
	}
	if report.Writes == nil || *report.Writes != 0 || report.Steps < 1 || report.AsOf.After(now) || now.Sub(report.AsOf) > 80*time.Minute {
		return errors.New("stale or invalid paper report")
	}
	return nil
}
