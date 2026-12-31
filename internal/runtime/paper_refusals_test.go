package runtime

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"tetik/internal/guard"
	"tetik/internal/signals"
)

// The codes are from agent/src/tools/{action,preflight,mod}.rs at 5a54282.
// Exercise the same tool dispatcher as a real wake, with local public-feed fixtures.
func TestRustPaperRefusals(t *testing.T) {
	const order = `{"state_version":1,"side":"buy","type":"market","qty_lots":1,"leverage":20,"price_level":"PX","stop_level":"PX","stop_offset_ticks":-4000}`
	cases := []struct {
		code, tool, args string
		setup            func(*shadow)
	}{
		{"account_unavailable", "preflight", order, func(s *shadow) { s.paper.Wallet = 0 }},
		{"state_version_required", "preflight", "{}", nil},
		{"stale_state_version", "preflight", `{"state_version":0}`, nil},
		{"level_id_required", "preflight", `{"state_version":1,"price":700000,"stop":696000}`, nil},
		{"level_unknown", "preflight", strings.Replace(order, "PX", "forged", 1), nil},
		{"level_offset_invalid", "preflight", strings.Replace(order, "-4000", fmt.Sprint(math.MaxInt64), 1), nil},
		{"preflight_store_unavailable", "preflight", order, func(s *shadow) { s.preflight = nil }},
		{"dossier_unavailable", "preflight", order, func(s *shadow) { s.dossier = nil }},
		{"dossier_stale", "preflight", order, func(s *shadow) { s.dossier.AsOf -= 120001 }},
		{"preflight_required", "place_order", order, nil},
		{"client_id_invalid", "cancel_order", `{"state_version":1,"client_id":"sl-not-an-entry"}`, func(s *shadow) { s.paper.Pending = &guard.Order{Lots: 1}; s.paper.PendingAfter = s.now().UnixMilli() }},
		{"qty_exceeds_position", "reduce", `{"state_version":1,"qty_lots":2}`, func(s *shadow) { s.paper.Position = &position{Lots: -1, Entry: 700000, Stop: 704000, Leverage: 20} }},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			r, ctx := newPaperRig(t)
			setFixtureDossier(r.s)
			if tc.setup != nil {
				tc.setup(r.s)
			}
			p := r.s.paper
			before := *p
			_, err := r.s.paperTool(ctx, toolCall("refusal", tc.tool, tc.args))
			if err == nil || err.Error() != tc.code {
				t.Fatalf("want %s got %v", tc.code, err)
			}
			if p.Wallet != before.Wallet || p.Version != before.Version || p.Fills != before.Fills || p.Pending != before.Pending || p.Position != before.Position {
				t.Fatalf("refusal mutated book: %+v", p)
			}
		})
	}

	for _, tc := range []struct{ code, thesis string }{
		{"thesis_required", ""},
		{"thesis_unanswered", "htf_ltf_mismatch"},
		{"accepted", "HTF_LTF_MISMATCH and target_absent reviewed"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			r, ctx := newPaperRig(t)
			setFixtureDossier(r.s)
			base := r.now.UnixMilli()
			r.bar = func(at int64) candle {
				mid := 700000 + (at-base)/60000*10
				return candle{At: at, Open: mid, High: mid + 10, Low: mid - 10, Close: mid}
			}
			r.s.dossier.Timeframes = map[string]signals.TrendCell{"15m": {Direction: "above"}, "1h": {Direction: "below"}}
			if _, err := r.s.paperTool(ctx, toolCall("grant", "preflight", order)); err != nil {
				t.Fatal(err)
			}
			args := order
			if tc.thesis != "" {
				args = strings.TrimSuffix(order, "}") + fmt.Sprintf(`,"thesis":%q}`, tc.thesis)
			}
			_, err := r.s.paperTool(ctx, toolCall("place", "place_order", args))
			if tc.code == "accepted" {
				if err != nil || r.s.paper.Fills != 1 {
					t.Fatalf("answered thesis rejected: %v", err)
				}
				return
			}
			if err == nil || err.Error() != tc.code || r.s.paper.Fills != 0 {
				t.Fatalf("expected %s got %v", tc.code, err)
			}
			if _, err := r.s.paperTool(ctx, toolCall("again", "place_order", args)); err == nil || err.Error() != "preflight_required" {
				t.Fatalf("reused grant: %v", err)
			}
		})
	}
}
