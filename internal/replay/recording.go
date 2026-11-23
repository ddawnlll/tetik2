// Package replay owns deterministic recording storage, strict playback, the
// integer fill simulator and the gym.
//
// A recording directory contains hourly zstd JSONL segments named
// `events-YYYYMMDDTHH.jsonl.zst`, an advisory `manifest.json`, and an optional
// `llm_steps.jsonl` file of recorded model decisions. The layout and framing
// match the reference Rust recorder so existing recordings remain readable.
package replay

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"tetik/internal/ledger"
)

const (
	// LLMStepsFile is the recorded decision file inside a recording directory.
	LLMStepsFile = "llm_steps.jsonl"
	// ManifestFile is the advisory metadata file.
	ManifestFile  = "manifest.json"
	formatVersion = 1
	syncEvery     = 256
)

// Event is one recorded event. JSON is canonical JSON.
type Event struct {
	TSms int64
	Kind string
	JSON json.RawMessage
}

// LoadedRecording is every event loaded from a recording directory.
type LoadedRecording struct {
	Events       []Event
	SkippedBytes uint64
}

// Record stores events in an hourly-segmented zstd recording under dir. The
// segment hour comes from the wall clock.
func Record(ctx context.Context, dir string, events []Event) error {
	return RecordWithClock(ctx, dir, func() int64 { return time.Now().UnixMilli() }, events)
}

// RecordWithClock stores events, taking each segment hour from clock. The
// function keeps replay tests deterministic; Record uses the wall clock.
func RecordWithClock(ctx context.Context, dir string, clock func() int64, events []Event) error {
	if dir == "" {
		return errors.New("recording directory is empty")
	}
	if clock == nil {
		return errors.New("recording clock is nil")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	writer, err := newSegmentWriter(dir)
	if err != nil {
		return err
	}
	for _, event := range events {
		if err := ctx.Err(); err != nil {
			writer.close()
			return err
		}
		canonical, err := CanonicalJSON(event.JSON)
		if err != nil {
			writer.close()
			return fmt.Errorf("event is not valid JSON: %w", err)
		}
		key := segmentKey(clock())
		if err := writer.write(key, canonical, event.TSms, event.Kind == "feed_gap"); err != nil {
			writer.close()
			return err
		}
	}
	if err := writer.close(); err != nil {
		return err
	}
	return writeManifest(dir, clock())
}

// CanonicalJSON removes insignificant whitespace and sorts object keys.
func CanonicalJSON(input []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if decoder.More() {
		return nil, errors.New("trailing JSON value")
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	encoded := out.Bytes()
	return bytes.TrimSuffix(encoded, []byte("\n")), nil
}

type segmentWriter struct {
	dir     string
	key     string
	file    *os.File
	encoder *zstd.Encoder
	events  uint64
}

func newSegmentWriter(dir string) (*segmentWriter, error) {
	return &segmentWriter{dir: dir}, nil
}

func (w *segmentWriter) write(key string, canonical []byte, tsMS int64, forceSync bool) error {
	if w.encoder == nil || w.key != key {
		if err := w.closeSegment(); err != nil {
			return err
		}
		path := filepath.Join(w.dir, "events-"+key+".jsonl.zst")
		file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return err
		}
		encoder, err := zstd.NewWriter(file, zstd.WithEncoderLevel(zstd.SpeedFastest))
		if err != nil {
			file.Close()
			return err
		}
		w.file, w.encoder, w.key, w.events = file, encoder, key, 0
	}
	if _, err := w.encoder.Write(canonical); err != nil {
		return err
	}
	if _, err := w.encoder.Write([]byte("\n")); err != nil {
		return err
	}
	w.events++
	if forceSync || w.events%syncEvery == 0 {
		if err := w.encoder.Flush(); err != nil {
			return err
		}
		if err := w.file.Sync(); err != nil {
			return err
		}
	}
	return nil
}

func (w *segmentWriter) closeSegment() error {
	if w.encoder == nil {
		return nil
	}
	if err := w.encoder.Close(); err != nil {
		w.file.Close()
		w.encoder, w.file = nil, nil
		return err
	}
	if err := w.file.Sync(); err != nil {
		w.file.Close()
		w.encoder, w.file = nil, nil
		return err
	}
	err := w.file.Close()
	w.encoder, w.file, w.key, w.events = nil, nil, "", 0
	return err
}

func (w *segmentWriter) close() error {
	return w.closeSegment()
}

// Load reads every segment under dir in file order and line order. A truncated
// zstd tail is skipped and reported in SkippedBytes instead of failing the
// whole recording.
func Load(dir string) (LoadedRecording, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return LoadedRecording{}, err
	}
	var paths []string
	for _, entry := range entries {
		if !entry.IsDir() && isSegment(entry.Name()) {
			paths = append(paths, filepath.Join(dir, entry.Name()))
		}
	}
	sort.Strings(paths)
	loaded := LoadedRecording{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return LoadedRecording{}, err
		}
		events, skipped, err := decodeSegment(path, data)
		if err != nil {
			return LoadedRecording{}, err
		}
		loaded.Events = append(loaded.Events, events...)
		loaded.SkippedBytes += skipped
	}
	return loaded, nil
}

func isSegment(name string) bool {
	return strings.HasPrefix(name, "events-") && strings.HasSuffix(name, ".jsonl.zst")
}

func decodeSegment(path string, data []byte) ([]Event, uint64, error) {
	frames := splitFrames(data)
	var events []Event
	var skipped uint64
	for index, frame := range frames {
		decoder, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
		if err != nil {
			return nil, 0, err
		}
		decoded, decodeErr := decoder.DecodeAll(frame, nil)
		decoder.Close()
		if decodeErr != nil {
			for _, later := range frames[index:] {
				skipped += uint64(len(later))
			}
			break
		}
		text := string(decoded)
		if index == len(frames)-1 && len(frames) > 1 && !strings.HasSuffix(text, "\n") {
			// A concatenated frame that does not end on a line boundary is
			// structurally incomplete; do not parse a half line.
			text = text[:strings.LastIndex(text, "\n")+1]
		}
		for _, line := range strings.Split(text, "\n") {
			if line == "" {
				continue
			}
			if !json.Valid([]byte(line)) {
				return nil, 0, fmt.Errorf("%s: invalid event JSON", path)
			}
			canonical, err := CanonicalJSON([]byte(line))
			if err != nil {
				return nil, 0, fmt.Errorf("%s: %w", path, err)
			}
			event := Event{JSON: canonical}
			if ts, ok, err := ledger.EventTime(canonical); err == nil && ok {
				event.TSms = ts
			}
			if kind, err := ledger.EventKind(canonical); err == nil {
				event.Kind = kind
			}
			events = append(events, event)
		}
	}
	return events, skipped, nil
}

// splitFrames splits concatenated zstd frames at their magic prefix. The magic
// value is rare enough in frame bodies that this stays exact for recordings
// produced by this package and by the reference recorder.
func splitFrames(data []byte) [][]byte {
	magic := []byte{0x28, 0xb5, 0x2f, 0xfd}
	if len(data) == 0 {
		return nil
	}
	var starts []int
	for offset := 0; offset+4 <= len(data); {
		index := bytes.Index(data[offset:], magic)
		if index < 0 {
			break
		}
		starts = append(starts, offset+index)
		offset += index + 4
	}
	if len(starts) == 0 || starts[0] != 0 {
		return [][]byte{data}
	}
	var frames [][]byte
	for i, start := range starts {
		end := len(data)
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		frames = append(frames, data[start:end])
	}
	return frames
}

func segmentKey(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("20060102T15")
}

// Manifest is the advisory recording metadata.
type Manifest struct {
	Version     int               `json:"version"`
	TotalEvents uint64            `json:"total_events"`
	UpdatedAt   *int64            `json:"updated_at"`
	Segments    []ManifestSegment `json:"segments"`
}

// ManifestSegment is one segment's manifest entry.
type ManifestSegment struct {
	Path         string `json:"path"`
	Events       uint64 `json:"events"`
	Bytes        uint64 `json:"bytes"`
	FirstEventAt *int64 `json:"first_event_at"`
	LastEventAt  *int64 `json:"last_event_at"`
}

func writeManifest(dir string, updatedAt int64) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var segments []ManifestSegment
	var total uint64
	for _, entry := range entries {
		if entry.IsDir() || !isSegment(entry.Name()) {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		events, _, err := decodeSegment(path, data)
		if err != nil {
			return err
		}
		segment := ManifestSegment{Path: entry.Name(), Events: uint64(len(events)), Bytes: uint64(len(data))}
		if len(events) > 0 {
			first, last := events[0].TSms, events[len(events)-1].TSms
			segment.FirstEventAt, segment.LastEventAt = &first, &last
		}
		total += segment.Events
		segments = append(segments, segment)
	}
	sort.Slice(segments, func(i, j int) bool { return segments[i].Path < segments[j].Path })
	manifest := Manifest{Version: formatVersion, TotalEvents: total, UpdatedAt: &updatedAt, Segments: segments}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	temporary := filepath.Join(dir, ManifestFile+".tmp")
	if err := os.WriteFile(temporary, append(encoded, '\n'), 0o644); err != nil {
		return err
	}
	file, err := os.Open(temporary)
	if err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	file.Close()
	return os.Rename(temporary, filepath.Join(dir, ManifestFile))
}

// RecordedStep is one replay-resolved model decision.
type RecordedStep struct {
	At    int64         `json:"at"`
	Role  string        `json:"role"`
	Reply RecordedReply `json:"reply"`
}

// RecordedReply is the recorded part of one model reply.
type RecordedReply struct {
	Content   string             `json:"content"`
	ToolCalls []RecordedToolCall `json:"tool_calls"`
}

// RecordedToolCall is one recorded tool call.
type RecordedToolCall struct {
	ID        *string         `json:"id,omitempty"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// LoadSteps loads `llm_steps.jsonl` from a recording directory.
func LoadSteps(dir string) ([]RecordedStep, error) {
	path := filepath.Join(dir, LLMStepsFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var steps []RecordedStep
	for index, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var step RecordedStep
		if err := json.Unmarshal([]byte(line), &step); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, index+1, err)
		}
		if len(steps) > 0 && step.At < steps[len(steps)-1].At {
			return nil, fmt.Errorf("%s:%d: step time went backwards", path, index+1)
		}
		steps = append(steps, step)
	}
	return steps, nil
}

// HashTrace returns the lowercase hexadecimal SHA-256 of one trace line.
func hashLine(hasher io.Writer, label string, index int, canonical []byte) error {
	if _, err := fmt.Fprintf(hasher, "%s %d\n", label, index); err != nil {
		return err
	}
	if _, err := hasher.Write(canonical); err != nil {
		return err
	}
	_, err := hasher.Write([]byte("\n"))
	return err
}

func sha256Hex(sum []byte) string { return hex.EncodeToString(sum) }
