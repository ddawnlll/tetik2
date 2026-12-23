package signals

import (
	"bytes"
	"encoding/json"
	"slices"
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

func TestDossierVolumeProfileUsesClosedVolume(t *testing.T) {
	prices := []int64{700000, 700010, 700020}
	volumes := []int64{100, 500, 200}
	var bars []Candle
	for i := 0; i < 40; i++ {
		p := prices[i%3]
		bars = append(bars, Candle{CloseMS: int64(i+1) * 900_000, Open: p, High: p, Low: p, Close: p, Volume: volumes[i%3], Closed: true})
	}
	last := bars[len(bars)-1].CloseMS
	d := BuildDossier(last, map[string][]Candle{"15m": bars})
	if d.Profile == nil || d.Profile.Bucket != 3 || d.Levels[d.Profile.POC].Ticks != 700010 || d.Levels[d.Profile.VAH].Ticks != 700020 || d.Levels[d.Profile.VAL].Ticks != 700010 {
		t.Fatalf("bad profile: %+v %+v", d.Profile, d.Levels)
	}
	if d.Profile.POC != "POC" || d.Profile.VAH != "VAH" || d.Profile.VAL != "VAL" {
		t.Fatalf("unstable profile ids: %+v", d.Profile)
	}
	zero := append([]Candle(nil), bars...)
	for i := range zero {
		zero[i].Volume = 0
	}
	none := BuildDossier(last, map[string][]Candle{"15m": zero})
	if none.Profile != nil || !slices.Contains(none.Missing, "volume_profile") {
		t.Fatalf("zero volume produced a profile: %+v", none)
	}
}

func TestDossierLiquidityPoolsMergeAndSweep(t *testing.T) {
	build := func(rows [][3]int64) Dossier {
		var bars []Candle
		for i, lhc := range rows {
			lo, hi, close := lhc[0], lhc[1], lhc[2]
			bars = append(bars, Candle{Open: lo + (hi-lo)/2, Low: lo, High: hi, Close: close, Closed: true, CloseMS: int64(i+1) * 300_000})
		}
		return BuildDossier(bars[len(bars)-1].CloseMS, map[string][]Candle{"5m": bars})
	}
	merged := build([][3]int64{{90, 100, 95}, {95, 105, 100}, {110, 120, 115}, {94, 104, 99}, {90, 100, 95}, {100, 110, 105}, {112, 122, 117}, {98, 108, 103}, {92, 102, 97}})
	if merged.Structure == nil {
		t.Fatal("missing structure")
	}
	var shorts []Pool
	for _, p := range merged.Structure.Liquidity {
		if p.Side == "short" {
			shorts = append(shorts, p)
		}
	}
	if len(shorts) != 1 || shorts[0].Level != "L1" || shorts[0].Swept || merged.Levels["L1"].Ticks != 122 {
		t.Fatalf("near-equal highs did not merge: %+v", merged)
	}
	swept := build([][3]int64{{90, 100, 95}, {100, 110, 105}, {110, 120, 115}, {100, 110, 105}, {95, 105, 100}, {108, 118, 113}, {119, 125, 124}, {117, 128, 119}})
	if swept.Structure == nil {
		t.Fatal("missing swept structure")
	}
	if len(swept.Structure.Liquidity) != 2 || swept.Levels["L1"].Ticks != 120 || swept.Levels["L2"].Ticks != 95 {
		t.Fatalf("missing pools: %+v", swept)
	}
	if high, low := swept.Structure.Liquidity[0], swept.Structure.Liquidity[1]; high.Level != "L1" || high.Side != "short" || !high.Swept || low.Level != "L2" || low.Side != "long" || low.Swept {
		t.Fatalf("bad pool sweep state: %+v", swept.Structure.Liquidity)
	}
}

func TestDossierCandleBodyFlow(t *testing.T) {
	var bars []Candle
	for i := 0; i < 30; i++ {
		close := int64(700000)
		if i%3 == 0 {
			close++
		} else if i%3 == 1 {
			close--
		}
		bars = append(bars, Candle{Open: 700000, High: 700002, Low: 699998, Close: close, Volume: 100, Closed: true, CloseMS: int64(i+1) * 60_000})
	}
	last := bars[len(bars)-1].CloseMS
	d := BuildDossier(last, map[string][]Candle{"1m": bars})
	if d.Flow == nil || d.Flow.Bars != 30 || d.Flow.CVDLots != 0 {
		t.Fatalf("bad balanced flow: %+v", d.Flow)
	}
	zero := append([]Candle(nil), bars...)
	for i := range zero {
		zero[i].Volume = 0
	}
	if none := BuildDossier(last, map[string][]Candle{"1m": zero}); none.Flow != nil || !slices.Contains(none.Missing, "order_flow") {
		t.Fatalf("zero volume produced flow: %+v", none)
	}
}

func TestDossierLevelIDsUniqueAcrossTimeframes(t *testing.T) {
	series := map[string][]Candle{}
	const end = int64(480 * 14_400_000)
	for i, frame := range []struct {
		name string
		ms   int64
	}{{"5m", 300_000}, {"1h", 3_600_000}, {"4h", 14_400_000}} {
		base := int64(700_000 + i*20_000)
		var bars []Candle
		for k := int64(0); k < 60; k++ {
			mid := base + []int64{0, 300, 600, 300, 0, -300, -600, -300}[k%8]
			bars = append(bars, Candle{Open: mid, High: mid + 50, Low: mid - 50, Close: mid, Volume: 1, Closed: true, CloseMS: end - (59-k)*frame.ms})
		}
		series[frame.name] = bars
	}
	d := BuildDossier(end, series)
	seen := map[string]string{}
	for name, tc := range map[string]struct {
		s       *Structure
		lo, hi  int64
		id, sfx string
	}{
		"5m": {d.Structure, 690_000, 710_000, "L1", "5M"},
		"1h": {d.Structure1H, 710_000, 730_000, "L1_1H", "1H"},
		"4h": {d.Structure4H, 730_000, 750_000, "L1_4H", "4H"},
	} {
		if tc.s == nil || len(tc.s.Liquidity) != 2 || tc.s.Liquidity[0].Level != tc.id || tc.s.High != "SH"+tc.sfx || tc.s.Low != "SL"+tc.sfx {
			t.Fatalf("%s structure %+v", name, tc.s)
		}
		ids := []string{tc.s.High, tc.s.Low}
		for _, p := range tc.s.Liquidity {
			ids = append(ids, p.Level)
		}
		for _, id := range ids {
			if other, dup := seen[id]; dup {
				t.Errorf("%s is used by %s and %s", id, other, name)
			}
			seen[id] = name
			if p := d.Levels[id].Ticks; p < tc.lo || p > tc.hi {
				t.Errorf("%s of %s points to %d", id, name, p)
			}
			if len(id) > 16 {
				t.Errorf("%s is longer than the tool schema allows", id)
			}
		}
	}

	// The 1h tolerance is 0.1 x ATR: highs 30 ticks apart merge there, while
	// the fixed 5-tick rule of 5m keeps them apart.
	for _, name := range []string{"5m", "1h"} {
		bars := series[name]
		for i := range bars {
			if i%16 == 2 {
				bars[i].High += 30
			}
		}
	}
	d = BuildDossier(end, series)
	shorts := func(s *Structure) (n int) {
		for _, p := range s.Liquidity {
			if p.Side == "short" {
				n++
			}
		}
		return n
	}
	if shorts(d.Structure) != 2 || shorts(d.Structure1H) != 1 {
		t.Fatalf("short pools 5m=%d 1h=%d", shorts(d.Structure), shorts(d.Structure1H))
	}

	// Without a warm ATR there is no tolerance, so there is no structure.
	short := map[string][]Candle{"1h": series["1h"][46:]}
	if d := BuildDossier(end, short); d.Structure1H != nil || !slices.Contains(d.Missing, "market_structure_1h") || !slices.Contains(d.Missing, "market_structure_4h") {
		t.Fatalf("structure without ATR: %+v %v", d.Structure1H, d.Missing)
	}
}
