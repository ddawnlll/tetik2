package runtime

import (
	"bytes"
	"strings"
	"testing"
)

func TestDemoEntryRefusesMissingCredsAndDisallowedConfirmDisable(t *testing.T) {
	t.Setenv("TETIK_DEMO_API_KEY", "")
	t.Setenv("TETIK_DEMO_API_SECRET", "")
	t.Setenv("BINANCE_API_KEY", "must-be-ignored")
	t.Setenv("BINANCE_API_SECRET", "must-be-ignored")

	var out bytes.Buffer
	err := runDemoEntry(t.Context(), []string{"--config-dir", "../../config", "--trade-id", "t1", "--entry", "700000", "--stop", "697000"}, strings.NewReader("y\n"), &out)
	if err == nil || !strings.Contains(err.Error(), "TETIK_DEMO_API_KEY") {
		t.Fatalf("missing creds err = %v, want TETIK_DEMO_API_KEY refusal", err)
	}

	t.Setenv("TETIK_DEMO_API_KEY", "fake-demo-k")
	t.Setenv("TETIK_DEMO_API_SECRET", "fake-demo-s")
	err = runDemoEntry(t.Context(), []string{"--config-dir", "../../config", "--confirm-each=false", "--trade-id", "t1", "--entry", "700000", "--stop", "697000"}, strings.NewReader("y\n"), &out)
	if err == nil || !strings.Contains(err.Error(), "confirm-each=false") {
		t.Fatalf("confirm-each=false err = %v, want refusal", err)
	}
}

func TestDemoRehearsalOfflineFullTrade(t *testing.T) {
	var out bytes.Buffer
	if err := runDemoRehearsal(t.Context(), []string{"--config-dir", "../../config", "--confirm-each"}, strings.NewReader("y\n"), &out); err != nil {
		t.Fatalf("runDemoRehearsal: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"CONFIRM DEMO ENTRY?",
		`"step":"startup_verified"`,
		`"step":"decision"`,
		`"step":"guard_admit"`,
		`"step":"preflight"`,
		`"step":"risk_reservation"`,
		`"step":"confirm_each"`,
		`"step":"entry_submit"`,
		`"step":"entry_fill"`,
		`"step":"stop_submit"`,
		`"step":"stop_confirmed"`,
		`"step":"exit_confirmed"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rehearsal output missing %s\nfull output:\n%s", want, got)
		}
	}
}
