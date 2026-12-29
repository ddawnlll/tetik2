package sim

import "math/big"

// FillQualitySample captures pre-fill observable order-flow and post-fill
// adverse selection diagnostics for Experiment 005.
type FillQualitySample struct {
	Filled            bool
	FillAgeMS         int64
	PreFillFlowImbPPM int64 // signed taker imbalance in signal direction prior to fill (-1e6..+1e6)
	Post1mReturnBPS   int64 // directional return 1m after fill (positive = favorable)
	HasPost1m         bool
	Post5mReturnBPS   int64 // directional return 5m after fill
	HasPost5m         bool
	Post15mReturnBPS  int64 // directional return 15m after fill
	HasPost15m        bool
	StoppedOut        bool
	NetPnLMicroUSDT   int64
}

// CancelPolicy defines an observable pre-fill cancellation rule (Experiment 005).
// Only information strictly known BEFORE the fill bar is allowed.
type CancelPolicy struct {
	MinAgeMS             int64 // do not evaluate cancel before this age
	MaxAdverseFlowImbPPM int64 // cancel if signed pre-fill taker imbalance <= this negative threshold
}

// FillQualityReport compares the frozen passive limit baseline against a
// flow-aware cancellation policy on the same initial eligible signals, tracking
// shadow outcomes of cancelled orders so incremental net USDT per eligible
// signal is exact.
type FillQualityReport struct {
	EligibleSignals              int
	BaselineFilled               int
	BaselineStopped              int
	BaselineNetMicroUSDT         int64
	PolicyFilled                 int
	PolicyCanceled               int
	PolicyStopped                int
	PolicyNetMicroUSDT           int64
	ShadowCanceledNetMicroUSDT   int64 // what the cancelled orders would have earned/lost
	IncrementalNetPerSignalMicro int64 // (PolicyNet - BaselineNet) / EligibleSignals
	MeanPost1mBPS                int64
	MeanPost5mBPS                int64
	MeanPost15mBPS               int64
}

// EvaluateFillQuality measures adverse selection and compares frozen passive
// limits against a pre-fill adverse-flow cancel policy.
func EvaluateFillQuality(orders []Order, barSeries [][]Bar, fundingSeries [][]FundingEvent, c Contract, cancelPol CancelPolicy) FillQualityReport {
	var rep FillQualityReport
	var sum1m, sum5m, sum15m int64
	var n1m, n5m, n15m int64

	for idx, ord := range orders {
		if idx >= len(barSeries) {
			break
		}
		bars := barSeries[idx]
		var funding []FundingEvent
		if idx < len(fundingSeries) {
			funding = fundingSeries[idx]
		}
		rep.EligibleSignals++

		base, err := SimulateTrade(ord, bars, funding, c)
		if err != nil || !base.Filled || base.ExitReason == ExitNoData {
			continue
		}
		rep.BaselineFilled++
		if base.ExitReason == ExitStop {
			rep.BaselineStopped++
		}
		rep.BaselineNetMicroUSDT += base.NetPnLMicroUSDT

		// Measure post-fill directional moves at +1, +5, +15 minutes (only counting
		// horizons actually observable in the bar granularity & remaining series).
		s := measurePostFill(ord, bars, base)
		if s.HasPost1m {
			sum1m += s.Post1mReturnBPS
			n1m++
		}
		if s.HasPost5m {
			sum5m += s.Post5mReturnBPS
			n5m++
		}
		if s.HasPost15m {
			sum15m += s.Post15mReturnBPS
			n15m++
		}

		// Evaluate pre-fill cancellation strictly from closed bars BEFORE FillBarIndex.
		if shouldCancelBeforeFill(ord, bars, base.FillBarIndex, cancelPol) {
			rep.PolicyCanceled++
			rep.ShadowCanceledNetMicroUSDT += base.NetPnLMicroUSDT
			continue
		}
		rep.PolicyFilled++
		if base.ExitReason == ExitStop {
			rep.PolicyStopped++
		}
		rep.PolicyNetMicroUSDT += base.NetPnLMicroUSDT
	}

	if n1m > 0 {
		rep.MeanPost1mBPS = sum1m / n1m
	}
	if n5m > 0 {
		rep.MeanPost5mBPS = sum5m / n5m
	}
	if n15m > 0 {
		rep.MeanPost15mBPS = sum15m / n15m
	}
	if rep.EligibleSignals > 0 {
		rep.IncrementalNetPerSignalMicro = (rep.PolicyNetMicroUSDT - rep.BaselineNetMicroUSDT) / int64(rep.EligibleSignals)
	}
	return rep
}

func shouldCancelBeforeFill(ord Order, bars []Bar, fillIdx int, pol CancelPolicy) bool {
	if pol.MaxAdverseFlowImbPPM >= 0 || fillIdx <= 0 {
		return false
	}
	// Accumulate taker imbalance strictly from closed bars after SignalMS and BEFORE fillIdx.
	// Use big.Int to avoid int64 overflow on high-volume 1e-8 altcoin bars.
	totalVol := new(big.Int)
	takerBuy := new(big.Int)
	hasFlow := false
	scalePPM := big.NewInt(1_000_000)
	for i := 0; i < fillIdx; i++ {
		b := bars[i]
		if b.OpenMS < ord.SignalMS {
			continue
		}
		age := b.CloseMS - ord.SignalMS
		if b.HasTakerBuyVol && b.VolumeE8 > 0 {
			totalVol.Add(totalVol, big.NewInt(b.VolumeE8))
			takerBuy.Add(takerBuy, big.NewInt(b.TakerBuyVolE8))
			hasFlow = true
		}
		if !hasFlow || totalVol.Sign() <= 0 || age < pol.MinAgeMS {
			continue
		}
		// Raw imbalance = (2*takerBuy - totalVol) / totalVol in ppm.
		delta := new(big.Int).Lsh(takerBuy, 1)
		delta.Sub(delta, totalVol)
		if ord.Side == Short {
			delta.Neg(delta)
		}
		imb := new(big.Int).Mul(delta, scalePPM)
		imb.Quo(imb, totalVol)
		if imb.IsInt64() && imb.Int64() <= pol.MaxAdverseFlowImbPPM {
			return true
		}
	}
	return false
}

func measurePostFill(ord Order, bars []Bar, out Outcome) FillQualitySample {
	s := FillQualitySample{
		Filled:          out.Filled,
		FillAgeMS:       out.FillLatencyMS,
		StoppedOut:      out.ExitReason == ExitStop,
		NetPnLMicroUSDT: out.NetPnLMicroUSDT,
	}
	if !out.Filled || out.FillBarIndex < 0 || out.FillBarIndex >= len(bars) || out.FillPrice <= 0 {
		return s
	}
	fillTime := bars[out.FillBarIndex].OpenMS
	barDur := bars[out.FillBarIndex].CloseMS - fillTime
	dirBPS := func(px int64) int64 {
		diff := px - out.FillPrice
		if ord.Side == Short {
			diff = -diff
		}
		n := new(big.Int).Mul(big.NewInt(diff), big.NewInt(10_000))
		n.Quo(n, big.NewInt(out.FillPrice))
		return n.Int64()
	}
	for i := out.FillBarIndex; i < len(bars); i++ {
		elapsed := bars[i].CloseMS - fillTime
		if !s.HasPost1m && barDur > 0 && barDur <= 60_000 && elapsed >= 60_000 {
			s.Post1mReturnBPS = dirBPS(bars[i].Close)
			s.HasPost1m = true
		}
		if !s.HasPost5m && elapsed >= 5*60_000 {
			s.Post5mReturnBPS = dirBPS(bars[i].Close)
			s.HasPost5m = true
		}
		if !s.HasPost15m && elapsed >= 15*60_000 {
			s.Post15mReturnBPS = dirBPS(bars[i].Close)
			s.HasPost15m = true
			break
		}
	}
	return s
}
