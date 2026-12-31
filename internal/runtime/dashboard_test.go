package runtime

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDashboardRejectsNonLoopbackAndServesReadOnly(t *testing.T) {
	if err := runAIDashboard(t.Context(), []string{"--addr", "0.0.0.0:8787"}, new(strings.Builder)); err == nil {
		t.Fatal("expected non-loopback bind to be refused")
	}

	paperDir := t.TempDir()
	arenaDir := t.TempDir()
	runDir := filepath.Join(arenaDir, "sample-run")
	if err := os.MkdirAll(runDir, 0700); err != nil {
		t.Fatal(err)
	}
	report := map[string]any{
		"mode":            "ai_arena_historical_event_driven",
		"exchange_writes": 0,
		"steps_completed": 2,
		"summaries": []map[string]any{{
			"arm_id": "algo_optslow_baseline", "kind": "deterministic", "end_net_usd": 102.5,
		}},
	}
	if err := atomicJSON(filepath.Join(runDir, "arena_report.json"), report); err != nil {
		t.Fatal(err)
	}

	h := newDashboardHandler(paperDir, arenaDir)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Tetik2 İzleme Paneli") {
		t.Fatalf("unexpected dashboard HTML status=%d", rec.Code)
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("missing security headers")
	}

	req = httptest.NewRequest(http.MethodGet, "/api/sources", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sources status=%d", rec.Code)
	}
	var srcResp struct {
		ExchangeWrites int               `json:"exchange_writes"`
		Sources        []dashboardSource `json:"sources"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &srcResp); err != nil || srcResp.ExchangeWrites != 0 || len(srcResp.Sources) != 1 {
		t.Fatalf("bad sources response: %s %v", rec.Body.String(), err)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/state?source="+srcResp.Sources[0].ID, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "algo_optslow_baseline") {
		t.Fatalf("bad state response: %d %s", rec.Code, rec.Body.String())
	}

	// Ensure write methods are rejected.
	req = httptest.NewRequest(http.MethodPost, "/api/state", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for POST, got %d", rec.Code)
	}

	// Health check works cleanly.
	req = httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz status=%d", rec.Code)
	}
}
