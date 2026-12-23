package operator

import (
	"bytes"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

// legacyConditionConfig copies the shipped config without the two keys of ADR
// 0013, so the reference sleep rules stay covered.
func legacyConditionConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../config")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "tetik.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	removed := 0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "require_sleep") || strings.HasPrefix(line, "losing_streak_cooldown") {
			removed++
			continue
		}
		kept = append(kept, line)
	}
	if removed != 2 {
		t.Fatalf("removed %d condition keys, want 2", removed)
	}
	if err := os.WriteFile(path, []byte(strings.Join(kept, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDoctorConditionStatus(t *testing.T) {
	now := time.Now().UTC()
	endMS := now.UnixMilli() - 60_000
	startMS := endMS - 300*60_000
	legacy := legacyConditionConfig(t)

	t.Run("shipped_config_without_sleep", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nosleep.sqlite")
		db, err := ledger.Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		db.Close()

		var buf bytes.Buffer
		if err := Run(t.Context(), "doctor", []string{"--config-only", "--config-dir", "../../config", "--ledger", path}, &buf); err != nil {
			t.Fatalf("doctor: %v", err)
		}
		if got := buf.String(); !strings.Contains(got, "condition: good reasons=[sleep_not_required,scorecard_not_measured] next_entry_min=0") {
			t.Fatalf("unexpected doctor output:\n%s", got)
		}
	})

	t.Run("good_with_sleep", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "sleep.sqlite")
		db, err := ledger.Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.SQL().Exec(`INSERT INTO sessions (started_ms, ended_ms, reason) VALUES (?, ?, 'sleep')`, startMS, endMS); err != nil {
			t.Fatal(err)
		}
		db.Close()

		var buf bytes.Buffer
		if err := Run(t.Context(), "doctor", []string{"--config-only", "--config-dir", legacy, "--ledger", path}, &buf); err != nil {
			t.Fatalf("doctor: %v", err)
		}
		got := buf.String()
		if !strings.Contains(got, "condition: good reasons=[scorecard_not_measured] next_entry_min=0") {
			t.Fatalf("unexpected doctor output:\n%s", got)
		}
	})

	t.Run("bad_without_sleep", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nosleep.sqlite")
		db, err := ledger.Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		db.Close()

		var buf bytes.Buffer
		if err := Run(t.Context(), "doctor", []string{"--config-only", "--config-dir", legacy, "--ledger", path}, &buf); err != nil {
			t.Fatalf("doctor: %v", err)
		}
		got := buf.String()
		if !strings.Contains(got, "condition: bad reasons=[sleep_not_measured,scorecard_not_measured] next_entry_min=blocked (condition_bad)") {
			t.Fatalf("unexpected doctor output:\n%s", got)
		}
	})

	t.Run("tilt_cooldown_wait_minutes", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "tilt.sqlite")
		db, err := ledger.Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.SQL().Exec(`INSERT INTO sessions (started_ms, ended_ms, reason) VALUES (?, ?, 'sleep')`, startMS, endMS); err != nil {
			t.Fatal(err)
		}
		if _, err := db.SQL().Exec(`INSERT INTO episodes (closed_ms, pnl_micro_usd) VALUES (?, ?), (?, ?)`,
			now.UnixMilli()-120_000, -100_000, now.UnixMilli()-60_000, -100_000); err != nil {
			t.Fatal(err)
		}
		db.Close()

		var buf bytes.Buffer
		if err := Run(t.Context(), "doctor", []string{"--config-only", "--config-dir", legacy, "--ledger", path}, &buf); err != nil {
			t.Fatalf("doctor: %v", err)
		}
		got := buf.String()
		if !strings.Contains(got, "condition: good reasons=[scorecard_not_measured] next_entry_min=") || !strings.Contains(got, "(tilt_cooldown)") {
			t.Fatalf("unexpected doctor output:\n%s", got)
		}
	})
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

func TestImportAndRevokeCommands(t *testing.T) {
	root := t.TempDir()
	db, err := ledger.Open(t.Context(), filepath.Join(root, "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	state := []byte(`{"tools_mode":true}`)
	if err := os.WriteFile(filepath.Join(root, "go-paper-state.json"), state, 0o600); err != nil {
		t.Fatal(err)
	}
	result := filepath.Join(root, "004d.json")
	write := func(plan string) {
		t.Helper()
		text := `{"plan_sha256":"` + plan + `","survivors_sha256":"` + strings.Repeat("b", 64) + `","results":[{"candidate_id":"sweep_reversal|1h|ny_ldn_hours|skip","n_in":25,"n_out":60,"mean_in":0.1,"p":0.01,"verdict":"confirmed"}]}`
		if err := os.WriteFile(result, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(filepath.Join("..", ".."))
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := Run(t.Context(), "lessons", args, &out)
		return out.String(), err
	}
	list := func() string {
		t.Helper()
		out, err := run("--db", filepath.Join(root, "ledger.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	write(strings.Repeat("a", 64))
	if _, err := run("import", "--paper-controls", root, "--result", result); err == nil {
		t.Fatal("imported a result of an unknown plan")
	}
	approved, err := os.ReadFile(planHashes)
	if err != nil {
		t.Fatal(err)
	}
	hash, _, found := strings.Cut(string(approved), "  docs/lab/004-plan.md")
	if !found {
		t.Fatal("plan 004 has no approved hash")
	}
	write(hash[strings.LastIndex(hash, "\n")+1:])
	if out, err := run("import", "--paper-controls", root, "--result", result); err != nil || out != "1 lessons imported\n" {
		t.Fatal(out, err)
	}
	if out := list(); !strings.Contains(out, `"status":"confirmed"`) || !strings.Contains(out, "sweep_reversal 1h setups did worse when ny_ldn_hours was true") {
		t.Fatal(out)
	}
	if _, err := run("revoke", "--paper-controls", root, "--lesson", "1"); err != nil {
		t.Fatal(err)
	}
	if out := list(); !strings.Contains(out, `"status":"revoked"`) {
		t.Fatal(out)
	}
	for _, args := range [][]string{{"import", "--paper-controls", root}, {"revoke", "--paper-controls", root}, {"revoke", "--paper-controls", root, "--lesson", "1"}} {
		if _, err := run(args...); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}
