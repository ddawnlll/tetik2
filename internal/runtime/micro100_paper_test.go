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

func TestRunMicro100PaperEndToEndReadOnlyExact100USD(t *testing.T) {
	syms := []string{
		"BTCUSDT", "ETHUSDT", "SOLUSDT", "BNBUSDT", "XRPUSDT",
		"DOGEUSDT", "ADAUSDT", "AVAXUSDT", "LINKUSDT", "SUIUSDT",
		"APTUSDT", "ARBUSDT", "OPUSDT", "NEARUSDT", "ATOMUSDT", "LTCUSDT",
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
					"quoteVolume": fmt.Sprintf("%.2f", 120_000_000.0-float64(i)*3_000_000.0),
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
			basePx := 15.0 + float64(idx)*3.0
			if sym == "BTCUSDT" {
				basePx = 65000.0
			} else if sym == "ETHUSDT" {
				basePx = 3200.0
			}
			const n = 735
			rows := make([][]any, 0, n)
			start := nowClosedEnd.Add(-time.Duration(n) * time.Hour)
			for i := 0; i < n; i++ {
				openMS := start.Add(time.Duration(i) * time.Hour).UnixMilli()
				closeMS := openMS + 3599_999
				px := basePx * (1.0 + dir*0.18*float64(i)/float64(n))
				qv := 4_000_000.0 + float64(idx)*100_000.0
				tbqv := qv * (0.50 + dir*0.08)
				rows = append(rows, []any{
					openMS, fmt.Sprintf("%.4f", px), fmt.Sprintf("%.4f", px*1.006), fmt.Sprintf("%.4f", px*0.994),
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
					"symbol": sym, "fundingRate": "0.0002", "fundingTime": ft,
				})
			}
			_ = json.NewEncoder(w).Encode(out)

		case "/fapi/v1/premiumIndexKlines":
			rows := make([][]any, 0, 30)
			for i := 0; i < 30; i++ {
				openMS := nowClosedEnd.Add(-time.Duration(30-i) * time.Hour).UnixMilli()
				rows = append(rows, []any{openMS, "0.0003", "0.0004", "0.0002", "0.0003"})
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
		"--once", "--dir", dir, "--start-usd", "100", "--top-k", "16",
		"--fapi-base", srv.URL, "--spot-base", srv.URL,
	}
	if err := Run(context.Background(), "micro100-paper", args, &buf); err != nil {
		t.Fatalf("micro100-paper step 1 failed: %v", err)
	}
	if signedOrWriteHits.Load() != 0 {
		t.Fatalf("expected 0 signed/write hits, got %d", signedOrWriteHits.Load())
	}
	var rep1 moe.Micro100StepReport
	if err := json.Unmarshal(buf.Bytes(), &rep1); err != nil {
		t.Fatalf("decode step 1 report: %v\nraw=%s", err, buf.String())
	}
	if rep1.StepNumber != 1 || rep1.ExchangeWrites != 0 || len(rep1.Arms) != 3 {
		t.Fatalf("unexpected step 1 report: %+v", rep1)
	}
	for _, a := range rep1.Arms {
		if a.CapitalTier != "T1_$100_Micro" {
			t.Errorf("arm %s expected T1_$100_Micro at $100, got %s", a.ArmID, a.CapitalTier)
		}
		if a.Liquidated {
			t.Errorf("arm %s unexpectedly liquidated on step 1", a.ArmID)
		}
	}

	// Verify state.json, report.json, steps.jsonl persisted cleanly on disk and BTC/ETH excluded at $100!
	rawState, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatalf("read state.json: %v", err)
	}
	var st moe.Micro100PaperState
	if err := json.Unmarshal(rawState, &st); err != nil {
		t.Fatalf("unmarshal state.json: %v", err)
	}
	for _, arm := range st.Arms {
		if _, hasBTC := arm.Positions["BTCUSDT"]; hasBTC {
			t.Errorf("arm %s opened $50-min BTCUSDT at $100 tier", arm.ArmID)
		}
		if _, hasETH := arm.Positions["ETHUSDT"]; hasETH {
			t.Errorf("arm %s opened $20-min ETHUSDT at $100 tier", arm.ArmID)
		}
	}
	for _, fn := range []string{"report.json", "steps.jsonl"} {
		if _, err := os.Stat(filepath.Join(dir, fn)); err != nil {
			t.Fatalf("expected persisted file %s: %v", fn, err)
		}
	}

	// Restart 1 hour later and confirm step 2 resumes seamlessly!
	stepShift.Store(1)
	buf.Reset()
	if err := Run(context.Background(), "micro100-paper", args, &buf); err != nil {
		t.Fatalf("micro100-paper step 2 restart failed: %v", err)
	}
	var rep2 moe.Micro100StepReport
	if err := json.Unmarshal(buf.Bytes(), &rep2); err != nil {
		t.Fatalf("decode step 2 report: %v", err)
	}
	if rep2.StepNumber != 2 || rep2.ExchangeWrites != 0 {
		t.Fatalf("expected step 2 with 0 exchange writes, got %+v", rep2)
	}
	if signedOrWriteHits.Load() != 0 {
		t.Fatalf("expected 0 signed/write hits after restart, got %d", signedOrWriteHits.Load())
	}
}
