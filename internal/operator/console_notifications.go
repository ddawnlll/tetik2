package operator

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"tetik/i18n"
	"tetik/internal/fixed"
	"tetik/internal/ledger"
)

const (
	maxNotificationItems     = 50
	maxDeviceRegistrations   = 16
	maxNotificationBodyRunes = 160
)

type notificationItem struct {
	ID       string `json:"id"`
	TSMS     int64  `json:"ts_ms"`
	Severity string `json:"severity"` // "info" | "warn" | "critical"
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Route    string `json:"route"`
}

type notificationCursor struct {
	EventID    int64
	EpisodeID  int64
	ClosedMS   int64
	DeskID     int64
	BreakerMS  int64
	ShadowCode string
}

func (c notificationCursor) encode() string {
	code := c.ShadowCode
	if code == "" {
		code = "none"
	}
	return fmt.Sprintf("e=%d,p=%d,pc=%d,d=%d,g=%d,s=%s", c.EventID, c.EpisodeID, c.ClosedMS, c.DeskID, c.BreakerMS, code)
}

func parseNotificationCursor(raw string) (notificationCursor, error) {
	var c notificationCursor
	if raw == "" {
		return c, nil
	}
	if len(raw) > 128 {
		return c, errors.New("cursor too long")
	}
	for _, part := range strings.Split(raw, ",") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			return c, errors.New("malformed cursor")
		}
		if k == "s" {
			switch v {
			case "none", "ok", "stale", "feed_stale", "model_disabled", "halted":
				c.ShadowCode = v
			default:
				return c, errors.New("invalid cursor shadow state")
			}
			continue
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return c, errors.New("invalid cursor number")
		}
		switch k {
		case "e":
			c.EventID = n
		case "p":
			c.EpisodeID = n
		case "pc":
			c.ClosedMS = n
		case "d":
			c.DeskID = n
		case "g":
			c.BreakerMS = n
		default:
			return c, errors.New("unknown cursor key")
		}
	}
	return c, nil
}

type deviceEntry struct {
	ID           string
	Platform     string
	PushToken    string
	SessionHash  [32]byte
	RegisteredMS int64
}

type pushRegistry struct {
	mu      sync.Mutex
	devices map[string]deviceEntry
}

func newPushRegistry() *pushRegistry {
	return &pushRegistry{devices: make(map[string]deviceEntry)}
}

func (p *pushRegistry) handleRegister(w http.ResponseWriter, r *http.Request, sessionToken string, nowMS int64) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID        string `json:"id"`
		Platform  string `json:"platform"`
		PushToken string `json:"push_token"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if !validDeviceID(body.ID) || (body.Platform != "android" && body.Platform != "web") || len(body.PushToken) > 512 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	entry := deviceEntry{
		ID:           body.ID,
		Platform:     body.Platform,
		PushToken:    body.PushToken,
		SessionHash:  sha256.Sum256([]byte(sessionToken)),
		RegisteredMS: nowMS,
	}
	p.mu.Lock()
	if _, exists := p.devices[body.ID]; !exists && len(p.devices) >= maxDeviceRegistrations {
		var oldestID string
		var oldestTS int64
		first := true
		for id, d := range p.devices {
			if first || d.RegisteredMS < oldestTS {
				oldestID, oldestTS, first = id, d.RegisteredMS, false
			}
		}
		if !first {
			delete(p.devices, oldestID)
		}
	}
	p.devices[body.ID] = entry
	count := len(p.devices)
	p.mu.Unlock()

	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":                 body.ID,
		"push_relay":         "none",
		"registered_devices": count,
	})
}

func (p *pushRegistry) handleUnregister(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodDelete {
		w.Header().Set("Allow", "DELETE")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !validDeviceID(id) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	delete(p.devices, id)
	p.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (p *pushRegistry) revokeSession(sessionToken string) {
	if sessionToken == "" {
		return
	}
	target := sha256.Sum256([]byte(sessionToken))
	p.mu.Lock()
	for id, d := range p.devices {
		if d.SessionHash == target {
			delete(p.devices, id)
		}
	}
	p.mu.Unlock()
}

func validDeviceID(id string) bool {
	if len(id) < 4 || len(id) > 64 {
		return false
	}
	for _, ch := range id {
		isOK := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_'
		if !isOK {
			return false
		}
	}
	return true
}

func truncateRunes(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	out := []rune(s)
	return string(out[:limit]) + "…"
}

func shadowHealthCode(shadow shadowView) string {
	if !shadow.Available {
		return "none"
	}
	snap, ok := readShadowSnapshot(shadow)
	if !ok {
		return "none"
	}
	var extra struct {
		Counters struct {
			ModelDisabled bool `json:"model_disabled"`
		} `json:"counters"`
	}
	_ = json.Unmarshal(shadow.State, &extra)
	switch {
	case snap.Guard.Halted:
		return "halted"
	case extra.Counters.ModelDisabled:
		return "model_disabled"
	case !shadow.Fresh:
		return "stale"
	case snap.Feed.Stale:
		return "feed_stale"
	default:
		return "ok"
	}
}

func notificationsPayload(ctx context.Context, read *ledger.DB, shadowPath string, now time.Time, sinceRaw string, limit int) (map[string]any, error) {
	initial := sinceRaw == ""
	since, err := parseNotificationCursor(sinceRaw)
	if err != nil {
		return nil, err
	}
	next := since
	items := make([]notificationItem, 0)

	shadow := shadowFor(shadowPath, now)
	sCode := shadowHealthCode(shadow)
	next.ShadowCode = sCode
	if sCode != since.ShadowCode {
		switch sCode {
		case "halted":
			items = append(items, notificationItem{
				ID:       "shadow:halted:" + strconv.FormatInt(now.UnixMilli()/60_000, 10),
				TSMS:     now.UnixMilli(),
				Severity: "critical",
				Kind:     "halt",
				Title:    i18n.Console("notif_shadow_halted_title"),
				Body:     i18n.Console("notif_shadow_halted_body"),
				Route:    "/",
			})
		case "model_disabled":
			items = append(items, notificationItem{
				ID:       "shadow:model_disabled:" + strconv.FormatInt(now.UnixMilli()/60_000, 10),
				TSMS:     now.UnixMilli(),
				Severity: "critical",
				Kind:     "model_disabled",
				Title:    i18n.Console("notif_model_disabled_title"),
				Body:     i18n.Console("notif_model_disabled_body"),
				Route:    "/ayarlar",
			})
		case "stale", "feed_stale":
			items = append(items, notificationItem{
				ID:       "shadow:stale:" + strconv.FormatInt(now.UnixMilli()/60_000, 10),
				TSMS:     now.UnixMilli(),
				Severity: "warn",
				Kind:     "stale",
				Title:    i18n.Console("notif_feed_stale_title"),
				Body:     i18n.Console("notif_feed_stale_body"),
				Route:    "/",
			})
		}
	}

	if read != nil {
		db := read.SQL()
		if err := collectLedgerNotifications(ctx, db, initial, since, &next, &items); err != nil {
			return nil, err
		}
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].TSMS != items[j].TSMS {
			return items[i].TSMS > items[j].TSMS
		}
		return items[i].ID > items[j].ID
	})
	if len(items) > limit {
		items = items[:limit]
	}

	return map[string]any{
		"items":       items,
		"next_cursor": next.encode(),
		"server_ms":   now.UnixMilli(),
		"push_relay":  "none",
	}, nil
}

func collectLedgerNotifications(ctx context.Context, db *sql.DB, initial bool, since notificationCursor, next *notificationCursor, items *[]notificationItem) error {
	// 1. Events: human halt/resume, model errors
	evQuery := `SELECT id, ts_ms, kind, CAST(payload AS TEXT) FROM events WHERE id > ? AND kind IN ('human','shadow_model_disabled','shadow_model_retry') ORDER BY id DESC LIMIT 50`
	if !initial {
		evQuery = `SELECT id, ts_ms, kind, CAST(payload AS TEXT) FROM events WHERE id > ? AND kind IN ('human','shadow_model_disabled','shadow_model_retry') ORDER BY id ASC LIMIT 50`
	}
	evRows, err := db.QueryContext(ctx, evQuery, since.EventID)
	if err != nil {
		return err
	}
	defer evRows.Close()
	for evRows.Next() {
		var id, ts int64
		var kind, payload string
		if err := evRows.Scan(&id, &ts, &kind, &payload); err != nil {
			return err
		}
		if id > next.EventID {
			next.EventID = id
		}
		switch kind {
		case "human":
			if strings.Contains(payload, `"halt"`) {
				*items = append(*items, notificationItem{
					ID:       fmt.Sprintf("event:%d", id),
					TSMS:     ts,
					Severity: "critical",
					Kind:     "halt",
					Title:    i18n.Console("notif_halt_title"),
					Body:     i18n.Console("notif_halt_body"),
					Route:    "/",
				})
			} else if strings.Contains(payload, `"resume"`) {
				*items = append(*items, notificationItem{
					ID:       fmt.Sprintf("event:%d", id),
					TSMS:     ts,
					Severity: "info",
					Kind:     "resume",
					Title:    i18n.Console("notif_resume_title"),
					Body:     i18n.Console("notif_resume_body"),
					Route:    "/",
				})
			}
		case "shadow_model_disabled":
			*items = append(*items, notificationItem{
				ID:       fmt.Sprintf("event:%d", id),
				TSMS:     ts,
				Severity: "critical",
				Kind:     "model_disabled",
				Title:    i18n.Console("notif_model_disabled_title"),
				Body:     i18n.Console("notif_model_disabled_body"),
				Route:    "/ayarlar",
			})
		case "shadow_model_retry":
			*items = append(*items, notificationItem{
				ID:       fmt.Sprintf("event:%d", id),
				TSMS:     ts,
				Severity: "warn",
				Kind:     "model_retry",
				Title:    i18n.Console("notif_model_retry_title"),
				Body:     i18n.Console("notif_model_retry_body"),
				Route:    "/ayarlar",
			})
		}
	}
	if err := evRows.Err(); err != nil {
		return err
	}
	// Advance EventID watermark past non-notifying events too so cursor never lags.
	var maxEv sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT MAX(id) FROM events`).Scan(&maxEv); err != nil {
		return err
	}
	if maxEv.Valid && maxEv.Int64 > next.EventID {
		next.EventID = maxEv.Int64
	}

	// 2. Guard breaker latches
	bRows, err := db.QueryContext(ctx, `SELECT day_utc, tripped_at_ms, reason_code FROM guard_state WHERE tripped = 1 AND tripped_at_ms > ? ORDER BY tripped_at_ms DESC LIMIT 20`, since.BreakerMS)
	if err != nil {
		return err
	}
	defer bRows.Close()
	for bRows.Next() {
		var dayUTC, trippedMS int64
		var reason sql.NullString
		if err := bRows.Scan(&dayUTC, &trippedMS, &reason); err != nil {
			return err
		}
		if trippedMS > next.BreakerMS {
			next.BreakerMS = trippedMS
		}
		body := i18n.Console("notif_breaker_body")
		if reason.Valid && reason.String != "" {
			body = truncateRunes(body+" ("+reason.String+")", maxNotificationBodyRunes)
		}
		*items = append(*items, notificationItem{
			ID:       fmt.Sprintf("breaker:%d", dayUTC),
			TSMS:     trippedMS,
			Severity: "critical",
			Kind:     "breaker",
			Title:    i18n.Console("notif_breaker_title"),
			Body:     body,
			Route:    "/",
		})
	}
	if err := bRows.Err(); err != nil {
		return err
	}

	// 3. Episodes opened / closed
	epRows, err := db.QueryContext(ctx, `SELECT id, opened_ms, closed_ms, side, setup_id, pnl_micro_usd FROM episodes WHERE id > ? OR (closed_ms IS NOT NULL AND closed_ms > ?) ORDER BY id DESC LIMIT 30`, since.EpisodeID, since.ClosedMS)
	if err != nil {
		return err
	}
	defer epRows.Close()
	for epRows.Next() {
		var id int64
		var opened, closed, pnl sql.NullInt64
		var side, setup sql.NullString
		if err := epRows.Scan(&id, &opened, &closed, &side, &setup, &pnl); err != nil {
			return err
		}
		if id > next.EpisodeID {
			next.EpisodeID = id
		}
		if closed.Valid && closed.Int64 > next.ClosedMS {
			next.ClosedMS = closed.Int64
		}
		sideLabel := ""
		if side.Valid {
			switch strings.ToLower(side.String) {
			case "long":
				sideLabel = "Long"
			case "short":
				sideLabel = "Short"
			default:
				sideLabel = side.String
			}
		}
		if closed.Valid && closed.Int64 > since.ClosedMS {
			pnlText := ""
			severity := "info"
			if pnl.Valid {
				pnlText = " Net: " + fixed.Format(pnl.Int64, 6) + " USDT"
				if pnl.Int64 < 0 {
					severity = "warn"
				}
			}
			body := strings.TrimSpace(sideLabel + pnlText)
			if body == "" {
				body = fmt.Sprintf("Kayıt #%d kapandı.", id)
			}
			*items = append(*items, notificationItem{
				ID:       fmt.Sprintf("episode_closed:%d", id),
				TSMS:     closed.Int64,
				Severity: severity,
				Kind:     "episode_closed",
				Title:    i18n.Console("notif_episode_closed_title"),
				Body:     truncateRunes(body, maxNotificationBodyRunes),
				Route:    "/gecmis",
			})
		} else if id > since.EpisodeID && opened.Valid {
			body := strings.TrimSpace(sideLabel)
			if setup.Valid && setup.String != "" {
				if body != "" {
					body += " · "
				}
				body += setup.String
			}
			if body == "" {
				body = fmt.Sprintf("Kayıt #%d açıldı.", id)
			}
			*items = append(*items, notificationItem{
				ID:       fmt.Sprintf("episode_open:%d", id),
				TSMS:     opened.Int64,
				Severity: "info",
				Kind:     "episode_open",
				Title:    i18n.Console("notif_episode_opened_title"),
				Body:     truncateRunes(body, maxNotificationBodyRunes),
				Route:    "/",
			})
		}
	}
	if err := epRows.Err(); err != nil {
		return err
	}

	// 4. Desk decisions
	dRows, err := db.QueryContext(ctx, `SELECT id, COALESCE(ended_ms, started_ms, 0), decision FROM desks WHERE id > ? ORDER BY id DESC LIMIT 20`, since.DeskID)
	if err != nil {
		return err
	}
	defer dRows.Close()
	for dRows.Next() {
		var id, ts int64
		var decision sql.NullString
		if err := dRows.Scan(&id, &ts, &decision); err != nil {
			return err
		}
		if id > next.DeskID {
			next.DeskID = id
		}
		body := fmt.Sprintf("Masa #%d", id)
		if decision.Valid && strings.TrimSpace(decision.String) != "" {
			body = truncateRunes(decision.String, maxNotificationBodyRunes)
		}
		*items = append(*items, notificationItem{
			ID:       fmt.Sprintf("desk:%d", id),
			TSMS:     ts,
			Severity: "info",
			Kind:     "desk",
			Title:    i18n.Console("notif_desk_title"),
			Body:     body,
			Route:    "/masa",
		})
	}
	return dRows.Err()
}
