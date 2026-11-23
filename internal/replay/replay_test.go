package replay

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tetik/internal/ledger"
)

func heartbeatEvent(ms int64) Event {
	return Event{TSms: ms, Kind: "heartbeat", JSON: json.RawMessage(`{"heartbeat":` + formatInt(ms) + `}`)}
}

func klineEvent(_ int, open, high, low, close int64, closeTime int64) Event {
	body := `{"market":{"kline":{"closed":true,"close":"` + FormatPrice(close) +
		`","close_time":` + formatInt(closeTime) +
		`,"high":"` + FormatPrice(high) + `","interval":"m1","low":"` + FormatPrice(low) +
		`","open":"` + FormatPrice(open) + `","open_time":` + formatInt(closeTime-59999) +
		`,"trades":1,"volume":"1.000"}}}`
	return Event{TSms: closeTime, Kind: "market.kline", JSON: json.RawMessage(body)}
}

func formatInt(value int64) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func fixedClock(ms int64) func() int64 { return func() int64 { return ms } }

func recordTest(t *testing.T, dir string, events []Event) {
	t.Helper()
	if err := RecordWithClock(context.Background(), dir, fixedClock(1_700_000_000_000), events); err != nil {
		t.Fatalf("record: %v", err)
	}
}

func writeSteps(t *testing.T, dir string, steps []RecordedStep) {
	t.Helper()
	var builder strings.Builder
	for _, step := range steps {
		encoded, err := json.Marshal(step)
		if err != nil {
			t.Fatal(err)
		}
		builder.Write(encoded)
		builder.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, LLMStepsFile), []byte(builder.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRecordLoadPreservesEventsAndManifest(t *testing.T) {
	dir := t.TempDir()
	var events []Event
	for index := int64(0); index < 100; index++ {
		events = append(events, heartbeatEvent(index*1_000))
	}
	recordTest(t, dir, events)
	loaded, err := Load(dir)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(loaded.Events) != len(events) {
		t.Fatalf("events = %d, want %d", len(loaded.Events), len(events))
	}
	for index := range events {
		if loaded.Events[index].TSms != events[index].TSms {
			t.Fatalf("event %d timestamp = %d", index, loaded.Events[index].TSms)
		}
		if loaded.Events[index].Kind != "heartbeat" {
			t.Fatalf("event %d kind = %q", index, loaded.Events[index].Kind)
		}
	}
	manifestBytes, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	var manifest Manifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Version != 1 || manifest.TotalEvents != 100 || len(manifest.Segments) != 1 {
		t.Fatalf("manifest = %#v", manifest)
	}
}

func TestRecordRotatesHourly(t *testing.T) {
	dir := t.TempDir()
	clock := int64(1_700_000_000_000)
	events := []Event{heartbeatEvent(1), heartbeatEvent(2), heartbeatEvent(3)}
	if err := RecordWithClock(context.Background(), dir, func() int64 {
		value := clock
		clock += 3_600_000
		return value
	}, events); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	segments := 0
	for _, entry := range entries {
		if isSegment(entry.Name()) {
			segments++
		}
	}
	if segments != 3 {
		t.Fatalf("segments = %d, want 3", segments)
	}
	loaded, err := Load(dir)
	if err != nil || len(loaded.Events) != 3 {
		t.Fatalf("loaded = %d err=%v", len(loaded.Events), err)
	}
}

func TestRecordAppendsFramesAndLoadsConcatenated(t *testing.T) {
	dir := t.TempDir()
	first := []Event{heartbeatEvent(1)}
	second := []Event{heartbeatEvent(2), heartbeatEvent(3)}
	recordTest(t, dir, first)
	recordTest(t, dir, second)
	loaded, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Events) != 3 {
		t.Fatalf("events = %d, want 3", len(loaded.Events))
	}
	entries, _ := os.ReadDir(dir)
	segments := 0
	for _, entry := range entries {
		if isSegment(entry.Name()) {
			segments++
		}
	}
	if segments != 1 {
		t.Fatalf("segments = %d, want 1", segments)
	}
}

func TestLoadSkipsTruncatedTail(t *testing.T) {
	dir := t.TempDir()
	first := make([]Event, 100)
	for index := range first {
		first[index] = heartbeatEvent(int64(index) * 1_000)
	}
	recordTest(t, dir, first)
	second := make([]Event, 100)
	for index := range second {
		second[index] = heartbeatEvent(int64(100+index) * 1_000)
	}
	recordTest(t, dir, second)
	entries, _ := os.ReadDir(dir)
	var segment string
	for _, entry := range entries {
		if isSegment(entry.Name()) {
			segment = filepath.Join(dir, entry.Name())
		}
	}
	info, err := os.Stat(segment)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(segment, info.Size()-5); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(dir)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(loaded.Events) != 100 {
		t.Fatalf("events = %d, want 100", len(loaded.Events))
	}
	if loaded.SkippedBytes == 0 {
		t.Fatal("truncated tail was not reported")
	}
}

func TestPlayIsDeterministicAndClocksEventTime(t *testing.T) {
	dir := t.TempDir()
	recordTest(t, dir, []Event{heartbeatEvent(1_000), heartbeatEvent(5_000)})
	first, err := Play(context.Background(), dir, Strict)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Play(context.Background(), dir, Strict)
	if err != nil {
		t.Fatal(err)
	}
	if first.LedgerHash != second.LedgerHash {
		t.Fatal("hash is not deterministic")
	}
	if first.Events != 2 || first.Decisions != 0 || first.DurationMS != 4_000 {
		t.Fatalf("report = %#v", first)
	}
	if _, err := Play(context.Background(), dir, FreshLLM); err == nil {
		t.Fatal("FreshLLM must be refused")
	}
}

func TestFeedGapStopsPlayback(t *testing.T) {
	dir := t.TempDir()
	gapBody := json.RawMessage(`{"feed_gap":{"from":2000,"reason":"reconnect","stream":"btcusdt@kline_1m","to":3000}}`)
	events := []Event{
		heartbeatEvent(1_000),
		{TSms: 3_000, Kind: "feed_gap", JSON: gapBody},
		heartbeatEvent(4_000),
	}
	recordTest(t, dir, events)
	steps := []RecordedStep{
		{At: 1_000, Role: "trader"},
		{At: 2_500, Role: "trader"},
		{At: 3_500, Role: "trader"},
	}
	writeSteps(t, dir, steps)
	report, err := Play(context.Background(), dir, Strict)
	if err != nil {
		t.Fatal(err)
	}
	if report.Events != 2 || report.Decisions != 1 {
		t.Fatalf("report events=%d decisions=%d", report.Events, report.Decisions)
	}
	if report.StoppedAt == nil || *report.StoppedAt != 2_000 {
		t.Fatalf("stopped_at = %v", report.StoppedAt)
	}
	if report.DurationMS != 2_000 {
		t.Fatalf("duration = %d", report.DurationMS)
	}
}

func TestFillSimMarketRoundTrip(t *testing.T) {
	sim := NewFillSim(NewFeeSchedule(2, 4), DefaultSimConfig())
	sim.SetMark(1_000)
	if _, err := sim.Place(OrderRequest{ClientID: "entry", Side: Long, Qty: 1}, 1); err != nil {
		t.Fatal(err)
	}
	buy := sim.Fills()[0]
	if buy.Price != 1_001 || buy.FeeMicroUSD != 40 {
		t.Fatalf("buy = %#v", buy)
	}
	sim.SetMark(1_100)
	if _, err := sim.Place(OrderRequest{ClientID: "exit", Side: Short, Qty: 1}, 2); err != nil {
		t.Fatal(err)
	}
	sell := sim.Fills()[1]
	if sell.Price != 1_099 || sell.Realized != 9_800 || sell.FeeMicroUSD != 43 || sell.Net != 9_757 {
		t.Fatalf("sell = %#v", sell)
	}
	if sim.NetMicroUSD() != 9_717 {
		t.Fatalf("net = %d", sim.NetMicroUSD())
	}
	if sim.Position() != nil {
		t.Fatal("position should be flat")
	}
}

func TestFillSimLimitFillsOnlyThroughLevel(t *testing.T) {
	sim := NewFillSim(NewFeeSchedule(2, 4), DefaultSimConfig())
	price := int64(1_000)
	if _, err := sim.Place(OrderRequest{ClientID: "bid", Side: Long, Qty: 1, Price: &price}, 1); err != nil {
		t.Fatal(err)
	}
	if fills := sim.Step(SimCandle{Open: 1_010, High: 1_010, Low: 999, Close: 1_000, At: 2}); len(fills) != 0 {
		t.Fatalf("touch filled: %#v", fills)
	}
	fills := sim.Step(SimCandle{Open: 1_000, High: 1_000, Low: 998, Close: 999, At: 3})
	if len(fills) != 1 || fills[0].Price != 1_000 || fills[0].FeeMicroUSD != 20 {
		t.Fatalf("fills = %#v", fills)
	}
}

func TestFillSimTakesStopBeforeTarget(t *testing.T) {
	sim := NewFillSim(NewFeeSchedule(2, 4), DefaultSimConfig())
	sim.SetMark(1_000)
	if _, err := sim.Place(OrderRequest{ClientID: "entry", Side: Long, Qty: 2}, 1); err != nil {
		t.Fatal(err)
	}
	if err := sim.PlaceAlgo(AlgoOrderRequest{ClientID: "sl", Trigger: 990, Side: Short, Qty: 2, IsStop: true}); err != nil {
		t.Fatal(err)
	}
	if err := sim.PlaceAlgo(AlgoOrderRequest{ClientID: "tp", Trigger: 1_010, Side: Short, Qty: 2, IsStop: false}); err != nil {
		t.Fatal(err)
	}
	fills := sim.Step(SimCandle{Open: 1_001, High: 1_011, Low: 989, Close: 1_000, At: 2})
	if len(fills) != 1 || fills[0].ClientID != "sl" || fills[0].Price != 989 {
		t.Fatalf("fills = %#v", fills)
	}
	if fills[0].Realized != -2_400 || sim.Position() != nil {
		t.Fatalf("realized = %d position = %#v", fills[0].Realized, sim.Position())
	}
}

func TestPlayRejectsRawLevelPrice(t *testing.T) {
	dir := t.TempDir()
	recordTest(t, dir, []Event{heartbeatEvent(1_000)})
	step := RecordedStep{
		At: 1_000,
		Reply: RecordedReply{ToolCalls: []RecordedToolCall{{
			Name:      "place_order",
			Arguments: json.RawMessage(`{"side":"buy","qty_lots":1,"leverage":1,"type":"limit","price":{"level_id":"ask.0"}}`),
		}}},
	}
	writeSteps(t, dir, []RecordedStep{step})
	_, err := Play(context.Background(), dir, Strict)
	if err == nil || !strings.Contains(err.Error(), "price_must_be_integer_ticks") {
		t.Fatalf("error = %v", err)
	}
}

func TestPlaySimulatesRecordedDecision(t *testing.T) {
	dir := t.TempDir()
	events := []Event{
		klineEvent(0, 1_000, 1_005, 995, 1_000, 59_999),
		klineEvent(1, 1_000, 1_010, 1_005, 1_008, 119_999),
		klineEvent(2, 1_008, 1_010, 990, 995, 179_999),
		klineEvent(3, 995, 997, 993, 996, 239_999),
		klineEvent(4, 996, 1_000, 994, 998, 299_999),
	}
	recordTest(t, dir, events)
	writeSteps(t, dir, []RecordedStep{
		{At: 90_000, Reply: RecordedReply{ToolCalls: []RecordedToolCall{{
			Name: "place_order", Arguments: json.RawMessage(`{"side":"buy","qty_lots":1,"leverage":1}`),
		}}}},
		{At: 150_000, Reply: RecordedReply{ToolCalls: []RecordedToolCall{{
			Name: "set_stop", Arguments: json.RawMessage(`{"price":1000}`),
		}}}},
		{At: 210_000, Reply: RecordedReply{ToolCalls: []RecordedToolCall{{
			Name: "place_order", Arguments: json.RawMessage(`{"side":"buy","qty_lots":1,"leverage":1,"type":"limit","price":995}`),
		}}}},
		{At: 270_000, Reply: RecordedReply{ToolCalls: []RecordedToolCall{{
			Name: "close", Arguments: json.RawMessage(`{}`),
		}}}},
	})
	first, err := Play(context.Background(), dir, Strict)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Play(context.Background(), dir, Strict)
	if err != nil {
		t.Fatal(err)
	}
	if first.LedgerHash != second.LedgerHash {
		t.Fatal("hash is not deterministic")
	}
	if first.Decisions != 4 || first.Events != 5 {
		t.Fatalf("report = %#v", first)
	}
}

func TestDiscoverAndGym(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "run-a")
	second := filepath.Join(root, "run-b")
	recordTest(t, first, []Event{heartbeatEvent(1_000)})
	recordTest(t, second, []Event{heartbeatEvent(2_000), heartbeatEvent(3_000)})
	recordings, err := DiscoverRecordings(root)
	if err != nil || len(recordings) != 2 {
		t.Fatalf("recordings = %v err=%v", recordings, err)
	}
	runs, err := Gym(context.Background(), root, 2)
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs = %d err=%v", len(runs), err)
	}
	if runs[0].Recording != first || runs[1].Events != 2 {
		t.Fatalf("runs = %#v", runs)
	}
	empty, err := Gym(context.Background(), filepath.Join(root, "absent"), 2)
	if err != nil || empty != nil {
		t.Fatalf("empty gym = %v err=%v", empty, err)
	}
}

func TestRunCommands(t *testing.T) {
	ctx := context.Background()
	var output bytes.Buffer
	if err := Run(ctx, "help", nil, &output); err != nil || !strings.Contains(output.String(), "backtest") {
		t.Fatalf("help = %q err=%v", output.String(), err)
	}
	if err := Run(ctx, "nope", nil, &output); err == nil {
		t.Fatal("unknown command must fail")
	}

	root := t.TempDir()
	recording := filepath.Join(root, "run-a")
	recordTest(t, recording, []Event{heartbeatEvent(1_000), heartbeatEvent(5_000)})

	output.Reset()
	if err := Run(ctx, "backtest", []string{recording}, &output); err != nil {
		t.Fatalf("backtest: %v", err)
	}
	if !strings.Contains(output.String(), "ledger_hash") {
		t.Fatalf("backtest output = %s", output.String())
	}

	outPath := filepath.Join(root, "reports", "backtest.json")
	output.Reset()
	if err := Run(ctx, "backtest", []string{recording, "--out", outPath}, &output); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(outPath); err != nil || !strings.Contains(string(data), "ledger_hash") {
		t.Fatalf("report file err=%v", err)
	}

	output.Reset()
	if err := Run(ctx, "gym", []string{root, "--parallel", "2"}, &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "events=2") {
		t.Fatalf("gym output = %s", output.String())
	}

	reportPath := filepath.Join(root, "graduation.md")
	output.Reset()
	if err := Run(ctx, "report", []string{root, "--out", reportPath}, &output); err != nil {
		t.Fatal(err)
	}
	markdown, err := os.ReadFile(reportPath)
	if err != nil || !strings.Contains(string(markdown), "Blockers") || !strings.Contains(string(markdown), "n/a") {
		t.Fatalf("markdown err=%v content=%s", err, markdown)
	}
}

func TestLedgerInteropAndVerifyCommand(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	db, err := ledger.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.AppendEvent(ctx, 1_000, "heartbeat", []byte(`{"heartbeat":1000}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AppendEvent(ctx, 2_000, "heartbeat", []byte(`{"heartbeat":2000}`)); err != nil {
		t.Fatal(err)
	}
	report, err := PlayLedger(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if report.Events != 2 || report.LedgerHash == "" {
		t.Fatalf("ledger report = %#v", report)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	var output bytes.Buffer
	if err := Run(ctx, "verify", []string{path}, &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "schema 0005 ok") {
		t.Fatalf("verify output = %s", output.String())
	}
	output.Reset()
	if err := Run(ctx, "ledger", []string{path}, &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "events") {
		t.Fatalf("ledger output = %s", output.String())
	}
}

func TestImportRecordingIntoLedger(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	recordTest(t, dir, []Event{heartbeatEvent(1_000), heartbeatEvent(5_000)})
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	db, err := ledger.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	imported, err := ImportRecording(ctx, db, dir)
	if err != nil || imported != 2 {
		t.Fatalf("imported = %d err=%v", imported, err)
	}
	count, err := db.EventCount(ctx)
	if err != nil || count != 2 {
		t.Fatalf("ledger events = %d err=%v", count, err)
	}
	report, err := PlayLedger(ctx, db)
	if err != nil || report.Events != 2 {
		t.Fatalf("report = %#v err=%v", report, err)
	}
}

func TestCanonicalJSONSortsKeys(t *testing.T) {
	canonical, err := CanonicalJSON([]byte(`{ "b": 2, "a": 1 }`))
	if err != nil {
		t.Fatal(err)
	}
	if string(canonical) != `{"a":1,"b":2}` {
		t.Fatalf("canonical = %s", canonical)
	}
}
