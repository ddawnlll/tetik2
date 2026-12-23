package edge

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// schemaSQL is a copy of the approved docs/lab/004-schema.sql.
//
//go:embed schema.sql
var schemaSQL string

func openReadOnly(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("edge: open database: %w", err)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(10000)")
	if err != nil {
		return nil, fmt.Errorf("edge: open database: %w", err)
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func openWritable(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(10000)")
	if err != nil {
		return nil, fmt.Errorf("edge: open database: %w", err)
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// createEpisodes opens the episode database and creates its schema when the
// file is new.
func createEpisodes(path string) (*sql.DB, error) {
	db, err := openWritable(path)
	if err != nil {
		return nil, err
	}
	var tables int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_schema WHERE type = 'table'`).Scan(&tables); err != nil {
		db.Close()
		return nil, fmt.Errorf("edge: read episode database: %w", err)
	}
	if tables == 0 {
		if _, err := db.Exec(schemaSQL); err != nil {
			db.Close()
			return nil, fmt.Errorf("edge: create episode schema: %w", err)
		}
	}
	return db, nil
}

// digestTables lists every table in a fixed order with its primary key. The
// creation time of a run is metadata and stays out of the digest.
// sealed selects the rows that exist before the holdout is opened.
var digestTables = []struct{ name, columns, key, sealed string }{
	{"runs", "run_id, stage, plan_sha256, dataset_sha256, git_commit, params_json", "run_id", "run_id <> 3"},
	{"universe", "*", "symbol, from_ms", "1"},
	{"candidates", "*", "candidate_id", "1"},
	{"signals", "*", "signal_id", "1"},
	{"conditions", "*", "signal_id, condition_id", "1"},
	{"outcomes", "*", "signal_id", "run_id <> 3"},
	{"holdout_opens", "*", "id", "0"},
}

// Digest returns one SHA-256 over the content of an episode database.
func Digest(ctx context.Context, path string) (string, error) { return digest(ctx, path, false) }

// SealedDigest is the Digest that the database had before its holdout was opened.
func SealedDigest(ctx context.Context, path string) (string, error) { return digest(ctx, path, true) }

func digest(ctx context.Context, path string, sealed bool) (string, error) {
	db, err := openReadOnly(path)
	if err != nil {
		return "", err
	}
	defer db.Close()
	sum := sha256.New()
	for _, table := range digestTables {
		where := "1"
		if sealed {
			where = table.sealed
		}
		if err := digestTable(ctx, db, sum, table.name, `SELECT `+table.columns+` FROM `+table.name+` WHERE `+where+` ORDER BY `+table.key); err != nil {
			return "", fmt.Errorf("edge: digest %s: %w", table.name, err)
		}
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

func digestTable(ctx context.Context, db *sql.DB, sum io.Writer, name, query string) error {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return err
	}
	values, targets := make([]any, len(columns)), make([]any, len(columns))
	for i := range values {
		targets[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(targets...); err != nil {
			return err
		}
		line, err := json.Marshal(append([]any{name}, values...))
		if err != nil {
			return err
		}
		if _, err := sum.Write(append(line, '\n')); err != nil {
			return err
		}
	}
	return rows.Err()
}

// market reads the V02 dataset and hashes the rows it is given. Callers hash
// candles in primary-key order.
type market struct {
	db      *sql.DB
	candles hash.Hash
	funding []byte // funding lines, appended after all candles
}

func openMarket(path string) (*market, error) {
	db, err := openReadOnly(path)
	if err != nil {
		return nil, err
	}
	return &market{db: db, candles: sha256.New()}, nil
}

// bars returns candles with from <= open_ms < to. The archive stores inclusive
// close times; a Bar's close time is exclusive.
func (m *market) bars(ctx context.Context, symbol, interval string, step, from, to int64) ([]Bar, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT open_ms, open_e8, high_e8, low_e8, close_e8, quote_volume_e8
		FROM candles WHERE symbol = ? AND interval = ? AND open_ms >= ? AND open_ms < ? ORDER BY open_ms`, symbol, interval, from, to)
	if err != nil {
		return nil, fmt.Errorf("edge: read %s %s: %w", symbol, interval, err)
	}
	defer rows.Close()
	var out []Bar
	for rows.Next() {
		var b Bar
		if err := rows.Scan(&b.OpenMS, &b.Open, &b.High, &b.Low, &b.Close, &b.QuoteVolume); err != nil {
			return nil, fmt.Errorf("edge: read %s %s: %w", symbol, interval, err)
		}
		b.CloseMS = b.OpenMS + step
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("edge: read %s %s: %w", symbol, interval, err)
	}
	return out, nil
}

func (m *market) hashBars(symbol, interval string, bars []Bar) {
	prefix := "candle|" + symbol + "|" + interval
	var line []byte
	for _, b := range bars {
		line = append(line[:0], prefix...)
		for _, v := range [...]int64{b.OpenMS, b.Open, b.High, b.Low, b.Close, b.QuoteVolume} {
			line = strconv.AppendInt(append(line, '|'), v, 10)
		}
		m.candles.Write(append(line, '\n'))
	}
}

// hasBars reports whether any 5m candle opens in [from, to).
func (m *market) hasBars(ctx context.Context, symbol string, from, to int64) (found bool, err error) {
	err = m.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM candles WHERE symbol = ? AND interval = '5m' AND open_ms >= ? AND open_ms < ?)`, symbol, from, to).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("edge: read %s 5m: %w", symbol, err)
	}
	return found, nil
}

func (m *market) settled(ctx context.Context, symbol string, from, to int64) ([]Funding, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT funding_ms, rate_ppb FROM funding
		WHERE symbol = ? AND funding_ms >= ? AND funding_ms < ? ORDER BY funding_ms`, symbol, from, to)
	if err != nil {
		return nil, fmt.Errorf("edge: read %s funding: %w", symbol, err)
	}
	defer rows.Close()
	var out []Funding
	for rows.Next() {
		var f Funding
		if err := rows.Scan(&f.AtMS, &f.RatePPB); err != nil {
			return nil, fmt.Errorf("edge: read %s funding: %w", symbol, err)
		}
		out = append(out, f)
		m.funding = fmt.Appendf(m.funding, "funding|%s|%d|%d\n", symbol, f.AtMS, f.RatePPB)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("edge: read %s funding: %w", symbol, err)
	}
	return out, nil
}

// sha256 closes the hash over everything read so far.
func (m *market) sha256() string {
	m.candles.Write(m.funding)
	return hex.EncodeToString(m.candles.Sum(nil))
}

func (m *market) symbols(ctx context.Context) ([]string, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT DISTINCT symbol FROM candles WHERE interval = '1d' ORDER BY symbol`)
	if err != nil {
		return nil, fmt.Errorf("edge: list symbols: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var symbol string
		if err := rows.Scan(&symbol); err != nil {
			return nil, fmt.Errorf("edge: list symbols: %w", err)
		}
		if strings.HasSuffix(symbol, "USDT") {
			out = append(out, symbol)
		}
	}
	return out, rows.Err()
}

// failed lists downloads that the sync recorded as failed, as "SYMBOL month".
func (m *market) failed(ctx context.Context, dataset, interval string) ([]string, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT symbol, month FROM failures WHERE dataset = ? AND interval = ? ORDER BY symbol, month`, dataset, interval)
	if err != nil {
		return nil, fmt.Errorf("edge: read sync failures: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var symbol, month string
		if err := rows.Scan(&symbol, &month); err != nil {
			return nil, fmt.Errorf("edge: read sync failures: %w", err)
		}
		out = append(out, symbol+" "+month)
	}
	return out, rows.Err()
}

func monthOf(at int64) string { return time.UnixMilli(at).UTC().Format("2006-01") }

func minuteOf(at int64) string { return time.UnixMilli(at).UTC().Format("2006-01-02 15:04") }

type planRun struct {
	plan, data, commit string
	params             planParams
}

func readPlanRun(ctx context.Context, db *sql.DB) (planRun, error) {
	var run planRun
	var raw string
	if err := db.QueryRowContext(ctx, `SELECT plan_sha256, dataset_sha256, git_commit, params_json FROM runs WHERE stage = 'plan'`).Scan(&run.plan, &run.data, &run.commit, &raw); err != nil {
		return run, fmt.Errorf("edge: no plan run in this database: %w", err)
	}
	if err := json.Unmarshal([]byte(raw), &run.params); err != nil {
		return run, fmt.Errorf("edge: plan parameters: %w", err)
	}
	return run, nil
}

func readMembers(ctx context.Context, db *sql.DB) ([]Member, error) {
	rows, err := db.QueryContext(ctx, `SELECT symbol, from_ms, to_ms, rank, quote_volume_e8 FROM universe ORDER BY from_ms, rank`)
	if err != nil {
		return nil, fmt.Errorf("edge: read universe: %w", err)
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.Symbol, &m.FromMS, &m.ToMS, &m.Rank, &m.QuoteVolume); err != nil {
			return nil, fmt.Errorf("edge: read universe: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// WriteCounts prints the outcome-blind Stage A report of a planned database.
func WriteCounts(ctx context.Context, path string, out io.Writer) error {
	db, err := openReadOnly(path)
	if err != nil {
		return err
	}
	defer db.Close()
	digest, err := Digest(ctx, path)
	if err != nil {
		return err
	}
	run, err := readPlanRun(ctx, db)
	if err != nil {
		return err
	}
	params := run.params

	var b strings.Builder
	fmt.Fprintf(&b, `# Experiment 004 - Stage A signal counts

Generated by `+"`lab episodes counts`"+`. No fill, return or profit was computed for this report.

| | |
| --- | --- |
| episode digest | %s |
| dataset SHA-256 | %s |
| plan SHA-256 | %s |
| git commit | %s |
| daily data | %s to %s |
| fees | maker %d bps, taker %d bps |

## Universe per quarter
`, digest, run.data, run.plan, run.commit, minuteOf(params.DailyFromMS), minuteOf(params.DailyToMS), params.Fees.MakerBPS, params.Fees.TakerBPS)
	if err := writeTable(ctx, db, &b, "quarter | symbols by rank",
		`SELECT strftime('%Y-%m-%d', from_ms/1000, 'unixepoch'), group_concat(symbol, ', ') FROM (SELECT * FROM universe ORDER BY from_ms, rank) GROUP BY from_ms ORDER BY from_ms`); err != nil {
		return err
	}
	fmt.Fprintf(&b, "\n## Symbols excluded by holes in the 1d data\n\n%d cases. These would be in the universe, but more than five of the 180 days are missing.\n\n| quarter | symbol | rank without the rule | missing days |\n| --- | --- | --- | --- |\n", len(params.Excluded))
	for _, e := range params.Excluded {
		fmt.Fprintf(&b, "| %s | %s | %d | %d |\n", minuteOf(e.FromMS)[:10], e.Symbol, e.Rank, e.Days)
	}
	tables := []struct{ title, header, query string }{
		{"Signals", "setup | timeframe | split | status | reason | signals",
			`SELECT setup_id, timeframe, split, status, COALESCE(reject_reason, ''), COUNT(*) FROM signals GROUP BY 1, 2, 3, 4, 5 ORDER BY 1, 2, 3, 4, 5`},
		{"Armed signals per year", "setup | timeframe | year | armed",
			`SELECT setup_id, timeframe, strftime('%Y', decision_ms/1000, 'unixepoch'), COUNT(*) FROM signals WHERE status = 'armed' GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`},
		{"Missing conditions (all splits, rejected signals included; btc_aligned is always NULL for BTCUSDT)", "condition | timeframe | signals | NULL",
			`SELECT condition_id, timeframe, COUNT(*), SUM(value IS NULL) FROM conditions JOIN signals USING (signal_id) GROUP BY 1, 2 ORDER BY 1, 2`},
	}
	for _, table := range tables {
		fmt.Fprintf(&b, "\n## %s\n", table.title)
		if err := writeTable(ctx, db, &b, table.header, table.query); err != nil {
			return err
		}
	}

	b.WriteString("\n## Triggers without a signal\n\nCounted by the detector on everything it read, so warm-up and quarters outside the universe are included.\n\n| timeframe | reason | triggers |\n| --- | --- | --- |\n")
	for _, c := range params.Counters {
		fmt.Fprintf(&b, "| %s | %s | %d |\n", c.Timeframe, c.Reason, c.Count)
	}

	b.WriteString(`
## Planned evidence items

Upper bounds for the discovery split: every armed signal is assumed to fill. The
minimum is 50 in-items and 200 out-items.

| candidate | in-items | out-items | |
| --- | --- | --- | --- |
`)
	rows, err := db.QueryContext(ctx, `SELECT candidate_id,
		COALESCE((SELECT max_items FROM planned_items p WHERE p.setup_id = c.setup_id AND p.timeframe = c.timeframe AND p.condition_id = c.condition_id AND p.split = 'discovery' AND in_condition = 1), 0),
		COALESCE((SELECT max_items FROM planned_items p WHERE p.setup_id = c.setup_id AND p.timeframe = c.timeframe AND p.condition_id = c.condition_id AND p.split = 'discovery' AND in_condition = 0), 0)
		FROM candidates c ORDER BY setup_id, timeframe, condition_id, direction DESC`)
	if err != nil {
		return fmt.Errorf("edge: planned items: %w", err)
	}
	defer rows.Close()
	underpowered, total := 0, 0
	for rows.Next() {
		var id string
		var in, outside int
		if err := rows.Scan(&id, &in, &outside); err != nil {
			return fmt.Errorf("edge: planned items: %w", err)
		}
		note := ""
		if in < minInItems || outside < minOutItems {
			note = "UNDERPOWERED (upper bound)"
			underpowered++
		}
		total++
		fmt.Fprintf(&b, "| `%s` | %d | %d | %s |\n", strings.ReplaceAll(id, "|", " / "), in, outside, note)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("edge: planned items: %w", err)
	}
	fmt.Fprintf(&b, "\n%d of %d candidates are underpowered even at this upper bound. They stay in the family of 72.\n", underpowered, total)

	fmt.Fprintf(&b, "\n## Gaps in the 5m data\n\n%d gaps. A gap restarts all detector state of its symbol.\n\n| symbol | from (UTC) | to (UTC) | missing bars |\n| --- | --- | --- | --- |\n", len(params.Gaps))
	for _, g := range params.Gaps {
		fmt.Fprintf(&b, "| %s | %s | %s | %d |\n", g.Symbol, minuteOf(g.FromMS), minuteOf(g.ToMS), (g.ToMS-g.FromMS)/m5MS)
	}
	b.WriteString("\n## Months without funding data\n\n")
	if len(params.NoFunding) == 0 {
		b.WriteString("None.\n")
	} else {
		fmt.Fprintf(&b, "%s. `funding_extreme` is NULL where its 90-day input is too short.\n", strings.Join(params.NoFunding, ", "))
	}
	_, err = io.WriteString(out, b.String())
	return err
}

func writeTable(ctx context.Context, db *sql.DB, b *strings.Builder, header, query string) error {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("edge: report: %w", err)
	}
	defer rows.Close()
	columns := strings.Count(header, "|") + 1
	fmt.Fprintf(b, "\n| %s |\n|%s\n", header, strings.Repeat(" --- |", columns))
	cells, targets := make([]string, columns), make([]any, columns)
	for i := range cells {
		targets[i] = &cells[i]
	}
	for rows.Next() {
		if err := rows.Scan(targets...); err != nil {
			return fmt.Errorf("edge: report: %w", err)
		}
		fmt.Fprintf(b, "| %s |\n", strings.Join(cells, " | "))
	}
	return errors.Join(rows.Err())
}
