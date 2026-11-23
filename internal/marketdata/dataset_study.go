package marketdata

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
)

const dayMS int64 = 86_400_000
const ppbPerBP int64 = 100_000

type dayLabel struct {
	dayMS        int64
	refCloseE8   int64
	closeE8      int64
	highE8       int64
	retPPB       int64
	excursionPPB int64
	up20         bool
	up40         bool
	complete     bool
}

type monthRate struct {
	Month        string `json:"month"`
	Days         int64  `json:"days"`
	CompleteDays int64  `json:"complete_days"`
	Up20         int64  `json:"up20"`
	Up40         int64  `json:"up40"`
	Up20PPM      int64  `json:"up20_ppm"`
	Up40PPM      int64  `json:"up40_ppm"`
}

type baseRateReport struct {
	Days         int64       `json:"days"`
	CompleteDays int64       `json:"complete_days"`
	Up20         int64       `json:"up20"`
	Up40         int64       `json:"up40"`
	Up20PPM      int64       `json:"up20_ppm"`
	Up40PPM      int64       `json:"up40_ppm"`
	Months       []monthRate `json:"months"`
}

func aggregateDays(store *datasetStore, interval string) (int64, error) {
	step, err := intervalMS(interval)
	if err != nil {
		return 0, err
	}
	expected := dayMS / step
	result, err := store.db.Exec(`WITH ranked AS (
        SELECT symbol,
               (open_ms / ?2) * ?2 AS day_ms,
               open_ms, open_e8, high_e8, low_e8, close_e8,
               quote_volume_e8, trades,
               ROW_NUMBER() OVER (
                   PARTITION BY symbol, (open_ms / ?2) ORDER BY open_ms
               ) AS first_rn,
               ROW_NUMBER() OVER (
                   PARTITION BY symbol, (open_ms / ?2) ORDER BY open_ms DESC
               ) AS last_rn,
               COUNT(*) OVER (PARTITION BY symbol, (open_ms / ?2)) AS candles
        FROM candles
        WHERE interval = ?1
    )
    INSERT OR REPLACE INTO days (
        symbol, interval, day_ms, open_e8, high_e8, low_e8, close_e8,
        quote_volume_e8, trades, candles, complete
    )
    SELECT symbol, ?1, day_ms,
           MAX(CASE WHEN first_rn = 1 THEN open_e8 END),
           MAX(high_e8),
           MIN(low_e8),
           MAX(CASE WHEN last_rn = 1 THEN close_e8 END),
           SUM(quote_volume_e8),
           SUM(trades),
           MAX(candles),
           CASE WHEN MAX(candles) >= ?3 THEN 1 ELSE 0 END
    FROM ranked
    GROUP BY symbol, day_ms`, interval, dayMS, expected)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

type storedDay struct {
	symbol   string
	dayMS    int64
	closeE8  int64
	highE8   int64
	complete bool
}

func buildLabels(store *datasetStore, interval string, cfg labelConfig) (int, error) {
	upPPB := cfg.upBP * ppbPerBP
	bigPPB := cfg.bigBP * ppbPerBP
	rows, err := store.db.Query(`SELECT symbol, day_ms, close_e8, high_e8, complete
        FROM days WHERE interval = ? ORDER BY symbol, day_ms`, interval)
	if err != nil {
		return 0, err
	}
	var days []storedDay
	for rows.Next() {
		var day storedDay
		var complete int64
		if err := rows.Scan(&day.symbol, &day.dayMS, &day.closeE8, &day.highE8, &complete); err != nil {
			rows.Close()
			return 0, err
		}
		day.complete = complete != 0
		days = append(days, day)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	var labels []struct {
		symbol string
		value  dayLabel
	}
	currentSymbol := ""
	var previousClose *int64
	for _, day := range days {
		if day.symbol != currentSymbol {
			currentSymbol = day.symbol
			previousClose = nil
		}
		if previousClose != nil {
			excursion := ratioPPB(day.highE8, *previousClose)
			labels = append(labels, struct {
				symbol string
				value  dayLabel
			}{
				symbol: day.symbol,
				value: dayLabel{
					dayMS: day.dayMS, refCloseE8: *previousClose, closeE8: day.closeE8,
					highE8: day.highE8, retPPB: ratioPPB(day.closeE8, *previousClose),
					excursionPPB: excursion, up20: excursion >= upPPB,
					up40: excursion >= bigPPB, complete: day.complete,
				},
			})
		}
		value := day.closeE8
		previousClose = &value
	}

	tx, err := store.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	insert, err := tx.Prepare(`INSERT OR REPLACE INTO labels (
        symbol, interval, day_ms, ref_close_e8, close_e8, high_e8,
        ret_ppb, excursion_ppb, up20, up40, complete
    ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return 0, err
	}
	for _, label := range labels {
		value := label.value
		if _, err := insert.Exec(label.symbol, interval, value.dayMS, value.refCloseE8,
			value.closeE8, value.highE8, value.retPPB, value.excursionPPB,
			boolInt(value.up20), boolInt(value.up40), boolInt(value.complete)); err != nil {
			insert.Close()
			return 0, err
		}
	}
	insert.Close()
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(labels), nil
}

func boolInt(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

func readBaseRate(store *datasetStore, interval string) (baseRateReport, error) {
	var report baseRateReport
	if err := store.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(complete), 0),
        COALESCE(SUM(up20), 0), COALESCE(SUM(up40), 0)
        FROM labels WHERE interval = ?`, interval).Scan(
		&report.Days, &report.CompleteDays, &report.Up20, &report.Up40); err != nil {
		return baseRateReport{}, err
	}
	report.Up20PPM = ppm(report.Up20, report.Days)
	report.Up40PPM = ppm(report.Up40, report.Days)
	report.Months = []monthRate{}
	rows, err := store.db.Query(`SELECT strftime('%Y-%m', day_ms / 1000, 'unixepoch') AS month,
        COUNT(*), COALESCE(SUM(complete), 0), COALESCE(SUM(up20), 0),
        COALESCE(SUM(up40), 0)
        FROM labels WHERE interval = ?
        GROUP BY month ORDER BY month`, interval)
	if err != nil {
		return baseRateReport{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var entry monthRate
		if err := rows.Scan(&entry.Month, &entry.Days, &entry.CompleteDays, &entry.Up20, &entry.Up40); err != nil {
			return baseRateReport{}, err
		}
		entry.Up20PPM = ppm(entry.Up20, entry.Days)
		entry.Up40PPM = ppm(entry.Up40, entry.Days)
		report.Months = append(report.Months, entry)
	}
	return report, rows.Err()
}

func ppm(part, whole int64) int64 {
	if whole <= 0 {
		return 0
	}
	value := big.NewInt(part)
	value.Mul(value, big.NewInt(1_000_000))
	value.Div(value, big.NewInt(whole))
	if !value.IsInt64() {
		return math.MaxInt64
	}
	return value.Int64()
}

// ratioPPB returns price/reference - 1 in parts per billion, floored toward
// negative infinity so 19.9999% can never round up into a 20% class.
func ratioPPB(priceE8, referenceE8 int64) int64 {
	if referenceE8 <= 0 {
		return 0
	}
	numerator := big.NewInt(priceE8 - referenceE8)
	numerator.Mul(numerator, big.NewInt(1_000_000_000))
	numerator.Div(numerator, big.NewInt(referenceE8))
	if !numerator.IsInt64() {
		return math.MaxInt64
	}
	return numerator.Int64()
}

func intervalMS(interval string) (int64, error) {
	if len(interval) < 2 {
		return 0, fmt.Errorf("bad interval: %q", interval)
	}
	number := interval[:len(interval)-1]
	unit := interval[len(interval)-1]
	amount, err := strconv.ParseInt(number, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("bad interval: %q", interval)
	}
	var unitMS int64
	switch unit {
	case 'm':
		unitMS = 60_000
	case 'h':
		unitMS = 3_600_000
	case 'd':
		unitMS = dayMS
	default:
		return 0, fmt.Errorf("bad interval unit: %q", string(unit))
	}
	if amount == 0 || amount > math.MaxInt64/unitMS {
		return 0, fmt.Errorf("interval %q does not divide a day", interval)
	}
	step := amount * unitMS
	if step <= 0 || dayMS%step != 0 {
		return 0, fmt.Errorf("interval %q does not divide a day", interval)
	}
	return step, nil
}
