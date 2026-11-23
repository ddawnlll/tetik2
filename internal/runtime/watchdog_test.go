package runtime

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWatchdogRefusesProductionBeforeCreatingAudit(t *testing.T) {
	t.Setenv("BINANCE_ENV", "live")
	t.Setenv("BINANCE_API_KEY", "not-a-real-key")
	t.Setenv("BINANCE_API_SECRET", "not-a-real-secret")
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
