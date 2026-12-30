package guard

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"
)

// Balance is exchange equity evidence with an observation timestamp.
type Balance struct {
	Wallet, Unrealized int64
	Observed           time.Time
}

// Evidence supplies account balance and conservative midnight reconstruction.
type Evidence interface {
	Balance(context.Context) (Balance, error)
	Reconstruct(context.Context) (int64, error)
}

// Gate serializes admission and rollover and persists the daily circuit breaker.
// An execution host must separately serialize approval with dispatch and position changes.
type Gate struct {
	mu            sync.Mutex
	db            *sql.DB
	source        Evidence
	now           func() time.Time
	day           int64
	halted        bool
	fault         bool
	conditionGate bool
	condCfg       ConditionConfig
	tiltCfg       TiltConfig
}

// EnableConditionGate enforces ledger-backed condition and tilt checks on new
// risk entries using config-supplied thresholds, matching Rust ActionHost::entry_gate (tetik#127).
func (g *Gate) EnableConditionGate(cCfg ConditionConfig, tCfg TiltConfig) *Gate {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.conditionGate = true
	g.condCfg = cCfg
	g.tiltCfg = tCfg
	return g
}

// New attaches to a ledger with the reference guard_state migration installed.
func New(db *sql.DB, source Evidence, now func() time.Time) *Gate {
	if now == nil {
		now = time.Now
	}
	return &Gate{db: db, source: source, now: now, day: utcDay(now())}
}

func utcDay(t time.Time) int64 {
	day, sec := t.Unix()/86400, t.Unix()%86400
	if sec < 0 {
		day--
	}
	return day
}
func equity(b Balance) (int64, bool) {
	n := b.Wallet + b.Unrealized
	return n, !(b.Unrealized > 0 && n < b.Wallet || b.Unrealized < 0 && n > b.Wallet)
}

// Halt irreversibly blocks new exposure for the life of this guard.
func (g *Gate) Halt() { g.mu.Lock(); defer g.mu.Unlock(); g.halted = true }

func (g *Gate) saveDay(ctx context.Context, day, amount int64, source string, now time.Time) error {
	if g.db == nil || amount <= 0 {
		return errors.New("opening balance unavailable")
	}
	_, err := g.db.ExecContext(ctx, `INSERT INTO guard_state(day_utc,opening_balance_micro_usdt,source,recorded_at_ms) VALUES (?,?,?,?) ON CONFLICT(day_utc) DO NOTHING`, day, amount, source, now.UnixMilli())
	return err
}

// OnTick records the first fresh equity sample after UTC midnight without resetting a persisted trip.
func (g *Gate) OnTick(ctx context.Context, b Balance) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	day := utcDay(now)
	if day <= g.day {
		return nil
	}
	if !fresh(now, b.Observed) || utcDay(b.Observed) != day {
		return errors.New("stale rollover balance")
	}
	n, ok := equity(b)
	if !ok {
		return errors.New("balance overflow")
	}
	if err := g.saveDay(ctx, day, n, "recorded", now); err != nil {
		return err
	}
	g.day = day
	g.fault = false
	return nil
}

// CheckDailyBreaker evaluates the 25% daily equity loss breaker on a live tick
// and durably latches it in guard_state if breached. It returns (true, nil)
// when the breaker is tripped (either previously or on this tick), and fails
// closed (true, err) on missing/stale data, missing rollover/restart opening
// balance, or database errors. Callers should cancel resting entries and block
// new exposure when tripped or errored, while continuing to protect and manage
// existing open positions.
func (g *Gate) CheckDailyBreaker(ctx context.Context, b Balance) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.halted {
		return true, nil
	}
	if g.fault {
		return true, errors.New("breaker store unavailable")
	}
	if g.db == nil {
		return true, errors.New("opening balance unavailable")
	}
	now := g.now()
	day := utcDay(now)
	if day < g.day {
		return true, errors.New("stale balance day")
	}
	var opening int64
	var tripped bool
	err := g.db.QueryRowContext(ctx, `SELECT opening_balance_micro_usdt,tripped FROM guard_state WHERE day_utc=?`, day).Scan(&opening, &tripped)
	if errors.Is(err, sql.ErrNoRows) {
		if day > g.day {
			return true, errors.New("rollover tick missing")
		}
		var hasHistory bool
		if herr := g.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM guard_state LIMIT 1)`).Scan(&hasHistory); herr != nil {
			g.fault = true
			return true, herr
		}
		if hasHistory {
			// Restarted on a new UTC day without today's opening balance: fail closed.
			return true, errors.New("opening balance unavailable")
		}
		return false, nil
	}
	if err != nil {
		g.fault = true
		return true, err
	}
	if tripped {
		return true, nil
	}
	if !fresh(now, b.Observed) || utcDay(b.Observed) != day {
		return true, errors.New("stale breaker balance")
	}
	n, ok := equity(b)
	if !ok || opening <= 0 || n < 0 || n < opening && productGE(uint64(opening-n), 4, uint64(opening), 1) {
		if _, err := g.db.ExecContext(ctx, `UPDATE guard_state SET tripped=1,tripped_at_ms=?,reason_code='daily_loss_breaker' WHERE day_utc=? AND tripped=0`, now.UnixMilli(), day); err != nil {
			g.fault = true
			return true, err
		}
		return true, nil
	}
	return false, nil
}

// Admit evaluates a proposal, denying when any required source is missing.
func (g *Gate) Admit(ctx context.Context, c Call, a Account, m Market, p Policy) Verdict {
	if bypass(c, a) {
		return management(c, a, m)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.halted {
		return deny("halted")
	}
	if g.db == nil {
		if g.conditionGate && isNewRiskEntry(c, a.Position) {
			return deny("condition_unavailable")
		}
		return deny("opening_balance_unavailable")
	}
	now := g.now()
	var medium bool
	if g.conditionGate && isNewRiskEntry(c, a.Position) {
		cond, _, tilt, err := MeasureConditionAndTilt(ctx, g.db, now, g.condCfg, g.tiltCfg)
		if err != nil {
			return deny("condition_unavailable")
		}
		if cond == Bad {
			return deny("condition_bad")
		}
		if !tilt.Until.IsZero() {
			return deny("tilt_cooldown")
		}
		medium = cond == Medium
	}
	day := utcDay(now)
	if day < g.day {
		return deny("stale_balance")
	}
	var opening int64
	var tripped bool
	read := func() error {
		var recorded int64
		var source string
		var tripAt sql.NullInt64
		var reason sql.NullString
		err := g.db.QueryRowContext(ctx, `SELECT opening_balance_micro_usdt,tripped,recorded_at_ms,source,tripped_at_ms,reason_code FROM guard_state WHERE day_utc=?`, day).Scan(&opening, &tripped, &recorded, &source, &tripAt, &reason)
		if err != nil {
			return err
		}
		switch source {
		case "recorded", "bootstrap", "reconstructed", "owner_set":
		default:
			return errors.New("invalid snapshot source")
		}
		if opening <= 0 || utcDay(time.UnixMilli(recorded)) != day || tripped != tripAt.Valid || tripped != reason.Valid || tripped && (reason.String == "" || utcDay(time.UnixMilli(tripAt.Int64)) != day) {
			return errors.New("invalid guard state")
		}
		return nil
	}
	if err := read(); errors.Is(err, sql.ErrNoRows) {
		if day > g.day {
			return deny("rollover_tick_missing")
		}
		var history bool
		if g.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events UNION ALL SELECT 1 FROM sessions UNION ALL SELECT 1 FROM llm_steps UNION ALL SELECT 1 FROM fills UNION ALL SELECT 1 FROM orders UNION ALL SELECT 1 FROM episodes UNION ALL SELECT 1 FROM daily_balances UNION ALL SELECT 1 FROM directives UNION ALL SELECT 1 FROM budget UNION ALL SELECT 1 FROM desks UNION ALL SELECT 1 FROM board UNION ALL SELECT 1 FROM verdicts UNION ALL SELECT 1 FROM ext_posts UNION ALL SELECT 1 FROM ext_class UNION ALL SELECT 1 FROM ext_calls UNION ALL SELECT 1 FROM source_cards UNION ALL SELECT 1 FROM arms UNION ALL SELECT 1 FROM experiments UNION ALL SELECT 1 FROM lessons UNION ALL SELECT 1 FROM guard_state LIMIT 1)`).Scan(&history) != nil {
			return deny("opening_balance_unavailable")
		}
		if g.source == nil {
			return deny("balance_unavailable")
		}
		source := "bootstrap"
		if history {
			var err error
			opening, err = g.source.Reconstruct(ctx)
			if err != nil {
				return deny("reconstruction_unavailable")
			}
			source = "reconstructed"
		} else {
			b, err := g.source.Balance(ctx)
			if err != nil {
				return deny("balance_unavailable")
			}
			at := g.now()
			if utcDay(at) != day || at.Before(now) || !fresh(at, b.Observed) {
				return deny("stale_balance")
			}
			var ok bool
			opening, ok = equity(b)
			if !ok {
				return deny("balance_overflow")
			}
		}
		at := g.now()
		if utcDay(at) != day || at.Before(now) || g.saveDay(ctx, day, opening, source, at) != nil || read() != nil {
			return deny("opening_balance_unavailable")
		}
	} else if err != nil {
		return deny("opening_balance_unavailable")
	}
	var future bool
	if g.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM guard_state WHERE day_utc>?)`, day).Scan(&future) != nil || future {
		return deny("breaker_state_unavailable")
	}
	if g.fault {
		return deny("breaker_store_unavailable")
	}
	if tripped {
		return deny("daily_loss_breaker")
	}
	if g.source == nil {
		return deny("balance_unavailable")
	}
	b, err := g.source.Balance(ctx)
	if err != nil {
		return deny("balance_unavailable")
	}
	at := g.now()
	if utcDay(at) != day || at.Before(now) || !fresh(at, b.Observed) {
		return deny("stale_balance")
	}
	n, ok := equity(b)
	if !ok || opening <= 0 || n < 0 || n < opening && productGE(uint64(opening-n), 4, uint64(opening), 1) {
		_, err = g.db.ExecContext(ctx, `UPDATE guard_state SET tripped=1,tripped_at_ms=?,reason_code='daily_loss_breaker' WHERE day_utc=? AND tripped=0`, at.UnixMilli(), day)
		if err != nil {
			g.fault = true
			return deny("breaker_store_unavailable")
		}
		return deny("daily_loss_breaker")
	}
	if !fresh(at, m.At) {
		return deny("stale_price")
	}
	v := check(c, a, m, p)
	if v.Allowed() && medium {
		requested := integer(c.Args["qty_lots"])
		scaled := requested / 2
		if scaled < 1 {
			return deny("condition_medium_qty_too_small")
		}
		v.Qty = scaled
	}
	return v
}
