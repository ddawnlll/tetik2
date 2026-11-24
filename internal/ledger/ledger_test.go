package ledger

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

var expectedTables = []string{
	"guard_state", "events", "sessions", "llm_steps", "orders", "fills",
	"episodes", "daily_balances", "directives", "budget", "desks", "board",
	"verdicts", "ext_posts", "ext_class", "ext_calls", "source_cards", "arms",
	"experiments", "lessons", "schema_migrations",
}

func openTestLedger(t *testing.T) (*DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	db, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db, path
}

func rawDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("raw open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func heartbeat(ms int64) []byte {
	return []byte(`{"heartbeat":` + itoa(ms) + `}`)
}

func itoa(value int64) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	var digits [20]byte
	index := len(digits)
	for value > 0 {
		index--
		digits[index] = byte('0' + value%10)
		value /= 10
	}
	if negative {
		index--
		digits[index] = '-'
	}
	return string(digits[index:])
}

func TestMigrateCreatesEveryTable(t *testing.T) {
	_, path := openTestLedger(t)
	db := rawDB(t, path)
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	names := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names[name] = true
	}
	for _, table := range expectedTables {
		if !names[table] {
			t.Errorf("missing table %s", table)
		}
	}
}

func TestMigrateIsIdempotentAndPreservesEvents(t *testing.T) {
	ctx := context.Background()
	db, path := openTestLedger(t)
	if _, err := db.AppendEvent(ctx, 1000, "heartbeat", heartbeat(1000)); err != nil {
		t.Fatalf("append: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		version, err := Migrate(ctx, path)
		if err != nil {
			t.Fatalf("migrate %d: %v", i, err)
		}
		if version != LatestVersion {
			t.Fatalf("version = %s, want %s", version, LatestVersion)
		}
	}
	raw := rawDB(t, path)
	var count int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("event count = %d, want 1", count)
	}
	var versions int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	if versions != 5 {
		t.Fatalf("migration count = %d, want 5", versions)
	}
}

func TestEventRoundTripIsZstdAndByteExact(t *testing.T) {
	ctx := context.Background()
	db, path := openTestLedger(t)
	payload := heartbeat(1_700_000_000_000)
	id, err := db.AppendEvent(ctx, 1_700_000_000_000, "heartbeat", payload)
	if err != nil {
		t.Fatalf("append: %v", err)
	}
	stored, ok, err := db.ReadStoredEvent(ctx, id)
	if err != nil || !ok {
		t.Fatalf("read stored: ok=%v err=%v", ok, err)
	}
	if !bytes.HasPrefix(stored.Payload, []byte{0x28, 0xb5, 0x2f, 0xfd}) {
		t.Fatalf("payload is not a zstd frame: %x", stored.Payload[:4])
	}
	decoded, err := DecodePayload(stored.Payload)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !bytes.Equal(decoded, payload) {
		t.Fatalf("decoded = %s, want %s", decoded, payload)
	}
	event, ok, err := db.ReadEvent(ctx, id)
	if err != nil || !ok {
		t.Fatalf("read event: ok=%v err=%v", ok, err)
	}
	if event.Kind != "heartbeat" || !bytes.Equal(event.JSON, payload) {
		t.Fatalf("event = %#v", event)
	}
	kind, err := EventKind(payload)
	if err != nil || kind != "heartbeat" {
		t.Fatalf("kind = %q err=%v", kind, err)
	}
	at, has, err := EventTime(payload)
	if err != nil || !has || at != 1_700_000_000_000 {
		t.Fatalf("time = %d has=%v err=%v", at, has, err)
	}
	if _, err := Validate(ctx, path); err != nil {
		t.Fatalf("validate: %v", err)
	}
}

func TestEventKindAndTimeForReferenceVariants(t *testing.T) {
	cases := []struct {
		json  string
		kind  string
		at    int64
		hasTS bool
	}{
		{`{"market":{"kline":{"close_time":5000}}}`, "market.kline", 5000, true},
		{`{"market":{"agg_trade":{"time":6000}}}`, "market.agg_trade", 6000, true},
		{`{"account":{"order":{"time":7000}}}`, "account.order", 7000, true},
		{`{"regime":{"from":"range","to":"trend","at":8000}}`, "regime", 8000, true},
		{`{"human":{"halt":{"reason":"x","at":9000}}}`, "human", 9000, true},
		{`{"feed_gap":{"from":1000,"to":11000,"reason":"x"}}`, "feed_gap", 11000, true},
		{`{"trigger":{"setup_id":"a","snapshot":1}}`, "trigger", 0, false},
		{`{"poll":null}`, "poll", 0, false},
	}
	for _, tc := range cases {
		kind, err := EventKind([]byte(tc.json))
		if err != nil || kind != tc.kind {
			t.Errorf("kind(%s) = %q, %v; want %q", tc.json, kind, err, tc.kind)
		}
		at, has, err := EventTime([]byte(tc.json))
		if err != nil {
			t.Errorf("time(%s): %v", tc.json, err)
			continue
		}
		if has != tc.hasTS || at != tc.at {
			t.Errorf("time(%s) = %d,%v; want %d,%v", tc.json, at, has, tc.at, tc.hasTS)
		}
	}
}

func TestOwnerHaltReturnsNewestDecision(t *testing.T) {
	ctx := context.Background()
	db, _ := openTestLedger(t)
	halt, err := db.OwnerHalt(ctx)
	if err != nil || halt != OwnerHaltNever {
		t.Fatalf("empty halt = %v, %v", halt, err)
	}
	if _, err := db.AppendEvent(ctx, 1, "human", []byte(`{"human":{"halt":{"reason":"risk","at":1}}}`)); err != nil {
		t.Fatal(err)
	}
	if halt, _ := db.OwnerHalt(ctx); halt != OwnerHaltHalted {
		t.Fatalf("halt = %v", halt)
	}
	if _, err := db.AppendEvent(ctx, 2, "human", []byte(`{"human":{"chat":{"text":"hi","at":2}}}`)); err != nil {
		t.Fatal(err)
	}
	if halt, _ := db.OwnerHalt(ctx); halt != OwnerHaltHalted {
		t.Fatalf("chat changed halt to %v", halt)
	}
	if _, err := db.AppendEvent(ctx, 3, "human", []byte(`{"human":{"resume":{"at":3}}}`)); err != nil {
		t.Fatal(err)
	}
	if halt, _ := db.OwnerHalt(ctx); halt != OwnerHaltResumed {
		t.Fatalf("resume = %v", halt)
	}
}

func TestValidateRejectsUnknownFutureSchema(t *testing.T) {
	ctx := context.Background()
	db, path := openTestLedger(t)
	if _, err := db.SQL().ExecContext(ctx,
		`INSERT INTO schema_migrations (version, applied_ms) VALUES ('9999', 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := Validate(ctx, path); err == nil {
		t.Fatal("expected unknown version to fail validation")
	}
}

func TestTradeRecordRoundTrip(t *testing.T) {
	ctx := context.Background()
	db, _ := openTestLedger(t)
	side := Long
	episodeID, err := db.OpenEpisode(ctx, NewEpisode{Mode: "replay", Side: &side, OpenedMS: 1_000})
	if err != nil {
		t.Fatalf("open episode: %v", err)
	}
	if err := db.RecordOrder(ctx, NewOrder{
		ClientID: "ent-1", Kind: "entry", Side: "buy", QtyLots: 1,
		Status: "filled", EpisodeID: &episodeID, CreatedMS: 1_100,
	}); err != nil {
		t.Fatalf("record order: %v", err)
	}
	for index, fill := range []NewFill{
		{ClientID: "ent-1", PriceTicks: 1001, QtyLots: 1, FeeMicroUSD: 50, TSms: 1_200},
		{ClientID: "ent-1", PriceTicks: 1010, QtyLots: 1, FeeMicroUSD: 50, TSms: 1_300},
	} {
		if err := db.RecordFill(ctx, fill); err != nil {
			t.Fatalf("record fill %d: %v", index, err)
		}
	}
	if err := db.CloseEpisode(ctx, episodeID, EpisodeClose{
		ClosedMS: 1_400, PnlMicroUSD: 900, RMultiple: 0.9, MAETicks: 5, MFETicks: 20,
	}); err != nil {
		t.Fatalf("close episode: %v", err)
	}
	row, ok, err := db.EpisodeRow(ctx, episodeID)
	if err != nil || !ok {
		t.Fatalf("episode row: ok=%v err=%v", ok, err)
	}
	if row.Side == nil || *row.Side != Long || *row.PnlMicroUSD != 900 {
		t.Fatalf("episode row = %#v", row)
	}
	trades, err := db.ClosedTradeFills(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(trades) != 1 || trades[0].Entry != 1001 || trades[0].Exit != 1010 {
		t.Fatalf("trades = %#v", trades)
	}
	outcomes, err := db.RecentEpisodeOutcomes(ctx, 10)
	if err != nil || len(outcomes) != 1 || outcomes[0].NetMicroUSD != 900 {
		t.Fatalf("outcomes = %#v err=%v", outcomes, err)
	}
	if total, err := db.RealizedTodayMicroUSDT(ctx, 0); err != nil || total != 900 {
		t.Fatalf("realized = %d err=%v", total, err)
	}
	if count, err := db.FillCount(ctx, "ent-1"); err != nil || count != 2 {
		t.Fatalf("fill count = %d err=%v", count, err)
	}
}

func TestCloseEpisodeRefusesMissingSideAndBadMeasurement(t *testing.T) {
	ctx := context.Background()
	db, _ := openTestLedger(t)
	id, err := db.OpenEpisode(ctx, NewEpisode{Mode: "replay", OpenedMS: 1_000})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CloseEpisode(ctx, id, EpisodeClose{ClosedMS: 2_000, RMultiple: 1}); err == nil {
		t.Fatal("expected missing side to be refused")
	}
	side := Long
	good, err := db.OpenEpisode(ctx, NewEpisode{Mode: "replay", Side: &side, OpenedMS: 1_000})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CloseEpisode(ctx, good, EpisodeClose{ClosedMS: 900, RMultiple: 1}); err == nil {
		t.Fatal("expected close before open to be refused")
	}
	if err := db.CloseEpisode(ctx, good, EpisodeClose{ClosedMS: 2_000, RMultiple: 1, MAETicks: -1}); err == nil {
		t.Fatal("expected negative excursion to be refused")
	}
}

func TestOrderUpsertAndUnknownStatusUpdate(t *testing.T) {
	ctx := context.Background()
	db, _ := openTestLedger(t)
	if err := db.RecordOrder(ctx, NewOrder{
		ClientID: "a", Kind: "entry", Side: "buy", PriceTicks: func() *int64 { v := int64(1000); return &v }(),
		QtyLots: 1, Status: "new", CreatedMS: 10,
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordOrder(ctx, NewOrder{
		ClientID: "a", Kind: "entry", Side: "buy", QtyLots: 1, Status: "filled", CreatedMS: 10,
	}); err != nil {
		t.Fatal(err)
	}
	row, ok, err := db.OrderRow(ctx, "a")
	if err != nil || !ok || *row.Status != "filled" {
		t.Fatalf("order row = %#v err=%v", row, err)
	}
	if err := db.UpdateOrderStatus(ctx, "missing", "filled", 20); err != nil {
		t.Fatalf("unknown status update: %v", err)
	}
	if err := db.UpdateOrderStatus(ctx, "a", "canceled", 30); err != nil {
		t.Fatal(err)
	}
	row, _, _ = db.OrderRow(ctx, "a")
	if *row.Status != "canceled" || *row.UpdatedMS != 30 {
		t.Fatalf("updated row = %#v", row)
	}
}

func TestSleepAndLLMStepRows(t *testing.T) {
	ctx := context.Background()
	db, _ := openTestLedger(t)
	if _, ok, err := db.SleptMinutesBetween(ctx, 0, 86_400_000); err != nil || ok {
		t.Fatalf("empty sleep = %v, %v", ok, err)
	}
	if err := db.RecordSession(ctx, 0, 3_600_000, "sleep"); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordSession(ctx, 1_800_000, 5_400_000, "sleep"); err != nil {
		t.Fatal(err)
	}
	minutes, ok, err := db.SleptMinutesBetween(ctx, 0, 7_200_000)
	if err != nil || !ok || minutes != 120 {
		t.Fatalf("sleep minutes = %d ok=%v err=%v", minutes, ok, err)
	}
	if err := db.RecordLLMStep(ctx, LLMStepRow{Role: "trader", Model: "m", Provider: "p", InputTokens: 1}); err != nil {
		t.Fatal(err)
	}
	if count, err := db.TradeRowCount(ctx, TradeFills); err != nil || count != 0 {
		t.Fatalf("fills = %d err=%v", count, err)
	}
}

func TestAppendBatch(t *testing.T) {
	ctx := context.Background()
	db, _ := openTestLedger(t)
	ids, err := db.AppendBatch(ctx, []EventInput{
		{TSms: 1, Kind: "heartbeat", JSON: heartbeat(1)},
		{TSms: 2, Kind: "heartbeat", JSON: heartbeat(2)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("ids = %v", ids)
	}
	events, err := db.Events(ctx)
	if err != nil || len(events) != 2 {
		t.Fatalf("events = %d err=%v", len(events), err)
	}
}

func TestLedgerPathCharactersAreNotQuerySyntax(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "ledger?mode=ro#frag.sqlite")
	db, err := OpenDurable(ctx, path)
	if err != nil {
		t.Fatalf("open special path: %v", err)
	}
	if _, err := db.AppendEvent(ctx, 1, "human", []byte(`{"human":{"halt":{}}}`)); err != nil {
		t.Fatalf("write to special path: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	read, err := OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatalf("read special path: %v", err)
	}
	defer read.Close()
	if _, err := read.EventCount(ctx); err != nil {
		t.Fatalf("read events: %v", err)
	}
}

func TestDurableLedgerUsesFullSynchronization(t *testing.T) {
	ctx := context.Background()
	check := func(open func(context.Context, string) (*DB, error), wantSync int) {
		t.Helper()
		db, err := open(ctx, filepath.Join(t.TempDir(), "ledger.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var sync, foreignKeys int
		if err := db.SQL().QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&sync); err != nil {
			t.Fatal(err)
		}
		if err := db.SQL().QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil {
			t.Fatal(err)
		}
		if sync != wantSync || foreignKeys != 1 {
			t.Fatalf("synchronous=%d foreign_keys=%d, want %d and 1", sync, foreignKeys, wantSync)
		}
	}
	check(Open, 1)
	check(OpenDurable, 2)
}
