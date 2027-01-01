package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"tetik/internal/config"
	"tetik/internal/guard"
	"tetik/internal/ledger"
	"tetik/internal/llm"
	"tetik/internal/signals"
)

type shadow struct {
	mu                                   sync.Mutex
	db                                   *ledger.DB
	paper                                *paper
	gate                                 *guard.Gate
	started                              time.Time
	brakeBaseline                        int64
	brakeReady                           bool
	now                                  func() time.Time
	client                               *llm.Client
	model, role, reasoningEffort         string
	choice                               *modelSwitch // nil: the model is fixed
	maxTokens                            int
	candidateMode                        bool
	scalp                                bool // one decision on every 1m close
	responseFormat                       json.RawMessage
	trader, root, checkpoint, statusPath string
	feed                                 publicFeed
	wakes, calls, failures, klines, gaps uint64
	decision                             map[string]any
	thread                               []llm.Message
	halted                               bool
	paperActions                         bool
	preflight                            *paperPreflight
	fees                                 guard.FeeSchedule
	prices                               llm.Prices
	budget                               llm.Budget // the zero value means the default plan
	pendingTTL                           time.Duration
	dossierCache                         map[string][]candle
	dossier                              *signals.Dossier
	dossierVersion                       uint64
	modelDisabled                        bool
	modelError                           map[string]any // why the last model call failed
	resilience                           config.Resilience
	wakeOn                               []string                             // candle closes that wake the model
	due                                  string                               // wake reason not yet delivered
	seen                                 paper                                // state at the last wake decision
	delivered                            string                               // reason of the last wake
	frameRetries                         int                                  // delays of the waiting wake
	wait                                 func(context.Context, time.Duration) // nil: real time
	feedFailures, modelFailures          int                                  // consecutive
	feedRetryAt, modelRetryAt            time.Time                            // zero: no backoff
	asyncWake                            bool                                 // run LLM wakes off the 5s candle protection loop
	wakeInFlight                         bool
	wakeErr                              error
	wakeWG                               sync.WaitGroup
}

func (s *shadow) status(ctx context.Context) map[string]any {
	b, err := s.paper.Balance(ctx)
	var eq any
	if err == nil {
		if equity, e := sum(b.Wallet, b.Unrealized); e == nil {
			eq = equity
		}
	}
	var p any
	if x := s.paper.Position; x != nil {
		side := "long"
		if x.Lots < 0 {
			side = "short"
		}
		p = map[string]any{"side": side, "qty_lots": max(x.Lots, -x.Lots), "entry_ticks": x.Entry, "mark_ticks": s.paper.Mark, "stop_ticks": x.Stop, "target_ticks": x.Target, "leverage": x.Leverage, "unrealized_micro_usdt": b.Unrealized}
	}
	var retryAt any
	if !s.modelRetryAt.IsZero() {
		retryAt = s.modelRetryAt.UnixMilli()
	}
	var modelError any
	if s.modelFailures > 0 && s.modelError != nil {
		modelError = s.modelError
	}
	now := s.now()
	return map[string]any{"mode": "shadow", "symbol": "BTCUSDT", "started_ms": s.started.UnixMilli(), "updated_ms": now.UnixMilli(), "state_version": s.paper.Version, "model": s.model, "effort": s.reasoningEffort, "scalp": s.scalp, "pending": s.paper.Pending, "pending_client_id": s.paper.pendingID(),
		"feed":     map[string]any{"last_kline_ms": s.paper.LastCandle, "stale": s.paper.LastCandle == 0 || now.UnixMilli()-s.paper.LastCandle > 120_000, "gaps": s.gaps},
		"account":  map[string]any{"wallet_micro_usdt": s.paper.Wallet, "equity_micro_usdt": eq, "realized_pnl_micro_usdt": s.paper.Realized, "fees_paid_micro_usdt": s.paper.Fees, "funding_micro_usdt": s.paper.Funding},
		"position": p, "last_decision": s.decision,
		"guard":    map[string]any{"halted": s.halted, "entries_enabled": s.paperActions && !s.halted, "denials": nil, "last_denial": nil},
		"counters": map[string]any{"wakes": s.wakes, "tool_calls": 0, "llm_calls": s.calls, "llm_errors": s.failures, "model_disabled": s.modelDisabled, "feed_failures": s.feedFailures, "model_failures": s.modelFailures, "model_retry_at_ms": retryAt, "model_error": modelError, "entry_attempts": 0, "entries_denied": nil},
	}
}

func (s *shadow) persist(ctx context.Context) error {
	if err := atomicJSON(s.checkpoint, s.paper); err != nil {
		s.halted = true
		s.gate.Halt()
		return err
	}
	if err := s.flushPaperReview(ctx); err != nil {
		return err
	}
	if err := atomicJSON(s.statusPath, s.status(ctx)); err != nil {
		s.halted = true
		s.gate.Halt()
		return err
	}
	return nil
}

// wakeReason returns why the model should be called after this poll, or "".
func (s *shadow) wakeReason(before, after paper, latest candle) string {
	switch {
	case s.wakes == 0:
		return "startup"
	case after.Fills > before.Fills && after.Position == nil:
		return "closed"
	case after.Fills > before.Fills:
		return "filled"
	// Never twice in a row: when model calls are slow, every new entry is
	// cancelled by the backfill rule, and each cancel would cause another call.
	case before.Pending != nil && after.Pending == nil && s.delivered != "order_cancelled":
		return "order_cancelled"
	}
	// The longest close since the last decision, however many were missed.
	for _, frame := range [...]struct {
		name string
		ms   int64
	}{{"4h", 14_400_000}, {"1h", 3_600_000}, {"15m", 900_000}, {"5m", 300_000}, {"1m", 60_000}} {
		if slices.Contains(s.wakeOn, frame.name) && (latest.At+1)/frame.ms > (before.LastCandle+1)/frame.ms {
			return "close_" + frame.name
		}
	}
	return ""
}

// wakeRank orders reasons, so a waiting trade event is not replaced by a close.
func wakeRank(reason string) int {
	switch {
	case reason == "":
		return 0
	case reason == "close_4h":
		return 2
	case strings.HasPrefix(reason, "close_"):
		return 1
	}
	return 3
}

// maxFrameRetries bounds the minutes a wake waits for missing candles.
const (
	maxFrameRetries    = 3
	fundingIntervalMS  = int64(8 * time.Hour / time.Millisecond)
	fundingFetchWindow = int64(48 * time.Hour / time.Millisecond)
)

func candidateAllowedFields(d signals.Dossier, obs map[string]any) (map[string]bool, []string) {
	allowed := map[string]bool{
		"candles_1m":    true,
		"indicators_1m": true,
	}
	for id := range d.Levels {
		allowed[id] = true
	}
	if len(d.Timeframes) > 0 {
		allowed["timeframes"] = true
	}
	if d.ATR15Ticks != nil {
		allowed["atr15_ticks"] = true
	}
	if d.Regime != nil {
		allowed["regime"] = true
	}
	if d.Structure != nil {
		allowed["structure"] = true
	}
	if d.Structure1H != nil {
		allowed["market_structure_1h"] = true
	}
	if d.Structure4H != nil {
		allowed["market_structure_4h"] = true
	}
	if d.Profile != nil {
		allowed["volume_profile"] = true
	}
	if d.Flow != nil {
		allowed["order_flow"] = true
	}
	if d.OrderBook != nil {
		allowed["order_book"] = true
		allowed["spread_bps"] = true
		if d.OrderBook.HasDepth {
			allowed["book_imbalance_ppm"] = true
		}
	}
	if d.Funding != nil {
		allowed["settled_funding"] = true
	}
	if d.Interest != nil {
		allowed["open_interest"] = true
	}
	if _, ok := obs["quote"]; ok {
		allowed["quote"] = true
	}
	list := make([]string, 0, len(allowed))
	for k := range allowed {
		list = append(list, k)
	}
	slices.Sort(list)
	return allowed, list
}

func normalizedEffort(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "low", "medium", "high", "max":
		return strings.ToLower(strings.TrimSpace(effort))
	default:
		return ""
	}
}

func isMutatingPaperTool(name string) bool {
	switch name {
	case "place_order", "reduce", "close", "cancel_order", "set_stop", "set_target":
		return true
	default:
		return false
	}
}

func (s *shadow) effectiveSystemPrompt(ctx context.Context) string {
	prompt := s.trader
	if s.paperActions || s.candidateMode {
		if recall := s.recallBlock(ctx); recall != "" {
			prompt += "\n\n" + recall
		}
	}
	return prompt
}

// wake calls the model with the current observation. It leaves s.due set when
// the model did not get to decide. When asyncWake is enabled, s.mu is held
// around state reads/writes and released during network I/O so 1m candle
// protection and daily breaker polling are never delayed by a slow LLM reply.
func (s *shadow) wake(ctx context.Context, rows []candle) error {
	lock := func() {
		if s.asyncWake {
			s.mu.Lock()
		}
	}
	unlock := func() {
		if s.asyncWake {
			s.mu.Unlock()
		}
	}

	dossier, complete := s.marketDossier(ctx, rows)
	var bq bookQuote
	var haveQuote bool
	if s.paperActions || s.candidateMode {
		if q, err := s.feed.bookQuote(ctx); err == nil {
			bq = q
			haveQuote = true
			dossier.AddOrderBook(q.Book)
		}
	}
	lock()
	if !complete && s.frameRetries < maxFrameRetries {
		s.frameRetries++ // the next call may be an hour away, so try again first
		unlock()
		return nil
	}
	reason := s.due
	s.due, s.delivered, s.frameRetries = "", reason, 0
	s.wakes++
	wakeID := s.wakes
	now := s.now()
	latest := rows[len(rows)-1]
	dossier.SetProvenance(now.UnixMilli(), "binance_futures_public")
	if s.paperActions && dossier.Funding != nil && s.paper.Position != nil && dossier.Funding.At > s.paper.LastFundingMS {
		next := *s.paper
		if err := next.applyFunding(dossier.Funding.At, dossier.Funding.RateE8); err == nil && next.LastFundingMS != s.paper.LastFundingMS {
			next.Version++
			if err := s.commitPaper(next); err != nil {
				unlock()
				return err
			}
		}
	}
	s.preflight = &paperPreflight{}
	s.dossier, s.dossierVersion = &dossier, s.paper.Version
	if s.scalp {
		decision := s.scalpObservation(ctx, wakeID, reason, now, rows, &dossier, bq, haveQuote)
		unlock()
		return s.scalpWake(ctx, decision, wakeID, reason, latest.At)
	}
	observation := map[string]any{"wake_id": wakeID, "wake_reason": reason, "observe_only": !s.paperActions, "symbol": "BTCUSDT", "now_ms": now.UnixMilli(), "state": s.status(ctx), "candles_1m": rows, "indicators_1m": observationIndicators(rows), "dossier": dossier}
	if haveQuote {
		observation["quote"] = bq.Market
	}
	if (s.paperActions || s.candidateMode) && haveQuote && dossier.ATR15Ticks != nil && *dossier.ATR15Ticks > 0 {
		ref := bq.Market.Last
		minDist := (*dossier.ATR15Ticks*6 + 4) / 5
		if minDist > 0 && ref > minDist {
			fees := s.fees
			if fees == (guard.FeeSchedule{}) {
				fees = guard.FeeSchedule{MakerBPS: config.DefaultMakerBPS, TakerBPS: config.DefaultTakerBPS}
			}
			frep := guard.EvaluateFeasibility(guard.FeasibilityInput{
				BalanceMicroUSDT: s.paper.Wallet,
				RiskPct:          guard.DefaultPolicy().RiskPct,
				Leverage:         guard.MaxLeverage,
				EntryTicks:       ref,
				StopTicks:        ref - minDist,
				ATR15Ticks:       *dossier.ATR15Ticks,
				Kind:             "post_only",
				Fees:             fees,
				StopSlippageBPS:  s.paper.StopSlippageBPS,
			})
			observation["feasibility_min_stop"] = frep
		}
	}
	candidateID := fmt.Sprintf("BTCUSDT-%d-%d", wakeID, latest.At)
	var allowedFields map[string]bool
	if s.candidateMode {
		var fieldList []string
		allowedFields, fieldList = candidateAllowedFields(dossier, observation)
		if _, ok := observation["feasibility_min_stop"]; ok {
			allowedFields["feasibility_min_stop"] = true
			fieldList = append(fieldList, "feasibility_min_stop")
			slices.Sort(fieldList)
		}
		observation["candidate_id"] = candidateID
		observation["suggested_expiry_ms"] = now.Add(time.Hour).UnixMilli()
		observation["allowed_evidence_field_ids"] = fieldList
	}
	paperActions := s.paperActions
	candidateMode := s.candidateMode
	responseFormat := s.responseFormat
	unlock()

	blob, err := json.Marshal(observation)
	if err != nil {
		return err
	}
	if _, err = s.db.AppendEvent(ctx, latest.At, "shadow_observation", blob); err != nil {
		return err
	}

	lock()
	if s.modelDisabled {
		unlock()
		return nil
	}
	level, err := s.plan().Level(ctx, s.db.SQL(), now)
	if err != nil {
		unlock()
		return err
	}
	if level == llm.BudgetMin || level == llm.BudgetExhausted || level == llm.BudgetSlow && wakeRank(reason) == 1 {
		unlock()
		return nil
	}
	// Refresh recalled lessons on EVERY wake so revoked lessons are immediately
	// removed from an open session's context.
	sysPrompt := s.effectiveSystemPrompt(ctx)
	if len(s.thread) == 0 {
		s.thread = []llm.Message{{Role: "system", Content: sysPrompt}}
	} else {
		s.thread[0].Content = sysPrompt
	}
	// Keep observations bounded until reference-compatible compaction is available.
	if len(s.thread) > 61 {
		s.thread = append(s.thread[:1], s.thread[len(s.thread)-40:]...)
	}
	requestMessages := append(slices.Clone(s.thread), llm.Message{Role: "user", Content: string(blob)})
	var tools []json.RawMessage
	if s.paperActions && !candidateMode {
		tools = paperTools()
	}
	modelName := s.model
	effort := normalizedEffort(s.reasoningEffort)
	unlock()

	mutatedThisWake := false
	var actions []string // tools used in this wake, with the refusal code if any
	maxTurns := 8
	if candidateMode {
		maxTurns = 1
	}
	maxTokens := s.maxTokens
	if maxTokens <= 0 {
		if effort == "max" {
			maxTokens = 16384
		} else {
			maxTokens = 12288
		}
	}
	for turn := 0; turn < maxTurns; turn++ {
		if turn > 0 {
			level, err := s.plan().Level(ctx, s.db.SQL(), s.now())
			if err != nil {
				return err
			}
			if level == llm.BudgetMin || level == llm.BudgetExhausted {
				return nil
			}
		}
		lock()
		s.calls++
		unlock()

		req := llm.Request{
			Model:           modelName,
			Messages:        requestMessages,
			MaxTokens:       maxTokens,
			Tools:           tools,
			ReasoningEffort: effort,
		}
		if candidateMode && len(responseFormat) > 0 {
			req.ResponseFormat = responseFormat
		}
		reply, err := s.client.Complete(ctx, req)
		unusable := errors.Is(err, llm.ErrUnusableReply)
		if err != nil && !unusable {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			lock()
			err := s.delayModel(ctx, providerFailure(err), reason)
			unlock()
			return err
		}
		if reply.Model == "" {
			reply.Model = modelName
		} else if reply.Model != modelName {
			drift, _ := json.Marshal(map[string]any{"wake_id": wakeID, "requested_model": modelName, "returned_model": reply.Model})
			_, _ = s.db.AppendEvent(ctx, s.now().UnixMilli(), "shadow_model_drift", drift)
		}
		// A billed reply is measured even when it cannot be used. Hash the actual
		// system prompt (including recalled lessons), not just the static base file.
		if disableReason, err := s.recordUsage(ctx, now, reply, sysPrompt); err != nil {
			return err
		} else if disableReason != "" {
			lock()
			err := s.disableModel(ctx, disableReason)
			unlock()
			return err
		}
		if unusable {
			lock()
			err := s.delayModel(ctx, map[string]any{"reason": "unusable_reply"}, reason)
			unlock()
			return err
		}
		choice := reply.Choices[0]
		m := choice.Message
		if candidateMode {
			if len(m.ToolCalls) != 0 {
				lock()
				err := s.disableModel(ctx, "unexpected_tool_in_candidate_mode")
				unlock()
				return err
			}
			if choice.FinishReason == "length" {
				rej, _ := json.Marshal(map[string]any{"wake_id": wakeID, "candidate_id": candidateID, "reason": "truncated_reply"})
				_, _ = s.db.AppendEvent(ctx, s.now().UnixMilli(), "shadow_candidate_rejected", rej)
				lock()
				s.decision = map[string]any{"wake_id": wakeID, "at_ms": s.now().UnixMilli(), "candidate_id": candidateID, "requested_model": modelName, "model": reply.Model, "valid": false, "error": "truncated_reply"}
				err := s.delayModel(ctx, map[string]any{"reason": "truncated_reply"}, reason)
				unlock()
				return err
			}
			parsed, valErr := ValidateCandidateDecision([]byte(m.Content), candidateID, allowedFields, s.now().UnixMilli())
			if valErr != nil {
				rej, _ := json.Marshal(map[string]any{"wake_id": wakeID, "candidate_id": candidateID, "reason": valErr.Error()})
				_, _ = s.db.AppendEvent(ctx, s.now().UnixMilli(), "shadow_candidate_rejected", rej)
				lock()
				s.decision = map[string]any{"wake_id": wakeID, "at_ms": s.now().UnixMilli(), "candidate_id": candidateID, "requested_model": modelName, "model": reply.Model, "valid": false, "error": valErr.Error()}
				err := s.delayModel(ctx, map[string]any{"reason": "invalid_candidate_decision"}, reason)
				unlock()
				return err
			}
			ev, _ := json.Marshal(map[string]any{"wake_id": wakeID, "candidate_id": candidateID, "model": reply.Model, "decision": parsed})
			if _, err := s.db.AppendEvent(ctx, s.now().UnixMilli(), "shadow_candidate_decision", ev); err != nil {
				return err
			}
			lock()
			s.decision = map[string]any{"wake_id": wakeID, "at_ms": s.now().UnixMilli(), "candidate_id": candidateID, "requested_model": modelName, "model": reply.Model, "valid": true, "decision": parsed}
			s.thread = append(s.thread, llm.Message{Role: "user", Content: string(blob)}, m)
			s.modelFailures, s.modelRetryAt = 0, time.Time{}
			unlock()
			return nil
		}
		if len(m.ToolCalls) != 0 {
			if !paperActions {
				lock()
				err := s.disableModel(ctx, "unexpected_tool_batch")
				unlock()
				return err
			}
			if len(m.ToolCalls) > 1 {
				requestMessages = append(requestMessages, m)
				for _, call := range m.ToolCalls {
					requestMessages = append(requestMessages, llm.Message{Role: "tool", ToolCallID: call.ID, Content: `{"error":"one tool call per turn"}`})
				}
				continue
			}
			call := m.ToolCalls[0]
			if call.ID == "" {
				return errors.New("paper tool call id missing")
			}
			var result any
			var toolErr error
			if isMutatingPaperTool(call.Function.Name) && mutatedThisWake {
				toolErr = errors.New("one mutating action per wake")
			} else {
				lock()
				result, toolErr = s.paperTool(ctx, call)
				unlock()
				if toolErr == nil && isMutatingPaperTool(call.Function.Name) {
					mutatedThisWake = true
				}
			}
			if toolErr != nil {
				if errors.Is(toolErr, errPaperPersistence) {
					return toolErr
				}
				result = map[string]string{"error": toolErr.Error()}
				actions = append(actions, call.Function.Name+": "+toolErr.Error())
			} else {
				actions = append(actions, call.Function.Name)
			}
			encoded, err := json.Marshal(result)
			if err != nil {
				return err
			}
			requestMessages = append(requestMessages, m, llm.Message{Role: "tool", ToolCallID: call.ID, Content: string(encoded)})
			continue
		}
		text := []rune(m.Content)
		truncated := len(text) > 4000
		if truncated {
			text = text[:4000]
		}
		lock()
		s.decision = map[string]any{"wake_id": wakeID, "at_ms": s.now().UnixMilli(), "requested_model": modelName, "model": reply.Model, "text": string(text), "truncated": truncated, "wake_reason": reason, "actions": actions}
		// Save only complete user/assistant pairs between wakes. Provider tool IDs
		// are local to one invocation and cannot be replayed after restart.
		s.thread = append(s.thread, llm.Message{Role: "user", Content: string(blob)}, m)
		s.modelFailures, s.modelRetryAt = 0, time.Time{}
		unlock()
		return nil
	}
	lock()
	s.modelFailures, s.modelRetryAt = 0, time.Time{}
	unlock()
	return nil
}

func usdToMicro(v float64) int64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	scaled := v * 1_000_000
	if scaled >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(math.Round(scaled))
}

func (s *shadow) plan() llm.Budget {
	if s.budget.Provider == "" {
		return llm.DefaultBudget()
	}
	return s.budget
}

// recordUsage stores the cost of one billed reply. When the gateway supplies
// real OpenCode Go billing metadata (usage.opencode / usage.cost), it records
// actual quota allowance separately from cash cost (0 while inside Go quota)
// instead of double-counting subscription usage as marginal cash spend.
// A non-empty reason means the cost cannot be measured.
func (s *shadow) recordUsage(ctx context.Context, now time.Time, reply llm.Reply, effectivePrompt string) (string, error) {
	prices := s.prices
	if prices.Input == 0 && prices.Output == 0 {
		prices = llm.Prices{Input: 150_000, Cache: 3_000, Output: 600_000, PeakMultiplier: 2}
	}
	hour := now.UTC().Hour()
	weekday := now.UTC().Weekday()
	peak := weekday >= time.Monday && weekday <= time.Friday && (hour >= 1 && hour < 4 || hour >= 6 && hour < 10)
	used := reply.Usage
	cached := max(used.CacheHit, used.InputDetails.Cached)
	if used.Input == 0 || used.Input > math.MaxInt64 || used.Output > math.MaxInt64 {
		return "unavailable_usage", nil
	}
	cost, err := prices.Cost(used.Input, cached, used.Output, peak)
	if err != nil {
		return "invalid_usage", nil
	}
	plan := s.plan()
	if plan.CountCalls {
		cost = 0 // a flat subscription has no price per call; the row itself counts
	}
	cashCost := cost
	listCost := cost
	allowance := cost
	billingSource := "estimated_list"
	if used.OpenCode != nil {
		if used.OpenCode.BillingSource != "" {
			billingSource = used.OpenCode.BillingSource
		}
		if used.OpenCode.ListCost > 0 {
			listCost = usdToMicro(used.OpenCode.ListCost)
		}
		if used.OpenCode.Allowance > 0 {
			allowance = usdToMicro(used.OpenCode.Allowance)
			cost = allowance
		}
		if used.Cost != nil {
			cashCost = usdToMicro(*used.Cost)
		} else if billingSource == "go" {
			cashCost = 0
		}
	} else if used.Cost != nil {
		cashCost = usdToMicro(*used.Cost)
		billingSource = "provider_reported"
	}
	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO budget(ts_ms,provider,model,cost_micro_usd) VALUES (?,?,?,?)`, now.UnixMilli(), plan.Provider, reply.Model, cost); err != nil {
		return "", err
	}
	roleName := s.role
	if roleName == "" {
		roleName = "trader"
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO llm_steps(role,model,provider,prompt_sha,input_tokens,cache_hit_tokens,output_tokens,cost_micro_usd,latency_ms) VALUES (?,?,?,?,?,?,?,?,?)`, roleName, reply.Model, plan.Provider, fmt.Sprintf("%x", sha256.Sum256([]byte(effectivePrompt))), used.Input, cached, used.Output, cost, reply.Latency.Milliseconds()); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if used.OpenCode != nil || used.OutputDetails.Reasoning > 0 || used.Cost != nil {
		detail, _ := json.Marshal(map[string]any{
			"role":                 roleName,
			"model":                reply.Model,
			"billing_source":       billingSource,
			"reasoning_tokens":     used.OutputDetails.Reasoning,
			"list_cost_micro_usd":  listCost,
			"allowance_micro_usd":  allowance,
			"cash_cost_micro_usd":  cashCost,
			"quota_cost_micro_usd": cost,
		})
		_, _ = s.db.AppendEvent(ctx, now.UnixMilli(), "shadow_usage_detail", detail)
	}
	return "", nil
}

// providerFailure describes a failed call without provider text.
func providerFailure(err error) map[string]any {
	if quota := (*llm.QuotaError)(nil); errors.As(err, &quota) {
		event := map[string]any{"reason": "provider_quota", "limit": quota.Limit}
		if !quota.ResetAt.IsZero() {
			event["resets_at_ms"] = quota.ResetAt.UnixMilli()
		}
		return event
	}
	return map[string]any{"reason": "provider_failure"}
}

// delayModel pauses model calls after a provider error. It must not use the
// guard's halt, which cannot be undone in the same process. Nothing else can
// open a position, so cancelling the pending entry stops new exposure.
// The wake stays due, and says so when the entry was removed.
func (s *shadow) delayModel(ctx context.Context, problem map[string]any, wake string) error {
	s.due = wake
	if s.paperActions && s.paper.Pending != nil {
		s.due = "order_cancelled"
	}
	s.failures++
	s.modelFailures++
	s.modelError = problem
	s.modelRetryAt = s.now().Add(backoff(s.modelFailures, s.resilience.RetryBase, s.resilience.RetryMax))
	if err := s.cancelPaperPending(); err != nil {
		return err
	}
	event := maps.Clone(problem)
	event["failures"], event["retry_at_ms"] = s.modelFailures, s.modelRetryAt.UnixMilli()
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = s.db.AppendEvent(ctx, s.now().UnixMilli(), "shadow_model_retry", data)
	return err
}

// disableModel is permanent: without usage data, spending is not measured.
func (s *shadow) disableModel(ctx context.Context, reason string) error {
	s.failures++
	s.modelDisabled = true
	s.gate.Halt()
	s.halted = true
	if err := s.cancelPaperPending(); err != nil {
		return err
	}
	data, _ := json.Marshal(map[string]string{"reason": reason})
	_, err := s.db.AppendEvent(ctx, s.now().UnixMilli(), "shadow_model_disabled", data)
	return err
}

func (s *shadow) cancelPaperPending() error {
	if !s.paperActions || s.paper.Pending == nil {
		return nil
	}
	next := *s.paper
	if next.Version == ^uint64(0) {
		return errors.New("paper state version exhausted")
	}
	next.Pending, next.PendingAfter, next.PendingExpireMS, next.PendingWakeID = nil, 0, 0, 0
	next.Version++
	return s.commitPaper(next)
}

// marketDossier also reports whether every timeframe is up to date.
func (s *shadow) marketDossier(ctx context.Context, rows []candle) (signals.Dossier, bool) {
	complete := true
	convert := func(rows []candle, ms int64) []signals.Candle {
		out := make([]signals.Candle, 0, len(rows))
		for _, c := range rows {
			out = append(out, signals.Candle{
				OpenMS:         c.At + 1 - ms, // a close time is the last millisecond
				CloseMS:        c.At,
				Open:           c.Open,
				High:           c.High,
				Low:            c.Low,
				Close:          c.Close,
				Volume:         c.Volume,
				TakerBuyVolume: c.TakerBuyVolume,
				HasTakerBuy:    c.HasTakerBuy,
				Closed:         true,
			})
		}
		return out
	}
	asOf := rows[len(rows)-1].At
	series := map[string][]signals.Candle{"1m": convert(rows, 60_000)}
	// Observation-only mode retains its original one-query public market feed;
	// paper-tools and candidate-evaluation modes fetch the full multi-timeframe dossier.
	if s.paperActions || s.candidateMode {
		if s.dossierCache == nil {
			s.dossierCache = make(map[string][]candle)
		}
		limited, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		for _, frame := range []struct {
			name string
			ms   int64
		}{{"15m", 900_000}, {"5m", 300_000}, {"1h", 3_600_000}, {"4h", 14_400_000}} {
			cached := s.dossierCache[frame.name]
			if len(cached) == 0 || asOf-cached[len(cached)-1].At >= frame.ms {
				if next, err := s.feed.klines(limited, frame.name, time.UnixMilli(asOf)); err == nil {
					s.dossierCache[frame.name] = next
					cached = next
				}
			}
			complete = complete && len(cached) > 0 && asOf-cached[len(cached)-1].At < frame.ms
			series[frame.name] = convert(cached, frame.ms)
		}
	}
	d := signals.BuildDossier(asOf, series)
	var funding *signals.Funding
	var interest *signals.Interest
	if s.paperActions || s.candidateMode {
		limited, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		funding, interest = s.feed.derivatives(limited, asOf)
	}
	d.AddDerivatives(funding, interest)
	return d, complete
}

// Recompute over the contiguous closed suffix so startup and restart produce
// the same observation, and never label a missing minute as market movement.
func observationIndicators(rows []candle) map[string]float64 {
	start := len(rows) - 1
	for start > 0 && rows[start].At-rows[start-1].At == 60_000 {
		start--
	}
	out := map[string]float64{}
	if start < 0 {
		return out
	}
	atr, ema, rsi := signals.NewATR(14), signals.NewEMA(20), signals.NewRSI(14)
	for _, row := range rows[start:] {
		c := signals.Candle{CloseMS: row.At, Open: row.Open, High: row.High, Low: row.Low, Close: row.Close, Closed: true}
		if v, ok := atr.Update(c); ok {
			out["atr_14_usdt"] = v
		}
		if v, ok := ema.Update(c); ok {
			out["ema_20_usdt"] = v
		}
		if v, ok := rsi.Update(c); ok {
			out["rsi_14"] = v
		}
	}
	return out
}

func (s *shadow) poll(ctx context.Context) error {
	lock := func() {
		if s.asyncWake {
			s.mu.Lock()
		}
	}
	unlock := func() {
		if s.asyncWake {
			s.mu.Unlock()
		}
	}
	lock()
	if s.wakeErr != nil {
		err := s.wakeErr
		s.wakeErr = nil
		unlock()
		return err
	}
	if s.paperActions {
		wasHalted := s.halted
		if err := s.ownerBrake(ctx); err != nil {
			unlock()
			return err
		}
		if s.halted != wasHalted {
			if err := s.persist(ctx); err != nil {
				unlock()
				return err
			}
		}
	}
	// The backoff covers only the feed request: the owner brake above and the
	// status file keep the normal rhythm.
	if s.now().Before(s.feedRetryAt) {
		unlock()
		return nil
	}
	start := s.paper.LastCandle
	limit := klineWindow
	if start > 0 {
		missing := (s.now().UnixMilli() - start) / 60_000
		if missing > int64(s.resilience.MaxBackfillCandles) {
			s.gaps++
			unlock()
			return fmt.Errorf("public feed gap of %d minutes exceeds the backfill limit", missing)
		}
		limit = max(limit, int(missing)+2) // the open candle and one that may close meanwhile
	}
	nowSnapshot := s.now()
	unlock()

	rows, err := s.feed.lastKlines(ctx, "1m", nowSnapshot, limit)
	if err != nil {
		return err
	}
	latest := rows[len(rows)-1]
	if s.now().UnixMilli()-latest.At > 120_000 {
		return feedError{errors.New("stale public feed")}
	}

	lock()
	s.feedFailures, s.feedRetryAt = 0, time.Time{}
	if latest.At <= start {
		unlock()
		return nil
	}
	if start > 0 && rows[0].At-start > 60_000 {
		s.gaps++
		unlock()
		return fmt.Errorf("public feed gap: %d minutes missing from the reply", (rows[0].At-start)/60_000-1)
	}
	// If an open (or fillable pending) paper position crosses an 8h UTC funding
	// settlement boundary (00:00, 08:00, 16:00 UTC), fetch settled funding with
	// s.mu released BEFORE applying exits on candles at or after the boundary.
	var fundingEvents []signals.Funding
	if s.paperActions && (s.paper.Position != nil || s.paper.Pending != nil) {
		anchor := s.paper.LastFundingMS
		if s.paper.Position != nil && s.paper.Position.OpenedAt > anchor {
			anchor = s.paper.Position.OpenedAt
		}
		if anchor == 0 {
			if start > 0 {
				anchor = start
			} else if latest.At > 60_000 {
				anchor = latest.At - 60_000
			}
		}
		if latest.At > anchor && latest.At/fundingIntervalMS > anchor/fundingIntervalMS {
			fetchStart := max(anchor, latest.At-fundingFetchWindow)
			unlock()
			limited, cancel := context.WithTimeout(ctx, time.Second)
			fundingEvents = s.feed.fundingRates(limited, fetchStart, latest.At)
			cancel()
			lock()
		}
	}
	for _, c := range rows {
		if c.At <= start || start == 0 && c.At != latest.At {
			continue
		}
		if s.paper.LastCandle > 0 && c.At-s.paper.LastCandle != 60_000 {
			s.gaps++
			unlock()
			return errors.New("public feed gap")
		}
		if s.paperActions {
			if err := s.ownerBrake(ctx); err != nil {
				unlock()
				return err
			}
			if s.paper.Version == ^uint64(0) {
				unlock()
				return errors.New("paper state version exhausted")
			}
			// Backfill is for protecting existing positions, not adding new
			// exposure after downtime or under yesterday's guard decision.
			if s.paper.Pending != nil && (c.At != latest.At || c.At/86_400_000 != s.paper.PendingAfter/86_400_000 || s.paper.PendingExpireMS > 0 && c.At >= s.paper.PendingExpireMS) {
				next := *s.paper
				next.Pending, next.PendingAfter, next.PendingExpireMS, next.PendingWakeID = nil, 0, 0, 0
				next.Version++
				if err := s.commitPaper(next); err != nil {
					unlock()
					return err
				}
				if s.paper.Version == ^uint64(0) {
					unlock()
					return errors.New("paper state version exhausted")
				}
			}
			if s.paper.Pending != nil {
				limit, err := s.db.PaperMaxLots(ctx, s.now().UnixMilli())
				if err != nil || limit != 0 && s.paper.Pending.Lots > limit {
					if e := s.cancelPaperPending(); e != nil {
						unlock()
						return errors.Join(err, e)
					}
					if err != nil {
						unlock()
						return err
					}
				}
			}
		}
		// The first candle of today: record the opening balance before its fills.
		if today := s.now().UnixMilli() / utcDayMS; s.paperActions && c.At/utcDayMS == today && s.paper.LastCandle/utcDayMS < today {
			if err := s.recordOpening(ctx); err != nil {
				unlock()
				return err
			}
		}
		// Settle any 8h UTC funding event at or before this candle BEFORE exits,
		// applying funding + candle on a copy so s.paper is never half-mutated on error.
		next := *s.paper
		if next.Position != nil {
			posCopy := *next.Position
			next.Position = &posCopy
		}
		if next.ReviewOpen != nil {
			roCopy := *next.ReviewOpen
			next.ReviewOpen = &roCopy
		}
		if s.paperActions && next.Position != nil && len(fundingEvents) > 0 {
			for _, f := range fundingEvents {
				if f.At <= c.At {
					prevFunding := next.LastFundingMS
					if err := next.applyFunding(f.At, f.RateE8); err != nil {
						unlock()
						return err
					}
					if next.LastFundingMS != prevFunding {
						if next.Version == ^uint64(0) {
							unlock()
							return errors.New("paper state version exhausted")
						}
						next.Version++
					}
				}
			}
		}
		if err := next.apply(c); err != nil {
			unlock()
			return err
		}
		if s.paperActions {
			if next.Version == ^uint64(0) {
				unlock()
				return errors.New("paper state version exhausted")
			}
			next.Version++
		}
		*s.paper = next
		if s.paperActions && s.paper.ReviewOutbox != nil {
			if err := s.commitPaper(*s.paper); err != nil {
				unlock()
				return err
			}
			if err := s.flushPaperReview(ctx); err != nil {
				unlock()
				return err
			}
		}
		s.klines++
	}
	s.paper.Observed = s.now()
	if s.paperActions {
		if err := s.recordOpening(ctx); err != nil {
			unlock()
			return err
		}
		// Evaluate the 25% daily circuit breaker on every candle tick: fail closed
		// on trip or breaker error by canceling resting entries, while keeping
		// existing open positions protected and manageable.
		bal, berr := s.paper.Balance(ctx)
		if berr != nil {
			if cerr := s.cancelPaperPending(); cerr != nil {
				unlock()
				return errors.Join(berr, cerr)
			}
			unlock()
			return berr
		}
		if tripped, chkErr := s.gate.CheckDailyBreaker(ctx, bal); tripped || chkErr != nil {
			cerr := s.cancelPaperPending()
			if chkErr != nil {
				s.halted = true
				s.gate.Halt()
				perr := s.persist(ctx)
				unlock()
				return errors.Join(chkErr, cerr, perr)
			}
			if cerr != nil {
				unlock()
				return cerr
			}
		}
	}
	if err := s.persist(ctx); err != nil {
		unlock()
		return err
	}
	if reason := s.wakeReason(s.seen, *s.paper, latest); wakeRank(reason) >= wakeRank(s.due) {
		s.due = reason
	}
	s.seen = *s.paper
	if !s.wakeInFlight {
		s.refreshModel()
	}
	shouldWake := s.due != "" && !s.now().Before(s.modelRetryAt) && !s.wakeInFlight
	if shouldWake && s.asyncWake {
		s.wakeInFlight = true
		window := slices.Clone(rows[max(0, len(rows)-klineWindow):])
		s.wakeWG.Add(1)
		unlock()
		go func() {
			defer s.wakeWG.Done()
			err := s.wake(ctx, window)
			s.mu.Lock()
			if err != nil && ctx.Err() == nil && s.wakeErr == nil {
				s.wakeErr = err
			}
			s.wakeInFlight = false
			s.mu.Unlock()
		}()
		return nil
	}
	unlock()
	if shouldWake {
		if err := s.wake(ctx, rows[max(0, len(rows)-klineWindow):]); err != nil {
			return err
		}
		s.seen = *s.paper
	}
	return nil
}

// recordOpening gives the guard the current equity. It keeps only the first
// value of a UTC day, as the opening balance of the daily breaker.
func (s *shadow) recordOpening(ctx context.Context) error {
	s.paper.Observed = s.now()
	balance, err := s.paper.Balance(ctx)
	if err != nil {
		return err
	}
	return s.gate.OnTick(ctx, balance)
}

const pollInterval = 5 * time.Second

func sleepFor(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

func runLoop(ctx context.Context, duration time.Duration, out io.Writer, s *shadow) error {
	// Observation mode cannot admit new exposure.
	if !s.paperActions {
		s.gate.Halt()
		s.halted = true
	} else if err := s.ownerBrake(ctx); err != nil {
		return err
	}
	if err := s.cancelPaperPending(); err != nil {
		return err
	}
	if err := s.persist(ctx); err != nil {
		return err
	}
	var run context.Context
	var cancel context.CancelFunc
	if duration > 0 {
		run, cancel = context.WithTimeout(ctx, duration)
	} else {
		run, cancel = context.WithCancel(ctx)
	}
	defer cancel()
	wait := s.wait
	if wait == nil {
		wait = sleepFor
	}
	var fatal error
	for {
		if err := s.poll(run); err != nil && run.Err() == nil {
			if outage := (feedError{}); !errors.As(err, &outage) {
				fatal = err
				break
			}
			s.mu.Lock()
			s.feedFailures++
			s.feedRetryAt = s.now().Add(backoff(s.feedFailures, s.resilience.RetryBase, s.resilience.RetryMax))
			s.mu.Unlock()
		}
		s.mu.Lock()
		err := s.persist(ctx)
		s.mu.Unlock()
		if err != nil {
			fatal = err
			break
		}
		wait(run, pollInterval)
		if run.Err() != nil {
			break
		}
	}
	// Cancel any in-flight async wake and wait cleanly before summarizing.
	cancel()
	s.wakeWG.Wait()
	s.mu.Lock()
	summary := map[string]any{"mode": "shadow", "observe_only": !s.paperActions, "signed_endpoints": 0, "market": "binance-futures-production-public", "started_ms": s.started.UnixMilli(), "interrupted": ctx.Err() != nil || fatal != nil, "minutes": int64(duration / time.Minute), "feed_klines": s.klines, "wakes": s.wakes, "llm_calls": s.calls, "llm_errors": s.failures, "paper_fills": s.paper.Fills, "guard_halt_denials": nil, "entries_after_halt": nil, "max_wake_latency_ms": nil}
	s.mu.Unlock()
	if err := atomicJSON(filepath.Join(s.root, "summary.json"), summary); err != nil {
		return errors.Join(fatal, err)
	}
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	return errors.Join(fatal, e.Encode(summary))
}
