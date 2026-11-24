package signals

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestDossierUsesClosedContiguousBars(t *testing.T) {
	var rows []Candle
	for i := int64(1); i <= 40; i++ {
		rows = append(rows, Candle{CloseMS: i * 900000, Open: 700000, High: 700010, Low: 699990, Close: 700000, Closed: true})
	}
	last := rows[len(rows)-1].CloseMS
	series := map[string][]Candle{"15m": rows}
	d := BuildDossier(last, series)
	if d.ATR15Ticks == nil || *d.ATR15Ticks != 20 || d.Regime == nil || d.Levels["B1"].Ticks != 699990 || d.Levels["E15M"].Ticks != 700000 {
		t.Fatalf("bad dossier: %+v", d)
	}
	a, _ := json.Marshal(d)
	series["15m"] = append(rows, Candle{CloseMS: last + 900000, Open: 1, High: 2, Low: 1, Close: 2, Closed: true})
	b, _ := json.Marshal(BuildDossier(last, series))
	if !bytes.Equal(a, b) {
		t.Fatal("future bar changed past dossier")
	}
	series["15m"] = append(append([]Candle{}, rows[:38]...), rows[39])
	gapped := BuildDossier(last, series)
	if gapped.ATR15Ticks != nil || gapped.Regime != nil || gapped.Timeframes["15m"].EMA != "" {
		t.Fatal("gap warmed an indicator")
	}
	if stale := BuildDossier(last+900000, series); len(stale.Timeframes) != 0 {
		t.Fatal("stale frame counted fresh")
	}
}

func TestDossierStructureConfirmationAndGapMidpoint(t *testing.T) {
	for _, bearish := range []bool{false, true} {
		ranges := [][3]int64{{100, 110, 105}, {99, 112, 110}, {120, 130, 125}, {111, 119, 116}, {110, 120, 117}, {109, 118, 115}}
		var bars []Candle
		for i, r := range ranges {
			if bearish {
				r = [3]int64{300 - r[1], 300 - r[0], 300 - r[2]}
			}
			bars = append(bars, Candle{Open: r[2], Low: r[0], High: r[1], Close: r[2], Closed: true, CloseMS: int64(i+1) * 300_000})
		}
		series := map[string][]Candle{"5m": bars}
		build := func(i int) Dossier { return BuildDossier(bars[i].CloseMS, series) }
		if early := build(3); early.Structure != nil {
			t.Fatal("unconfirmed swing published")
		}
		current := build(4)
		if current.Structure == nil {
			t.Fatal("missing current structure")
		}
		swing, gap := current.Structure.High, current.Structure.BullGap
		if bearish {
			swing, gap = current.Structure.Low, current.Structure.BearGap
		}
		if swing == "" || gap == nil || current.Levels[swing].At != bars[4].CloseMS || current.Levels[gap.Top].At != bars[2].CloseMS {
			t.Fatalf("bad structure: %+v, %+v", current.Structure, current.Levels)
		}
		filled := build(5).Structure
		if !bearish && filled.BullGap != nil || bearish && filled.BearGap != nil {
			t.Fatal("gap remained after close at its midpoint")
		}
	}
}
