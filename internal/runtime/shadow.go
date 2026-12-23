package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"tetik/internal/config"
	"tetik/internal/guard"
	"tetik/internal/ledger"
	"tetik/internal/llm"
	"tetik/internal/signals"
)

type shadow struct {
	db                                          *ledger.DB
	paper                                       *paper
	gate                                        *guard.Gate
	started                                     time.Time
	brakeBaseline                               int64
	brakeReady                                  bool
	now                                         func() time.Time
	client                                      *llm.Client
	model, trader, root, checkpoint, statusPath string
	feed                                        publicFeed
	wakes, calls, failures, klines, gaps        uint64
	decision                                    map[string]any
	thread                                      []llm.Message
	halted                                      bool
	paperActions                                bool
	preflight                                   guard.Preflight
	fees                                        guard.FeeSchedule
	dossierCache                                map[string][]candle
	dossier                                     *signals.Dossier
	dossierVersion                              uint64
	modelDisabled                               bool
	resilience                                  config.Resilience
	wakeOn                                      []string                             // candle closes that wake the model
	due                                         string                               // wake reason not yet delivered
	seen                                        paper                                // state at the last wake decision
	delivered                                   string                               // reason of the last wake
	frameRetries                                int                                  // delays of the waiting wake
	wait                                        func(context.Context, time.Duration) // nil: real time
	feedFailures, modelFailures                 int                                  // consecutive
	feedRetryAt, modelRetryAt                   time.Time                            // zero: no backoff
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
	now := s.now()
	return map[string]any{"mode": "shadow", "symbol": "BTCUSDT", "started_ms": s.started.UnixMilli(), "updated_ms": now.UnixMilli(), "state_version": s.paper.Version, "pending": s.paper.Pending,
		"feed":     map[string]any{"last_kline_ms": s.paper.LastCandle, "stale": s.paper.LastCandle == 0 || now.UnixMilli()-s.paper.LastCandle > 120_000, "gaps": s.gaps},
		"account":  map[string]any{"wallet_micro_usdt": s.paper.Wallet, "equity_micro_usdt": eq, "realized_pnl_micro_usdt": s.paper.Realized, "fees_paid_micro_usdt": s.paper.Fees, "funding_micro_usdt": nil},
		"position": p, "last_decision": s.decision,
		"guard":    map[string]any{"halted": s.halted, "entries_enabled": s.paperActions && !s.halted, "denials": nil, "last_denial": nil},
		"counters": map[string]any{"wakes": s.wakes, "tool_calls": 0, "llm_calls": s.calls, "llm_errors": s.failures, "model_disabled": s.modelDisabled, "feed_failures": s.feedFailures, "model_failures": s.modelFailures, "model_retry_at_ms": retryAt, "entry_attempts": 0, "entries_denied": nil},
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
const maxFrameRetries = 3

// wake calls the model with the current observation. It leaves s.due set when
// the model did not get to decide.
func (s *shadow) wake(ctx context.Context, rows []candle) error {
	dossier, complete := s.marketDossier(ctx, rows)
	if !complete && s.frameRetries < maxFrameRetries {
		s.frameRetries++ // the next call may be an hour away, so try again first
		return nil
	}
	reason := s.due
	s.due, s.delivered, s.frameRetries = "", reason, 0
	s.wakes++
	now := s.now()
	latest := rows[len(rows)-1]
	s.dossier, s.dossierVersion = &dossier, s.paper.Version
	observation := map[string]any{"wake_reason": reason, "observe_only": !s.paperActions, "symbol": "BTCUSDT", "state": s.status(ctx), "candles_1m": rows, "indicators_1m": observationIndicators(rows), "dossier": dossier}
	if s.paperActions {
		if q, err := s.feed.quote(ctx); err == nil {
			observation["quote"] = q
		}
	}
	blob, err := json.Marshal(observation)
	if err != nil {
		return err
	}
	if _, err = s.db.AppendEvent(ctx, latest.At, "shadow_observation", blob); err != nil {
		return err
	}
	if s.modelDisabled {
		return nil
	}
	level, err := llm.DefaultBudget().Level(ctx, s.db.SQL(), now)
	if err != nil {
		return err
	}
	if level == llm.BudgetMin || level == llm.BudgetExhausted || level == llm.BudgetSlow && wakeRank(reason) == 1 {
		return nil
	}
	if len(s.thread) == 0 {
		prompt := s.trader
		if s.paperActions {
			if recall := s.recallBlock(ctx); recall != "" {
				prompt += "\n\n" + recall
			}
		}
		s.thread = []llm.Message{{Role: "system", Content: prompt}}
	}
	// Keep observations bounded until reference-compatible compaction is available.
	if len(s.thread) > 61 {
		s.thread = append(s.thread[:1], s.thread[len(s.thread)-40:]...)
	}
	requestMessages := append(s.thread, llm.Message{Role: "user", Content: string(blob)})
	var tools []json.RawMessage
	if s.paperActions {
		tools = paperTools()
	}
	for turn := 0; turn < 4; turn++ {
		if turn > 0 {
			level, err := llm.DefaultBudget().Level(ctx, s.db.SQL(), s.now())
			if err != nil {
				return err
			}
			if level == llm.BudgetMin || level == llm.BudgetExhausted {
				return nil
			}
		}
		s.calls++
		reply, err := s.client.Complete(ctx, llm.Request{Model: s.model, Messages: requestMessages, MaxTokens: 1200, Tools: tools})
		unusable := errors.Is(err, llm.ErrUnusableReply)
		if err != nil && !unusable {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return s.delayModel(ctx, "provider_failure", reason)
		}
		if reply.Model == "" {
			reply.Model = s.model
		}
		// A billed reply is measured even when it cannot be used.
		if reason, err := s.recordUsage(ctx, now, reply); err != nil {
			return err
		} else if reason != "" {
			return s.disableModel(ctx, reason)
		}
		if unusable {
			return s.delayModel(ctx, "unusable_reply", reason)
		}
		m := reply.Choices[0].Message
		if len(m.ToolCalls) != 0 {
			if !s.paperActions {
				return s.disableModel(ctx, "unexpected_tool_batch")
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
			result, err := s.paperTool(ctx, call)
			if err != nil {
				if errors.Is(err, errPaperPersistence) {
					return err
				}
				result = map[string]string{"error": err.Error()}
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
		s.decision = map[string]any{"at_ms": s.now().UnixMilli(), "model": reply.Model, "text": string(text), "truncated": truncated}
		// Save only complete user/assistant pairs between wakes. Provider tool IDs
		// are local to one invocation and cannot be replayed after restart.
		s.thread = append(s.thread, llm.Message{Role: "user", Content: string(blob)}, m)
		s.modelFailures, s.modelRetryAt = 0, time.Time{}
		return nil
	}
	s.modelFailures, s.modelRetryAt = 0, time.Time{}
	return nil
}

// recordUsage stores the cost of one billed reply. A non-empty reason means the
// cost cannot be measured.
func (s *shadow) recordUsage(ctx context.Context, now time.Time, reply llm.Reply) (string, error) {
	prices := llm.Prices{Input: 150_000, Cache: 3_000, Output: 600_000, PeakMultiplier: 2}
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
	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO budget(ts_ms,provider,model,cost_micro_usd) VALUES (?,?,?,?)`, now.UnixMilli(), "opencode-go", reply.Model, cost); err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO llm_steps(role,model,provider,prompt_sha,input_tokens,cache_hit_tokens,output_tokens,cost_micro_usd,latency_ms) VALUES (?,?,?,?,?,?,?,?,?)`, "trader", reply.Model, "opencode-go", fmt.Sprintf("%x", sha256.Sum256([]byte(s.trader))), used.Input, cached, used.Output, cost, reply.Latency.Milliseconds()); err != nil {
		return "", err
	}
	return "", tx.Commit()
}

// delayModel pauses model calls after a provider error. It must not use the
// guard's halt, which cannot be undone in the same process. Nothing else can
// open a position, so cancelling the pending entry stops new exposure.
// The wake stays due, and says so when the entry was removed.
func (s *shadow) delayModel(ctx context.Context, reason, wake string) error {
	s.due = wake
	if s.paperActions && s.paper.Pending != nil {
		s.due = "order_cancelled"
	}
	s.failures++
	s.modelFailures++
	s.modelRetryAt = s.now().Add(backoff(s.modelFailures, s.resilience.RetryBase, s.resilience.RetryMax))
	if err := s.cancelPaperPending(); err != nil {
		return err
	}
	data, err := json.Marshal(map[string]any{"reason": reason, "failures": s.modelFailures, "retry_at_ms": s.modelRetryAt.UnixMilli()})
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
	next.Pending, next.PendingAfter = nil, 0
	next.Version++
	return s.commitPaper(next)
}

// marketDossier also reports whether every timeframe is up to date.
func (s *shadow) marketDossier(ctx context.Context, rows []candle) (signals.Dossier, bool) {
	complete := true
	convert := func(rows []candle) []signals.Candle {
		out := make([]signals.Candle, 0, len(rows))
		for _, c := range rows {
			out = append(out, signals.Candle{CloseMS: c.At, Open: c.Open, High: c.High, Low: c.Low, Close: c.Close, Volume: c.Volume, Closed: true})
		}
		return out
	}
	asOf := rows[len(rows)-1].At
	series := map[string][]signals.Candle{"1m": convert(rows)}
	// Observation-only mode retains its original one-query public market feed.
	if s.paperActions {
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
			series[frame.name] = convert(cached)
		}
	}
	d := signals.BuildDossier(asOf, series)
	var funding *signals.Funding
	var interest *signals.Interest
	if s.paperActions {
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
	if s.paperActions {
		wasHalted := s.halted
		if err := s.ownerBrake(ctx); err != nil {
			return err
		}
		if s.halted != wasHalted {
			if err := s.persist(ctx); err != nil {
				return err
			}
		}
	}
	// The backoff covers only the feed request: the owner brake above and the
	// status file keep the normal rhythm.
	if s.now().Before(s.feedRetryAt) {
		return nil
	}
	start := s.paper.LastCandle
	limit := klineWindow
	if start > 0 {
		missing := (s.now().UnixMilli() - start) / 60_000
		if missing > int64(s.resilience.MaxBackfillCandles) {
			s.gaps++
			return fmt.Errorf("public feed gap of %d minutes exceeds the backfill limit", missing)
		}
		limit = max(limit, int(missing)+2) // the open candle and one that may close meanwhile
	}
	rows, err := s.feed.lastKlines(ctx, "1m", s.now(), limit)
	if err != nil {
		return err
	}
	latest := rows[len(rows)-1]
	if s.now().UnixMilli()-latest.At > 120_000 {
		return feedError{errors.New("stale public feed")}
	}
	s.feedFailures, s.feedRetryAt = 0, time.Time{}
	if latest.At <= start {
		return nil
	}
	if start > 0 && rows[0].At-start > 60_000 {
		s.gaps++
		return fmt.Errorf("public feed gap: %d minutes missing from the reply", (rows[0].At-start)/60_000-1)
	}
	for _, c := range rows {
		if c.At <= start || start == 0 && c.At != latest.At {
			continue
		}
		if s.paper.LastCandle > 0 && c.At-s.paper.LastCandle != 60_000 {
			s.gaps++
			return errors.New("public feed gap")
		}
		if s.paperActions {
			if err := s.ownerBrake(ctx); err != nil {
				return err
			}
			if s.paper.Version == ^uint64(0) {
				return errors.New("paper state version exhausted")
			}
			// Backfill is for protecting existing positions, not adding new
			// exposure after downtime or under yesterday's guard decision.
			if s.paper.Pending != nil && (c.At != latest.At || c.At/86_400_000 != s.paper.PendingAfter/86_400_000) {
				next := *s.paper
				next.Pending, next.PendingAfter = nil, 0
				next.Version++
				if err := s.commitPaper(next); err != nil {
					return err
				}
				if s.paper.Version == ^uint64(0) {
					return errors.New("paper state version exhausted")
				}
			}
			if s.paper.Pending != nil {
				limit, err := s.db.PaperMaxLots(ctx, s.now().UnixMilli())
				if err != nil || limit != 0 && s.paper.Pending.Lots > limit {
					if e := s.cancelPaperPending(); e != nil {
						return errors.Join(err, e)
					}
					if err != nil {
						return err
					}
				}
			}
		}
		// The first candle of today: record the opening balance before its fills.
		if today := s.now().UnixMilli() / utcDayMS; s.paperActions && c.At/utcDayMS == today && s.paper.LastCandle/utcDayMS < today {
			if err := s.recordOpening(ctx); err != nil {
				return err
			}
		}
		if err := s.paper.apply(c); err != nil {
			return err
		}
		if s.paperActions {
			s.paper.Version++
			if s.paper.ReviewOutbox != nil {
				if err := s.commitPaper(*s.paper); err != nil {
					return err
				}
				if err := s.flushPaperReview(ctx); err != nil {
					return err
				}
			}
		}
		s.klines++
	}
	s.paper.Observed = s.now()
	if s.paperActions {
		if err := s.recordOpening(ctx); err != nil {
			return err
		}
	}
	if err := s.persist(ctx); err != nil {
		return err
	}
	if reason := s.wakeReason(s.seen, *s.paper, latest); wakeRank(reason) >= wakeRank(s.due) {
		s.due = reason
	}
	if s.due != "" && !s.now().Before(s.modelRetryAt) {
		if err := s.wake(ctx, rows[max(0, len(rows)-klineWindow):]); err != nil {
			return err
		}
	}
	s.seen = *s.paper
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
	run := ctx
	cancel := func() {}
	if duration > 0 {
		run, cancel = context.WithTimeout(ctx, duration)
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
			s.feedFailures++
			s.feedRetryAt = s.now().Add(backoff(s.feedFailures, s.resilience.RetryBase, s.resilience.RetryMax))
		}
		if err := s.persist(ctx); err != nil {
			fatal = err
			break
		}
		wait(run, pollInterval)
		if run.Err() != nil {
			break
		}
	}
	summary := map[string]any{"mode": "shadow", "observe_only": !s.paperActions, "signed_endpoints": 0, "market": "binance-futures-production-public", "started_ms": s.started.UnixMilli(), "interrupted": ctx.Err() != nil || fatal != nil, "minutes": int64(duration / time.Minute), "feed_klines": s.klines, "wakes": s.wakes, "llm_calls": s.calls, "llm_errors": s.failures, "paper_fills": s.paper.Fills, "guard_halt_denials": nil, "entries_after_halt": nil, "max_wake_latency_ms": nil}
	if err := atomicJSON(filepath.Join(s.root, "summary.json"), summary); err != nil {
		return errors.Join(fatal, err)
	}
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	return errors.Join(fatal, e.Encode(summary))
}
