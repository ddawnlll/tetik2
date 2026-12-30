package edge

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"slices"
	"strings"
	"time"
)

// Fill and cost rules fixed by docs/lab/004-plan.md, "Fills and costs".
const (
	timeExitBars   = 24 // setup bars
	throughDivisor = 10_000
	slipBTCBPS     = 2
	slipAltBPS     = 5
	ppm            = int64(1_000_000)

	fundingStepMS = 8 * hourMS // the longest settlement interval
)

// Costs are the rates of one settle run.
type Costs struct{ MakerBPS, TakerBPS, SlipBTCBPS, SlipAltBPS int64 }

// Outcome is the simulated result of one armed signal. R values are parts per
// million of the initial risk. Costs are positive when paid.
type Outcome struct {
	Fill                                  string // filled, expired, overlap, no_data
	OpenedMS, ClosedMS, Exit              int64
	ExitReason                            string // target, stop, time
	GrossPPM, FeePPM, SlipPPM, FundingPPM int64
	MAEPPM, MFEPPM                        int64
}

func setupStep(timeframe string) (int64, error) {
	switch timeframe {
	case "1h":
		return hourMS, nil
	case "4h":
		return 4 * hourMS, nil
	}
	return 0, fmt.Errorf("edge: unknown timeframe %q", timeframe)
}

// ratio is a*b/d rounded down, or up when up is set. b and d are positive.
func ratio(a, b, d int64, up bool) (int64, error) {
	if b <= 0 || d <= 0 || a == math.MinInt64 {
		return 0, errors.New("edge: invalid ratio")
	}
	hi, lo := bits.Mul64(uint64(max(a, -a)), uint64(b))
	if hi >= uint64(d) {
		return 0, errors.New("edge: ratio out of range")
	}
	quotient, rest := bits.Div64(hi, lo, uint64(d))
	if quotient >= math.MaxInt64 {
		return 0, errors.New("edge: ratio out of range")
	}
	out := int64(quotient)
	if rest > 0 && (a > 0) == up {
		out++ // away from zero: a cost rounds up, a loss rounds down
	}
	if a < 0 {
		out = -out
	}
	return out, nil
}

// Settle simulates one armed signal on 5m bars. It is pessimistic whenever a
// bar is ambiguous: the entry needs a trade 1 bp through the limit, only the
// stop can trigger in the fill bar, and the stop wins over the target. A
// missing bar between the decision and the exit gives no_data. Overlap with
// other trades is decided by settleGroup.
//
// MAE and MFE leave out what is ambiguous in the good direction: the favourable
// side of the fill bar and of a stop bar.
func Settle(s Signal, m5 []Bar, funding []Funding, c Costs) (Outcome, error) {
	out, _, err := settle(s, m5, funding, c)
	return out, err
}

// position is the time in which a trade may be open. from is -1 when the entry
// is not known to have filled.
type position struct{ from, to int64 }

func settle(s Signal, m5 []Bar, funding []Funding, c Costs) (Outcome, position, error) {
	none := position{from: -1}
	fail := func(err error) (Outcome, position, error) { return Outcome{}, none, err }
	step, err := setupStep(s.Timeframe)
	if err != nil {
		return fail(err)
	}
	side := slices.Index(sideNames[:], s.Side)
	if side < 0 {
		return fail(fmt.Errorf("edge: unknown side %q", s.Side))
	}
	if min(c.MakerBPS, c.TakerBPS, c.SlipBTCBPS, c.SlipAltBPS) < 0 || max(c.MakerBPS, c.TakerBPS, c.SlipBTCBPS, c.SlipAltBPS) > maxFeeBPS {
		return fail(errors.New("edge: costs out of range"))
	}
	sign := signs[side]
	entry, stop, target := sign*s.Entry, sign*s.Stop, sign*s.Target
	risk := entry - stop
	if s.RejectReason != "" || min(s.Entry, s.Stop, s.Target) <= 0 || max(s.Entry, s.Stop, s.Target) > maxPrice || risk <= 0 || target <= entry || s.ExpiresMS <= s.DecisionMS {
		return fail(fmt.Errorf("edge: %s %d cannot be settled", s.Symbol, s.DecisionMS))
	}

	start, _ := slices.BinarySearchFunc(m5, s.DecisionMS, func(b Bar, at int64) int { return cmp.Compare(b.OpenMS, at) })
	next, opened := s.DecisionMS, int64(-1)
	worst, best := entry, entry
	exit, reason := int64(0), ""
	for _, raw := range m5[start:] {
		if opened < 0 && next >= s.ExpiresMS {
			return Outcome{Fill: "expired"}, none, nil
		}
		if raw.OpenMS != next {
			break
		}
		next = raw.CloseMS
		bar := raw.view(side)
		filling := false
		if opened < 0 {
			if throughDivisor*(entry-bar.Low) < s.Entry {
				continue
			}
			opened, filling = raw.OpenMS, true
		}
		switch {
		case !filling && raw.OpenMS >= opened+timeExitBars*step:
			exit, reason = bar.Open, "time"
		case bar.Low <= stop:
			exit, reason = min(stop, bar.Open), "stop"
		case !filling && bar.High >= target:
			exit, reason = target, "target"
			worst = min(worst, bar.Low)
		default:
			worst = min(worst, bar.Low)
			if !filling {
				best = max(best, bar.High)
			}
			continue
		}
		worst, best = min(worst, exit), max(best, exit)
		out, err := cost(s, c, funding, outcomePath{opened, raw.OpenMS, entry, exit, worst, best, risk, sign, reason})
		// The time inside a bar is unknown, so a stop or target keeps the trade
		// open until the end of its bar.
		held := position{opened, raw.CloseMS}
		if reason == "time" {
			held.to = raw.OpenMS
		}
		return out, held, err
	}
	if opened < 0 {
		if next >= s.ExpiresMS {
			return Outcome{Fill: "expired"}, none, nil
		}
		return Outcome{Fill: "no_data"}, none, nil
	}
	// The trade was open when the data ended. Its exit is unknown, so it may be
	// open until the time exit.
	return Outcome{Fill: "no_data"}, position{opened, opened + timeExitBars*step}, nil
}

// outcomePath is a finished trade in the side's view.
type outcomePath struct {
	opened, closed, entry, exit, worst, best, risk, sign int64
	reason                                               string
}

func cost(s Signal, c Costs, funding []Funding, p outcomePath) (Outcome, error) {
	price := p.sign * p.exit
	slip, exitFee := c.SlipAltBPS, c.TakerBPS
	if s.Symbol == btcSymbol {
		slip = c.SlipBTCBPS
	}
	if p.reason == "target" {
		slip, exitFee = 0, c.MakerBPS
	}
	rates := int64(0)
	for _, f := range funding {
		if at := settledAt(f); at > p.opened && at <= p.closed {
			rates += f.RatePPB
		}
	}
	out := Outcome{Fill: "filled", OpenedMS: p.opened, ClosedMS: p.closed, Exit: price, ExitReason: p.reason}
	var errs [6]error
	out.GrossPPM, errs[0] = ratio(p.exit-p.entry, ppm, p.risk, false)
	out.FeePPM, errs[1] = ratio(c.MakerBPS*s.Entry+exitFee*price, ppm/bpsUnit, p.risk, true)
	out.SlipPPM, errs[2] = ratio(slip*price, ppm/bpsUnit, p.risk, true)
	// The rate is in ppb, so ppm of R is rate x entry / (1000 R).
	out.FundingPPM, errs[3] = ratio(p.sign*rates, s.Entry, 1000*p.risk, true)
	out.MAEPPM, errs[4] = ratio(p.entry-p.worst, ppm, p.risk, true)
	out.MFEPPM, errs[5] = ratio(p.best-p.entry, ppm, p.risk, false)
	return out, errors.Join(errs[:]...)
}

// settledAt is the nominal settlement time. The archive stamps many
// settlements a few milliseconds late.
func settledAt(f Funding) int64 { return f.AtMS / minuteMS * minuteMS }

// fundingKnown reports whether no settlement can be missing between opened and
// closed: the rates around the trade are never more than eight hours apart, and
// none of these steps is longer than both the step before and after it. Two lost
// settlements with one between them look like a change of the interval and are
// not found.
func fundingKnown(settled []Funding, opened, closed int64) bool {
	previous := int64(-1)
	for i, f := range settled {
		at := settledAt(f)
		if at > opened && (previous < 0 || at-previous > fundingStepMS) {
			return false
		}
		// A step longer than both of its neighbours has lost a settlement. When a
		// contract changes its interval, one neighbour is as long.
		if at > opened && i >= 2 && i+1 < len(settled) &&
			at-previous > previous-settledAt(settled[i-2]) && at-previous > settledAt(settled[i+1])-at {
			return false
		}
		if at > closed {
			return true
		}
		previous = at
	}
	return previous >= 0 && previous+fundingStepMS > closed
}

// settleGroup settles all armed signals of one symbol, setup and timeframe,
// given in decision order. An entry that fills earlier blocks a later one, so
// overlap is decided in the order of the fills, not of the decisions. A trade
// that runs into missing data has no result, but it blocks like any other.
func settleGroup(signals []Signal, m5 []Bar, funding []Funding, c Costs) ([]Outcome, error) {
	out, held := make([]Outcome, len(signals)), make([]position, len(signals))
	var opened []int
	for i, s := range signals {
		var err error
		if out[i], held[i], err = settle(s, m5, funding, c); err != nil {
			return nil, err
		}
		if held[i].from >= 0 {
			opened = append(opened, i)
		}
	}
	slices.SortStableFunc(opened, func(a, b int) int { return cmp.Compare(held[a].from, held[b].from) })
	var trades []position
	openAt := func(at int64, filling bool) bool {
		return slices.ContainsFunc(trades, func(p position) bool {
			return at < p.to && (at > p.from || filling && at == p.from)
		})
	}
	for _, i := range opened {
		if openAt(signals[i].DecisionMS, false) || openAt(held[i].from, true) {
			out[i] = Outcome{Fill: "overlap"}
			continue
		}
		trades = append(trades, held[i])
	}
	for i, s := range signals {
		if held[i].from < 0 && openAt(s.DecisionMS, false) {
			out[i] = Outcome{Fill: "overlap"}
		}
	}
	return out, nil
}

// settleWindow is the range of 5m bars that discovery signals can need. It never
// reaches into the holdout: a trade that would is left without data.
func settleWindow(signals []Signal) (from, to int64) {
	from, to = neededBars(signals)
	return from, min(to, holdoutStartMS)
}

func neededBars(signals []Signal) (from, to int64) {
	from = math.MaxInt64
	for _, s := range signals {
		step := hourMS
		if s.Timeframe == "4h" {
			step *= 4
		}
		from, to = min(from, s.DecisionMS), max(to, s.ExpiresMS+timeExitBars*step)
	}
	return from, to
}

// fundingEnd is one day after the last bar, because fundingKnown needs the rates
// after a trade. It stays out of the holdout.
func fundingEnd(to int64) int64 { return min(to+dayMS, holdoutStartMS) }

// SettleConfig is the input of one settle run.
type SettleConfig struct {
	Market, DB         string
	Split              string
	Fees               Fees
	PlanSHA256, Commit string
	Now                time.Time
}

type settleParams struct {
	Split          string `json:"split"`
	Costs          Costs  `json:"costs"`
	UnknownFunding int    `json:"trades_with_unknown_funding"`
}

type storedSignal struct {
	id int64
	Signal
}

// SettleAll writes the outcome of every armed discovery signal in one
// transaction. No other split is accepted.
func SettleAll(ctx context.Context, cfg SettleConfig) error {
	if cfg.Split != "discovery" {
		return fmt.Errorf("edge: only the discovery split can be settled, not %q", cfg.Split)
	}
	signals, err := readyToSettle(ctx, cfg)
	if err != nil {
		return err
	}
	params := settleParams{Split: cfg.Split, Costs: Costs{cfg.Fees.MakerBPS, cfg.Fees.TakerBPS, slipBTCBPS, slipAltBPS}}
	outcomes, data, err := settleSignals(ctx, cfg.Market, signals, &params, settleWindow)
	if err != nil {
		return err
	}
	return writeOutcomes(ctx, cfg, 2, data, signals, outcomes, params, nil)
}

// settleSignals settles signals of one split and returns the outcomes with the
// hash of the prices it read.
func settleSignals(ctx context.Context, marketPath string, signals []storedSignal, params *settleParams, window func([]Signal) (int64, int64)) (map[int64]Outcome, string, error) {
	m, err := openMarket(marketPath)
	if err != nil {
		return nil, "", err
	}
	defer m.db.Close()
	outcomes := map[int64]Outcome{}
	slices.SortStableFunc(signals, func(a, b storedSignal) int { return cmp.Compare(a.Symbol, b.Symbol) })
	for symbolSignals := range chunksBy(signals, func(s storedSignal) string { return s.Symbol }) {
		var plain []Signal
		for _, s := range symbolSignals {
			plain = append(plain, s.Signal)
		}
		symbol := plain[0].Symbol
		from, to := window(plain)
		bars, err := m.bars(ctx, symbol, "5m", m5MS, from, to)
		if err != nil {
			return nil, "", err
		}
		if err := checkBars(symbol, bars); err != nil {
			return nil, "", err
		}
		m.hashBars(symbol, "5m", bars)
		ratesEnd := fundingEnd(to)
		if params.Split == "holdout" {
			ratesEnd = to + dayMS
		}
		settled, err := m.settled(ctx, symbol, from-dayMS, ratesEnd)
		if err != nil {
			return nil, "", err
		}
		slices.SortStableFunc(symbolSignals, func(a, b storedSignal) int {
			return cmp.Or(cmp.Compare(a.Setup, b.Setup), cmp.Compare(a.Timeframe, b.Timeframe))
		})
		for group := range chunksBy(symbolSignals, func(s storedSignal) string { return s.Setup + s.Timeframe }) {
			plain = plain[:0]
			for _, s := range group {
				plain = append(plain, s.Signal)
			}
			results, err := settleGroup(plain, bars, settled, params.Costs)
			if err != nil {
				return nil, "", err
			}
			for i, o := range results {
				if o.Fill == "filled" && !fundingKnown(settled, o.OpenedMS, o.ClosedMS) {
					params.UnknownFunding++
					o = Outcome{Fill: "no_data"}
				}
				outcomes[group[i].id] = o
			}
		}
	}
	return outcomes, m.sha256(), nil
}

// chunksBy yields runs of equal keys.
func chunksBy(signals []storedSignal, key func(storedSignal) string) func(func([]storedSignal) bool) {
	return func(yield func([]storedSignal) bool) {
		for len(signals) > 0 {
			n := 1
			for n < len(signals) && key(signals[n]) == key(signals[0]) {
				n++
			}
			if !yield(signals[:n]) {
				return
			}
			signals = signals[n:]
		}
	}
}

// readyToSettle checks that the database holds exactly this plan without outcomes and
// returns its armed discovery signals in decision order.
func readyToSettle(ctx context.Context, cfg SettleConfig) ([]storedSignal, error) {
	db, err := openReadOnly(cfg.DB)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	run, err := readPlanRun(ctx, db)
	if err != nil {
		return nil, err
	}
	if run.plan != cfg.PlanSHA256 {
		return nil, errors.New("edge: the signals belong to another plan file")
	}
	if run.params.Fees != cfg.Fees {
		return nil, errors.New("edge: the fees changed since the plan run")
	}
	var used bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM outcomes) OR EXISTS (SELECT 1 FROM runs WHERE stage = 'settle')`).Scan(&used); err != nil {
		return nil, fmt.Errorf("edge: read outcomes: %w", err)
	}
	if used {
		return nil, errors.New("edge: this database is already settled")
	}
	return armedSignals(ctx, db, "discovery")
}

// SettledRun returns the plan hash of the settle run, or an error when the
// database has none.
func SettledRun(ctx context.Context, path string) (string, error) {
	db, err := openReadOnly(path)
	if err != nil {
		return "", err
	}
	defer db.Close()
	var plan string
	if err := db.QueryRowContext(ctx, `SELECT plan_sha256 FROM runs WHERE stage = 'settle'`).Scan(&plan); err != nil {
		return "", fmt.Errorf("edge: no settle run in this database: %w", err)
	}
	return plan, nil
}

// writeOutcomes stores one settle run in one transaction. before runs first in
// the same transaction.
func writeOutcomes(ctx context.Context, cfg SettleConfig, runID int, datasetHash string, signals []storedSignal, outcomes map[int64]Outcome, params settleParams, before func(*sql.Tx) error) error {
	encoded, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("edge: %w", err)
	}
	db, err := openWritable(cfg.DB)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("edge: write outcomes: %w", err)
	}
	defer tx.Rollback()
	if before != nil {
		if err := before(tx); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO runs VALUES (?, 'settle', ?, ?, ?, ?, ?)`, runID, cfg.PlanSHA256, datasetHash, cfg.Commit, string(encoded), cfg.Now.UnixMilli()); err != nil {
		return fmt.Errorf("edge: write run: %w", err)
	}
	insert, err := tx.PrepareContext(ctx, `INSERT INTO outcomes (signal_id, run_id, fill, opened_ms, closed_ms, exit_e8, exit_reason, gross_r_ppm, fee_r_ppm, slip_r_ppm, funding_r_ppm, mae_r_ppm, mfe_r_ppm)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("edge: write outcomes: %w", err)
	}
	defer insert.Close()
	for _, s := range signals {
		o, ok := outcomes[s.id]
		if !ok {
			return fmt.Errorf("edge: signal %d has no outcome", s.id)
		}
		values := make([]any, 10) // NULL unless filled
		if o.Fill == "filled" {
			values = []any{o.OpenedMS, o.ClosedMS, o.Exit, o.ExitReason, o.GrossPPM, o.FeePPM, o.SlipPPM, o.FundingPPM, o.MAEPPM, o.MFEPPM}
		}
		if _, err := insert.ExecContext(ctx, append([]any{s.id, runID, o.Fill}, values...)...); err != nil {
			return fmt.Errorf("edge: write outcome of signal %d: %w", s.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("edge: write outcomes: %w", err)
	}
	return nil
}

func armedSignals(ctx context.Context, db *sql.DB, split string) ([]storedSignal, error) {
	rows, err := db.QueryContext(ctx, `SELECT signal_id, symbol, setup_id, timeframe, side, decision_ms, expires_ms, entry_e8, stop_e8, target_e8, atr_e8, evidence_json
		FROM signals WHERE status = 'armed' AND split = ? ORDER BY decision_ms, signal_id`, split)
	if err != nil {
		return nil, fmt.Errorf("edge: read signals: %w", err)
	}
	defer rows.Close()
	var out []storedSignal
	for rows.Next() {
		var s storedSignal
		if err := rows.Scan(&s.id, &s.Symbol, &s.Setup, &s.Timeframe, &s.Side, &s.DecisionMS, &s.ExpiresMS, &s.Entry, &s.Stop, &s.Target, &s.ATR, &s.EvidenceJSON); err != nil {
			return nil, fmt.Errorf("edge: read signals: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// StageAGates are the gate results that the database itself cannot show.
type StageAGates struct {
	SameDigest        string // yes, no, or not checked
	TruncationChecked int
	TruncationFailed  []string
	Charts            int
}

// WriteStageA prints counts and gates only. Stage B has not passed, so the
// report says nothing about results.
func WriteStageA(ctx context.Context, path string, gates StageAGates, out interface{ WriteString(string) (int, error) }) error {
	digest, err := Digest(ctx, path)
	if err != nil {
		return err
	}
	db, err := openReadOnly(path)
	if err != nil {
		return err
	}
	defer db.Close()
	run, err := readPlanRun(ctx, db)
	if err != nil {
		return err
	}
	var data, raw string
	if err := db.QueryRowContext(ctx, `SELECT dataset_sha256, params_json FROM runs WHERE stage = 'settle'`).Scan(&data, &raw); err != nil {
		return fmt.Errorf("edge: no settle run in this database: %w", err)
	}
	var params settleParams
	if err := json.Unmarshal([]byte(raw), &params); err != nil {
		return fmt.Errorf("edge: settle parameters: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `# Experiment 004 - Stage A

Generated by `+"`lab episodes settle`"+`. Counts and gates only. No result is shown before Stage B passes.

| | |
| --- | --- |
| episode digest | %s |
| price data of the settle run, SHA-256 | %s |
| plan SHA-256 | %s |
| split | %s |
| costs | maker %d bps, taker %d bps, slippage %d bps for BTCUSDT and %d bps for others |

## Signals by fill type
`, digest, data, run.plan, params.Split, params.Costs.MakerBPS, params.Costs.TakerBPS, params.Costs.SlipBTCBPS, params.Costs.SlipAltBPS)
	if err := writeTable(ctx, db, &b, "setup | timeframe | fill | signals",
		`SELECT setup_id, timeframe, fill, COUNT(*) FROM outcomes JOIN signals USING (signal_id) GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`); err != nil {
		return err
	}
	fmt.Fprintf(&b, "\n%d of the no_data signals were filled, but a funding rate around the trade is missing.\n\n## Trades by exit reason\n", params.UnknownFunding)
	if err := writeTable(ctx, db, &b, "exit | trades", `SELECT exit_reason, COUNT(*) FROM outcomes WHERE fill = 'filled' GROUP BY 1 ORDER BY 1`); err != nil {
		return err
	}
	truncation := fmt.Sprintf("%d of %d random signals are identical", gates.TruncationChecked-len(gates.TruncationFailed), gates.TruncationChecked)
	for _, failed := range gates.TruncationFailed {
		truncation += "; DIFFERENT: " + failed
	}
	fmt.Fprintf(&b, `
## Gates

| gate | status |
| --- | --- |
| two builds give the same digest | %s |
| rebuilding from data cut at the decision | %s |
| %d charts checked by eye | waiting for the owner, see var/lab/review/index.html |
| missing inputs are NULL and gaps are listed | %d gaps, see 004-counts.md |
`, gates.SameDigest, truncation, gates.Charts, len(run.params.Gaps))
	_, err = out.WriteString(b.String())
	return err
}
