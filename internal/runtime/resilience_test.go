package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"tetik/internal/config"
	"tetik/internal/guard"
	"tetik/internal/ledger"
	"tetik/internal/llm"
)

// paperRig runs the real paper loop against local fakes on a fake clock.
// Waiting moves the clock forward, so no test sleeps.
type paperRig struct {
	t      *testing.T
	s      *shadow
	now    time.Time
	waits  []time.Duration
	stop   context.CancelFunc
	onWait func(waits int) // called before the clock moves; may call stop

	feed  func(w http.ResponseWriter, r *http.Request) bool // true: request handled
	bar   func(at int64) candle                             // price path; At is the close time
	model func(call int, req llm.Request) (status int, body string)
	calls int
	seen  []llm.Request
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// brokenBody makes the fake provider drop the connection inside its reply.
const brokenBody = "broken body"

func textReply(text string) string {
	return fmt.Sprintf(`{"model":"test-model","choices":[{"message":{"role":"assistant","content":%q}}],"usage":{"prompt_tokens":1000,"completion_tokens":100}}`, text)
}

func toolReply(calls ...llm.ToolCall) string {
	b, err := json.Marshal(calls)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf(`{"model":"test-model","choices":[{"message":{"role":"assistant","content":"","tool_calls":%s}}],"usage":{"prompt_tokens":1000,"completion_tokens":100}}`, b)
}

func toolCall(id, name, args string) llm.ToolCall {
	return llm.ToolCall{ID: id, Type: "function", Function: llm.FunctionCall{Name: name, Arguments: args}}
}

func usd(ticks int64) string { return fmt.Sprintf("%d.%d", ticks/10, ticks%10) }

func newPaperRig(t *testing.T) (*paperRig, context.Context) {
	t.Helper()
	t.Setenv("TEST_MODEL_KEY", "fake-credential")
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	// 12:00:01 UTC, one second after a minute close.
	r := &paperRig{t: t, now: time.Date(2027, 1, 15, 12, 0, 1, 0, time.UTC), stop: cancel}
	r.bar = func(at int64) candle {
		return candle{At: at, Open: 700_000, High: 700_010, Low: 699_990, Close: 700_000}
	}
	r.model = func(int, llm.Request) (int, string) { return 200, textReply("wait") }
	server := httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(server.Close)
	root := t.TempDir()
	db, err := ledger.Open(ctx, filepath.Join(root, "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	client, err := llm.New(server.URL+"/v1", "TEST_MODEL_KEY", 5*time.Second, 1)
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return r.now }
	p := &paper{Wallet: 20_000_000, ToolsMode: true, Version: 1}
	if _, err := db.SQL().Exec(`INSERT INTO guard_state(day_utc,opening_balance_micro_usdt,source,recorded_at_ms) VALUES (?,?,'bootstrap',?)`, r.now.Unix()/86400, p.Wallet, r.now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	r.s = &shadow{db: db, paper: p, gate: guard.New(db.SQL(), p, clock), started: r.now, now: clock, client: client, model: "test-model", trader: "fixture", root: root,
		checkpoint: filepath.Join(root, "checkpoint.json"), statusPath: filepath.Join(root, "state.json"), paperActions: true,
		feed:       publicFeed{base: server.URL, http: &http.Client{Timeout: 30 * time.Second}},
		resilience: config.Resilience{RetryBase: 5 * time.Second, RetryMax: 5 * time.Minute, MaxBackfillCandles: 1000}}
	r.s.wait = func(_ context.Context, d time.Duration) {
		r.waits = append(r.waits, d)
		if r.onWait != nil {
			r.onWait(len(r.waits))
		}
		r.now = r.now.Add(d)
	}
	return r, ctx
}

func (r *paperRig) serve(w http.ResponseWriter, req *http.Request) {
	if req.Header.Get("X-MBX-APIKEY") != "" || req.URL.Query().Has("signature") {
		r.t.Error("paper mode sent a signed request")
	}
	if req.URL.Path == "/v1/chat/completions" {
		var body llm.Request
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			r.t.Error(err)
		}
		r.calls++
		r.seen = append(r.seen, body)
		status, reply := r.model(r.calls, body)
		if reply == brokenBody {
			w.WriteHeader(status)
			fmt.Fprint(w, "{")
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(status)
		fmt.Fprint(w, reply)
		return
	}
	// Programs that look for new local servers ask for "/". The paper loop never
	// does, and these requests must not count as feed requests.
	if req.URL.Path == "/" {
		http.NotFound(w, req)
		return
	}
	if r.feed != nil && r.feed(w, req) {
		return
	}
	switch req.URL.Path {
	case "/fapi/v1/ticker/bookTicker":
		fmt.Fprintf(w, `{"symbol":"BTCUSDT","bidPrice":"69999.9","askPrice":"70000.0","time":%d}`, r.now.UnixMilli())
	case "/fapi/v1/klines":
		frame, err := time.ParseDuration(req.URL.Query().Get("interval"))
		if err != nil {
			r.t.Error(err)
		}
		limit, err := strconv.Atoi(req.URL.Query().Get("limit"))
		if err != nil || limit > 1500 {
			r.t.Errorf("limit %q: %v", req.URL.Query().Get("limit"), err)
		}
		ms := frame.Milliseconds()
		last := r.now.UnixMilli()/ms*ms + ms - 1 // the candle still open
		rows := make([][]any, 0, limit)
		for at := last - int64(limit-1)*ms; at <= last; at += ms {
			c := r.bar(at)
			rows = append(rows, []any{at - ms + 1, usd(c.Open), usd(c.High), usd(c.Low), usd(c.Close), "1.0", at})
		}
		_ = json.NewEncoder(w).Encode(rows)
	default:
		http.NotFound(w, req)
	}
}

// lastClosed is the close time of the newest finished 1m candle.
func (r *paperRig) lastClosed() int64 { return r.now.UnixMilli()/60_000*60_000 - 1 }

func (r *paperRig) events(kind string) int {
	r.t.Helper()
	var n int
	if err := r.s.db.SQL().QueryRow(`SELECT COUNT(*) FROM events WHERE kind=?`, kind).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

func TestPaperLoopSurvivesFeedOutage(t *testing.T) {
	r, ctx := newPaperRig(t)
	start := r.lastClosed()
	failures := 0
	begin := r.now
	var asked []time.Duration
	r.s.feed.http.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Query().Get("interval") == "1m" {
			asked = append(asked, r.now.Sub(begin))
		}
		// The second failure is a request that never gets an answer. Its own
		// deadline is already over, so the test does not wait for it.
		if req.URL.Query().Get("interval") == "1m" && failures == 1 {
			failures++
			ctx, cancel := context.WithTimeout(req.Context(), 0)
			defer cancel()
			req = req.WithContext(ctx)
		}
		return http.DefaultTransport.RoundTrip(req)
	})
	r.feed = func(w http.ResponseWriter, req *http.Request) bool {
		if req.URL.Query().Get("interval") != "1m" || r.s.klines == 0 {
			return false
		}
		if failures > 0 {
			return false
		}
		failures++
		w.WriteHeader(500)
		return true
	}
	r.onWait = func(n int) {
		switch n {
		case 2: // first failure: the outage is visible to the owner
			c := r.s.status(ctx)["counters"].(map[string]any)
			if c["feed_failures"] != 1 {
				t.Errorf("status hides the outage: %v", c)
			}
			r.now = r.now.Add(2 * time.Minute)
		case 5:
			r.stop()
		}
	}
	if err := runLoop(ctx, 0, io.Discard, r.s); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("loop died: %v", err)
	}
	// Success, failure, failure 5s later, one idle tick, success 10s later.
	if fmt.Sprint(r.waits) != "[5s 5s 5s 5s 5s]" || fmt.Sprint(asked) != "[0s 5s 2m10s 2m20s]" {
		t.Fatalf("waits %v, feed requests at %v", r.waits, asked)
	}
	missed := (r.s.paper.LastCandle - start) / 60_000
	if missed < 2 || r.s.klines != uint64(missed)+1 || r.s.gaps != 0 || r.s.feedFailures != 0 {
		t.Fatalf("missed=%d klines=%d gaps=%d failures=%d", missed, r.s.klines, r.s.gaps, r.s.feedFailures)
	}

	// Malformed data is not an outage: the loop must end.
	bad, ctx := newPaperRig(t)
	bad.feed = func(w http.ResponseWriter, _ *http.Request) bool { fmt.Fprint(w, `[["x"]]`); return true }
	var feed feedError
	if err := runLoop(ctx, 0, io.Discard, bad.s); err == nil || errors.As(err, &feed) || len(bad.waits) != 0 {
		t.Fatalf("malformed data: err=%v waits=%v", err, bad.waits)
	}

	for n, want := range map[int]time.Duration{1: 5 * time.Second, 2: 10 * time.Second, 6: 160 * time.Second, 7: 5 * time.Minute, 1 << 30: 5 * time.Minute} {
		if got := backoff(n, 5*time.Second, 5*time.Minute); got != want {
			t.Errorf("backoff(%d)=%v, want %v", n, got, want)
		}
	}
	for status, retry := range map[int]bool{429: true, 500: true, 503: true, 400: false, 403: false, 302: false} {
		one, ctx := newPaperRig(t)
		one.feed = func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(status); return true }
		if _, err := one.s.feed.klines(ctx, "1m", one.now); err == nil || errors.As(err, &feed) != retry {
			t.Errorf("HTTP %d: retryable=%v err=%v", status, !retry, err)
		}
	}
}

// openLong puts a protected long position into the rig at the last closed candle.
func (r *paperRig) openLong(stop int64) {
	r.s.paper.LastCandle = r.lastClosed()
	r.s.paper.Position = &position{Lots: 1, Entry: 700_000, Stop: stop, Target: 710_000, Leverage: 20}
	r.s.paper.Fills = 1
}

func TestPaperStopHitDuringOutageIsApplied(t *testing.T) {
	for name, tc := range map[string]struct{ open, exit int64 }{
		"at the stop":         {700_000, 696_000},
		"gap to a worse open": {690_000, 690_000},
	} {
		t.Run(name, func(t *testing.T) {
			r, ctx := newPaperRig(t)
			r.openLong(696_000)
			crash := r.s.paper.LastCandle + 100*60_000 // candle 100 of a 180-minute outage
			r.bar = func(at int64) candle {
				if at == crash {
					return candle{At: at, Open: tc.open, High: 700_000, Low: 689_000, Close: 700_000}
				}
				return candle{At: at, Open: 700_000, High: 700_010, Low: 699_990, Close: 700_000}
			}
			r.now = r.now.Add(180 * time.Minute)
			if err := r.s.poll(ctx); err != nil {
				t.Fatal(err)
			}
			p := r.s.paper
			if p.Position != nil || p.Fills != 2 || p.Realized != (tc.exit-700_000)*100 || r.s.klines != 180 {
				t.Fatalf("position=%+v realized=%d klines=%d", p.Position, p.Realized, r.s.klines)
			}
			if len(r.seen) != 1 || strings.Count(r.seen[0].Messages[1].Content, `"closed_at_ms"`) != 61 {
				t.Fatalf("the backfill must not grow the observation: %d calls", len(r.seen))
			}
		})
	}
}

func TestPaperGapBeyondBackfillExits(t *testing.T) {
	r, ctx := newPaperRig(t)
	r.s.resilience.MaxBackfillCandles = 40 // below the usual request size
	r.s.paper.LastCandle = r.lastClosed()
	r.now = r.now.Add(40 * time.Minute)
	r.s.paper.Pending = &guard.Order{Direction: 1, Lots: 1, Entry: 700_005, Stop: 696_000, Leverage: 20, Kind: "post_only"}
	r.s.paper.PendingAfter = r.lastClosed() - 30*60_000
	if err := r.s.poll(ctx); err != nil {
		t.Fatalf("a gap at the limit must be filled: %v", err)
	}
	// Every backfilled candle trades through the entry, and none may fill it.
	if r.s.klines != 40 || r.s.paper.Pending != nil || r.s.paper.Fills != 0 {
		t.Fatalf("klines=%d paper=%+v", r.s.klines, r.s.paper)
	}

	r.now = r.now.Add(41 * time.Minute)
	calls := r.calls
	err := runLoop(ctx, 0, io.Discard, r.s)
	if err == nil || !strings.Contains(err.Error(), "41 minutes") || len(r.waits) != 0 {
		t.Fatalf("err=%v waits=%v", err, r.waits)
	}
	if r.s.paper.Fills != 0 || r.s.paper.Position != nil || r.calls != calls || r.s.klines != 40 {
		t.Fatalf("acted across an unfilled gap: %+v", r.s.paper)
	}
}

const rigEntry = `{"side":"buy","type":"post_only","qty_lots":1,"leverage":20,"price_level":"PX","price_offset_ticks":-1050,"stop_level":"PX","stop_offset_ticks":-5050,"thesis":"test post only htf_ltf_mismatch target_absent","state_version":%d}`

func TestPaperModelFailureRecovers(t *testing.T) {
	r, ctx := newPaperRig(t)
	minute := func() {
		t.Helper()
		r.now = r.now.Add(time.Minute)
		if err := r.s.poll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// A steady trend, because the preflight rightly refuses mid-range entries.
	base := r.now.UnixMilli()
	r.bar = func(at int64) candle {
		mid := 700_000 + (at-base)/60_000*10
		return candle{At: at, Open: mid, High: mid + 10, Low: mid - 10, Close: mid}
	}
	r.s.resilience.RetryBase = 90 * time.Second // longer than one candle, so a skipped wake is visible
	r.model = func(call int, _ llm.Request) (int, string) {
		if call <= 2 {
			return 500, ""
		}
		switch call {
		case 3:
			return 200, toolReply(toolCall("a", "preflight", fmt.Sprintf(rigEntry, r.s.paper.Version)))
		case 4:
			return 200, toolReply(toolCall("b", "place_order", fmt.Sprintf(rigEntry, r.s.paper.Version)))
		}
		return 200, textReply("done")
	}
	r.s.paper.LastCandle = r.lastClosed()
	r.s.paper.Pending = &guard.Order{Direction: 1, Lots: 1, Entry: 690_000, Stop: 686_000, Leverage: 20, Kind: "post_only"}
	r.s.paper.PendingAfter = r.lastClosed()

	minute() // first failure
	if r.s.paper.Pending != nil || r.s.halted || r.s.modelDisabled || r.s.modelFailures != 1 || r.events("shadow_model_retry") != 1 {
		t.Fatalf("after one failure: %+v halted=%v disabled=%v failures=%d", r.s.paper, r.s.halted, r.s.modelDisabled, r.s.modelFailures)
	}
	if data, err := readCheckpoint(r.s.checkpoint); err != nil || !strings.Contains(string(data), `"pending": null`) {
		t.Fatalf("the cancellation is not durable: %s %v", data, err)
	}
	c := r.s.status(ctx)["counters"].(map[string]any)
	if c["model_failures"] != 1 || c["model_retry_at_ms"] != r.now.Add(90*time.Second).UnixMilli() {
		t.Fatalf("status %v", c)
	}
	minute() // still inside the backoff: no call
	if r.calls != 1 {
		t.Fatalf("called the model during the backoff: %d", r.calls)
	}
	minute() // second failure, the backoff doubles to three minutes
	if r.calls != 2 || r.s.modelFailures != 2 {
		t.Fatalf("calls=%d failures=%d", r.calls, r.s.modelFailures)
	}
	minute()
	minute()
	if r.calls != 2 {
		t.Fatalf("called the model during the second backoff: %d", r.calls)
	}
	minute() // the provider is back: a new entry must work without a restart
	if r.s.paper.Pending == nil || r.s.paper.Pending.Entry != 699_000 || r.s.modelFailures != 0 || r.s.failures != 2 {
		for _, m := range r.seen[len(r.seen)-1].Messages {
			t.Logf("%s: %.200s", m.Role, m.Content)
		}
		t.Fatalf("no entry after recovery: %+v failures=%d", r.s.paper, r.s.modelFailures)
	}
	if c := r.s.status(ctx)["counters"].(map[string]any); c["model_retry_at_ms"] != nil {
		t.Fatalf("status %v", c)
	}
}

func TestPaperUsageFailureStaysDisabled(t *testing.T) {
	r, ctx := newPaperRig(t)
	r.model = func(int, llm.Request) (int, string) {
		return 200, `{"model":"test-model","choices":[{"message":{"role":"assistant","content":"free?"}}]}`
	}
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	r.model = func(int, llm.Request) (int, string) { return 200, textReply("back") }
	r.now = r.now.Add(time.Hour)
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	if r.calls != 1 || !r.s.modelDisabled || !r.s.halted || r.events("shadow_model_disabled") != 1 || r.events("shadow_model_retry") != 0 {
		t.Fatalf("calls=%d disabled=%v halted=%v", r.calls, r.s.modelDisabled, r.s.halted)
	}
}

func TestPaperMultipleToolCallsRejected(t *testing.T) {
	r, ctx := newPaperRig(t)
	r.model = func(call int, req llm.Request) (int, string) {
		entry := fmt.Sprintf(rigEntry, r.s.paper.Version)
		if call == 1 {
			return 200, toolReply(toolCall("first", "preflight", entry), toolCall("second", "place_order", entry))
		}
		return 200, textReply("understood")
	}
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	if r.calls != 2 || r.s.modelDisabled || r.s.halted || r.s.paper.Pending != nil {
		t.Fatalf("calls=%d disabled=%v pending=%+v", r.calls, r.s.modelDisabled, r.s.paper.Pending)
	}
	m := r.seen[1].Messages
	m = m[len(m)-3:]
	if len(m[0].ToolCalls) != 2 || m[1].ToolCallID != "first" || m[2].ToolCallID != "second" {
		t.Fatalf("messages %+v", m)
	}
	for _, reply := range m[1:] {
		if reply.Role != "tool" || reply.Content != `{"error":"one tool call per turn"}` {
			t.Fatalf("reply %+v", reply)
		}
	}
	// Neither call ran, so the preflight permit does not exist either.
	if _, err := r.s.paperTool(ctx, toolCall("later", "place_order", fmt.Sprintf(rigEntry, r.s.paper.Version))); err == nil || !strings.Contains(err.Error(), "preflight_required") {
		t.Fatalf("a call of the batch ran: %v", err)
	}
}

func TestPaperPersistenceErrorIsFatal(t *testing.T) {
	r, ctx := newPaperRig(t)
	good := r.s.checkpoint
	r.onWait = func(n int) {
		if n > 1 {
			t.Error("the loop continued after a checkpoint error")
			r.stop()
			return
		}
		r.s.checkpoint = filepath.Join(filepath.Dir(good), "missing", "checkpoint.json")
	}
	err := runLoop(ctx, 0, io.Discard, r.s)
	var feed feedError
	if err == nil || errors.As(err, &feed) || !r.s.halted {
		t.Fatalf("err=%v halted=%v", err, r.s.halted)
	}
}

// The backoff applies to the feed request only. The owner's halt and the
// status file keep the normal five-second rhythm.
func TestPaperOwnerHaltDuringFeedOutage(t *testing.T) {
	r, ctx := newPaperRig(t)
	r.s.resilience.RetryBase = 5 * time.Minute
	requests := 0
	r.feed = func(w http.ResponseWriter, _ *http.Request) bool {
		requests++
		w.WriteHeader(503)
		return true
	}
	r.onWait = func(n int) {
		switch n {
		case 2:
			if _, err := r.s.db.AppendEvent(ctx, r.now.UnixMilli(), "human", json.RawMessage(`{"human":{"halt":{}}}`)); err != nil {
				t.Error(err)
			}
		case 3:
			if !r.s.halted {
				t.Error("the owner halt waited for the feed")
			}
			r.stop()
		}
	}
	if err := runLoop(ctx, 0, io.Discard, r.s); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if requests != 1 || len(r.waits) != 3 {
		t.Fatalf("requests=%d waits=%v", requests, r.waits)
	}
}

// A reply that was billed but cannot be used must still reach the budget. When
// its usage is missing, spending is not measured and the stop is permanent.
func TestPaperUnusableReplyIsMeasured(t *testing.T) {
	const usage = `"usage":{"prompt_tokens":1000,"completion_tokens":1200}`
	for name, tc := range map[string]struct {
		body     string
		measured bool
	}{
		"empty content":           {`{"choices":[{"message":{"role":"assistant","content":""},"finish_reason":"length"}],` + usage + `}`, true},
		"bad tool call":           {`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"a","type":"function","function":{"name":"close","arguments":""}}]}}],` + usage + `}`, true},
		"empty content, no usage": {`{"choices":[{"message":{"role":"assistant","content":""}}]}`, false},
		"not JSON":                {`<html>`, false},
	} {
		t.Run(name, func(t *testing.T) {
			r, ctx := newPaperRig(t)
			r.model = func(int, llm.Request) (int, string) { return 200, tc.body }
			if err := r.s.poll(ctx); err != nil {
				t.Fatal(err)
			}
			var rows int
			if err := r.s.db.SQL().QueryRow(`SELECT COUNT(*) FROM budget WHERE cost_micro_usd > 0`).Scan(&rows); err != nil {
				t.Fatal(err)
			}
			if (rows == 1) != tc.measured || r.s.modelDisabled == tc.measured || (r.s.modelFailures == 1) != tc.measured {
				t.Fatalf("budget rows=%d disabled=%v failures=%d", rows, r.s.modelDisabled, r.s.modelFailures)
			}
		})
	}

	// A connection that breaks inside the reply is an outage like any other.
	cut, ctx := newPaperRig(t)
	cut.model = func(int, llm.Request) (int, string) { return 200, brokenBody }
	if err := cut.s.poll(ctx); err != nil || cut.s.modelDisabled || cut.s.modelFailures != 1 {
		t.Fatalf("err=%v disabled=%v failures=%d", err, cut.s.modelDisabled, cut.s.modelFailures)
	}

	// A good first turn must not reset the backoff of a wake that then fails.
	r, ctx := newPaperRig(t)
	r.model = func(call int, _ llm.Request) (int, string) {
		if call%2 == 1 {
			return 200, toolReply(toolCall("a", "get_state", "{}"))
		}
		return 500, ""
	}
	for want := 1; want <= 3; want++ {
		if err := r.s.poll(ctx); err != nil {
			t.Fatal(err)
		}
		if r.s.modelFailures != want {
			t.Fatalf("failures=%d, want %d", r.s.modelFailures, want)
		}
		r.now = r.now.Add(time.Minute)
	}
}

// Losses backfilled after midnight belong to the new day, so its opening
// balance is the one from before them.
func TestPaperBackfillRecordsOpeningBeforeLosses(t *testing.T) {
	r, ctx := newPaperRig(t)
	r.now = time.Date(2027, 1, 15, 23, 50, 1, 0, time.UTC)
	r.openLong(696_000)
	midnight := time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC)
	r.bar = func(at int64) candle {
		low := int64(699_990)
		if at == midnight.Add(30*time.Minute).UnixMilli()-1 {
			low = 696_000
		}
		return candle{At: at, Open: 700_000, High: 700_010, Low: low, Close: 700_000}
	}
	r.now = midnight.Add(170 * time.Minute)
	if err := r.s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	var opening int64
	if err := r.s.db.SQL().QueryRow(`SELECT opening_balance_micro_usdt FROM guard_state WHERE day_utc=?`, midnight.Unix()/86400).Scan(&opening); err != nil {
		t.Fatal(err)
	}
	if opening != 20_000_000 || r.s.paper.Wallet >= opening || r.s.paper.RealizedDay != r.s.paper.Wallet-opening {
		t.Fatalf("opening=%d wallet=%d day=%d", opening, r.s.paper.Wallet, r.s.paper.RealizedDay)
	}
}
