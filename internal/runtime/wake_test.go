package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"tetik/internal/guard"
	"tetik/internal/llm"
)

// wakeRig starts at 12:00:01 UTC, which is both a 1h and a 4h close, with the
// shipped wake frames.
func wakeRig(t *testing.T) (*paperRig, context.Context) {
	t.Helper()
	r, ctx := newPaperRig(t)
	r.s.wakeOn = []string{"1h", "4h"}
	return r, ctx
}

// minutes polls once per minute, as the live loop does for each new candle.
func (r *paperRig) minutes(ctx context.Context, n int) {
	r.t.Helper()
	for range n {
		r.now = r.now.Add(time.Minute)
		if err := r.s.poll(ctx); err != nil {
			r.t.Fatal(err)
		}
	}
}

// fiveMinutes advances n candles in steps of five, to keep long spans fast.
func (r *paperRig) fiveMinutes(ctx context.Context, n int) {
	r.t.Helper()
	for ; n > 0; n -= 5 {
		r.now = r.now.Add(5 * time.Minute)
		if err := r.s.poll(ctx); err != nil {
			r.t.Fatal(err)
		}
	}
}

// reasons lists the recorded wake reasons in order.
func (r *paperRig) reasons() []string {
	r.t.Helper()
	events, err := r.s.db.Events(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, e := range events {
		if e.Kind != "shadow_observation" {
			continue
		}
		var body struct {
			Reason string `json:"wake_reason"`
		}
		if err := json.Unmarshal(e.JSON, &body); err != nil {
			r.t.Fatal(err)
		}
		out = append(out, body.Reason)
	}
	return out
}

func (r *paperRig) wantReasons(want ...string) {
	r.t.Helper()
	if got := r.reasons(); !slices.Equal(got, want) {
		r.t.Fatalf("wakes %v, want %v", got, want)
	}
	if r.calls != len(want) {
		r.t.Fatalf("model calls %d, want %d", r.calls, len(want))
	}
}

func TestWakeOnlyOnHourlyClose(t *testing.T) {
	r, ctx := wakeRig(t)
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	r.wantReasons("startup")
	r.minutes(ctx, 59)
	r.wantReasons("startup")
	r.minutes(ctx, 1)
	r.wantReasons("startup", "close_1h")
	if r.s.klines != 61 {
		t.Fatalf("candles must still arrive every minute: %d", r.s.klines)
	}
	var seen struct {
		Reason string `json:"wake_reason"`
	}
	messages := r.seen[1].Messages
	if err := json.Unmarshal([]byte(messages[len(messages)-1].Content), &seen); err != nil || seen.Reason != "close_1h" {
		t.Fatalf("the model does not see the reason: %+v %v", seen, err)
	}
}

func TestWakeFourHourCloseOnce(t *testing.T) {
	r, ctx := wakeRig(t)
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	r.fiveMinutes(ctx, 240)
	r.wantReasons("startup", "close_1h", "close_1h", "close_1h", "close_4h")
	r.fiveMinutes(ctx, 55)
	if r.calls != 5 {
		t.Fatalf("calls %d", r.calls)
	}
}

func TestWakeOnFillAndExit(t *testing.T) {
	r, ctx := wakeRig(t)
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	r.s.paper.Pending = &guard.Order{Direction: 1, Lots: 1, Entry: 699_000, Stop: 695_000, Leverage: 20, Kind: "post_only"}
	r.s.paper.PendingAfter = r.now.UnixMilli()
	r.s.seen = *r.s.paper
	low := map[int]int64{5: 698_999, 9: 695_000}
	begin := r.now
	r.bar = func(at int64) candle {
		c := candle{At: at, Open: 700_000, High: 700_010, Low: 699_990, Close: 700_000}
		if l, ok := low[int((at-begin.UnixMilli())/60_000)+1]; ok {
			c.Low = l
		}
		return c
	}
	r.minutes(ctx, 20)
	r.wantReasons("startup", "filled", "closed")

	// An order that the harness cancels also needs a decision.
	r.s.paper.Pending = &guard.Order{Direction: 1, Lots: 2, Entry: 690_000, Stop: 686_000, Leverage: 20, Kind: "post_only"}
	r.s.paper.PendingAfter = r.now.UnixMilli()
	r.s.seen = *r.s.paper
	if _, err := r.s.db.SQL().Exec(`INSERT INTO directives(kind,value,set_by,set_ms,active) VALUES('max_size','0.001','fixture',?,1)`, r.now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	r.minutes(ctx, 3)
	r.wantReasons("startup", "filled", "closed", "order_cancelled")

	// Entry and stop inside one candle is one closed trade.
	s := &shadow{wakes: 1, wakeOn: []string{"1h"}}
	before := paper{LastCandle: 59_999, Pending: &guard.Order{}}
	if got := s.wakeReason(before, paper{LastCandle: 119_999, Fills: 2}, candle{At: 119_999}); got != "closed" {
		t.Fatalf("same-candle trade: %q", got)
	}
	// A trade event outranks a close in the same candle.
	if got := s.wakeReason(paper{LastCandle: 3_539_999}, paper{LastCandle: 3_599_999, Fills: 1, Position: &position{}}, candle{At: 3_599_999}); got != "filled" {
		t.Fatalf("fill on the hour: %q", got)
	}
}

func TestProtectionRunsBetweenWakes(t *testing.T) {
	r, ctx := wakeRig(t)
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	r.openLong(696_000)
	r.s.seen = *r.s.paper
	hit := r.now.Add(7*time.Minute).UnixMilli()/60_000*60_000 - 1
	r.bar = func(at int64) candle {
		c := candle{At: at, Open: 700_000, High: 700_010, Low: 699_990, Close: 700_000}
		if at == hit {
			c.Low = 696_000
		}
		return c
	}
	r.minutes(ctx, 6)
	if r.s.paper.Position == nil {
		t.Fatal("closed too early")
	}
	r.wantReasons("startup") // no call while the stop is watched
	r.minutes(ctx, 1)
	if r.s.paper.Position != nil || r.s.paper.LastCandle != hit || r.s.paper.Realized != -400_000 {
		t.Fatalf("paper=%+v", r.s.paper)
	}
	r.wantReasons("startup", "closed")
}

func TestWakeOnceAfterOutage(t *testing.T) {
	r, ctx := wakeRig(t)
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	r.now = r.now.Add(9*time.Hour + 20*time.Minute) // nine 1h and two 4h closes missed
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	r.minutes(ctx, 5)
	r.wantReasons("startup", "close_4h")

	// A wake lost to a provider error is delivered once the provider is back.
	r.model = func(call int, _ llm.Request) (int, string) {
		if call == 3 {
			return 500, ""
		}
		return 200, textReply("wait")
	}
	r.s.resilience.RetryBase = 150 * time.Second
	r.minutes(ctx, 35) // 22:00 close fails
	if got := r.reasons(); r.calls != 3 || !slices.Equal(got, []string{"startup", "close_4h", "close_1h"}) {
		t.Fatalf("calls=%d reasons=%v", r.calls, got)
	}
	r.minutes(ctx, 10)
	r.wantReasons("startup", "close_4h", "close_1h", "close_1h")
}

func TestWakeSlowBudgetSkipsOnlyHourlyCloses(t *testing.T) {
	r, ctx := wakeRig(t)
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	budget := llm.DefaultBudget()
	month := budget.Windows[len(budget.Windows)-1]
	if _, err := r.s.db.SQL().Exec(`INSERT INTO budget(ts_ms,provider,model,cost_micro_usd) VALUES(?,?,'m',?)`, r.now.Add(-20*24*time.Hour).UnixMilli(), budget.Provider, month.Limit*int64(budget.SlowPct+1)/100); err != nil {
		t.Fatal(err)
	}
	r.fiveMinutes(ctx, 200)
	if r.calls != 1 {
		t.Fatalf("hourly closes were not skipped: %d", r.calls)
	}
	r.fiveMinutes(ctx, 40)
	if r.calls != 2 {
		t.Fatalf("the 4h close was skipped: %d", r.calls)
	}
	r.openLong(696_000)
	r.s.seen = *r.s.paper
	r.bar = func(at int64) candle {
		return candle{At: at, Open: 700_000, High: 700_010, Low: 695_000, Close: 700_000}
	}
	r.minutes(ctx, 1)
	if got := r.reasons(); r.calls != 3 || got[len(got)-1] != "closed" {
		t.Fatalf("an event wake was skipped: calls=%d %v", r.calls, got)
	}
}

func TestPaperPromptNamesOnlyRealTools(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("..", "..", "prompts", paperPromptFile))
	if err != nil {
		t.Fatal(err)
	}
	real := map[string]bool{}
	for _, raw := range paperTools() {
		var tool struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		}
		if err := json.Unmarshal(raw, &tool); err != nil || tool.Function.Name == "" {
			t.Fatal(err)
		}
		real[tool.Function.Name] = true
	}
	named := map[string]bool{}
	for _, m := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(string(text), -1) {
		if !real[m[1]] {
			t.Errorf("%q is not a paper tool", m[1])
		}
		named[m[1]] = true
	}
	for name := range real {
		if !named[name] {
			t.Errorf("the prompt does not explain %q", name)
		}
	}
	for _, missing := range []string{"convene_desk", "sleep", "define_trigger", "run_python"} {
		if strings.Contains(string(text), missing) {
			t.Errorf("the prompt names %q", missing)
		}
	}
	if !strings.Contains(string(text), "No trading edge is proven") {
		t.Error("the prompt does not state that no edge is proven")
	}
}

// restingEntry places a simulated entry far from the market.
func (r *paperRig) restingEntry() {
	r.s.paper.Pending = &guard.Order{Direction: 1, Lots: 1, Entry: 690_000, Stop: 686_000, Leverage: 20, Kind: "post_only"}
	r.s.paper.PendingAfter = r.now.UnixMilli()
	r.s.seen = *r.s.paper
}

func TestWakeWaitsForMissingFrame(t *testing.T) {
	for _, tc := range []struct{ failures, minutes int }{{1, 1}, {100, 3}} {
		r, ctx := wakeRig(t)
		if err := r.s.poll(ctx); err != nil {
			t.Fatal(err)
		}
		r.minutes(ctx, 59)
		failed := 0
		r.feed = func(w http.ResponseWriter, req *http.Request) bool {
			if req.URL.Query().Get("interval") != "1h" || failed >= tc.failures {
				return false
			}
			failed++
			w.WriteHeader(503)
			return true
		}
		r.minutes(ctx, tc.minutes) // the close, and all but the last retry
		r.wantReasons("startup")
		r.minutes(ctx, 1)
		r.wantReasons("startup", "close_1h") // bounded: it does not wait for ever
		if missing := strings.Contains(observed(t, r), `"candles_1h"`); missing != (tc.failures == 100) {
			t.Fatalf("%d failures: 1h candles missing: %t", tc.failures, missing)
		}
		r.minutes(ctx, 5)
		r.wantReasons("startup", "close_1h")
	}
}

func TestWakeCancelledOrderDoesNotLoop(t *testing.T) {
	r, ctx := wakeRig(t)
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		r.restingEntry()
		r.now = r.now.Add(2 * time.Minute) // two candles at once: the entry is cancelled
		if err := r.s.poll(ctx); err != nil {
			t.Fatal(err)
		}
		if r.s.paper.Pending != nil {
			t.Fatal("the entry survived a backfill")
		}
	}
	r.wantReasons("startup", "order_cancelled")
	r.minutes(ctx, 51)
	r.restingEntry()
	r.now = r.now.Add(2 * time.Minute) // cancelled again, but on the hour
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	r.wantReasons("startup", "order_cancelled", "close_1h")
}

func TestWakeReportsOrderCancelledByProviderFailure(t *testing.T) {
	r, ctx := wakeRig(t)
	r.model = func(call int, _ llm.Request) (int, string) {
		if call == 2 {
			return 500, ""
		}
		return 200, textReply("wait")
	}
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	r.minutes(ctx, 59)
	r.restingEntry()
	r.minutes(ctx, 3)
	if r.s.paper.Pending != nil {
		t.Fatal("the entry survived the provider failure")
	}
	r.wantReasons("startup", "close_1h", "order_cancelled")
}

func TestStatusShowsStopAndTarget(t *testing.T) {
	r, ctx := wakeRig(t)
	r.openLong(696_000)
	r.s.paper.Position.Target = 710_000
	p, _ := r.s.status(ctx)["position"].(map[string]any)
	if p["stop_ticks"] != int64(696_000) || p["target_ticks"] != int64(710_000) {
		t.Fatalf("position %v", p)
	}
}

// observed is the dossier of the last model call.
func observed(t *testing.T, r *paperRig) string {
	t.Helper()
	b, err := json.Marshal(r.s.dossier)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
