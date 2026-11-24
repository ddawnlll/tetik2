package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/klauspost/compress/zstd"
)

// StoredEvent is one `events` row exactly as it survives on disk. Payload is
// zstd-compressed JSON, matching the reference writer.
type StoredEvent struct {
	ID      int64
	TSms    int64
	Kind    string
	Payload []byte
}

// Event is one event with its payload already decompressed to canonical JSON.
type Event struct {
	ID   int64
	TSms int64
	Kind string
	JSON []byte
}

// EventInput is one event to append. JSON must already be canonical JSON.
type EventInput struct {
	TSms int64
	Kind string
	JSON []byte
}

var encoder, _ = zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest))
var decoder, _ = zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))

// EncodePayload compresses canonical JSON for `events.payload`.
func EncodePayload(jsonBytes []byte) ([]byte, error) {
	if len(jsonBytes) == 0 {
		return nil, errors.New("event payload is empty")
	}
	return encoder.EncodeAll(jsonBytes, nil), nil
}

// DecodePayload decompresses one `events.payload`.
func DecodePayload(payload []byte) ([]byte, error) {
	decoded, err := decoder.DecodeAll(payload, nil)
	if err != nil {
		return nil, fmt.Errorf("event payload zstd: %w", err)
	}
	return decoded, nil
}

// AppendEvent compresses and appends one event, returning its row id.
func (db *DB) AppendEvent(ctx context.Context, tsMS int64, kind string, jsonBytes []byte) (int64, error) {
	if kind == "" {
		return 0, errors.New("event kind is empty")
	}
	payload, err := EncodePayload(jsonBytes)
	if err != nil {
		return 0, err
	}
	return db.AppendStoredEvent(ctx, StoredEvent{TSms: tsMS, Kind: kind, Payload: payload})
}

// AppendStoredEvent appends a row whose payload is already compressed.
func (db *DB) AppendStoredEvent(ctx context.Context, event StoredEvent) (int64, error) {
	if event.Kind == "" {
		return 0, errors.New("event kind is empty")
	}
	if len(event.Payload) == 0 {
		return 0, errors.New("event payload is empty")
	}
	result, err := db.sql.ExecContext(ctx,
		`INSERT INTO events (ts_ms, kind, payload) VALUES (?, ?, ?)`,
		event.TSms, event.Kind, event.Payload)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// AppendBatch appends many events in one transaction.
func (db *DB) AppendBatch(ctx context.Context, events []EventInput) ([]int64, error) {
	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO events (ts_ms, kind, payload) VALUES (?, ?, ?)`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	ids := make([]int64, 0, len(events))
	for _, event := range events {
		if event.Kind == "" {
			return nil, errors.New("event kind is empty")
		}
		payload, err := EncodePayload(event.JSON)
		if err != nil {
			return nil, err
		}
		result, err := stmt.ExecContext(ctx, event.TSms, event.Kind, payload)
		if err != nil {
			return nil, err
		}
		id, err := result.LastInsertId()
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return ids, nil
}

// ReadStoredEvent reads one compressed row.
func (db *DB) ReadStoredEvent(ctx context.Context, id int64) (StoredEvent, bool, error) {
	var event StoredEvent
	err := db.sql.QueryRowContext(ctx,
		`SELECT id, ts_ms, kind, payload FROM events WHERE id = ?`, id).
		Scan(&event.ID, &event.TSms, &event.Kind, &event.Payload)
	if errors.Is(err, sql.ErrNoRows) {
		return StoredEvent{}, false, nil
	}
	if err != nil {
		return StoredEvent{}, false, err
	}
	return event, true, nil
}

// ReadEvent reads and decompresses one event.
func (db *DB) ReadEvent(ctx context.Context, id int64) (Event, bool, error) {
	stored, ok, err := db.ReadStoredEvent(ctx, id)
	if err != nil || !ok {
		return Event{}, ok, err
	}
	payload, err := DecodePayload(stored.Payload)
	if err != nil {
		return Event{}, false, err
	}
	return Event{ID: stored.ID, TSms: stored.TSms, Kind: stored.Kind, JSON: payload}, true, nil
}

// Events returns every event in id order.
func (db *DB) Events(ctx context.Context) ([]Event, error) {
	rows, err := db.sql.QueryContext(ctx,
		`SELECT id, ts_ms, kind, payload FROM events ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []Event
	for rows.Next() {
		var stored StoredEvent
		if err := rows.Scan(&stored.ID, &stored.TSms, &stored.Kind, &stored.Payload); err != nil {
			return nil, err
		}
		payload, err := DecodePayload(stored.Payload)
		if err != nil {
			return nil, err
		}
		events = append(events, Event{ID: stored.ID, TSms: stored.TSms, Kind: stored.Kind, JSON: payload})
	}
	return events, rows.Err()
}

// EventCount returns the number of committed events.
func (db *DB) EventCount(ctx context.Context) (int64, error) {
	var count int64
	err := db.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM events`).Scan(&count)
	return count, err
}

// OwnerHalt is the newest owner brake decision in the ledger.
type OwnerHalt int

const (
	// OwnerHaltNever means no halt or resume was ever recorded.
	OwnerHaltNever OwnerHalt = iota
	// OwnerHaltHalted means the newest decision was a halt.
	OwnerHaltHalted
	// OwnerHaltResumed means the newest decision was a resume.
	OwnerHaltResumed
)

// OwnerHalt returns the newest owner halt or resume decision, ignoring chat.
func (db *DB) OwnerHalt(ctx context.Context) (OwnerHalt, error) {
	decision, _, err := db.OwnerBrake(ctx, -1)
	return decision, err
}

// OwnerBrake returns the newest decision and its row ID, except that a halt
// after a running process's baseline wins even if followed by a resume.
// Use baseline -1 at boot to accept the newest decision.
func (db *DB) OwnerBrake(ctx context.Context, baseline int64) (OwnerHalt, int64, error) {
	rows, err := db.sql.QueryContext(ctx,
		`SELECT id, payload FROM events WHERE kind = 'human' ORDER BY id DESC`)
	if err != nil {
		return OwnerHaltNever, 0, err
	}
	defer rows.Close()
	var latestID int64
	for rows.Next() {
		var id int64
		var payload []byte
		if err := rows.Scan(&id, &payload); err != nil {
			return OwnerHaltNever, 0, err
		}
		if latestID != 0 && id <= baseline {
			break
		}
		jsonBytes, err := DecodePayload(payload)
		if err != nil {
			return OwnerHaltNever, 0, err
		}
		command, err := humanCommand(jsonBytes)
		if err != nil {
			return OwnerHaltNever, 0, err
		}
		switch command {
		case "halt":
			return OwnerHaltHalted, id, nil
		case "resume":
			if baseline < 0 || id <= baseline {
				return OwnerHaltResumed, id, nil
			}
			if latestID == 0 {
				latestID = id
			}
		}
	}
	if latestID != 0 {
		return OwnerHaltResumed, latestID, rows.Err()
	}
	return OwnerHaltNever, 0, rows.Err()
}

func humanCommand(jsonBytes []byte) (string, error) {
	var wrapper map[string]json.RawMessage
	if err := json.Unmarshal(jsonBytes, &wrapper); err != nil {
		return "", err
	}
	human, ok := wrapper["human"]
	if !ok {
		return "", nil
	}
	var command map[string]json.RawMessage
	if err := json.Unmarshal(human, &command); err != nil {
		return "", err
	}
	for _, name := range []string{"halt", "resume", "chat"} {
		if _, ok := command[name]; ok {
			return name, nil
		}
	}
	return "", nil
}

// EventKind derives the stable `events.kind` spelling from canonical event
// JSON: `market.kline`, `account.order`, `human` and so on.
func EventKind(jsonBytes []byte) (string, error) {
	var wrapper map[string]json.RawMessage
	if err := json.Unmarshal(jsonBytes, &wrapper); err != nil {
		return "", err
	}
	if len(wrapper) != 1 {
		return "", errors.New("event must have exactly one variant")
	}
	for top, payload := range wrapper {
		switch top {
		case "market", "account":
			var inner map[string]json.RawMessage
			if err := json.Unmarshal(payload, &inner); err != nil {
				return "", err
			}
			if len(inner) != 1 {
				return "", fmt.Errorf("%s event has malformed body", top)
			}
			for sub := range inner {
				return top + "." + sub, nil
			}
		case "trigger", "alarm", "regime", "human", "source", "feed_gap", "desk_result",
			"heartbeat", "poll":
			return top, nil
		default:
			return "", fmt.Errorf("unknown event variant %q", top)
		}
	}
	return "", errors.New("event contains no variant")
}

// EventTime derives the event's own timestamp from canonical JSON. The second
// result is false for variants that carry no time (trigger, alarm, desk_result,
// poll).
func EventTime(jsonBytes []byte) (int64, bool, error) {
	var wrapper map[string]json.RawMessage
	if err := json.Unmarshal(jsonBytes, &wrapper); err != nil {
		return 0, false, err
	}
	for top, payload := range wrapper {
		switch top {
		case "heartbeat":
			var at int64
			if err := json.Unmarshal(payload, &at); err != nil {
				return 0, false, err
			}
			return at, true, nil
		case "market", "account":
			var inner map[string]json.RawMessage
			if err := json.Unmarshal(payload, &inner); err != nil {
				return 0, false, err
			}
			for sub, body := range inner {
				field := "time"
				if sub == "kline" {
					field = "close_time"
				}
				var object map[string]json.RawMessage
				if err := json.Unmarshal(body, &object); err != nil {
					return 0, false, err
				}
				var at int64
				if err := json.Unmarshal(object[field], &at); err != nil {
					return 0, false, fmt.Errorf("%s.%s.%s: %w", top, sub, field, err)
				}
				return at, true, nil
			}
		case "regime":
			return objectTime(payload, "at")
		case "human":
			var command map[string]json.RawMessage
			if err := json.Unmarshal(payload, &command); err != nil {
				return 0, false, err
			}
			for _, body := range command {
				return objectTime(body, "at")
			}
		case "source":
			return objectTime(payload, "received_at")
		case "feed_gap":
			return objectTime(payload, "to")
		}
	}
	return 0, false, nil
}

func objectTime(body json.RawMessage, field string) (int64, bool, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(body, &object); err != nil {
		return 0, false, err
	}
	var at int64
	if err := json.Unmarshal(object[field], &at); err != nil {
		return 0, false, err
	}
	return at, true, nil
}

func nowMillis() int64 { return time.Now().UnixMilli() }
