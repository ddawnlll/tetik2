package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestProductionCommandsFailClosed(t *testing.T) {
	t.Setenv("BINANCE_ENV", "live")
	t.Setenv("TETIK_DEMO_API_KEY", "fixture-key")
	t.Setenv("TETIK_DEMO_API_SECRET", "fixture-secret")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"core"}, "not enabled"},
		{[]string{"core", "--demo-reconcile", "--dir", filepath.Join(t.TempDir(), "must-not-create")}, "requires BINANCE_ENV=demo"},
		{[]string{"core", "--demo-protect", "--dir", filepath.Join(t.TempDir(), "must-not-create")}, "requires BINANCE_ENV=demo"},
		{[]string{"watchdog"}, "production watchdog is not enabled"},
		{[]string{"watchdog", "--demo"}, "requires BINANCE_ENV=demo"},
		{[]string{"radar-exec", "--execute"}, "disabled"},
	} {
		var out bytes.Buffer
		err := run(t.Context(), "tetik", tc.args, &out)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: unexpected result %v (%q)", tc.args, err, out.String())
		}
	}
}
