package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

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
	offset := map[string]any{"type": "integer"}
	order := map[string]any{
		"side":     map[string]any{"enum": []string{"buy", "sell"}},
		"type":     map[string]any{"enum": []string{"market", "post_only"}},
		"qty_lots": integer, "leverage": integer, "state_version": version,
		"price_level": level, "stop_level": level, "target_level": level,
		"price_offset_ticks": offset, "stop_offset_ticks": offset, "target_offset_ticks": offset,
		"thesis": map[string]any{"type": "string", "minLength": 1, "maxLength": 2000},
	}
	var tools []json.RawMessage
	add := func(name, desc string, props map[string]any, required ...string) {
		if required == nil {
			required = []string{} // "required": null is not a valid schema
		}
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
		required := []string{"side", "type", "qty_lots", "leverage", "state_version", "price_level", "stop_level"}
		if name == "place_order" {
			required = append(required, "thesis")
		}
		add(name, "Paper entry only. Reference current dossier levels with optional signed offsets in ticks. A market entry must equal the fresh executable quote. Place once after preflight and address all flags in the thesis.", order, required...)
	}
	add("reduce", "Reduce a simulated position at the public executable quote", map[string]any{"qty_lots": integer, "state_version": version}, "qty_lots", "state_version")
	add("close", "Close simulated exposure", map[string]any{"state_version": version}, "state_version")
	add("cancel_order", "Cancel only the pending simulated entry by pending_client_id", map[string]any{"state_version": version, "client_id": map[string]any{"type": "string"}}, "state_version", "client_id")
	for _, name := range []string{"set_stop", "set_target"} {
		add(name, "Set the exact trigger in 0.10 USDT ticks for the full simulated position", map[string]any{"price": integer, "state_version": version}, "price", "state_version")
	}
	return tools
}

// A grant belongs to one dossier and can only be consumed once.
type paperPreflight struct {
	grant guard.Preflight
	flags []string
}

func paperFlags(d *signals.Dossier, order guard.Order) []string {
	flags := []string{}
	slow, fast := d.Timeframes["1h"].Direction, d.Timeframes["15m"].Direction
	if slow == "above" && fast == "below" || slow == "below" && fast == "above" {
		flags = append(flags, "htf_ltf_mismatch")
	}
	if order.Target == 0 {
		flags = append(flags, "target_absent")
	}
	return flags
}

func (p *paperPreflight) consume(order guard.Order, ver uint64, now time.Time, thesis string) error {
	if !p.grant.Take(order, ver, now) {
		return errors.New("preflight_required")
	}
	if strings.TrimSpace(thesis) == "" || utf8.RuneCountInString(thesis) > 2000 {
		return errors.New("thesis_required")
	}
	if len(p.flags) >= 2 {
		lower := strings.ToLower(thesis)
		for _, flag := range p.flags {
			if !strings.Contains(lower, flag) {
				return errors.New("thesis_unanswered")
			}
		}
	}
	return nil
}

func (p *paper) pendingID() string {
	if p.Pending == nil || p.PendingAfter <= 0 {
		return ""
	}
	return fmt.Sprintf("ent-%x-%x", p.PendingAfter, p.PendingWakeID)
}

type paperArgs struct {
	ClientID     string `json:"client_id"`
	Thesis       string `json:"thesis"`
	PriceOffset  int64  `json:"price_offset_ticks"`
	StopOffset   int64  `json:"stop_offset_ticks"`
	TargetOffset int64  `json:"target_offset_ticks"`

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

	// Set only by the minute loop, never decoded from a model. The harness then
	// prices the entry from the quote it is checked against.
	plan *scalpPlan
}

func (s *shadow) dossierFresh() bool {
	now := s.now().UnixMilli()
	return s.dossier != nil && s.dossier.AsOf > 0 && s.dossier.AsOf <= now && now-s.dossier.AsOf <= 120_000
}

func (s *shadow) resolvePaperLevels(arg *paperArgs) error {
	if s.dossier == nil {
		return errors.New("dossier_unavailable")
	}
	if arg.Version == nil || *arg.Version != s.dossierVersion {
		return errors.New("stale_state_version")
	}
	if !s.dossierFresh() {
		return errors.New("dossier_stale")
	}
	for _, field := range []struct {
		id     string
		ticks  *int64
		offset int64
	}{
		{arg.PriceLevel, &arg.Price, arg.PriceOffset},
		{arg.StopLevel, &arg.Stop, arg.StopOffset},
		{arg.TargetLevel, &arg.Target, arg.TargetOffset},
	} {
		if field.id == "" {
			if *field.ticks != 0 || field.offset != 0 {
				return errors.New("level_id_required")
			}
			continue
		}
		if *field.ticks != 0 {
			return errors.New("level_conflict")
		}
		point, ok := s.dossier.Levels[field.id]
		if !ok || point.Ticks <= 0 || point.At > s.dossier.AsOf {
			return errors.New("level_unknown")
		}
		ticks, err := sum(point.Ticks, field.offset)
		if err != nil || ticks <= 0 {
			return errors.New("level_offset_invalid")
		}
		*field.ticks = ticks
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
	if s.paper == nil {
		return nil, errors.New("account_unavailable")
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
			return nil, errors.New("dossier_unavailable")
		}
		return map[string]any{"state_version": s.dossierVersion, "dossier": s.dossier}, nil
	}
	return s.paperAction(ctx, name, arg)
}

// paperAction checks and applies one simulated action. s.mu is held.
func (s *shadow) paperAction(ctx context.Context, name string, arg paperArgs) (any, error) {
	if err := s.ownerBrake(ctx); err != nil {
		return nil, err
	}
	if arg.Version == nil {
		return nil, errors.New("state_version_required")
	}
	if *arg.Version != s.paper.Version || *arg.Version == ^uint64(0) {
		return nil, errors.New("stale_state_version")
	}
	entry := name == "preflight" || name == "place_order"
	if entry {
		if s.dossier == nil {
			return nil, errors.New("dossier_unavailable")
		}
		if s.paper.Wallet <= 0 {
			return nil, errors.New("account_unavailable")
		}
		if s.preflight == nil {
			return nil, errors.New("preflight_store_unavailable")
		}
		if name == "preflight" || arg.plan != nil {
			s.preflight = &paperPreflight{}
		}
		if arg.plan == nil {
			if arg.PriceLevel == "" || arg.StopLevel == "" {
				return nil, errors.New("level_id_required")
			}
			if err := s.resolvePaperLevels(&arg); err != nil {
				return nil, err
			}
		}
	} else if arg.PriceLevel != "" || arg.StopLevel != "" || arg.TargetLevel != "" || arg.PriceOffset != 0 || arg.StopOffset != 0 || arg.TargetOffset != 0 {
		return nil, errors.New("level references are only accepted for paper entries")
	}
	permit := s.preflight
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
		if *arg.Version != s.paper.Version || entry && permit != s.preflight {
			return nil, errors.New("stale_state_version")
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
		if !s.dossierFresh() {
			return nil, errors.New("dossier_stale")
		}
		limit, err := s.db.PaperMaxLots(ctx, s.now().UnixMilli())
		if err != nil {
			return nil, err
		}
		if limit != 0 && arg.Lots > limit {
			return nil, errors.New("directive_max_size")
		}
		if arg.plan != nil {
			if err := s.priceScalp(&arg, market, next); err != nil {
				return nil, err
			}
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
		if name == "preflight" || arg.plan != nil {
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
			if *arg.Version != s.paper.Version || entry && permit != s.preflight {
				return nil, errors.New("stale_state_version")
			}
			now = s.now()
			if len(bars) < 15 {
				return nil, errors.New("atr_unavailable")
			}
			if now.Before(market.At) || now.Sub(market.At) > guard.MaxAge {
				return nil, errors.New("fresh paper quote unavailable")
			}
			if err := s.ownerBrake(ctx); err != nil {
				return nil, err
			}
			if s.halted {
				return nil, errors.New("halted")
			}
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
			if !s.dossierFresh() {
				return nil, errors.New("dossier_stale")
			}
			if v := permit.grant.Grant(order, view, now); !v.Allowed() {
				return nil, errors.New(v.Clause)
			}
			permit.flags = paperFlags(s.dossier, order)
			if name == "preflight" {
				return map[string]any{"flags": permit.flags, "allowed": true, "paper": true, "state_version": next.Version}, nil
			}
		}
		if err := permit.consume(order, next.Version, now, arg.Thesis); err != nil {
			return nil, err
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
			if ttl := s.pendingTTL; arg.plan != nil {
				next.PendingExpireMS = now.Add(scalpOrderTTL).UnixMilli()
			} else if ttl > 0 {
				next.PendingExpireMS = now.Add(ttl).UnixMilli()
			} else {
				next.PendingExpireMS = 0
			}
		}
	} else {
		if name == "reduce" && account.Position != 0 && arg.Lots > max(account.Position, -account.Position) {
			return nil, errors.New("qty_exceeds_position")
		}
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
			if arg.ClientID == "" || arg.ClientID != next.pendingID() {
				return nil, errors.New("client_id_invalid")
			}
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
