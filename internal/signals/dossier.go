package signals

import "math"

type DossierLevel struct {
	Ticks int64 `json:"price_ticks"`
	At    int64 `json:"as_of_ms"`
}

type TrendCell struct {
	Direction string `json:"direction"`
	Close     string `json:"close_level"`
	EMA       string `json:"ema20_level,omitempty"`
}

// Dossier is a closed-candle view. Level IDs always refer to this snapshot,
// never a previous wake, and can be recorded without a wall clock.
type Dossier struct {
	AsOf        int64                   `json:"as_of_ms"`
	Levels      map[string]DossierLevel `json:"levels"`
	Timeframes  map[string]TrendCell    `json:"timeframes"`
	ATR15Ticks  *int64                  `json:"atr15_ticks"`
	Regime      *Regime                 `json:"regime"`
	Structure   *Structure              `json:"structure"`
	Profile     *Profile                `json:"volume_profile"`
	Flow        *Flow                   `json:"order_flow"`
	Funding     *Funding                `json:"settled_funding"`
	Interest    *Interest               `json:"open_interest"`
	Missing     []string                `json:"limitations"`
	Structure1H *Structure              `json:"market_structure_1h,omitempty"` // ids end in 1H
	Structure4H *Structure              `json:"market_structure_4h,omitempty"` // ids end in 4H
}

type Funding struct {
	RateE8 int64 `json:"fraction_1e8"`
	At     int64 `json:"at_ms"`
}

type Interest struct {
	At          int64 `json:"at_ms"`
	Lots        int64 `json:"lots"`
	Delta5mLots int64 `json:"delta_5m_lots"`
}

func (d *Dossier) AddDerivatives(f *Funding, oi *Interest) {
	d.Funding, d.Interest = f, oi
	if f == nil {
		d.Missing = append(d.Missing, "settled_funding")
	}
	if oi == nil {
		d.Missing = append(d.Missing, "open_interest")
	}
}

var dossierFrames = [...]struct {
	name, suffix string
	ms           int64
}{
	{"1m", "1M", 60_000}, {"5m", "5M", 300_000}, {"15m", "15M", 900_000}, {"1h", "1H", 3_600_000}, {"4h", "4H", 14_400_000},
}

// BuildDossier uses only contiguous, recently closed bars available at asOf.
// Unavailable sections remain visibly absent, never zero-valued signals.
func BuildDossier(asOf int64, series map[string][]Candle) Dossier {
	d := Dossier{AsOf: asOf, Levels: map[string]DossierLevel{}, Timeframes: map[string]TrendCell{}}
	for _, section := range []string{"liquidations"} {
		d.Missing = append(d.Missing, section)
	}
	for _, frame := range dossierFrames {
		var bars []Candle
		for _, c := range series[frame.name] {
			if !c.Closed || c.CloseMS > asOf {
				continue
			}
			if c.CloseMS <= 0 || c.Low <= 0 || c.Open < c.Low || c.Open > c.High || c.Close < c.Low || c.Close > c.High {
				bars = bars[:0]
				continue
			}
			if n := len(bars); n > 0 && c.CloseMS-bars[n-1].CloseMS != frame.ms {
				bars = bars[:0]
			}
			bars = append(bars, c)
		}
		if len(bars) == 0 || asOf-bars[len(bars)-1].CloseMS >= frame.ms {
			d.Missing = append(d.Missing, "candles_"+frame.name)
			continue
		}
		last := bars[len(bars)-1]
		closeID, emaID := "P"+frame.suffix, "E"+frame.suffix
		d.Levels[closeID] = DossierLevel{last.Close, last.CloseMS}
		if frame.name == "1m" {
			d.Levels["PX"] = d.Levels[closeID]
		}
		cell := TrendCell{Close: closeID, Direction: "unknown"}
		ema := NewEMA(20)
		atr := NewATR(14)
		var emaValue, atrValue float64
		for _, c := range bars {
			emaValue, _ = ema.Update(c)
			if frame.name == "15m" || frame.name == "1h" || frame.name == "4h" {
				atrValue, _ = atr.Update(c)
			}
		}
		if value := tickEstimate(emaValue); value > 0 {
			d.Levels[emaID] = DossierLevel{value, last.CloseMS}
			cell.EMA, cell.Direction = emaID, "flat"
			if last.Close > value {
				cell.Direction = "above"
			}
			if last.Close < value {
				cell.Direction = "below"
			}
		} else {
			d.Missing = append(d.Missing, "ema20_"+frame.name)
		}
		d.Timeframes[frame.name] = cell
		if frame.name == "5m" {
			d.Structure = addStructure(bars, d.Levels, frame.suffix, "", equalTolerance)
		}
		// Higher frames need a warm ATR, because their tolerance is 0.1 x ATR.
		if ticks := tickEstimate(atrValue); ticks > 0 && (frame.name == "1h" || frame.name == "4h") {
			structure := addStructure(bars, d.Levels, frame.suffix, "_"+frame.suffix, ticks/10)
			if frame.name == "1h" {
				d.Structure1H = structure
			} else {
				d.Structure4H = structure
			}
		}
		if frame.name == "15m" {
			d.Profile = addVolumeProfile(bars, d.Levels)
			if ticks := tickEstimate(atrValue); ticks > 0 {
				d.ATR15Ticks = &ticks
				if len(bars) >= 40 {
					regime := ClassifyRegime(bars[len(bars)-40:], float64(ticks)/10, DefaultRegimeConfig())
					d.Regime = &regime
					d.Levels["B1"] = DossierLevel{regime.BandLo, last.CloseMS}
					d.Levels["B2"] = DossierLevel{regime.BandHi, last.CloseMS}
				}
			}
		}
		if frame.name == "1m" {
			d.Flow = addFlow(bars)
		}
	}
	if d.ATR15Ticks == nil {
		d.Missing = append(d.Missing, "atr15")
	}
	if d.Regime == nil {
		d.Missing = append(d.Missing, "regime")
	}
	if d.Structure == nil {
		d.Missing = append(d.Missing, "market_structure")
	} else if len(d.Structure.Liquidity) == 0 {
		d.Missing = append(d.Missing, "liquidity_pools")
	}
	if d.Structure1H == nil {
		d.Missing = append(d.Missing, "market_structure_1h")
	}
	if d.Structure4H == nil {
		d.Missing = append(d.Missing, "market_structure_4h")
	}
	if d.Profile == nil {
		d.Missing = append(d.Missing, "volume_profile")
	}
	if d.Flow == nil {
		d.Missing = append(d.Missing, "order_flow")
	} else {
		d.Missing = append(d.Missing, "cvd_divergence")
	}
	return d
}

func tickEstimate(usdt float64) int64 {
	ticks := math.Round(usdt * 10)
	if ticks > 0 && ticks < float64(math.MaxInt64) {
		return int64(ticks)
	}
	return 0
}
