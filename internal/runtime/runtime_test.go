package runtime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"tetik/internal/guard"
	"tetik/internal/ledger"
	"tetik/internal/llm"
)

func TestObservationIndicatorsRequireContiguousWarmup(t *testing.T) {
	rows := make([]candle, 20)
	for i := range rows {
		rows[i] = candle{At: int64(i+1) * 60_000, Open: 700000, Close: 700000, High: 700010, Low: 699990}
	}
	warm := observationIndicators(rows)
	if warm["ema_20_usdt"] != 70000 || warm["atr_14_usdt"] != 2 || len(warm) != 3 {
		t.Fatalf("unexpected warmed indicators: %v", warm)
	}
	rows[len(rows)-1].At += 60_000
	if got := observationIndicators(rows); len(got) != 0 {
		t.Fatalf("published indicators over a market gap: %v", got)
	}
}

func TestPaperScenarios(t *testing.T) {
	for name, pnl := range map[string]int64{"entry-tp": 800_000, "entry-sl": -400_000, "same-candle": -400_000} {
		var buf bytes.Buffer
		if err := runScenario(t.Context(), name, "../../config", "", &buf); err != nil {
			t.Fatal(err)
		}
		var got struct {
			Fills  int   `json:"paper_fills"`
			PnL    int64 `json:"realized_pnl_micro_usdt"`
			Signed int   `json:"signed_endpoints"`
		}
		if err := json.Unmarshal(buf.Bytes(), &got); err != nil || got.Fills != 2 || got.PnL != pnl || got.Signed != 0 {
			t.Fatalf("%s: %+v, %v", name, got, err)
		}
	}
}

func TestShadowModelObservationAndUsage(t *testing.T) {
	t.Setenv("TEST_MODEL_KEY", "fake-credential")
	at := time.UnixMilli(1_800_000_000_000)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fapi/v1/klines":
			if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.URL.Query().Get("symbol") != "BTCUSDT" {
				t.Error("unsafe public request")
			}
			fmt.Fprintf(w, `[[0,"70000.0","70001.0","69999.0","70000.0","0",%d]]`, at.UnixMilli()-500)
		case "/v1/chat/completions":
			if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer fake-credential" {
				t.Error("invalid model request")
			}
			var req llm.Request
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Tools) != 0 || len(req.Messages) != 2 {
				t.Errorf("bad request: %v", err)
			}
			fmt.Fprint(w, `{"model":"test-model","choices":[{"message":{"role":"assistant","content":"Model observation"}}],"usage":{"prompt_tokens":1000,"completion_tokens":100}}`)
		default:
			t.Errorf("unexpected endpoint %q", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer fake.Close()
	root := t.TempDir()
	db, err := ledger.Open(t.Context(), filepath.Join(root, "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p := paper{Wallet: 20_000_000}
	clock := func() time.Time { return at }
	client, err := llm.New(fake.URL+"/v1", "TEST_MODEL_KEY", 2*time.Second, 1)
	if err != nil {
		t.Fatal(err)
	}
	s := shadow{db: db, paper: &p, gate: guard.New(db.SQL(), &p, clock), started: at, now: clock, client: client, model: "test-model", trader: "fixture", root: root, checkpoint: filepath.Join(root, "checkpoint.json"), statusPath: filepath.Join(root, "state.json"), feed: publicFeed{base: fake.URL, http: fake.Client()}}
	if err := s.poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.wakes != 1 || s.calls != 1 || s.klines != 1 || p.Fills != 0 {
		t.Fatalf("incorrect counters: %d %d %d %d", s.wakes, s.calls, s.klines, p.Fills)
	}
	var spend int64
	if err = db.SQL().QueryRow(`SELECT SUM(cost_micro_usd) FROM budget`).Scan(&spend); err != nil || spend <= 0 {
		t.Fatalf("usage %d: %v", spend, err)
	}
}
