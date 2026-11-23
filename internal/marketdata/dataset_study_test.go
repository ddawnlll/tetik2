package marketdata

import (
	"path/filepath"
	"testing"
)

const e8 = int64(100_000_000)
const studyBase = int64(1_735_689_600_000) // 2025-01-01T00:00:00Z

func studyRow(openMS, open, high, low, close, quote int64) klineRow {
	return klineRow{
		openMS: openMS, closeMS: openMS + 299_999, openE8: open * e8, highE8: high * e8,
		lowE8: low * e8, closeE8: close * e8, volumeE4: 10_000, quoteVolumeE8: quote,
		trades: 1, takerBuyBaseE4: 5_000, takerBuyQuoteE8: quote / 2,
	}
}

func studyDay(dayIndex, open, high, low, close, candles int64) []klineRow {
	rows := make([]klineRow, 0, candles)
	start := studyBase + dayIndex*dayMS
	for index := int64(0); index < candles; index++ {
		rows = append(rows, studyRow(start+index*300_000, open, high, low, close, 100))
	}
	return rows
}

func studyStore(t *testing.T, rows []klineRow) *datasetStore {
	t.Helper()
	store, err := openDatasetStore(filepath.Join(t.TempDir(), "dataset.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.writeKlines("BTCUSDT", "5m", mustMonth(t, "2025-01"), rows, 0, 0); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestAggregateBuildsDailyCandles(t *testing.T) {
	rows := studyDay(0, 100, 101, 99, 100, 288)
	rows = append(rows, studyDay(1, 100, 125, 100, 120, 288)...)
	store := studyStore(t, rows)
	defer store.Close()
	days, err := aggregateDays(store, "5m")
	if err != nil || days != 2 {
		t.Fatalf("aggregate = %d, %v", days, err)
	}
	var open, high, low, close, volume, candles, complete int64
	if err := store.db.QueryRow(`SELECT open_e8, high_e8, low_e8, close_e8,
        quote_volume_e8, candles, complete FROM days WHERE symbol = 'BTCUSDT' AND day_ms = ?`,
		studyBase).Scan(&open, &high, &low, &close, &volume, &candles, &complete); err != nil {
		t.Fatal(err)
	}
	if open != 100*e8 || high != 101*e8 || low != 99*e8 || close != 100*e8 {
		t.Fatalf("ohlc = %d %d %d %d", open, high, low, close)
	}
	if volume != 288*100 || candles != 288 || complete != 1 {
		t.Fatalf("volume=%d candles=%d complete=%d", volume, candles, complete)
	}
}

func TestLabelsUseThePreviousCloseAndFloor(t *testing.T) {
	rows := studyDay(0, 100, 100, 100, 100, 288)
	rows = append(rows, studyDay(1, 100, 125, 100, 120, 288)...)
	store := studyStore(t, rows)
	defer store.Close()
	if _, err := aggregateDays(store, "5m"); err != nil {
		t.Fatal(err)
	}
	labels, err := buildLabels(store, "5m", labelConfig{upBP: 2000, bigBP: 4000})
	if err != nil || labels != 1 {
		t.Fatalf("labels = %d, %v", labels, err)
	}
	var reference, ret, excursion, up20, up40 int64
	if err := store.db.QueryRow(`SELECT ref_close_e8, ret_ppb, excursion_ppb, up20, up40
        FROM labels WHERE symbol = 'BTCUSDT' AND day_ms = ?`, studyBase+dayMS).Scan(
		&reference, &ret, &excursion, &up20, &up40); err != nil {
		t.Fatal(err)
	}
	if reference != 100*e8 || ret != 200_000_000 || excursion != 250_000_000 {
		t.Fatalf("label = %d %d %d", reference, ret, excursion)
	}
	if up20 != 1 || up40 != 0 {
		t.Fatalf("flags = %d %d", up20, up40)
	}
}

func TestIncompleteDaysAreLabelledAndMarked(t *testing.T) {
	rows := studyDay(0, 100, 100, 100, 120, 288)
	rows = append(rows, studyDay(1, 120, 144, 120, 130, 100)...)
	store := studyStore(t, rows)
	defer store.Close()
	if _, err := aggregateDays(store, "5m"); err != nil {
		t.Fatal(err)
	}
	if _, err := buildLabels(store, "5m", labelConfig{upBP: 2000, bigBP: 4000}); err != nil {
		t.Fatal(err)
	}
	var complete, excursion, up20 int64
	if err := store.db.QueryRow(`SELECT complete, excursion_ppb, up20 FROM labels WHERE day_ms = ?`,
		studyBase+dayMS).Scan(&complete, &excursion, &up20); err != nil {
		t.Fatal(err)
	}
	if complete != 0 || excursion != 200_000_000 || up20 != 1 {
		t.Fatalf("complete=%d excursion=%d up20=%d", complete, excursion, up20)
	}
}

func TestBaseRateCountsTheLabelledDays(t *testing.T) {
	rows := studyDay(0, 100, 100, 100, 100, 288)
	rows = append(rows, studyDay(1, 100, 125, 100, 120, 288)...)
	rows = append(rows, studyDay(2, 120, 170, 120, 160, 288)...)
	store := studyStore(t, rows)
	defer store.Close()
	if _, err := aggregateDays(store, "5m"); err != nil {
		t.Fatal(err)
	}
	labels, err := buildLabels(store, "5m", labelConfig{upBP: 2000, bigBP: 4000})
	if err != nil || labels != 2 {
		t.Fatalf("labels = %d, %v", labels, err)
	}
	rate, err := readBaseRate(store, "5m")
	if err != nil {
		t.Fatal(err)
	}
	if rate.Days != 2 || rate.CompleteDays != 2 || rate.Up20 != 2 || rate.Up40 != 1 {
		t.Fatalf("rate = %+v", rate)
	}
	if rate.Up20PPM != 1_000_000 || rate.Up40PPM != 500_000 {
		t.Fatalf("ppm = %d %d", rate.Up20PPM, rate.Up40PPM)
	}
	if len(rate.Months) != 1 || rate.Months[0].Month != "2025-01" {
		t.Fatalf("months = %+v", rate.Months)
	}
}

func TestIntervalLengthsAreStrict(t *testing.T) {
	if value, err := intervalMS("5m"); err != nil || value != 300_000 {
		t.Fatalf("5m = %d, %v", value, err)
	}
	if value, err := intervalMS("1h"); err != nil || value != 3_600_000 {
		t.Fatalf("1h = %d, %v", value, err)
	}
	if value, err := intervalMS("1d"); err != nil || value != dayMS {
		t.Fatalf("1d = %d, %v", value, err)
	}
	for _, bad := range []string{"0m", "7m", "5x", "", "m"} {
		if _, err := intervalMS(bad); err == nil {
			t.Fatalf("%q must be rejected", bad)
		}
	}
	if value := ratioPPB(119_999_999, 100_000_000); value != 199_999_990 {
		t.Fatalf("ratio = %d", value)
	}
	for _, test := range []struct {
		text   string
		digits int
		want   int64
	}{
		{"0.00139900", scale8, 139_900},
		{"6029148207.98293700", scale6, 6_029_148_207_982_937},
	} {
		value, ok := archiveParseFixed(test.text, test.digits)
		if !ok || value != test.want {
			t.Fatalf("parse = %d, %v", value, ok)
		}
	}
}
