package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"tetik/internal/config"
	"tetik/internal/guard"
	"tetik/internal/llm"
	"tetik/internal/signals"
)

// The minute loop (ADR 0025): the model gives one decision per closed 1m candle
// and the harness turns it into an order at the price of that moment. The tool
// loop cannot do this, because a new candle makes its state version stale.

const (
	scalpPromptFile = "trader_scalp.md"
	scalpRiskPct    = int64(1_000_000) // 1% of the wallet, below the policy limit of 3%
	scalpLeverage   = uint32(5)
	scalpOrderTTL   = 3 * time.Minute
	scalpDeadline   = 55 * time.Second // the next candle needs a fresh answer
	scalpTurns      = 2                // a refused action may be corrected once
	scalpMaxTokens  = 4096
)

// scalpPlan is a valid entry decision. Distances are in ticks from the entry.
type scalpPlan struct{ stop, target int64 }

type scalpDecision struct {
	Action string `json:"action"`
	Entry  string `json:"entry"`
	Stop   int64  `json:"stop_ticks"`
	Target int64  `json:"target_ticks"`
	Reason string `json:"reason"`
}

func scalpTool() json.RawMessage {
	b, _ := json.Marshal(map[string]any{"type": "function", "function": map[string]any{
		"name": "decide", "description": "Give the one decision for this closed 1-minute candle.",
		"parameters": map[string]any{"type": "object", "additionalProperties": false, "required": []string{"action", "reason"}, "properties": map[string]any{
			"action":       map[string]any{"type": "string", "enum": []string{"open_long", "open_short", "close", "cancel", "hold"}},
			"entry":        map[string]any{"type": "string", "enum": []string{"market", "limit"}, "description": "For open actions. limit rests at the best bid or ask for three minutes and pays the lower fee."},
			"stop_ticks":   map[string]any{"type": "integer", "minimum": 1, "description": "For open actions: distance from entry to stop, in ticks."},
			"target_ticks": map[string]any{"type": "integer", "minimum": 1, "description": "For open actions: distance from entry to target, in ticks."},
			"reason":       map[string]any{"type": "string", "minLength": 1, "maxLength": 600, "description": "One or two short sentences in Turkish."},
		}}}})
	return b
}

// parseScalp accepts exactly one well-formed decision.
func parseScalp(m llm.Message) (scalpDecision, error) {
	var d scalpDecision
	if len(m.ToolCalls) != 1 || m.ToolCalls[0].ID == "" || m.ToolCalls[0].Function.Name != "decide" {
		return d, errors.New("call decide exactly once")
	}
	raw := m.ToolCalls[0].Function.Arguments
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) > 4096 || !json.Valid([]byte(raw)) || dec.Decode(&d) != nil {
		return d, errors.New("invalid decision arguments")
	}
	if strings.TrimSpace(d.Reason) == "" || len([]rune(d.Reason)) > 2000 {
		return d, errors.New("reason is required")
	}
	switch d.Action {
	case "hold", "close", "cancel":
	case "open_long", "open_short":
		if d.Entry != "market" && d.Entry != "limit" {
			return d, errors.New("entry must be market or limit")
		}
		if d.Stop <= 0 || d.Target <= 0 {
			return d, errors.New("stop_ticks and target_ticks are required")
		}
	default:
		return d, errors.New("unknown action")
	}
	return d, nil
}

func (s *shadow) scalpFees() guard.FeeSchedule {
	if s.fees == (guard.FeeSchedule{}) {
		return guard.FeeSchedule{MakerBPS: config.DefaultMakerBPS, TakerBPS: config.DefaultTakerBPS}
	}
	return s.fees
}

// scalpSize returns the feasibility of an entry at this stop distance.
func (s *shadow) scalpSize(kind string, direction, entry, distance, wallet int64) guard.FeasibilityReport {
	var atr int64
	if s.dossier != nil && s.dossier.ATR15Ticks != nil {
		atr = *s.dossier.ATR15Ticks
	}
	return guard.EvaluateFeasibility(guard.FeasibilityInput{BalanceMicroUSDT: wallet, RiskPct: scalpRiskPct, Leverage: scalpLeverage, EntryTicks: entry,
		StopTicks: entry - direction*distance, ATR15Ticks: atr, Kind: kind, Fees: s.scalpFees(), StopSlippageBPS: s.paper.StopSlippageBPS})
}

func minScalpStop(r guard.FeasibilityReport) int64 {
	return max(r.MinStopTicksForATR, r.MinStopTicksForFeeRule)
}

// priceScalp fills price, stop, target and size from the quote. The guard and
// the preflight check the result like any other order.
func (s *shadow) priceScalp(arg *paperArgs, m guard.Market, next paper) error {
	direction := int64(1)
	if arg.Side == "sell" {
		direction = -1
	}
	// Market: buy at the ask, sell at the bid. Limit: join the other side.
	arg.Price = m.Ask
	if (direction > 0) != (arg.Kind == "market") {
		arg.Price = m.Bid
	}
	if arg.Price <= arg.plan.stop || arg.Price <= arg.plan.target {
		return errors.New("price_or_stop_invalid")
	}
	r := s.scalpSize(arg.Kind, direction, arg.Price, arg.plan.stop, next.Wallet)
	if r.MinStopTicksForATR <= 0 {
		return errors.New("atr_unavailable")
	}
	if least := minScalpStop(r); arg.plan.stop < least {
		return fmt.Errorf("stop_ticks must be at least %d", least)
	}
	if arg.plan.target < arg.plan.stop {
		return errors.New("target_ticks must be at least stop_ticks")
	}
	if !r.Feasible || r.MaxLots <= 0 {
		return errors.New("stop_ticks too wide for the risk budget")
	}
	arg.Lots, arg.Leverage = r.MaxLots, scalpLeverage
	arg.Stop, arg.Target = arg.Price-direction*arg.plan.stop, arg.Price+direction*arg.plan.target
	return nil
}

// scalpAct applies one decision to the account as it is now. s.mu is held.
func (s *shadow) scalpAct(ctx context.Context, d scalpDecision) error {
	var err error
	for range 2 { // a candle may close while the quote is read
		version := s.paper.Version
		arg := paperArgs{Version: &version}
		name := ""
		switch d.Action {
		case "hold":
			return nil
		case "close":
			if s.paper.Position == nil {
				return errors.New("no open position")
			}
			name = "close"
		case "cancel":
			if s.paper.Pending == nil {
				return errors.New("no resting entry")
			}
			name, arg.ClientID = "cancel_order", s.paper.pendingID()
		default:
			name = "place_order"
			arg.Side, arg.Kind, arg.Thesis = "buy", "market", d.Reason
			if d.Action == "open_short" {
				arg.Side = "sell"
			}
			if d.Entry == "limit" {
				arg.Kind = "post_only"
			}
			arg.plan = &scalpPlan{d.Stop, d.Target}
		}
		if _, err = s.paperAction(ctx, name, arg); err == nil || err.Error() != "stale_state_version" {
			return err
		}
	}
	return err
}

func compactCandles(rows []signals.Candle, n int) [][7]any {
	out := [][7]any{}
	for _, c := range rows[max(0, len(rows)-n):] {
		taker := any(nil)
		if c.HasTakerBuy {
			taker = c.TakerBuyVolume / 100_000
		}
		out = append(out, [7]any{time.UnixMilli(c.CloseMS).UTC().Format("15:04"), c.Open, c.High, c.Low, c.Close, c.Volume / 100_000, taker})
	}
	return out
}

// scalpObservation is small on purpose: it is sent every minute. s.mu is held.
func (s *shadow) scalpObservation(ctx context.Context, wake uint64, reason string, now time.Time, rows []candle, d *signals.Dossier, q bookQuote, quoted bool) map[string]any {
	view := func(rows []candle) []signals.Candle {
		out := make([]signals.Candle, 0, len(rows))
		for _, c := range rows {
			out = append(out, signals.Candle{CloseMS: c.At, Open: c.Open, High: c.High, Low: c.Low, Close: c.Close, Volume: c.Volume, TakerBuyVolume: c.TakerBuyVolume, HasTakerBuy: c.HasTakerBuy})
		}
		return out
	}
	obs := map[string]any{"wake_id": wake, "wake_reason": reason, "symbol": guard.Symbol, "now_ms": now.UnixMilli(), "state": s.status(ctx),
		"candle_columns": []string{"close_utc", "open", "high", "low", "close", "volume_lots", "taker_buy_lots"},
		"candles_1m":     compactCandles(view(rows), 45), "candles_5m": compactCandles(view(s.dossierCache["5m"]), 36),
		"candles_15m": compactCandles(view(s.dossierCache["15m"]), 24), "candles_1h": compactCandles(view(s.dossierCache["1h"]), 24),
		"indicators_1m": observationIndicators(rows), "atr15_ticks": d.ATR15Ticks, "regime": d.Regime, "order_flow": d.Flow, "order_book": d.OrderBook,
		"settled_funding": d.Funding, "open_interest": d.Interest, "trend": d.Timeframes, "limitations": d.Missing}
	if quoted && q.Market.Last > 0 {
		obs["quote"] = q.Market
		limits := map[string]any{}
		for _, kind := range []string{"market", "post_only"} {
			// Any valid distance gives the same minimum and fee.
			r := s.scalpSize(kind, 1, q.Market.Last, max(q.Market.Last/100, 1), s.paper.Wallet)
			limits[strings.Replace(kind, "post_only", "limit", 1)] = map[string]any{"min_stop_ticks": minScalpStop(r), "round_trip_fee_ticks": (r.FeePerLotMicroUSDT + 99) / 100}
		}
		obs["entry_limits"] = limits
	}
	return obs
}

// scalpWake asks for one decision and applies it. s.mu is not held.
func (s *shadow) scalpWake(ctx context.Context, observation map[string]any, wake uint64, reason string, candleAt int64) error {
	blob, err := json.Marshal(observation)
	if err != nil {
		return err
	}
	if _, err := s.db.AppendEvent(ctx, candleAt, "shadow_observation", blob); err != nil {
		return err
	}
	// The ledger keeps the full state; the model does not need its own counters.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.modelDisabled {
		return nil
	}
	model, effort, client := s.model, normalizedEffort(s.reasoningEffort), s.client
	prompt := s.effectiveSystemPrompt(ctx)
	messages := []llm.Message{{Role: "system", Content: prompt}, {Role: "user", Content: string(blob)}}
	actions := []string{}
	note := func(text string) {
		s.decision = map[string]any{"wake_id": wake, "at_ms": s.now().UnixMilli(), "requested_model": model, "model": model, "text": text, "truncated": false, "wake_reason": reason, "actions": slices.Clone(actions)}
		s.modelFailures, s.modelRetryAt = 0, time.Time{}
	}
	deadline := time.Now().Add(scalpDeadline)
	var d scalpDecision
	for range scalpTurns {
		level, err := s.plan().Level(ctx, s.db.SQL(), s.now())
		if err != nil {
			return err
		}
		if level == llm.BudgetMin || level == llm.BudgetExhausted {
			return s.delayModel(ctx, map[string]any{"reason": "provider_quota", "limit": "own_call_limit"}, reason)
		}
		s.calls++
		s.mu.Unlock()
		limited, cancel := context.WithDeadline(ctx, deadline)
		reply, err := client.Complete(limited, llm.Request{Model: model, Messages: messages, MaxTokens: scalpMaxTokens, Tools: []json.RawMessage{scalpTool()}, ReasoningEffort: effort})
		cancel()
		s.mu.Lock()
		unusable := errors.Is(err, llm.ErrUnusableReply)
		if err != nil && !unusable {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if len(actions) > 0 { // the correction came too late; the refusal stands
				note(d.Reason)
				return nil
			}
			return s.delayModel(ctx, providerFailure(err), reason)
		}
		if reply.Model == "" {
			reply.Model = model
		}
		if disable, err := s.recordUsage(ctx, s.now(), reply, prompt); err != nil {
			return err
		} else if disable != "" {
			return s.disableModel(ctx, disable)
		}
		if unusable {
			return s.delayModel(ctx, map[string]any{"reason": "unusable_reply"}, reason)
		}
		m := reply.Choices[0].Message
		parsed, err := parseScalp(m)
		if err == nil {
			d = parsed
			if err = s.scalpAct(ctx, d); errors.Is(err, errPaperPersistence) {
				return err
			}
			if err == nil {
				if d.Action != "hold" {
					actions = append(actions, d.Action)
				}
				note(d.Reason)
				return nil
			}
		}
		name := d.Action
		if name == "" {
			name = "decide"
		}
		actions = append(actions, name+": "+err.Error())
		if d.Reason == "" {
			d.Reason = "Geçerli bir karar gelmedi."
		}
		messages = append(messages, m)
		refusal, _ := json.Marshal(map[string]string{"error": err.Error()})
		if len(m.ToolCalls) == 0 {
			messages = append(messages, llm.Message{Role: "user", Content: string(refusal)})
		}
		for _, call := range m.ToolCalls {
			messages = append(messages, llm.Message{Role: "tool", ToolCallID: call.ID, Content: string(refusal)})
		}
	}
	note(d.Reason)
	return nil
}
