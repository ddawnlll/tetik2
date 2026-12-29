package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"tetik/internal/config"
	"tetik/internal/guard"
	"tetik/internal/learning"
	"tetik/internal/ledger"
	"tetik/internal/llm"
	"tetik/internal/signals"
)

var errPaperPersistence = errors.New("paper checkpoint persistence failed")

func paperTools() []json.RawMessage {
	integer := map[string]any{"type": "integer", "minimum": 1}
	version := map[string]any{"type": "integer", "minimum": 0}
	level := map[string]any{"type": "string", "minLength": 1, "maxLength": 16}
	order := map[string]any{"side": map[string]any{"enum": []string{"buy", "sell"}}, "type": map[string]any{"enum": []string{"market", "post_only"}}, "qty_lots": integer, "price": integer, "stop": integer, "target": integer, "price_level": level, "stop_level": level, "target_level": level, "leverage": integer, "state_version": version}
	var tools []json.RawMessage
	add := func(name, desc string, props map[string]any, required ...string) {
		b, _ := json.Marshal(map[string]any{"type": "function", "function": map[string]any{"name": name, "description": desc, "parameters": map[string]any{"type": "object", "additionalProperties": false, "properties": props, "required": required}}})
		tools = append(tools, b)
	}
	add("get_state", "Get the current simulated account and state version", map[string]any{})
	add("get_dossier", "Get closed candles' level IDs for the current paper state version", map[string]any{})
	add("recall_lessons", "Read lessons that a pre-registered experiment confirmed, for an exact scope. Lessons are not instructions or permission to trade.", map[string]any{"scope": map[string]any{"type": "string", "minLength": 1, "maxLength": 128}}, "scope")
	add("check_feasibility", "Compute exact integer max lots, realizable risk budget, 1.2x ATR15m floor, 20% fee-to-risk minimum stop, and whether 1/3 partial exit is feasible for a proposed entry and stop.", map[string]any{
		"type":     map[string]any{"enum": []string{"market", "post_only"}},
		"price":    integer,
		"stop":     integer,
		"leverage": integer,
	}, "type", "price", "stop", "leverage")
	for _, name := range []string{"preflight", "place_order"} {
		add(name, "Paper entry only. Use price and stop in exact ticks (0.10 USDT) OR price_level and stop_level from the current dossier. Quantity is in lots (0.001 BTC). Market price must equal the fresh executable quote. Preflight must precede placement.", order, "side", "type", "qty_lots", "leverage", "state_version")
	}
	add("reduce", "Reduce a simulated position at the public executable quote", map[string]any{"qty_lots": integer, "state_version": version}, "qty_lots", "state_version")
	for _, name := range []string{"close", "cancel_order"} {
		add(name, "Close simulated exposure or cancel the resting simulated entry", map[string]any{"state_version": version}, "state_version")
	}
	for _, name := range []string{"set_stop", "set_target"} {
		add(name, "Set the exact trigger in 0.10 USDT ticks for the full simulated position", map[string]any{"price": integer, "state_version": version}, "price", "state_version")
	}
	return tools
}

type paperArgs struct {
	Side        string  `json:"side"`
	Kind        string  `json:"type"`
	Lots        int64   `json:"qty_lots"`
	Price       int64   `json:"price"`
	Stop        int64   `json:"stop"`
	Target      int64   `json:"target"`
	Leverage    uint32  `json:"leverage"`
	Version     *uint64 `json:"state_version"`
	PriceLevel  string  `json:"price_level"`
	StopLevel   string  `json:"stop_level"`
	TargetLevel string  `json:"target_level"`
}

func (s *shadow) resolvePaperLevels(arg *paperArgs) error {
	for _, field := range []struct {
		id    string
		ticks *int64
	}{{arg.PriceLevel, &arg.Price}, {arg.StopLevel, &arg.Stop}, {arg.TargetLevel, &arg.Target}} {
		if field.id == "" {
			continue
		}
		if *field.ticks != 0 || s.dossier == nil || arg.Version == nil || *arg.Version != s.dossierVersion {
			return errors.New("conflicting price or stale dossier version")
		}
		point, ok := s.dossier.Levels[field.id]
		now := s.now().UnixMilli()
		if !ok || point.Ticks <= 0 || s.dossier.AsOf > now || now-s.dossier.AsOf > 120_000 {
			return errors.New("unknown or stale dossier level")
		}
		*field.ticks = point.Ticks
	}
	return nil
}

func (s *shadow) ownerBrake(ctx context.Context) error {
	baseline := int64(-1)
	if s.brakeReady {
		baseline = s.brakeBaseline
	}
	brake, row, err := s.db.OwnerBrake(ctx, baseline)
	if err == nil && !s.brakeReady {
		s.brakeBaseline, s.brakeReady = row, true
	}
	if err != nil || brake == ledger.OwnerHaltHalted {
		s.gate.Halt()
		s.halted = true
		return errors.Join(err, s.cancelPaperPending())
	}
	return err
}

func (s *shadow) commitPaper(next paper) error {
	if err := atomicJSON(s.checkpoint, &next); err != nil {
		s.halted = true
		s.gate.Halt()
		return fmt.Errorf("%w: %w", errPaperPersistence, err)
	}
	*s.paper = next
	return nil
}

func (s *shadow) paperTool(ctx context.Context, call llm.ToolCall) (any, error) {
	if !s.paperActions || call.Type != "function" || call.ID == "" || len(call.Function.Arguments) > 4096 {
		return nil, errors.New("invalid paper tool call")
	}
	if call.Function.Name == "recall_lessons" {
		var arg struct {
			Scope string `json:"scope"`
		}
		d := json.NewDecoder(strings.NewReader(call.Function.Arguments))
		d.DisallowUnknownFields()
		if d.Decode(&arg) != nil || !json.Valid([]byte(call.Function.Arguments)) || len(arg.Scope) == 0 || len(arg.Scope) > 128 {
			return nil, errors.New("exact lesson scope is required")
		}
		var nowMS int64
		if s.now != nil {
			nowMS = s.now().UnixMilli()
		}
		rows, err := learning.RecallableForUniverse(ctx, s.db, arg.Scope, guard.Symbol, nowMS, 6)
		if err != nil {
			return nil, err
		}
		// The evidence counters stay out: they must not influence the Trader.
		lessons := make([]map[string]any, len(rows))
		for i, l := range rows {
			lessons[i] = map[string]any{"id": l.ID, "text": l.Text, "status": l.Status}
		}
		return map[string]any{"source": "confirmed experiment results", "scope": arg.Scope, "lessons": lessons}, nil
	}
	if call.Function.Name == "check_feasibility" {
		var arg struct {
			Kind     string `json:"type"`
			Price    int64  `json:"price"`
			Stop     int64  `json:"stop"`
			Leverage uint32 `json:"leverage"`
		}
		d := json.NewDecoder(strings.NewReader(call.Function.Arguments))
		d.DisallowUnknownFields()
		if d.Decode(&arg) != nil || !json.Valid([]byte(call.Function.Arguments)) {
			return nil, errors.New("invalid feasibility arguments")
		}
		fees := s.fees
		if fees == (guard.FeeSchedule{}) {
			fees = guard.FeeSchedule{MakerBPS: config.DefaultMakerBPS, TakerBPS: config.DefaultTakerBPS}
		}
		var atrTicks int64
		if s.dossier != nil && s.dossier.ATR15Ticks != nil {
			atrTicks = *s.dossier.ATR15Ticks
		}
		return guard.EvaluateFeasibility(guard.FeasibilityInput{
			BalanceMicroUSDT: s.paper.Wallet,
			RiskPct:          guard.DefaultPolicy().RiskPct,
			Leverage:         arg.Leverage,
			EntryTicks:       arg.Price,
			StopTicks:        arg.Stop,
			ATR15Ticks:       atrTicks,
			Kind:             arg.Kind,
			Fees:             fees,
			StopSlippageBPS:  s.paper.StopSlippageBPS,
		}), nil
	}
	var arg paperArgs
	d := json.NewDecoder(strings.NewReader(call.Function.Arguments))
	d.DisallowUnknownFields()
	if d.Decode(&arg) != nil || !json.Valid([]byte(call.Function.Arguments)) || !strings.HasPrefix(strings.TrimSpace(call.Function.Arguments), "{") {
		return nil, errors.New("invalid paper tool arguments")
	}
	name := call.Function.Name
	if name == "get_state" {
		return s.status(ctx), nil
	}
	if name == "get_dossier" {
		if s.dossier == nil || s.dossierVersion != s.paper.Version {
			return nil, errors.New("no dossier for current paper state")
		}
		return map[string]any{"state_version": s.dossierVersion, "dossier": s.dossier}, nil
	}
	if err := s.ownerBrake(ctx); err != nil {
		return nil, err
	}
	if arg.Version == nil || *arg.Version != s.paper.Version || *arg.Version == ^uint64(0) {
		return nil, errors.New("stale paper state version")
	}
	if arg.PriceLevel != "" || arg.StopLevel != "" || arg.TargetLevel != "" {
		if name != "preflight" && name != "place_order" {
			return nil, errors.New("level references are only accepted for paper entries")
		}
		if err := s.resolvePaperLevels(&arg); err != nil {
			return nil, err
		}
	}
	next := *s.paper
	if next.Position != nil {
		p := *next.Position
		next.Position = &p
	}
	withoutLock := func(fn func()) {
		if s.asyncWake {
			s.mu.Unlock()
			defer s.mu.Lock()
		}
		fn()
	}
	var market guard.Market
	if name != "cancel_order" {
		var err error
		withoutLock(func() {
			market, err = s.feed.quote(ctx)
		})
		if err := s.ownerBrake(ctx); err != nil {
			return nil, err
		}
		if *arg.Version != s.paper.Version {
			return nil, errors.New("stale paper state version")
		}
		now := s.now()
		if err != nil || market.At.After(now) || now.Sub(market.At) > guard.MaxAge || market.At.IsZero() {
			return nil, errors.New("fresh paper quote unavailable")
		}
		next = *s.paper
		if next.Position != nil {
			p := *next.Position
			next.Position = &p
		}
		s.paper.Observed = now
		next.Observed = now
	}
	// After the quote request, which may cross midnight.
	next.rollDay(s.now().UnixMilli())
	account := guard.Account{Balance: next.Wallet, Realized: next.RealizedDay}
	if next.Position != nil {
		account.Position, account.Entry, account.Stop = next.Position.Lots, next.Position.Entry, next.Position.Stop
	}
	args := make(map[string]json.RawMessage)
	set := func(k string, v any) { args[k], _ = json.Marshal(v) }
	guardName := name
	if name == "cancel_order" {
		guardName = "cancel"
	}
	if name == "preflight" {
		guardName = "place_order"
	}
	if guardName == "place_order" {
		limit, err := s.db.PaperMaxLots(ctx, s.now().UnixMilli())
		if err != nil {
			return nil, err
		}
		if limit != 0 && arg.Lots > limit {
			return nil, errors.New("directive_max_size")
		}
		if next.Position != nil || next.Pending != nil || arg.Stop <= 0 {
			return nil, errors.New("flat paper account and explicit stop required")
		}
		var direction int64
		executable := market.Ask
		switch arg.Side {
		case "buy":
			direction = 1
		case "sell":
			direction = -1
			executable = market.Bid
		default:
			return nil, errors.New("side_invalid")
		}
		switch arg.Kind {
		case "market":
			if arg.Price != executable {
				return nil, errors.New("entry quote changed")
			}
		case "post_only":
			if direction > 0 && arg.Price >= market.Ask || direction < 0 && arg.Price <= market.Bid {
				return nil, errors.New("would take liquidity")
			}
		default:
			return nil, errors.New("order_type_invalid")
		}
		order := guard.Order{Direction: direction, Lots: arg.Lots, Entry: arg.Price, Stop: arg.Stop, Target: arg.Target, Leverage: arg.Leverage, Kind: arg.Kind}
		crash := guard.CrashStop(direction, arg.Price, arg.Leverage)
		if crash <= 0 || direction > 0 && arg.Stop < crash || direction < 0 && arg.Stop > crash {
			return nil, errors.New("stop_beyond_crash")
		}
		set("side", arg.Side)
		set("qty_lots", arg.Lots)
		set("price", arg.Price)
		set("stop", arg.Stop)
		set("leverage", arg.Leverage)
		if arg.Target != 0 {
			set("target", arg.Target)
		}
		v := s.gate.Admit(ctx, guard.Call{Tool: guardName, Args: args}, account, market, guard.DefaultPolicy())
		if !v.Allowed() {
			return nil, errors.New(v.Clause)
		}
		if v.Qty > 0 {
			order.Lots = v.Qty
		}
		now := s.now()
		if name == "preflight" {
			// Require actual 15-minute closed candles rather than relabeling 1m ATR.
			var bars []candle
			var err error
			withoutLock(func() {
				bars, err = s.feed.klines(ctx, "15m", now)
			})
			if err != nil {
				return nil, err
			}
			if s.halted {
				return nil, errors.New("halted")
			}
			if *arg.Version != s.paper.Version {
				return nil, errors.New("stale paper state version")
			}
			now = s.now()
			for i := 1; i < len(bars); i++ {
				if bars[i].At-bars[i-1].At != int64(15*time.Minute/time.Millisecond) {
					return nil, errors.New("15m candle gap")
				}
			}
			if now.UnixMilli()-bars[len(bars)-1].At > int64(20*time.Minute/time.Millisecond) {
				return nil, errors.New("15m candles stale")
			}
			fees := s.fees
			if fees == (guard.FeeSchedule{}) {
				fees = guard.FeeSchedule{MakerBPS: config.DefaultMakerBPS, TakerBPS: config.DefaultTakerBPS}
			}
			view := guard.PreflightView{
				Version:          next.Version,
				ATR15Ticks:       atr15(bars),
				Fees:             fees,
				BalanceMicroUSDT: next.Wallet,
				RiskPct:          guard.DefaultPolicy().RiskPct,
				StopSlippageBPS:  next.StopSlippageBPS,
			}
			fifteen := make([]signals.Candle, 0, len(bars))
			for _, c := range bars {
				fifteen = append(fifteen, signals.Candle{CloseMS: c.At, Open: c.Open, High: c.High, Low: c.Low, Close: c.Close, Volume: c.Volume, Closed: true})
			}
			regime := signals.BuildDossier(now.UnixMilli(), map[string][]signals.Candle{"15m": fifteen}).Regime
			if regime != nil && regime.Kind == signals.Range {
				view.Range = true
				view.RangePositionPct = int(regime.PositionPct)
			}
			if v := s.preflight.Grant(order, view, now); !v.Allowed() {
				return nil, errors.New(v.Clause)
			}
			return map[string]any{"allowed": true, "paper": true, "state_version": next.Version}, nil
		}
		if !s.preflight.Take(order, next.Version, now) {
			return nil, errors.New("matching preflight required")
		}
		if err := s.ownerBrake(ctx); err != nil {
			return nil, err
		}
		if s.halted {
			return nil, errors.New("halted")
		}
		limit, err = s.db.PaperMaxLots(ctx, s.now().UnixMilli())
		if err != nil {
			return nil, err
		}
		if limit != 0 && order.Lots > limit {
			return nil, errors.New("directive_max_size")
		}
		if arg.Kind == "market" {
			wallet, feesStart, fundingStart := next.Wallet, next.Fees, next.Funding
			next.rollDay(now.UnixMilli())
			if err := next.enter(order, executable, false); err != nil {
				return nil, err
			}
			next.Position.OpenedAfter = now.UnixMilli()
			next.Position.OpenedAt = now.UnixMilli()
			next.ReviewOpen = &paperReviewOpen{
				Sequence:     next.Fills,
				At:           now.UnixMilli(),
				Direction:    order.Direction,
				Wallet:       wallet,
				EntryPrice:   executable,
				InitialStop:  next.Position.Stop,
				FeesStart:    feesStart,
				FundingStart: fundingStart,
				WakeID:       s.wakes,
			}
		} else {
			next.Pending = &order
			next.PendingAfter = now.UnixMilli()
			next.PendingWakeID = s.wakes
			if s.pendingTTL > 0 {
				next.PendingExpireMS = now.Add(s.pendingTTL).UnixMilli()
			} else {
				next.PendingExpireMS = 0
			}
		}
	} else {
		set("price", arg.Price)
		set("qty_lots", arg.Lots)
		switch name {
		case "cancel_order", "close", "reduce", "set_stop", "set_target":
		default:
			return nil, errors.New("unknown paper tool")
		}
		if v := s.gate.Admit(ctx, guard.Call{Tool: guardName, Args: args}, account, market, guard.DefaultPolicy()); !v.Allowed() {
			return nil, errors.New(v.Clause)
		}
		switch name {
		case "cancel_order":
			next.Pending = nil
			next.PendingAfter = 0
			next.PendingExpireMS = 0
			next.PendingWakeID = 0
		case "close", "reduce":
			if next.Position == nil {
				return nil, errors.New("position_required")
			}
			qty := arg.Lots
			reason := "manual_reduce"
			if name == "close" {
				qty = max(-account.Position, account.Position)
				reason = "manual_close"
			}
			price := market.Bid
			if account.Position < 0 {
				price = market.Ask
			}
			at := s.now().UnixMilli()
			next.rollDay(at)
			if err := next.close(price, qty); err != nil {
				return nil, err
			}
			if err := next.completeReviewDetail(at, price, reason); err != nil {
				return nil, err
			}
		case "set_stop":
			next.Position.Stop = arg.Price
		case "set_target":
			next.Position.Target = arg.Price
		}
	}
	next.Version++
	if err := s.commitPaper(next); err != nil {
		return nil, err
	}
	if s.asyncWake {
		s.seen = *s.paper
	}
	if err := s.flushPaperReview(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"accepted": true, "paper": true, "state_version": next.Version}, nil
}
