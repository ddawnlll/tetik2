package replay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"tetik/internal/ledger"
)

// Mode selects how a replay is driven.
type Mode int

const (
	// Strict uses the deterministic clock and recorded decisions.
	Strict Mode = iota
	// FreshLLM would need a live model client and is refused.
	FreshLLM
)

// Report is the result of one strict replay run.
type Report struct {
	Recording       string `json:"recording"`
	Events          uint64 `json:"events"`
	Decisions       uint64 `json:"decisions"`
	NetMicroUSD     int64  `json:"net_micro_usdt"`
	FirstDivergence *int64 `json:"first_divergence_at"`
	DurationMS      uint64 `json:"duration_ms"`
	LedgerHash      string `json:"ledger_hash"`
	SkippedBytes    uint64 `json:"skipped_bytes"`
	StoppedAt       *int64 `json:"stopped_at"`
	Fills           uint64 `json:"-"`
}

// Play runs a strict replay over one recording directory.
func Play(ctx context.Context, recording string, mode Mode) (Report, error) {
	if mode == FreshLLM {
		return Report{}, errors.New("FreshLLM replay needs a live model client; only recorded strict replay is implemented")
	}
	loaded, err := Load(recording)
	if err != nil {
		return Report{}, err
	}
	steps, err := LoadSteps(recording)
	if err != nil {
		return Report{}, err
	}
	return playTrace(ctx, recording, loaded.Events, steps, loaded.SkippedBytes)
}

// PlayLedger replays the events stored in a SQLite ledger. Recorded decisions
// are not present in the ledger, so the trace has no decisions.
func PlayLedger(ctx context.Context, db *ledger.DB) (Report, error) {
	events, err := db.Events(ctx)
	if err != nil {
		return Report{}, err
	}
	converted := make([]Event, 0, len(events))
	for _, event := range events {
		converted = append(converted, Event{TSms: event.TSms, Kind: event.Kind, JSON: event.JSON})
	}
	return playTrace(ctx, db.Path(), converted, nil, 0)
}

func playTrace(ctx context.Context, recording string, events []Event, steps []RecordedStep, skipped uint64) (Report, error) {
	firstEvent := int64(0)
	hasFirst := false
	for _, event := range events {
		if ts, ok, err := ledger.EventTime(event.JSON); err == nil && ok {
			firstEvent = ts
			hasFirst = true
			break
		}
	}
	if len(steps) > 0 && hasFirst && steps[0].At < firstEvent {
		return Report{}, fmt.Errorf("recorded step at %d precedes the first event at %d", steps[0].At, firstEvent)
	}

	sim := NewFillSim(DefaultFeeSchedule(), DefaultSimConfig())
	hasher := sha256.New()
	var eventCount, decisionCount uint64
	var stoppedAt *int64
	last := firstEvent
	stepIndex := 0
	hashedFills := 0

	for index, event := range events {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		eventTime, hasTime := last, false
		if ts, ok, err := ledger.EventTime(event.JSON); err == nil && ok {
			eventTime, hasTime = ts, true
		}
		cutoff := eventTime
		if gap, ok := feedGap(event.JSON); ok {
			cutoff = gap.From
		}
		for stepIndex < len(steps) && steps[stepIndex].At < cutoff {
			if err := applyStep(sim, steps[stepIndex], stepIndex, &last, &decisionCount, &hashedFills, hasher); err != nil {
				return Report{}, err
			}
			stepIndex++
		}
		if hasTime {
			if eventTime < last {
				return Report{}, fmt.Errorf("recording time went backwards at event %d: %d < %d", index, eventTime, last)
			}
			last = eventTime
		}
		canonical, err := CanonicalJSON(event.JSON)
		if err != nil {
			return Report{}, fmt.Errorf("event %d is not canonical JSON: %w", index, err)
		}
		if err := hashLine(hasher, "event", index, canonical); err != nil {
			return Report{}, err
		}
		eventCount++
		if kline, ok, err := closedKline(event.JSON); err != nil {
			return Report{}, fmt.Errorf("event %d: %w", index, err)
		} else if ok {
			produced := sim.Step(kline)
			if err := hashNewFills(hasher, produced, &hashedFills); err != nil {
				return Report{}, err
			}
		}
		if gap, ok := feedGap(event.JSON); ok {
			stopped := gap.From
			stoppedAt = &stopped
			if _, err := hasher.Write([]byte("feed_gap_stop\n")); err != nil {
				return Report{}, err
			}
			break
		}
		for stepIndex < len(steps) && steps[stepIndex].At == eventTime {
			if err := applyStep(sim, steps[stepIndex], stepIndex, &last, &decisionCount, &hashedFills, hasher); err != nil {
				return Report{}, err
			}
			stepIndex++
		}
	}
	if stoppedAt == nil {
		for stepIndex < len(steps) {
			if err := applyStep(sim, steps[stepIndex], stepIndex, &last, &decisionCount, &hashedFills, hasher); err != nil {
				return Report{}, err
			}
			stepIndex++
		}
	}

	duration := uint64(0)
	if eventCount > 0 || decisionCount > 0 {
		if last > firstEvent {
			duration = uint64(last - firstEvent)
		}
	}
	return Report{
		Recording:    recording,
		Events:       eventCount,
		Decisions:    decisionCount,
		NetMicroUSD:  sim.NetMicroUSD(),
		DurationMS:   duration,
		LedgerHash:   sha256Hex(hasher.Sum(nil)),
		SkippedBytes: skipped,
		StoppedAt:    stoppedAt,
		Fills:        uint64(hashedFills),
	}, nil
}

func applyStep(sim *FillSim, step RecordedStep, stepIndex int, last *int64, decisions *uint64, hashedFills *int, hasher interface {
	Write([]byte) (int, error)
}) error {
	if step.At < *last {
		return fmt.Errorf("step %d moves the clock backwards: %d < %d", stepIndex, step.At, *last)
	}
	*last = step.At
	raw, err := json.Marshal(step)
	if err != nil {
		return err
	}
	canonical, err := CanonicalJSON(raw)
	if err != nil {
		return fmt.Errorf("step %d is not canonical JSON: %w", stepIndex, err)
	}
	if err := hashLine(hasher, "step", stepIndex, canonical); err != nil {
		return err
	}
	for callIndex, call := range step.Reply.ToolCalls {
		produced, err := applyToolCall(sim, call, stepIndex, callIndex, step.At)
		if err != nil {
			return err
		}
		if err := hashNewFills(hasher, produced, hashedFills); err != nil {
			return err
		}
	}
	*decisions = *decisions + 1
	return nil
}

func hashNewFills(hasher interface {
	Write([]byte) (int, error)
}, fills []Fill, hashed *int) error {
	for _, fill := range fills {
		raw, err := json.Marshal(fill)
		if err != nil {
			return err
		}
		canonical, err := CanonicalJSON(raw)
		if err != nil {
			return err
		}
		if err := hashLine(hasher, "fill", *hashed, canonical); err != nil {
			return err
		}
		*hashed = *hashed + 1
	}
	return nil
}

func applyToolCall(sim *FillSim, call RecordedToolCall, stepIndex, callIndex int, at int64) ([]Fill, error) {
	switch call.Name {
	case "place_order":
		fill, err := placeOrder(sim, call, stepIndex, callIndex, at)
		if err != nil {
			return nil, err
		}
		if fill == nil {
			return nil, nil
		}
		return []Fill{*fill}, nil
	case "amend_order":
		old, err := clientIDArg(call, stepIndex, callIndex)
		if err != nil {
			return nil, err
		}
		fill, err := placeOrder(sim, call, stepIndex, callIndex, at)
		if err != nil {
			return nil, err
		}
		if err := sim.Cancel(old); err != nil {
			return nil, toolError(stepIndex, callIndex, "amend_order cancel rejected: "+err.Error())
		}
		if fill == nil {
			return nil, nil
		}
		return []Fill{*fill}, nil
	case "set_stop":
		return placeProtective(sim, call, stepIndex, callIndex, true)
	case "set_target":
		return placeProtective(sim, call, stepIndex, callIndex, false)
	case "reduce":
		return reducePosition(sim, call, stepIndex, callIndex, at)
	case "close":
		return closePosition(sim, call, stepIndex, callIndex, at)
	case "cancel", "cancel_order":
		id, err := clientIDArg(call, stepIndex, callIndex)
		if err != nil {
			return nil, err
		}
		if err := sim.Cancel(id); err != nil {
			return nil, toolError(stepIndex, callIndex, "cancel_order rejected: "+err.Error())
		}
	}
	return nil, nil
}

func placeOrder(sim *FillSim, call RecordedToolCall, stepIndex, callIndex int, at int64) (*Fill, error) {
	side, err := sideArg(call, stepIndex, callIndex)
	if err != nil {
		return nil, err
	}
	qty, err := qtyArg(call, stepIndex, callIndex)
	if err != nil {
		return nil, err
	}
	arguments, err := argumentsMap(call)
	if err != nil {
		return nil, toolError(stepIndex, callIndex, "arguments invalid")
	}
	reduceOnly, _ := arguments["reduce_only"].(bool)
	var price *int64
	if raw, ok := arguments["price"]; ok {
		number, ok := raw.(json.Number)
		if !ok {
			return nil, toolError(stepIndex, callIndex, "price_must_be_integer_ticks")
		}
		ticks, err := strconv.ParseInt(number.String(), 10, 64)
		if err != nil || ticks <= 0 {
			return nil, toolError(stepIndex, callIndex, "price_must_be_integer_ticks")
		}
		price = &ticks
	}
	if kind, _ := arguments["type"].(string); kind != "" {
		switch kind {
		case "market":
			if price != nil {
				return nil, toolError(stepIndex, callIndex, "market_order_must_not_carry_a_price")
			}
		case "limit", "post_only":
			if price == nil {
				return nil, toolError(stepIndex, callIndex, "limit_order_needs_an_integer_price")
			}
			if kind == "post_only" {
				if mark, ok := sim.Mark(); !ok || mark <= 0 {
					return nil, toolError(stepIndex, callIndex, "post_only_mark_unavailable")
				}
				if sim.crosses(side, *price) {
					return nil, toolError(stepIndex, callIndex, "post_only_rejected (-2010)")
				}
			}
		default:
			return nil, toolError(stepIndex, callIndex, "order_type_invalid")
		}
	}
	if !reduceOnly {
		if _, ok := arguments["leverage"]; !ok {
			return nil, toolError(stepIndex, callIndex, "leverage_required")
		}
	}
	order := OrderRequest{
		ClientID:   fmt.Sprintf("ent-%d-%d", stepIndex, callIndex),
		Side:       side,
		Qty:        qty,
		Price:      price,
		ReduceOnly: reduceOnly,
	}
	if reduceOnly {
		if sim.Position() == nil {
			return nil, toolError(stepIndex, callIndex, "reduce_only without a position")
		}
		if qty > sim.Position().Qty {
			return nil, toolError(stepIndex, callIndex, "reduce_only qty exceeds position")
		}
	}
	fill, err := sim.Place(order, at)
	if err != nil {
		return nil, toolError(stepIndex, callIndex, "place_order rejected: "+err.Error())
	}
	return fill, nil
}

func placeProtective(sim *FillSim, call RecordedToolCall, stepIndex, callIndex int, isStop bool) ([]Fill, error) {
	position := sim.Position()
	if position == nil {
		return nil, toolError(stepIndex, callIndex, "position_required")
	}
	arguments, err := argumentsMap(call)
	if err != nil {
		return nil, toolError(stepIndex, callIndex, "arguments invalid")
	}
	raw, ok := arguments["price"].(json.Number)
	if !ok {
		return nil, toolError(stepIndex, callIndex, "price_invalid")
	}
	trigger, err := strconv.ParseInt(raw.String(), 10, 64)
	if err != nil || trigger <= 0 {
		return nil, toolError(stepIndex, callIndex, "price_invalid")
	}
	prefix := "tp"
	if isStop {
		prefix = "sl"
	}
	algo := AlgoOrderRequest{
		ClientID: fmt.Sprintf("%s-%d-%d", prefix, stepIndex, callIndex),
		Trigger:  trigger,
		Side:     position.Side.Opposite(),
		Qty:      position.Qty,
		IsStop:   isStop,
	}
	if err := sim.PlaceAlgo(algo); err != nil {
		return nil, toolError(stepIndex, callIndex, "protective order rejected: "+err.Error())
	}
	return nil, nil
}

func reducePosition(sim *FillSim, call RecordedToolCall, stepIndex, callIndex int, at int64) ([]Fill, error) {
	position := sim.Position()
	if position == nil {
		return nil, toolError(stepIndex, callIndex, "position_required")
	}
	qty, err := qtyArg(call, stepIndex, callIndex)
	if err != nil {
		return nil, err
	}
	if qty > position.Qty {
		return nil, toolError(stepIndex, callIndex, "qty_exceeds_position")
	}
	fill, err := sim.Place(OrderRequest{
		ClientID:   fmt.Sprintf("ent-%d-%d", stepIndex, callIndex),
		Side:       position.Side.Opposite(),
		Qty:        qty,
		ReduceOnly: true,
	}, at)
	if err != nil {
		return nil, toolError(stepIndex, callIndex, "reduce rejected: "+err.Error())
	}
	if fill == nil {
		return nil, nil
	}
	return []Fill{*fill}, nil
}

func closePosition(sim *FillSim, call RecordedToolCall, stepIndex, callIndex int, at int64) ([]Fill, error) {
	position := sim.Position()
	if position == nil {
		return nil, toolError(stepIndex, callIndex, "position_required")
	}
	fill, err := sim.Place(OrderRequest{
		ClientID:   fmt.Sprintf("ent-%d-%d", stepIndex, callIndex),
		Side:       position.Side.Opposite(),
		Qty:        position.Qty,
		ReduceOnly: true,
	}, at)
	if err != nil {
		return nil, toolError(stepIndex, callIndex, "close rejected: "+err.Error())
	}
	if fill == nil {
		return nil, nil
	}
	return []Fill{*fill}, nil
}

func argumentsMap(call RecordedToolCall) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(call.Arguments))
	decoder.UseNumber()
	var arguments map[string]any
	if err := decoder.Decode(&arguments); err != nil {
		return nil, err
	}
	return arguments, nil
}

func sideArg(call RecordedToolCall, stepIndex, callIndex int) (Side, error) {
	arguments, err := argumentsMap(call)
	if err != nil {
		return "", toolError(stepIndex, callIndex, "arguments invalid")
	}
	text, _ := arguments["side"].(string)
	switch text {
	case "buy", "long", "Buy", "Long", "BUY", "LONG":
		return Long, nil
	case "sell", "short", "Sell", "Short", "SELL", "SHORT":
		return Short, nil
	default:
		return "", toolError(stepIndex, callIndex, "side_invalid")
	}
}

func qtyArg(call RecordedToolCall, stepIndex, callIndex int) (int64, error) {
	arguments, err := argumentsMap(call)
	if err != nil {
		return 0, toolError(stepIndex, callIndex, "arguments invalid")
	}
	raw, ok := arguments["qty_lots"].(json.Number)
	if !ok {
		return 0, toolError(stepIndex, callIndex, "qty_invalid")
	}
	qty, err := strconv.ParseInt(raw.String(), 10, 64)
	if err != nil || qty <= 0 {
		return 0, toolError(stepIndex, callIndex, "qty_invalid")
	}
	return qty, nil
}

func clientIDArg(call RecordedToolCall, stepIndex, callIndex int) (string, error) {
	arguments, err := argumentsMap(call)
	if err != nil {
		return "", toolError(stepIndex, callIndex, "arguments invalid")
	}
	id, ok := arguments["client_id"].(string)
	if !ok || id == "" {
		return "", toolError(stepIndex, callIndex, "client_id_invalid")
	}
	return id, nil
}

func toolError(stepIndex, callIndex int, detail string) error {
	return fmt.Errorf("step %d call %d: %s", stepIndex, callIndex, detail)
}

func closedKline(eventJSON []byte) (SimCandle, bool, error) {
	var wrapper map[string]json.RawMessage
	if err := json.Unmarshal(eventJSON, &wrapper); err != nil {
		return SimCandle{}, false, err
	}
	market, ok := wrapper["market"]
	if !ok {
		return SimCandle{}, false, nil
	}
	var inner map[string]json.RawMessage
	if err := json.Unmarshal(market, &inner); err != nil {
		return SimCandle{}, false, err
	}
	body, ok := inner["kline"]
	if !ok {
		return SimCandle{}, false, nil
	}
	var kline struct {
		Open      string `json:"open"`
		High      string `json:"high"`
		Low       string `json:"low"`
		Close     string `json:"close"`
		CloseTime int64  `json:"close_time"`
		Closed    bool   `json:"closed"`
	}
	if err := json.Unmarshal(body, &kline); err != nil {
		return SimCandle{}, false, err
	}
	if !kline.Closed {
		return SimCandle{}, false, nil
	}
	open, err := parsePriceString(kline.Open)
	if err != nil {
		return SimCandle{}, false, err
	}
	high, err := parsePriceString(kline.High)
	if err != nil {
		return SimCandle{}, false, err
	}
	low, err := parsePriceString(kline.Low)
	if err != nil {
		return SimCandle{}, false, err
	}
	closePrice, err := parsePriceString(kline.Close)
	if err != nil {
		return SimCandle{}, false, err
	}
	return SimCandle{Open: open, High: high, Low: low, Close: closePrice, At: kline.CloseTime}, true, nil
}

type gap struct {
	From int64
}

func feedGap(eventJSON []byte) (gap, bool) {
	var wrapper map[string]json.RawMessage
	if err := json.Unmarshal(eventJSON, &wrapper); err != nil {
		return gap{}, false
	}
	body, ok := wrapper["feed_gap"]
	if !ok {
		return gap{}, false
	}
	var parsed struct {
		From int64 `json:"from"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return gap{}, false
	}
	return gap{From: parsed.From}, true
}

func parsePriceString(text string) (int64, error) {
	negative := false
	if len(text) > 0 && text[0] == '-' {
		negative = true
		text = text[1:]
	}
	whole := text
	fraction := ""
	for index, char := range text {
		if char == '.' {
			whole, fraction = text[:index], text[index+1:]
			break
		}
	}
	if whole == "" || len(fraction) > 1 {
		if len(fraction) > 1 {
			trimmed := fraction[1:]
			for _, char := range trimmed {
				if char != '0' {
					return 0, fmt.Errorf("inexact price %q", text)
				}
			}
			fraction = fraction[:1]
		}
	}
	for len(fraction) < 1 {
		fraction += "0"
	}
	value, err := strconv.ParseInt(whole+fraction, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("price %q: %w", text, err)
	}
	if negative {
		value = -value
	}
	return value, nil
}
