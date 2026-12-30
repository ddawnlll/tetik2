package operator

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tetik/internal/ledger"
)

func TestConsoleNotificationsAndDevices(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "ledger.sqlite")
	statePath := filepath.Join(dir, "state.json")

	db, err := ledger.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	now := time.UnixMilli(1_700_000_000_000)
	if _, err := db.AppendEvent(ctx, now.UnixMilli()-20_000, "human", []byte(`{"human":{"halt":{"at":1699999980000,"reason":"kasa"}}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL().ExecContext(ctx, `
		INSERT INTO episodes(id,mode,setup_id,side,opened_ms,closed_ms,pnl_micro_usd) VALUES(1,'paper','sweep_reversal','long',?,?,?);
		INSERT INTO desks(id,trigger_id,started_ms,ended_ms,decision) VALUES(10,'close_4h',?,?,'Long 0,003 BTC');
		INSERT INTO guard_state VALUES(19675,100000000,'recorded',?,1,?,'daily_loss_breaker');
	`, now.UnixMilli()-60_000, now.UnixMilli()-10_000, -1_280_000, now.UnixMilli()-30_000, now.UnixMilli()-25_000, now.UnixMilli()-15_000, now.UnixMilli()-15_000); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, []byte(`{"updated_ms":1699999995000,"guard":{"halted":false},"feed":{"stale":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	read, err := ledger.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer db.Close()

	auth := newConsoleAuth("tok-1", "sahip", "sifre", func() time.Time { return now })
	handler := consoleWithAuth(auth, statePath, func() time.Time { return now }, nil, read)

	// Unauthenticated request rejected.
	wUnauth := httptest.NewRecorder()
	handler.ServeHTTP(wUnauth, httptest.NewRequest(http.MethodGet, "/api/notifications", http.NoBody))
	if wUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth /api/notifications: got %d, want 401", wUnauth.Code)
	}

	// Bad cursor rejected with 400.
	rBad := httptest.NewRequest(http.MethodGet, "/api/notifications?since=invalid", http.NoBody)
	rBad.Header.Set("Authorization", "Bearer tok-1")
	wBad := httptest.NewRecorder()
	handler.ServeHTTP(wBad, rBad)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("bad cursor: got %d, want 400", wBad.Code)
	}

	// Initial fetch returns events, breaker, closed episode with exact fixed-point USDT, and desk decision.
	r1 := httptest.NewRequest(http.MethodGet, "/api/notifications", http.NoBody)
	r1.Header.Set("Authorization", "Bearer tok-1")
	w1 := httptest.NewRecorder()
	handler.ServeHTTP(w1, r1)
	if w1.Code != http.StatusOK {
		t.Fatalf("initial /api/notifications: got %d %s", w1.Code, w1.Body.String())
	}
	var resp1 struct {
		Items      []notificationItem `json:"items"`
		NextCursor string             `json:"next_cursor"`
		PushRelay  string             `json:"push_relay"`
	}
	if err := json.Unmarshal(w1.Body.Bytes(), &resp1); err != nil {
		t.Fatal(err)
	}
	if resp1.PushRelay != "none" || len(resp1.Items) < 4 {
		t.Fatalf("unexpected initial notifications: %+v", resp1)
	}
	if !strings.Contains(w1.Body.String(), "-1.280000 USDT") {
		t.Errorf("expected exact fixed-point USDT in episode notification: %s", w1.Body.String())
	}

	// Second poll with next_cursor returns zero duplicates.
	r2 := httptest.NewRequest(http.MethodGet, "/api/notifications?since="+resp1.NextCursor, http.NoBody)
	r2.Header.Set("Authorization", "Bearer tok-1")
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, r2)
	var resp2 struct {
		Items      []notificationItem `json:"items"`
		NextCursor string             `json:"next_cursor"`
	}
	if err := json.Unmarshal(w2.Body.Bytes(), &resp2); err != nil {
		t.Fatal(err)
	}
	if len(resp2.Items) != 0 {
		t.Fatalf("expected no duplicate items on second poll, got %+v", resp2.Items)
	}

	// Make shadow stale (>90s) -> emits stale notification.
	now = now.Add(2 * time.Minute)
	r3 := httptest.NewRequest(http.MethodGet, "/api/notifications?since="+resp2.NextCursor, http.NoBody)
	r3.Header.Set("Authorization", "Bearer tok-1")
	w3 := httptest.NewRecorder()
	handler.ServeHTTP(w3, r3)
	if !strings.Contains(w3.Body.String(), `"kind":"stale"`) {
		t.Errorf("expected stale notification after 2m: %s", w3.Body.String())
	}

	// Register and revoke device.
	rReg := httptest.NewRequest(http.MethodPost, "/api/devices", strings.NewReader(`{"id":"android-01","platform":"android","push_token":""}`))
	rReg.Header.Set("Authorization", "Bearer tok-1")
	wReg := httptest.NewRecorder()
	handler.ServeHTTP(wReg, rReg)
	if wReg.Code != http.StatusAccepted {
		t.Fatalf("POST /api/devices: got %d %s", wReg.Code, wReg.Body.String())
	}
	rDel := httptest.NewRequest(http.MethodDelete, "/api/devices/android-01", http.NoBody)
	rDel.Header.Set("Authorization", "Bearer tok-1")
	wDel := httptest.NewRecorder()
	handler.ServeHTTP(wDel, rDel)
	if wDel.Code != http.StatusNoContent {
		t.Fatalf("DELETE /api/devices/android-01: got %d", wDel.Code)
	}
}
