package edge

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Splits and evidence minimums fixed by docs/lab/004-plan.md. Ends are exclusive.
const (
	discoveryStartMS = 1_585_699_200_000 // 2020-04-01
	embargoStartMS   = 1_764_201_600_000 // 2025-11-27
	holdoutStartMS   = 1_764_547_200_000 // 2025-12-01
	holdoutEndMS     = 1_796_083_200_000 // 2026-12-01

	warmupMS    = 120 * dayMS
	minInItems  = 50
	minOutItems = 200
)

// splitOf returns the split of a decision time, or "" outside the experiment.
func splitOf(decisionMS int64) string {
	switch {
	case decisionMS < discoveryStartMS || decisionMS >= holdoutEndMS:
		return ""
	case decisionMS < embargoStartMS:
		return "discovery"
	case decisionMS < holdoutStartMS:
		return "embargo"
	}
	return "holdout"
}

// clusterKey is the evidence cluster: the UTC day for 1h, the ISO week for 4h.
func clusterKey(decisionMS int64, timeframe string) string {
	t := time.UnixMilli(decisionMS).UTC()
	if timeframe == "4h" {
		year, week := t.ISOWeek()
		return fmt.Sprintf("%04d-W%02d", year, week)
	}
	return t.Format(time.DateOnly)
}

var (
	timeframes       = []string{"1h", "4h"}
	familyConditions = []string{"htf_aligned", "regime_range", "regime_trend", "band_edge", "ny_ldn_hours", "vol_high", "funding_extreme", "btc_aligned", "rr_ge_2"}
)

// Candidate is one member of the pre-registered family.
type Candidate struct {
	ID, Setup, Timeframe, Condition string
	Direction                       int // +1 take, -1 skip
}

// Candidates returns the family of 72 in a fixed order.
func Candidates() []Candidate {
	var out []Candidate
	for _, setup := range []string{setupSweep, setupFVG} {
		for _, timeframe := range timeframes {
			for _, condition := range familyConditions {
				id := setup + "|" + timeframe + "|" + condition
				out = append(out, Candidate{id + "|take", setup, timeframe, condition, 1}, Candidate{id + "|skip", setup, timeframe, condition, -1})
			}
		}
	}
	return out
}

// PlanConfig is the input of one plan run.
type PlanConfig struct {
	Market, DB         string // SQLite paths
	Fees               Fees
	PlanSHA256, Commit string
	Now                time.Time
}

type counter struct {
	Timeframe string `json:"timeframe"`
	Reason    string `json:"reason"`
	Count     int    `json:"count"`
}

// dataGap is a hole in the 5m bars, [FromMS, ToMS).
type dataGap struct {
	Symbol string `json:"symbol"`
	FromMS int64  `json:"from_ms"`
	ToMS   int64  `json:"to_ms"`
}

type planParams struct {
	Fees        Fees       `json:"fees"`
	DailyFromMS int64      `json:"daily_from_ms"`
	DailyToMS   int64      `json:"daily_to_ms"`
	Counters    []counter  `json:"triggers_without_signal"`
	Gaps        []dataGap  `json:"gaps_5m"`
	NoFunding   []string   `json:"months_without_funding"`
	Excluded    []Excluded `json:"excluded_by_1d_holes"`
}

// span is a time range [from, to).
type span struct{ from, to int64 }

// memberSpans joins the adjacent quarters of each symbol.
func memberSpans(members []Member) map[string][]span {
	out := map[string][]span{}
	for _, m := range members {
		spans := out[m.Symbol]
		if n := len(spans); n > 0 && spans[n-1].to == m.FromMS {
			spans[n-1].to = m.ToMS
			continue
		}
		out[m.Symbol] = append(spans, span{m.FromMS, m.ToMS})
	}
	return out
}

// withWarmup extends every span backwards and joins the ones that then overlap,
// so that no candle is read twice.
func withWarmup(spans []span) []span {
	var out []span
	for _, s := range spans {
		s.from -= warmupMS
		if n := len(out); n > 0 && s.from <= out[n-1].to {
			out[n-1].to = s.to
			continue
		}
		out = append(out, s)
	}
	return out
}

func inside(spans []span, at int64) bool {
	return slices.ContainsFunc(spans, func(s span) bool { return at >= s.from && at < s.to })
}

// tradedMonths returns the months in which the symbol has daily candles inside
// the spans, as the part of each month from its first to its last such day.
func tradedMonths(daily []Bar, spans []span) []span {
	var out []span
	for _, d := range daily {
		if !inside(spans, d.OpenMS) {
			continue
		}
		if n := len(out); n > 0 && monthOf(out[n-1].from) == monthOf(d.OpenMS) {
			out[n-1].to = d.CloseMS
			continue
		}
		out = append(out, span{d.OpenMS, d.CloseMS})
	}
	return out
}

func readDaily(ctx context.Context, m *market) (map[string][]Bar, error) {
	if failed, err := m.failed(ctx, "klines", "1d"); err != nil {
		return nil, err
	} else if len(failed) > 0 {
		return nil, fmt.Errorf("edge: the ranking needs every 1d month, but the sync failed for: %s", strings.Join(failed, ", "))
	}
	symbols, err := m.symbols(ctx)
	if err != nil {
		return nil, err
	}
	daily := map[string][]Bar{}
	for _, symbol := range symbols {
		bars, err := m.bars(ctx, symbol, "1d", dayMS, 0, holdoutEndMS)
		if err != nil {
			return nil, err
		}
		for _, b := range bars {
			if b.OpenMS%dayMS != 0 || b.QuoteVolume < 0 {
				return nil, fmt.Errorf("edge: %s has an invalid 1d candle at %d", symbol, b.OpenMS)
			}
		}
		daily[symbol] = bars
	}
	btc := daily[btcSymbol]
	if len(btc) == 0 {
		return nil, errors.New("edge: no 1d data for BTCUSDT")
	}
	for i := 1; i < len(btc); i++ {
		if btc[i].OpenMS != btc[i-1].OpenMS+dayMS {
			return nil, fmt.Errorf("edge: 1d data for BTCUSDT is missing in %s", monthOf(btc[i-1].OpenMS+dayMS))
		}
	}
	return daily, nil
}

// Plan writes the universe, the candidate family, and every signal with its
// conditions. It reads prices only up to each decision and computes no result.
func Plan(ctx context.Context, cfg PlanConfig) error {
	if _, err := os.Stat(cfg.DB); err == nil {
		if err := refuseUsed(ctx, cfg.DB); err != nil {
			return err
		}
	}
	m, err := openMarket(cfg.Market)
	if err != nil {
		return err
	}
	defer m.db.Close()
	daily, err := readDaily(ctx, m)
	if err != nil {
		return err
	}
	volumes := make(map[string][]Daily, len(daily))
	for symbol, bars := range daily {
		for _, b := range bars {
			volumes[symbol] = append(volumes[symbol], Daily{b.OpenMS, b.QuoteVolume})
		}
	}
	members, excluded := Universe(volumes)
	if len(members) == 0 {
		return errors.New("edge: no quarter has a universe")
	}
	spans := memberSpans(members)
	if err := checkPresent(ctx, m, daily, spans); err != nil {
		return err
	}
	signals, params, err := detectAll(ctx, m, daily, spans, cfg.Fees)
	if err != nil {
		return err
	}
	params.Excluded = append(params.Excluded, excluded...)
	return writePlan(ctx, cfg, m.sha256(), members, signals, params)
}

func refuseUsed(ctx context.Context, path string) error {
	db, err := openReadOnly(path)
	if err != nil {
		return err
	}
	defer db.Close()
	var used bool
	err = db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM signals) OR EXISTS (SELECT 1 FROM runs)`).Scan(&used)
	if err != nil {
		return fmt.Errorf("edge: %s is not an episode database: %w", path, err)
	}
	if used {
		return fmt.Errorf("edge: %s already has a plan; use a new database", path)
	}
	return nil
}

// checkPresent fails when a month that Detect needs has no 5m candle at all.
// Shorter holes are data gaps: Detect restarts after them and the report lists them.
func checkPresent(ctx context.Context, m *market, daily map[string][]Bar, spans map[string][]span) error {
	missing, err := failedFor(ctx, m, spans)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return fmt.Errorf("edge: the sync failed for: %s", strings.Join(missing, ", "))
	}
	for _, symbol := range slices.Sorted(maps.Keys(spans)) {
		for _, month := range tradedMonths(daily[symbol], withWarmup(spans[symbol])) {
			found, err := m.hasBars(ctx, symbol, month.from, month.to)
			if err != nil {
				return err
			}
			if !found {
				missing = append(missing, symbol+" "+monthOf(month.from))
			}
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("edge: 5m data is missing for: %s", strings.Join(missing, ", "))
	}
	return nil
}

func detectAll(ctx context.Context, m *market, daily map[string][]Bar, spans map[string][]span, fees Fees) ([]Signal, planParams, error) {
	days := daily[btcSymbol]
	params := planParams{Fees: fees, DailyFromMS: days[0].OpenMS, DailyToMS: days[len(days)-1].CloseMS, Gaps: []dataGap{}, NoFunding: []string{}, Excluded: []Excluded{}}
	btc, err := readSpans(ctx, m, btcSymbol, withWarmup(spans[btcSymbol]))
	if err != nil {
		return nil, params, err
	}
	var signals []Signal
	counts := map[counter]int{}
	for _, symbol := range slices.Sorted(maps.Keys(daily)) {
		m.hashBars(symbol, "1d", daily[symbol])
		if len(spans[symbol]) == 0 {
			continue
		}
		wide, bars := withWarmup(spans[symbol]), btc
		if symbol != btcSymbol {
			if bars, err = readSpans(ctx, m, symbol, wide); err != nil {
				return nil, params, err
			}
		}
		m.hashBars(symbol, "5m", bars)
		params.Gaps = append(params.Gaps, findGaps(symbol, daily[symbol], bars, wide)...)
		var settled []Funding
		for _, s := range wide {
			part, err := m.settled(ctx, symbol, s.from, s.to)
			if err != nil {
				return nil, params, err
			}
			settled = append(settled, part...)
		}
		funded := map[string]bool{}
		for _, f := range settled {
			funded[monthOf(f.AtMS)] = true
		}
		for _, month := range tradedMonths(daily[symbol], wide) {
			if name := monthOf(month.from); !funded[name] {
				params.NoFunding = append(params.NoFunding, symbol+" "+name)
			}
		}

		in := Input{Symbol: symbol, M5: bars, Funding: settled, BTC5: btc}
		for _, timeframe := range timeframes {
			detected, triggers, err := Detect(in, timeframe, fees)
			if err != nil {
				return nil, params, fmt.Errorf("%s %s: %w", symbol, timeframe, err)
			}
			for reason, n := range triggers {
				counts[counter{Timeframe: timeframe, Reason: reason}] += n
			}
			for _, s := range detected {
				if inside(spans[symbol], s.DecisionMS) && splitOf(s.DecisionMS) != "" {
					signals = append(signals, s)
				}
			}
		}
	}
	for c, n := range counts {
		c.Count = n
		params.Counters = append(params.Counters, c)
	}
	slices.SortFunc(params.Counters, func(a, b counter) int {
		return cmp.Or(cmp.Compare(a.Timeframe, b.Timeframe), cmp.Compare(a.Reason, b.Reason))
	})
	slices.SortFunc(signals, func(a, b Signal) int {
		return cmp.Or(cmp.Compare(a.DecisionMS, b.DecisionMS), cmp.Compare(a.Symbol, b.Symbol), cmp.Compare(a.Setup, b.Setup),
			cmp.Compare(a.Timeframe, b.Timeframe), cmp.Compare(a.Side, b.Side))
	})
	return signals, params, nil
}

func failedFor(ctx context.Context, m *market, spans map[string][]span) ([]string, error) {
	var out []string
	for _, kind := range []struct{ dataset, interval string }{{"klines", "5m"}, {"funding", ""}} {
		failed, err := m.failed(ctx, kind.dataset, kind.interval)
		if err != nil {
			return nil, err
		}
		for _, f := range failed {
			if symbol, _, _ := strings.Cut(f, " "); len(spans[symbol]) > 0 {
				out = append(out, f)
			}
		}
	}
	return out, nil
}

func readSpans(ctx context.Context, m *market, symbol string, spans []span) ([]Bar, error) {
	var out []Bar
	for _, s := range spans {
		bars, err := m.bars(ctx, symbol, "5m", m5MS, s.from, s.to)
		if err != nil {
			return nil, err
		}
		out = append(out, bars...)
	}
	return out, nil
}

// findGaps lists the missing 5m bars between the first and the last day that
// the symbol traded in each span, both ends included.
func findGaps(symbol string, daily, bars []Bar, spans []span) []dataGap {
	var out []dataGap
	for _, s := range spans {
		from, to := int64(-1), int64(-1)
		for _, d := range daily {
			if d.OpenMS >= s.from && d.OpenMS < s.to {
				if from < 0 {
					from = d.OpenMS
				}
				to = d.CloseMS
			}
		}
		next := from
		for _, b := range bars {
			if b.OpenMS < s.from || b.OpenMS >= s.to {
				continue
			}
			if b.OpenMS > next {
				out = append(out, dataGap{symbol, next, b.OpenMS})
			}
			next = b.CloseMS
		}
		if next < to {
			out = append(out, dataGap{symbol, next, to})
		}
	}
	return out
}

func writePlan(ctx context.Context, cfg PlanConfig, datasetHash string, members []Member, signals []Signal, params planParams) error {
	encoded, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("edge: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(cfg.DB), 0o755); err != nil {
		return fmt.Errorf("edge: %w", err)
	}
	db, err := createEpisodes(cfg.DB)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("edge: write plan: %w", err)
	}
	defer tx.Rollback()
	const runID = 1
	if _, err := tx.ExecContext(ctx, `INSERT INTO runs VALUES (?, 'plan', ?, ?, ?, ?, ?)`, runID, cfg.PlanSHA256, datasetHash, cfg.Commit, string(encoded), cfg.Now.UnixMilli()); err != nil {
		return fmt.Errorf("edge: write run: %w", err)
	}
	for _, m := range members {
		if _, err := tx.ExecContext(ctx, `INSERT INTO universe VALUES (?, ?, ?, ?, ?)`, m.Symbol, m.FromMS, m.ToMS, m.Rank, m.QuoteVolume); err != nil {
			return fmt.Errorf("edge: write universe: %w", err)
		}
	}
	for _, c := range Candidates() {
		if _, err := tx.ExecContext(ctx, `INSERT INTO candidates VALUES (?, ?, ?, ?, ?)`, c.ID, c.Setup, c.Timeframe, c.Condition, c.Direction); err != nil {
			return fmt.Errorf("edge: write candidates: %w", err)
		}
	}
	if err := writeSignals(ctx, tx, runID, signals); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("edge: write plan: %w", err)
	}
	return nil
}

func writeSignals(ctx context.Context, tx *sql.Tx, runID int, signals []Signal) error {
	signal, err := tx.PrepareContext(ctx, `INSERT INTO signals VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("edge: write signals: %w", err)
	}
	defer signal.Close()
	condition, err := tx.PrepareContext(ctx, `INSERT INTO conditions VALUES (?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("edge: write conditions: %w", err)
	}
	defer condition.Close()
	for i, s := range signals {
		status, reason := "armed", any(nil)
		if s.RejectReason != "" {
			status, reason = "rejected", s.RejectReason
		}
		if _, err := signal.ExecContext(ctx, i+1, runID, s.Symbol, s.Setup, s.Timeframe, s.Side, s.DecisionMS, s.ExpiresMS,
			clusterKey(s.DecisionMS, s.Timeframe), splitOf(s.DecisionMS), s.Entry, s.Stop, s.Target, s.ATR, status, reason, s.EvidenceJSON); err != nil {
			return fmt.Errorf("edge: write signal %s %s %d: %w", s.Symbol, s.Setup, s.DecisionMS, err)
		}
		for _, c := range s.Conditions {
			var value, input any
			if c.Value != nil {
				input = c.InputMS
				value = 0
				if *c.Value {
					value = 1
				}
			}
			if _, err := condition.ExecContext(ctx, i+1, c.ID, value, input); err != nil {
				return fmt.Errorf("edge: write condition %s of signal %d: %w", c.ID, i+1, err)
			}
		}
	}
	return nil
}
