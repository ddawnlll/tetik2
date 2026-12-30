package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tetik/internal/moe"
)

func TestRunMoEPaperEndToEndReadOnlyAndRestartSafe(t *testing.T) {
	syms := []string{
		"BTCUSDT", "ETHUSDT", "SOLUSDT", "BNBUSDT", "XRPUSDT",
		"DOGEUSDT", "ADAUSDT", "AVAXUSDT", "LINKUSDT", "SUIUSDT",
		"APTUSDT", "ARBUSDT", "OPUSDT", "NEARUSDT",
	}

	var signedOrWriteHits atomic.Int64
	var stepShift atomic.Int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("X-MBX-APIKEY") != "" || strings.Contains(r.URL.RawQuery, "signature=") {
			signedOrWriteHits.Add(1)
			http.Error(w, "signed or write request forbidden", http.StatusForbidden)
			return
		}
		shift := stepShift.Load()
		nowClosedEnd := time.Now().UTC().Truncate(time.Hour).Add(time.Duration(shift-1) * time.Hour)
		if shift == 1 {
			nowClosedEnd = time.Now().UTC().Truncate(time.Hour)
		}

		switch r.URL.Path {
		case "/fapi/v1/exchangeInfo", "/api/v3/exchangeInfo":
			type sWire struct {
				Symbol       string           `json:"symbol"`
				Status       string           `json:"status"`
				ContractType string           `json:"contractType"`
				QuoteAsset   string           `json:"quoteAsset"`
				Filters      []map[string]any `json:"filters"`
			}
			out := make([]sWire, 0, len(syms))
			for _, sym := range syms {
				mn := "5"
				if sym == "BTCUSDT" {
					mn = "50"
				} else if sym == "ETHUSDT" {
					mn = "20"
				}
				out = append(out, sWire{
					Symbol: sym, Status: "TRADING", ContractType: "PERPETUAL", QuoteAsset: "USDT",
					Filters: []map[string]any{
						{"filterType": "MIN_NOTIONAL", "notional": mn},
						{"filterType": "LOT_SIZE", "minQty": "0.001", "stepSize": "0.001"},
					},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"symbols": out})

		case "/fapi/v1/ticker/24hr":
			out := make([]map[string]any, 0, len(syms))
			for i, sym := range syms {
				out = append(out, map[string]any{
					"symbol":      sym,
					"quoteVolume": fmt.Sprintf("%.2f", 100_000_000.0-float64(i)*2_000_000.0),
				})
			}
			_ = json.NewEncoder(w).Encode(out)

		case "/fapi/v1/klines", "/api/v3/klines":
			sym := r.URL.Query().Get("symbol")
			idx := 0
			for i, s := range syms {
				if s == sym {
					idx = i
					break
				}
			}
			dir := 1.0
			if idx%2 == 1 {
				dir = -1.0
			}
			basePx := 20.0 + float64(idx)*4.0
			if sym == "BTCUSDT" {
				basePx = 60000.0
			} else if sym == "ETHUSDT" {
				basePx = 3000.0
			}
			const n = 735
			rows := make([][]any, 0, n)
			start := nowClosedEnd.Add(-time.Duration(n) * time.Hour)
			for i := 0; i < n; i++ {
				openMS := start.Add(time.Duration(i) * time.Hour).UnixMilli()
				closeMS := openMS + 3599_999
				px := basePx * (1.0 + dir*0.15*float64(i)/float64(n))
				qv := 2_000_000.0 + float64(idx)*50_000.0
				tbqv := qv * (0.50 + dir*0.07)
				rows = append(rows, []any{
					openMS, fmt.Sprintf("%.4f", px), fmt.Sprintf("%.4f", px*1.005), fmt.Sprintf("%.4f", px*0.995),
					fmt.Sprintf("%.4f", px), "1000", closeMS, fmt.Sprintf("%.2f", qv), 500, "500", fmt.Sprintf("%.2f", tbqv), "0",
				})
			}
			_ = json.NewEncoder(w).Encode(rows)

		case "/fapi/v1/fundingRate":
			sym := r.URL.Query().Get("symbol")
			out := make([]map[string]any, 0, 24)
			for i := 0; i < 24; i++ {
				ft := nowClosedEnd.Add(-time.Duration(i*8) * time.Hour).UnixMilli()
				out = append(out, map[string]any{
					"symbol": sym, "fundingRate": "0.0003", "fundingTime": ft,
				})
			}
			_ = json.NewEncoder(w).Encode(out)

		case "/fapi/v1/premiumIndexKlines":
			rows := make([][]any, 0, 30)
			for i := 0; i < 30; i++ {
				openMS := nowClosedEnd.Add(-time.Duration(30-i) * time.Hour).UnixMilli()
				rows = append(rows, []any{openMS, "0.0004", "0.0005", "0.0003", "0.0004"})
			}
			_ = json.NewEncoder(w).Encode(rows)

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	var buf bytes.Buffer
	args := []string{
		"--once", "--dir", dir, "--capital-usd", "1000", "--top-k", "14",
		"--fapi-base", srv.URL, "--spot-base", srv.URL,
	}
	if err := Run(context.Background(), "moe-paper", args, &buf); err != nil {
		t.Fatalf("moe-paper step 1 failed: %v", err)
	}
	if signedOrWriteHits.Load() != 0 {
		t.Fatalf("expected 0 signed/write hits, got %d", signedOrWriteHits.Load())
	}
	var rep1 moe.PaperStepReport
	if err := json.Unmarshal(buf.Bytes(), &rep1); err != nil {
		t.Fatalf("decode step 1 report: %v\nraw=%s", err, buf.String())
	}
	if rep1.StepNumber != 1 || rep1.ExchangeWrites != 0 || len(rep1.Arms) != 3 {
		t.Fatalf("unexpected step 1 report: %+v", rep1)
	}

	// Verify state.json, comparison.json, steps.jsonl persisted cleanly on disk.
	for _, fn := range []string{"state.json", "comparison.json", "steps.jsonl"} {
		if _, err := os.Stat(filepath.Join(dir, fn)); err != nil {
			t.Fatalf("expected persisted file %s: %v", fn, err)
		}
	}

	// Restart process 1 hour later and confirm step 2 resumes seamlessly from state.json!
	stepShift.Store(1)
	buf.Reset()
	if err := Run(context.Background(), "moe-paper", args, &buf); err != nil {
		t.Fatalf("moe-paper step 2 restart failed: %v", err)
	}
	var rep2 moe.PaperStepReport
	if err := json.Unmarshal(buf.Bytes(), &rep2); err != nil {
		t.Fatalf("decode step 2 report: %v", err)
	}
	if rep2.StepNumber != 2 {
		t.Fatalf("expected resumed step_number=2, got %d", rep2.StepNumber)
	}
	t.Run("AI paper restart and emergency halt", func(t *testing.T) {
		paperDir := t.TempDir()
		flags := []string{"--once", "--dir", paperDir, "--top-k", "14", "--fapi-base", srv.URL, "--spot-base", srv.URL}
		var first, again bytes.Buffer
		if err := runAIPaper(context.Background(), flags, &first); err != nil {
			t.Fatal(err)
		}
		if err := runAIPaper(context.Background(), flags, &again); err != nil || first.String() != again.String() {
			t.Fatal("restart mismatch", err)
		}
		if err := checkPaperHealth(paperDir, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := checkPaperHealth(paperDir, time.Now().Add(2*time.Hour)); err == nil {
			t.Fatal("watchdog accepted stale report")
		}
		if err := runAIPaper(context.Background(), append(flags, "--top-k", "13"), &again); err == nil {
			t.Fatal("changed configuration accepted")
		}
		if err := os.WriteFile(filepath.Join(paperDir, "HALT"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := runAIPaper(context.Background(), flags, &again); err == nil {
			t.Fatal("ignored HALT")
		}
	})
	if signedOrWriteHits.Load() != 0 {
		t.Fatalf("expected 0 signed/write hits after restart, got %d", signedOrWriteHits.Load())
	}
}
