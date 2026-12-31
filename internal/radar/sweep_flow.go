package radar

import (
	"math"
	"math/big"
)

// SweepFlowConfig configures Strategy B: Liquidity Sweep + Real Order Flow /
// Absorption (Section 5). All thresholds are pre-registered integer parameters.
type SweepFlowConfig struct {
	LookbackBars             int   // prior window for swing extreme (default 20)
	MaxConfirmBars           int   // max bars after sweep for BOS close (default 3)
	MinVolumeMultiplePPM     int64 // sweep volume vs prior median (default 1_200_000 = 1.2x)
	MinAbsorptionCloseLocPPM int64 // sweep close location in favorable half (default 500_000 = 50%)
	NoiseFloorATRMultPPM     int64 // minimum stop distance in ppm of ATR14 (default 1_200_000 = 1.2x)
	HoldMS                   int64 // default 24 * H1MS
	RequireOIDelta           bool  // if true, non-nil oiDeltaPPM is mandatory
	MinAbsOIDeltaPPM         int64 // optional minimum |oiDeltaPPM| when RequireOIDelta is true
}

// DefaultSweepFlowConfig returns conservative starting thresholds for Strategy B.
func DefaultSweepFlowConfig() SweepFlowConfig {
	return SweepFlowConfig{
		LookbackBars:             20,
		MaxConfirmBars:           3,
		MinVolumeMultiplePPM:     1_200_000,
		MinAbsorptionCloseLocPPM: 500_000,
		NoiseFloorATRMultPPM:     1_200_000,
		HoldMS:                   24 * H1MS,
	}
}

// SweepFlowCandidate is one confirmed Strategy B opportunity with real taker
// flow absorption, price/CVD divergence, and structure break.
type SweepFlowCandidate struct {
	Symbol               string `json:"symbol"`
	Side                 Side   `json:"side"`
	AtMS                 int64  `json:"at_ms"`
	SweepBarMS           int64  `json:"sweep_bar_ms"`
	SweptLevel           int64  `json:"swept_level_e8"`
	SweepExtreme         int64  `json:"sweep_extreme_e8"`
	BreakLevel           int64  `json:"break_level_e8"`
	EntryRef             int64  `json:"entry_ref_e8"`
	RetestEntry          int64  `json:"retest_entry_e8"`
	Stop                 int64  `json:"stop_e8"`
	Target2R             int64  `json:"target_2r_e8"`
	Target3R             int64  `json:"target_3r_e8"`
	HoldMS               int64  `json:"hold_ms"`
	SweepTakerDelta      int64  `json:"sweep_taker_delta"`
	SweepVolumeRatioPPM  int64  `json:"sweep_volume_ratio_ppm"`
	AbsorptionCloseLocPP int64  `json:"absorption_close_loc_ppm"`
	CVDDivergenceDelta   int64  `json:"cvd_divergence_delta"`
	OIDeltaPPM           *int64 `json:"oi_delta_ppm,omitempty"`
}

// ScanSweepFlow detects Strategy B (Liquidity Sweep + Real Order Flow /
// Absorption + CVD Divergence + Structure Break) on strictly closed bars.
// It fails closed (returns nil) whenever real taker-buy volume is absent or
// inconsistent (TakerBuy <= 0 on volume-bearing bars or TakerBuy > Volume).
func ScanSweepFlow(symbol string, bars []Bar, oiDeltaPPM *int64, cfg SweepFlowConfig) *SweepFlowCandidate {
	lookback := cfg.LookbackBars
	if lookback < 5 {
		lookback = 20
	}
	maxConfirm := cfg.MaxConfirmBars
	if maxConfirm < 1 {
		maxConfirm = 3
	}
	minVolPPM := cfg.MinVolumeMultiplePPM
	if minVolPPM <= 0 {
		minVolPPM = 1_200_000
	}
	minCloseLoc := cfg.MinAbsorptionCloseLocPPM
	if minCloseLoc <= 0 || minCloseLoc > 1_000_000 {
		minCloseLoc = 500_000
	}
	noisePPM := cfg.NoiseFloorATRMultPPM
	if noisePPM <= 0 {
		noisePPM = 1_200_000
	}
	holdMS := cfg.HoldMS
	if holdMS <= 0 {
		holdMS = 24 * H1MS
	}

	if cfg.RequireOIDelta {
		if oiDeltaPPM == nil || abs64(*oiDeltaPPM) < cfg.MinAbsOIDeltaPPM {
			return nil
		}
	}

	n := len(bars)
	if n < lookback+2 {
		return nil
	}

	// Validate monotonic timestamps, valid OHLC, and mandatory real taker flow
	// across the evaluation window (fail closed if taker volume is missing).
	windowStart := max(0, n-lookback-maxConfirm-2)
	evalBars := bars[windowStart:]
	m := len(evalBars)
	cvd := make([]*big.Int, m)
	running := new(big.Int)
	for i, b := range evalBars {
		if b.Low <= 0 || b.High < b.Low || b.Open < b.Low || b.Open > b.High || b.Close < b.Low || b.Close > b.High {
			return nil
		}
		if i > 0 && b.OpenMS <= evalBars[i-1].OpenMS {
			return nil
		}
		if b.Volume < 0 || b.TakerBuy < 0 || b.TakerBuy > b.Volume {
			return nil
		}
		// Real taker flow is mandatory: if a bar has positive volume but zero
		// taker buy volume, treat taker flow as absent and fail closed.
		if b.Volume > 0 && b.TakerBuy == 0 {
			return nil
		}
		delta := takerDeltaBig(b)
		running = new(big.Int).Add(running, delta)
		cvd[i] = running
	}

	lastIdx := m - 1
	lastBar := evalBars[lastIdx]
	atr14 := atr(evalBars, min(14, m-1))
	minStopDist := mulDiv(atr14, noisePPM, 1_000_000)
	if atr14 <= 0 || minStopDist <= 0 {
		return nil
	}

	// Search the newest eligible sweep bar within [lastIdx-maxConfirm, lastIdx-1].
	minSweepIdx := max(lookback, lastIdx-maxConfirm)
	for sIdx := lastIdx - 1; sIdx >= minSweepIdx; sIdx-- {
		sweepBar := evalBars[sIdx]
		if sweepBar.Volume <= 0 || sweepBar.Range() <= 0 {
			continue
		}
		prior := evalBars[sIdx-lookback : sIdx]
		vols := make([]int64, len(prior))
		for i, pb := range prior {
			vols[i] = pb.Volume
		}
		medVol := median(vols)
		if medVol <= 0 {
			continue
		}
		volRatioPPM := mulDiv(sweepBar.Volume, 1_000_000, medVol)
		if volRatioPPM < minVolPPM {
			continue
		}
		sweepDeltaBig := takerDeltaBig(sweepBar)
		if !sweepDeltaBig.IsInt64() {
			continue
		}
		sweepDelta := sweepDeltaBig.Int64()

		// Locate prior swing low and prior swing high strictly before sIdx.
		priorLowRel, priorHighRel := 0, 0
		for i := 1; i < len(prior); i++ {
			if prior[i].Low < prior[priorLowRel].Low {
				priorLowRel = i
			}
			if prior[i].High > prior[priorHighRel].High {
				priorHighRel = i
			}
		}
		priorLowIdx := sIdx - lookback + priorLowRel
		priorHighIdx := sIdx - lookback + priorHighRel

		// Check LONG sweep + aggressive selling absorbed + bullish CVD divergence + first BOS up.
		if sweepBar.Low < evalBars[priorLowIdx].Low &&
			sweepBar.Close > evalBars[priorLowIdx].Low &&
			sweepDelta < 0 {
			closeLoc := mulDiv(satSub(sweepBar.Close, sweepBar.Low), 1_000_000, sweepBar.Range())
			cvdDiff := new(big.Int).Sub(cvd[sIdx], cvd[priorLowIdx])
			if closeLoc >= minCloseLoc && cvdDiff.Sign() > 0 && lastBar.Close > sweepBar.High &&
				!closedAbove(evalBars[sIdx+1:lastIdx], sweepBar.High) &&
				!brokenBelow(evalBars[sIdx+1:lastIdx+1], sweepBar.Low) {
				stop := satSub(sweepBar.Low, mulDiv(atr14, 150_000, 1_000_000))
				if floor := satSub(lastBar.Close, minStopDist); stop > floor {
					stop = floor
				}
				if stop > 0 && stop < lastBar.Close {
					dist := satSub(lastBar.Close, stop)
					var oiCopy *int64
					if oiDeltaPPM != nil {
						v := *oiDeltaPPM
						oiCopy = &v
					}
					return &SweepFlowCandidate{
						Symbol:               symbol,
						Side:                 Long,
						AtMS:                 lastBar.OpenMS,
						SweepBarMS:           sweepBar.OpenMS,
						SweptLevel:           evalBars[priorLowIdx].Low,
						SweepExtreme:         sweepBar.Low,
						BreakLevel:           sweepBar.High,
						EntryRef:             lastBar.Close,
						RetestEntry:          sweepBar.High,
						Stop:                 stop,
						Target2R:             satAdd(lastBar.Close, satMul(dist, 2)),
						Target3R:             satAdd(lastBar.Close, satMul(dist, 3)),
						HoldMS:               holdMS,
						SweepTakerDelta:      sweepDelta,
						SweepVolumeRatioPPM:  volRatioPPM,
						AbsorptionCloseLocPP: closeLoc,
						CVDDivergenceDelta:   clampBigInt64(cvdDiff),
						OIDeltaPPM:           oiCopy,
					}
				}
			}
		}

		// Check SHORT sweep + aggressive buying absorbed + bearish CVD divergence + first BOS down.
		if sweepBar.High > evalBars[priorHighIdx].High &&
			sweepBar.Close < evalBars[priorHighIdx].High &&
			sweepDelta > 0 {
			closeLoc := mulDiv(satSub(sweepBar.High, sweepBar.Close), 1_000_000, sweepBar.Range())
			cvdDiff := new(big.Int).Sub(cvd[sIdx], cvd[priorHighIdx])
			if closeLoc >= minCloseLoc && cvdDiff.Sign() < 0 && lastBar.Close < sweepBar.Low &&
				!closedBelow(evalBars[sIdx+1:lastIdx], sweepBar.Low) &&
				!brokenAbove(evalBars[sIdx+1:lastIdx+1], sweepBar.High) {
				stop := satAdd(sweepBar.High, mulDiv(atr14, 150_000, 1_000_000))
				if ceiling := satAdd(lastBar.Close, minStopDist); stop < ceiling {
					stop = ceiling
				}
				if stop > lastBar.Close {
					dist := satSub(stop, lastBar.Close)
					target2R := satSub(lastBar.Close, satMul(dist, 2))
					if target2R <= 0 {
						continue
					}
					var oiCopy *int64
					if oiDeltaPPM != nil {
						v := *oiDeltaPPM
						oiCopy = &v
					}
					return &SweepFlowCandidate{
						Symbol:               symbol,
						Side:                 Short,
						AtMS:                 lastBar.OpenMS,
						SweepBarMS:           sweepBar.OpenMS,
						SweptLevel:           evalBars[priorHighIdx].High,
						SweepExtreme:         sweepBar.High,
						BreakLevel:           sweepBar.Low,
						EntryRef:             lastBar.Close,
						RetestEntry:          sweepBar.Low,
						Stop:                 stop,
						Target2R:             target2R,
						Target3R:             max(satSub(lastBar.Close, satMul(dist, 3)), 0),
						HoldMS:               holdMS,
						SweepTakerDelta:      sweepDelta,
						SweepVolumeRatioPPM:  volRatioPPM,
						AbsorptionCloseLocPP: closeLoc,
						CVDDivergenceDelta:   clampBigInt64(cvdDiff),
						OIDeltaPPM:           oiCopy,
					}
				}
			}
		}
	}
	return nil
}

func takerDeltaBig(b Bar) *big.Int {
	// delta = 2*TakerBuy - Volume = TakerBuy - (Volume - TakerBuy)
	d := new(big.Int).Lsh(big.NewInt(b.TakerBuy), 1)
	return d.Sub(d, big.NewInt(b.Volume))
}

func brokenBelow(bars []Bar, level int64) bool {
	for _, b := range bars {
		if b.Low < level {
			return true
		}
	}
	return false
}

func brokenAbove(bars []Bar, level int64) bool {
	for _, b := range bars {
		if b.High > level {
			return true
		}
	}
	return false
}

func closedAbove(bars []Bar, level int64) bool {
	for _, b := range bars {
		if b.Close > level {
			return true
		}
	}
	return false
}

func closedBelow(bars []Bar, level int64) bool {
	for _, b := range bars {
		if b.Close < level {
			return true
		}
	}
	return false
}

func clampBigInt64(v *big.Int) int64 {
	if v.IsInt64() {
		return v.Int64()
	}
	if v.Sign() < 0 {
		return math.MinInt64
	}
	return math.MaxInt64
}
