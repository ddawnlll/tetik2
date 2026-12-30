package runtime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tetik/internal/guard"
	"tetik/internal/ledger"
	"tetik/internal/llm"
	"tetik/internal/signals"
)

func TestPaperDossierReferencesCannotReplay(t *testing.T) {
	at := time.UnixMilli(1_800_000_000_000)
	s := shadow{now: func() time.Time { return at }, dossierVersion: 11, dossier: &signals.Dossier{AsOf: at.UnixMilli() - 50, Levels: map[string]signals.DossierLevel{"PX": {Ticks: 700000}}}}
	version := uint64(11)
	arg := paperArgs{Version: &version, PriceLevel: "PX"}
	if err := s.resolvePaperLevels(&arg); err != nil || arg.Price != 700000 {
		t.Fatalf("did not resolve: %+v %v", arg, err)
	}
	if err := s.resolvePaperLevels(&arg); err == nil {
		t.Fatal("accepted literal plus level")
	}
	arg.Price = 0
	version--
	if err := s.resolvePaperLevels(&arg); err == nil {
		t.Fatal("accepted previous version")
	}
	version++
	at = at.Add(2 * time.Minute)
	if err := s.resolvePaperLevels(&arg); err == nil {
		t.Fatal("accepted old dossier")
	}
}

func TestPaperModelFailureDurablyCancelsEntry(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	db, err := ledger.Open(ctx, filepath.Join(root, "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p := paper{ToolsMode: true, Version: 2, Pending: &guard.Order{Direction: 1, Lots: 1}, PendingAfter: 1}
	s := shadow{db: db, now: time.Now, gate: guard.New(db.SQL(), &p, time.Now), paper: &p, paperActions: true, checkpoint: filepath.Join(root, "paper.json")}
	if err := s.disableModel(ctx, "provider_failure"); err != nil {
		t.Fatal(err)
	}
	if !s.modelDisabled || !s.halted || p.Pending != nil || p.Version != 3 {
		t.Fatalf("cancel not applied: %+v", p)
	}
	var restored paper
	data, err := os.ReadFile(s.checkpoint)
	if err != nil || json.Unmarshal(data, &restored) != nil || restored.Pending != nil || restored.Version != 3 {
		t.Fatal("cancellation was not durable")
	}
}

func TestPaperToolRequiresMatchingPreflightAndSurvivesRestart(t *testing.T) {
	ctx := t.Context()
	at := time.UnixMilli(1_800_000_000_000)
	clock := func() time.Time { return at }
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("X-MBX-APIKEY") != "" || r.URL.Query().Has("signature") {
			t.Error("paper mode sent a signed request")
			w.WriteHeader(400)
			return
		}
		switch r.URL.Path {
		case "/fapi/v1/ticker/bookTicker":
			fmt.Fprintf(w, `{"symbol":"BTCUSDT","bidPrice":"69999.9","askPrice":"70000.0","time":%d}`, at.UnixMilli())
		case "/fapi/v1/klines":
			if r.URL.Query().Get("interval") != "15m" {
				t.Error("expected 15m ATR candles")
			}
			rows := make([][]any, 15)
			for i := range rows {
				rows[i] = []any{0, "70000.0", "70001.0", "69999.0", "70000.0", 0, at.UnixMilli() - int64(15-i)*900000}
			}
			_ = json.NewEncoder(w).Encode(rows)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fixture.Close()
	dir := t.TempDir()
	db, err := ledger.Open(ctx, filepath.Join(dir, "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p := paper{Wallet: 20_000_000, Version: 1, ToolsMode: true}
	s := &shadow{db: db, paper: &p, gate: guard.New(db.SQL(), &p, clock), now: clock, checkpoint: filepath.Join(dir, "checkpoint.json"), paperActions: true, feed: publicFeed{base: fixture.URL, http: fixture.Client()}}
	call := func(s *shadow, name, args string) error {
		_, err := s.paperTool(ctx, llm.ToolCall{ID: "test", Type: "function", Function: llm.FunctionCall{Name: name, Arguments: args}})
		return err
	}
	setFixtureDossier(s)
	const entry = `{"side":"buy","type":"market","qty_lots":1,"leverage":20,"price_level":"PX","stop_level":"PX","stop_offset_ticks":-4000,"thesis":"test market entry","state_version":1}`
	if err := call(s, "place_order", entry); err == nil || !strings.Contains(err.Error(), "preflight_required") {
		t.Fatalf("unauthorized order: %v", err)
	}
	if err := call(s, "preflight", entry); err != nil {
		t.Fatal(err)
	}
	const oversized = `{"side":"buy","type":"market","qty_lots":2,"leverage":20,"price_level":"PX","stop_level":"PX","stop_offset_ticks":-4000,"thesis":"test market entry","state_version":1}`
	if err := ledger.SetPaperMaxSize(ctx, db.SQL(), at.UnixMilli(), "0.001", "fixture", nil); err != nil {
		t.Fatal(err)
	}
	if err := call(s, "place_order", oversized); err == nil || !strings.Contains(err.Error(), "directive_max_size") {
		t.Fatalf("owner max size did not win: %v", err)
	}
	if err := call(s, "place_order", entry); err != nil {
		t.Fatal(err)
	}
	if p.Position == nil || p.Position.Lots != 1 || p.Fills != 1 || p.Version != 2 {
		t.Fatalf("bad entry: %+v", p)
	}
	data, err := os.ReadFile(s.checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	var restored paper
	if err := json.Unmarshal(data, &restored); err != nil || !restored.validCheckpoint(at) {
		t.Fatalf("bad checkpoint: %+v %v", restored, err)
	}
	s.paper = &restored
	s.gate = guard.New(db.SQL(), &restored, clock)
	if err := call(s, "place_order", entry); err == nil || !strings.Contains(err.Error(), "stale_state_version") {
		t.Fatalf("replayed order: %v", err)
	}
	if _, err := db.AppendEvent(ctx, at.UnixMilli(), "human", json.RawMessage(`{"human":{"halt":{}}}`)); err != nil {
		t.Fatal(err)
	}
	if err := call(s, "close", `{"state_version":2}`); err != nil {
		t.Fatalf("halt blocked safe exit: %v", err)
	}
	if !s.halted || restored.Fills != 2 || restored.Position != nil || restored.Version != 3 {
		t.Fatalf("bad exit: %+v", restored)
	}
	outcomes, err := db.RecentEpisodeOutcomes(ctx, 5)
	if err != nil || len(outcomes) != 1 || outcomes[0].NetMicroUSD != restored.Wallet-20_000_000 || restored.ReviewOutbox != nil {
		t.Fatalf("bad measured outcome: %+v, %v", outcomes, err)
	}
}

func TestPaperReviewOutboxReplaysAfterLedgerCommit(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := ledger.Open(ctx, filepath.Join(dir, "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := paperReviewClosed{Open: paperReviewOpen{Sequence: 1, Direction: -1, At: 10}, Closed: 20, Net: -30}
	p := paper{ToolsMode: true, Fills: 2, Version: 3, ReviewOutbox: &r}
	s := shadow{db: db, paper: &p, checkpoint: filepath.Join(dir, "checkpoint.json")}
	if err := s.commitPaper(p); err != nil {
		t.Fatal(err)
	}
	if err := s.writePaperReview(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := s.flushPaperReview(ctx); err != nil {
		t.Fatal(err)
	}
	outcomes, err := db.RecentEpisodeOutcomes(ctx, 5)
	if err != nil || len(outcomes) != 1 || outcomes[0].NetMicroUSD != -30 || p.ReviewOutbox != nil {
		t.Fatalf("replay: %+v, %v", outcomes, err)
	}
}

func TestPaperDoesNotFillOnPartiallyObservedSubmissionCandle(t *testing.T) {
	p := paper{Wallet: 20_000_000, Pending: &guard.Order{Direction: 1, Lots: 1, Entry: 700000, Stop: 696000, Leverage: 20, Kind: "post_only"}, PendingAfter: 20_000}
	c := candle{At: 59_999, Open: 700100, High: 700100, Low: 695000, Close: 696000}
	if err := p.apply(c); err != nil || p.Fills != 0 || p.Pending == nil {
		t.Fatalf("historical candle filled: %+v, %v", p, err)
	}
	c.At += 60_000
	if err := p.apply(c); err != nil || p.Fills != 2 || p.Position != nil || p.PendingAfter != 0 {
		t.Fatalf("eligible candle did not fill and stop: %+v, %v", p, err)
	}
}

func setFixtureDossier(s *shadow) {
	s.preflight = &paperPreflight{}
	s.dossierVersion = s.paper.Version
	s.dossier = &signals.Dossier{AsOf: s.now().UnixMilli(), Levels: map[string]signals.DossierLevel{"PX": {Ticks: 700000, At: s.now().UnixMilli()}}}
}
