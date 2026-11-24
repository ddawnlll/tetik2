package binance

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"tetik/internal/execution"
	"tetik/internal/guard"
	"tetik/internal/protection"
)

func TestDemoCursorDoesNotAdvanceOnPositionMismatch(t *testing.T) {
	ctx := t.Context()
	var stage atomic.Int32
	now := time.Unix(1_800_000_000, 0)
	row := func(id, order int64, side, qty string, maker bool) string {
		return fmt.Sprintf(`{"id":%d,"orderId":%d,"time":%d,"symbol":"BTCUSDT","side":%q,"positionSide":"BOTH","qty":%q,"price":"70000","commission":"0.001","commissionAsset":"USDT","realizedPnl":"0","maker":%t}`, id, order, now.UnixMilli(), side, qty, maker)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fapi/v1/order" && r.Method == "GET" && r.URL.Query().Get("orderId") == "8" {
			fmt.Fprint(w, `{"symbol":"BTCUSDT","orderId":8,"positionSide":"BOTH","side":"SELL","reduceOnly":true}`)
			return
		}
		if r.URL.Path != "/fapi/v1/userTrades" || r.Method != "GET" {
			t.Error("expected read-only trade query")
		}
		if stage.Load() == 0 {
			if r.URL.Query().Get("fromId") != "1" {
				t.Error("cursor advanced after mismatch")
			}
			fmt.Fprintf(w, "[%s]", row(12, 7, "BUY", "0.003", true))
		} else {
			if r.URL.Query().Get("fromId") != "13" {
				t.Error("cursor did not resume after committed fill")
			}
			fmt.Fprintf(w, "[%s]", row(14, 8, "SELL", "0.003", false))
		}
	}))
	defer server.Close()
	j, err := openEntryJournal(ctx, t.TempDir(), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	d := DemoExecution{journal: j, demoAdapter: &Demo{endpoint: server.URL, client: server.Client(), now: func() time.Time { return now }, key: "fixture", secret: "fixture"}}
	defer d.CloseJournal()
	order := guard.Order{Direction: 1, Lots: 3, Entry: 700000, Stop: 695000, Leverage: 2, Kind: "post_only"}
	if err := j.stage(ctx, "ent-twelve", order); err != nil {
		t.Fatal(err)
	}
	r := DemoRecovery{ID: "ent-twelve", Original: order, Entry: execution.EntryState{ExchangeID: 7, FilledLots: 3}, Snapshot: protection.Snapshot{Position: protection.Position{Lots: 2}}}
	if n, err := d.reconcileFills(ctx, r, false); err == nil || n != 0 {
		t.Fatalf("mismatch committed: %d %v", n, err)
	}
	r.Snapshot.Position.Lots = 3
	if n, err := d.reconcileFills(ctx, r, false); err != nil || n != 12 {
		t.Fatalf("maker fill did not commit: %d %v", n, err)
	}
	stage.Store(1)
	r.Snapshot.Position.Lots = 0
	if n, err := d.reconcileFills(ctx, r, true); err != nil || n != 14 {
		t.Fatalf("closure did not settle: %d %v", n, err)
	}
	var fills, active int
	if err := j.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM demo_fill),(SELECT COUNT(*) FROM demo_intent WHERE active=1)`).Scan(&fills, &active); err != nil || fills != 2 || active != 0 {
		t.Fatalf("fills: %d; active: %d; err: %v", fills, active, err)
	}
}
