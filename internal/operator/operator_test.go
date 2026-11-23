package operator

import (
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"tetik/internal/ledger"
)

func TestOfflineChecks(t *testing.T) {
	for _, tt := range []struct {
		command string
		args    []string
	}{{"doctor", []string{"--config-only", "--config-dir", "../../config"}}, {"prompts-check", []string{"--dir", "../../prompts"}}} {
		if err := Run(t.Context(), tt.command, tt.args, io.Discard); err != nil {
			t.Fatalf("%s: %v", tt.command, err)
		}
	}
}

func TestOwnerOpeningNeverClearsBreaker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	db, err := ledger.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UnixMilli()
	day := now / 86_400_000
	if _, err = db.SQL().Exec(`INSERT INTO guard_state VALUES (?,?, 'bootstrap',?,1,?,'daily_loss_breaker')`, day, 10_000_000, now, now); err != nil {
		t.Fatal(err)
	}
	if err = Run(t.Context(), "guard", []string{"set-opening", "--usdt", "20.5", "--db", path, "--config-dir", "../../config"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	var amount int64
	var tripped bool
	if err = db.SQL().QueryRow(`SELECT opening_balance_micro_usdt,tripped FROM guard_state WHERE day_utc=?`, day).Scan(&amount, &tripped); err != nil || amount != 20_500_000 || !tripped {
		t.Fatalf("amount=%d tripped=%v err=%v", amount, tripped, err)
	}
}

func TestConsoleAuthorizationAndFutureTimestamp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	handler := consoleHandler("test-token", path, func() time.Time { return time.UnixMilli(100_000) })
	get := func(auth string) int {
		r := httptest.NewRequest("GET", "/api/shadow", nil)
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	if get("") != 401 || get("Bearer wrong") != 401 || get("Bearer test-token") != 404 {
		t.Fatal("missing state or auth incorrectly reported")
	}
	if err := os.WriteFile(path, []byte(`{"updated_ms":100001}`), 0600); err != nil {
		t.Fatal(err)
	}
	if get("Bearer test-token") != 503 {
		t.Fatal("future state accepted")
	}
	if err := os.WriteFile(path, []byte(`{"updated_ms":99999}`), 0600); err != nil {
		t.Fatal(err)
	}
	if get("Bearer test-token") != 200 {
		t.Fatal("fresh state rejected")
	}
}
