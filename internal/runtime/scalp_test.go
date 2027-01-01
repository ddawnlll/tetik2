package runtime

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tetik/internal/guard"
	"tetik/internal/ledger"
	"tetik/internal/llm"
	"tetik/internal/signals"
)

// scalpRig answers model calls with the given tool arguments, in order.
func scalpRig(t *testing.T, onQuote func(*shadow), answers ...string) (*shadow, *[]string) {
	t.Helper()
	at := time.UnixMilli(1_800_000_000_000)
	clock := func() time.Time { return at }
	var s *shadow
	requests := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fapi/v1/ticker/bookTicker":
			if onQuote != nil {
				onQuote(s)
			}
			fmt.Fprintf(w, `{"symbol":"BTCUSDT","bidPrice":"69999.9","askPrice":"70000.0","time":%d}`, at.UnixMilli())
		case "/fapi/v1/klines":
			rows := make([][]any, 15)
			for i := range rows {
				rows[i] = []any{0, "70000.0", "70100.0", "69900.0", "70000.0", 0, at.UnixMilli() - int64(15-i)*900000}
			}
			_ = json.NewEncoder(w).Encode(rows)
		case "/v1/chat/completions":
			body, _ := io.ReadAll(r.Body)
			*requests = append(*requests, string(body))
			n := len(*requests) - 1
			if n >= len(answers) {
				http.Error(w, "down", http.StatusBadGateway)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"model": "m", "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5},
				"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": "c", "type": "function", "function": map[string]any{"name": "decide", "arguments": answers[n]}}}}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("TEST_KEY", "k")
	client, err := llm.New(srv.URL+"/v1", "TEST_KEY", 5*time.Second, 1)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	db, err := ledger.Open(t.Context(), filepath.Join(dir, "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.SQL().Exec(`INSERT INTO guard_state(day_utc,opening_balance_micro_usdt,source,recorded_at_ms) VALUES(?,?,'bootstrap',?)`, at.Unix()/86400, 100_000_000, at.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	budget, err := llm.CallBudget("gemini-app", 100, 1000, 10000)
	if err != nil {
		t.Fatal(err)
	}
	atr := int64(2000)
	p := &paper{Wallet: 100_000_000, Version: 1, ToolsMode: true}
	s = &shadow{db: db, paper: p, gate: guard.New(db.SQL(), p, clock), now: clock, checkpoint: filepath.Join(dir, "checkpoint.json"), paperActions: true, asyncWake: true, scalp: true,
		feed: publicFeed{base: srv.URL, http: srv.Client()}, client: client, model: "m", role: "trader", trader: "prompt", budget: budget, preflight: &paperPreflight{},
		dossier: &signals.Dossier{AsOf: at.UnixMilli() - 50, ATR15Ticks: &atr, Levels: map[string]signals.DossierLevel{}}, dossierVersion: 1}
	return s, requests
}

func runScalp(t *testing.T, s *shadow) {
	t.Helper()
	if err := s.scalpWake(t.Context(), map[string]any{"wake_id": 1}, 1, "close_1m", s.now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
}

func TestScalpOpensAtTheLiveQuoteWithinOnePercent(t *testing.T) {
	for _, c := range []struct {
		action, entry     string
		direction, priced int64
	}{{"open_long", "market", 1, 700_000}, {"open_short", "market", -1, 699_999}, {"open_long", "limit", 1, 699_999}, {"open_short", "limit", -1, 700_000}} {
		s, calls := scalpRig(t, nil, fmt.Sprintf(`{"action":%q,"entry":%q,"stop_ticks":4000,"target_ticks":6000,"reason":"test"}`, c.action, c.entry))
		runScalp(t, s)
		var lots, entry, stop, target int64
		if c.entry == "market" {
			if s.paper.Position == nil {
				t.Fatalf("%+v: no position: %v", c, s.decision)
			}
			x := s.paper.Position
			lots, entry, stop, target = x.Lots*c.direction, x.Entry, x.Stop, x.Target
		} else {
			if s.paper.Pending == nil || s.paper.PendingExpireMS != s.now().Add(scalpOrderTTL).UnixMilli() {
				t.Fatalf("%+v: no resting entry: %v", c, s.decision)
			}
			x := s.paper.Pending
			lots, entry, stop, target = x.Lots, x.Entry, x.Stop, x.Target
		}
		if entry != c.priced || stop != entry-c.direction*4000 || target != entry+c.direction*6000 || lots < 1 || lots*4000*100 > 1_000_000 {
			t.Fatalf("%+v: lots %d entry %d stop %d target %d", c, lots, entry, stop, target)
		}
		if len(*calls) != 1 {
			t.Fatal("want one model call, got", len(*calls))
		}
	}
}

func TestScalpSurvivesACandleThatClosesDuringTheQuote(t *testing.T) {
	quotes := 0
	s, _ := scalpRig(t, func(s *shadow) {
		if quotes++; quotes == 1 {
			s.mu.Lock()
			s.paper.Version++
			s.mu.Unlock()
		}
	}, `{"action":"open_long","entry":"market","stop_ticks":4000,"target_ticks":4000,"reason":"test"}`)
	runScalp(t, s)
	if s.paper.Position == nil || quotes != 2 {
		t.Fatalf("quotes %d, decision %v", quotes, s.decision)
	}
}

func TestScalpRefusalCanBeCorrectedOnce(t *testing.T) {
	tight := `{"action":"open_long","entry":"market","stop_ticks":500,"target_ticks":6000,"reason":"dar"}`
	s, calls := scalpRig(t, nil, tight, `{"action":"open_long","entry":"market","stop_ticks":4000,"target_ticks":6000,"reason":"ok"}`)
	runScalp(t, s)
	if s.paper.Position == nil || len(*calls) != 2 || !strings.Contains((*calls)[1], "stop_ticks must be at least") {
		t.Fatal(s.decision, len(*calls))
	}
	s, calls = scalpRig(t, nil, tight, tight)
	runScalp(t, s)
	if s.paper.Position != nil || len(*calls) != 2 || len(s.decision["actions"].([]string)) != 2 {
		t.Fatal("a tight stop must stay refused", s.decision)
	}
}

func TestScalpHoldCloseAndRefusals(t *testing.T) {
	s, calls := scalpRig(t, nil, `{"action":"hold","reason":"bekle"}`)
	runScalp(t, s)
	if s.decision["text"] != "bekle" || len(*calls) != 1 || s.paper.Version != 1 {
		t.Fatal(s.decision)
	}
	s, _ = scalpRig(t, nil, `{"action":"close","reason":"bitti"}`)
	s.paper.Position = &position{Lots: 1, Entry: 700_000, Stop: 696_000, Target: 706_000, Leverage: 5}
	runScalp(t, s)
	if s.paper.Position != nil {
		t.Fatal("not closed", s.decision)
	}
	// The guard still decides: a halted account opens nothing.
	open := `{"action":"open_long","entry":"market","stop_ticks":4000,"target_ticks":6000,"reason":"x"}`
	s, _ = scalpRig(t, nil, open, open)
	s.gate.Halt()
	runScalp(t, s)
	if s.paper.Position != nil {
		t.Fatal("opened while halted")
	}
	// An outage opens nothing and is retried later.
	s, _ = scalpRig(t, nil)
	runScalp(t, s)
	if s.paper.Position != nil || s.modelFailures != 1 || s.modelRetryAt.IsZero() {
		t.Fatal("outage not recorded")
	}
}

func TestParseScalpRejectsBadDecisions(t *testing.T) {
	call := func(name, args string) llm.Message {
		return llm.Message{ToolCalls: []llm.ToolCall{{ID: "1", Type: "function", Function: llm.FunctionCall{Name: name, Arguments: args}}}}
	}
	for _, m := range []llm.Message{{}, call("x", `{"action":"hold","reason":"a"}`), call("decide", `{"action":"hold"}`), call("decide", `{"action":"buy","reason":"a"}`),
		call("decide", `{"action":"open_long","reason":"a"}`), call("decide", `{"action":"open_long","entry":"market","stop_ticks":-1,"target_ticks":5,"reason":"a"}`),
		call("decide", `{"action":"hold","reason":"a","plan":{}}`), call("decide", `{"action":"hold","reason":"a"} x`)} {
		if d, err := parseScalp(m); err == nil {
			t.Errorf("accepted %+v", d)
		}
	}
}
