package runtime

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestWatchdogRefusesProductionBeforeCreatingAudit(t *testing.T) {
	t.Setenv("BINANCE_ENV", "live")
	t.Setenv("TETIK_DEMO_API_KEY", "not-a-real-key")
	t.Setenv("TETIK_DEMO_API_SECRET", "not-a-real-secret")
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "explicitly select --demo"},
		{[]string{"--demo"}, "requires BINANCE_ENV=demo"},
	} {
		args := append([]string{"--alarm-file", path}, tc.args...)
		err := Run(context.Background(), "watchdog", args, io.Discard)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("watchdog(%v): got %v, want %q", args, err, tc.want)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unexpected audit file: %v", err)
	}
}

func TestWatchdogRefusesConcurrentOwner(t *testing.T) {
	t.Setenv("BINANCE_ENV", "demo")
	t.Setenv("TETIK_DEMO_API_KEY", "not-a-real-key")
	t.Setenv("TETIK_DEMO_API_SECRET", "not-a-real-secret")
	f, err := os.Create(filepath.Join(t.TempDir(), "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Prevent network access even if the lock stops being checked.
	err = Run(ctx, "watchdog", []string{"--demo", "--once", "--alarm-file", f.Name()}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "acquire demo watchdog audit lock") {
		t.Fatalf("expected watchdog lock contention, got %v", err)
	}
}
