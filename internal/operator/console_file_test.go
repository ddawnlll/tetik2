package operator

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"tetik/internal/ledger"
)

func TestPaperConsoleControls(t *testing.T) {
	ctx := t.Context()
	db, err := ledger.Open(ctx, filepath.Join(t.TempDir(), "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	clock := func() time.Time { return time.UnixMilli(101) }
	handler := controlledConsole("fixture-token", "", clock, db)
	call := func(h http.Handler, method, action, token string, want int) {
		t.Helper()
		r := httptest.NewRequest(method, "/api/"+action, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d", method, action, w.Code, want)
		}
	}
	call(handler, "POST", "halt", "other", 401)
	call(handler, "GET", "halt", "fixture-token", 405)
	call(consoleHandler("fixture-token", "", clock), "POST", "halt", "fixture-token", 404)
	if n, err := db.EventCount(ctx); err != nil || n != 0 {
		t.Fatalf("unexpected events: %d %v", n, err)
	}
	call(handler, "POST", "halt", "fixture-token", 202)
	call(handler, "POST", "resume", "fixture-token", 202)
	for _, tc := range []struct {
		body string
		code int
	}{{`{"kind":"max_size","value":"0.0001"}`, 400}, {`{"kind":"max_sleep","value":"30s"}`, 400}, {`{"kind":"max_size","value":"0.001","expires_at_ms":200}`, 202}} {
		r := httptest.NewRequest("POST", "/api/directive", strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer fixture-token")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatalf("directive %s: %d != %d", tc.body, w.Code, tc.code)
		}
	}
	if n, err := db.PaperMaxLots(ctx, 101); err != nil || n != 1 {
		t.Fatalf("limit %d %v", n, err)
	}
	if n, err := db.PaperMaxLots(ctx, 200); err != nil || n != 0 {
		t.Fatalf("expired limit %d %v", n, err)
	}
	if state, id, err := db.OwnerBrake(ctx, 0); err != nil || state != ledger.OwnerHaltHalted || id != 1 {
		t.Fatalf("running: %d %d %v", state, id, err)
	}
	if state, id, err := db.OwnerBrake(ctx, -1); err != nil || state != ledger.OwnerHaltResumed || id != 2 {
		t.Fatalf("restarted: %d %d %v", state, id, err)
	}
	rows, err := db.Events(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if at, ok, err := ledger.EventTime(row.JSON); err != nil || !ok || at != 101 {
			t.Fatalf("noncanonical owner event: %q", row.JSON)
		}
	}
}

func TestShadowStatusRejectsFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shadow.json")
	if err := unix.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		_, code := shadowStatus(path, time.Now().UnixMilli())
		done <- code
	}()
	select {
	case code := <-done:
		if code != http.StatusServiceUnavailable {
			t.Fatalf("status: %d", code)
		}
	case <-time.After(time.Second):
		t.Fatal("reading status FIFO blocked")
	}
}
