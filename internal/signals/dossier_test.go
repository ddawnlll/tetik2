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
