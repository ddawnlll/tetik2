package operator

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"tetik/internal/ledger"
)

const (
	activityScan = 400 // newest events read on the first request
	activityKeep = 60
)

// activityItem is one visible step of an agent. Notes are model text.
type activityItem struct {
	ID       int64    `json:"id"`
	At       int64    `json:"at"`
	Kind     string   `json:"kind"` // decision, model_error, model_disabled or desk_failed
	Text     string   `json:"text,omitempty"`
	Model    string   `json:"model,omitempty"`
	Wake     string   `json:"wake_reason,omitempty"`
	Actions  []string `json:"actions,omitempty"`
	Reason   string   `json:"reason,omitempty"`
	Limit    string   `json:"limit,omitempty"`
	ResetsAt int64    `json:"resets_at_ms,omitempty"`
	Count    int      `json:"count,omitempty"` // repeated failures in a row
	Since    int64    `json:"since,omitempty"`
}

// activityPanel lists what the agents did. Every observation embeds the decision
// before it, so the Trader needs no extra write. Payloads are decoded only once.
type activityPanel struct {
	mu    sync.Mutex
	last  int64 // newest event id already read
	note  int64 // time of the newest decision already listed
	items []activityItem
}

func (p *activityPanel) serve(w http.ResponseWriter, r *http.Request, read *ledger.DB) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.refresh(ctx, read); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	out := make([]activityItem, 0, len(p.items))
	for i := len(p.items) - 1; i >= 0; i-- {
		out = append(out, p.items[i])
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (p *activityPanel) refresh(ctx context.Context, read *ledger.DB) error {
	rows, err := read.SQL().QueryContext(ctx, `SELECT id,ts_ms,kind,payload FROM (SELECT id,ts_ms,kind,payload FROM events WHERE id>? AND kind IN ('shadow_observation','shadow_model_retry','shadow_model_disabled','desk_failed') ORDER BY id DESC LIMIT ?) ORDER BY id`, p.last, activityScan)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, at int64
		var kind string
		var payload []byte
		if err := rows.Scan(&id, &at, &kind, &payload); err != nil {
			return err
		}
		if raw, err := ledger.DecodePayload(payload); err == nil {
			p.add(id, at, kind, raw)
		}
		p.last = id // an unreadable event is skipped, never retried
	}
	if n := len(p.items) - activityKeep; n > 0 {
		p.items = append([]activityItem(nil), p.items[n:]...)
	}
	return rows.Err()
}

func (p *activityPanel) add(id, at int64, kind string, raw []byte) {
	if kind == "shadow_observation" {
		var o struct {
			State struct {
				Decision *struct {
					At      int64    `json:"at_ms"`
					Text    string   `json:"text"`
					Model   string   `json:"model"`
					Wake    string   `json:"wake_reason"`
					Actions []string `json:"actions"`
				} `json:"last_decision"`
			} `json:"state"`
		}
		if json.Unmarshal(raw, &o) != nil || o.State.Decision == nil {
			return
		}
		if d := o.State.Decision; d.At > p.note && d.Text != "" {
			p.note = d.At
			p.items = append(p.items, activityItem{ID: id, At: d.At, Kind: "decision", Text: d.Text, Model: d.Model, Wake: d.Wake, Actions: d.Actions})
		}
		return
	}
	var e struct {
		Reason   string `json:"reason"`
		Limit    string `json:"limit"`
		ResetsAt int64  `json:"resets_at_ms"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return
	}
	item := activityItem{ID: id, At: at, Kind: map[string]string{"shadow_model_retry": "model_error", "shadow_model_disabled": "model_disabled", "desk_failed": "desk_failed"}[kind], Reason: e.Reason, Limit: e.Limit, ResetsAt: e.ResetsAt, Count: 1, Since: at}
	// An outage is one entry, not one per retry.
	for i := len(p.items) - 1; i >= 0 && p.items[i].Kind != "decision"; i-- {
		if p.items[i].Kind == item.Kind {
			item.Count, item.Since = p.items[i].Count+1, p.items[i].Since
			p.items = append(p.items[:i], p.items[i+1:]...)
			break
		}
	}
	p.items = append(p.items, item)
}
