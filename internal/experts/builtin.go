package experts

import (
	"math"
	"sort"

	"tetik/internal/moe"
)

// Helper: compute optimal per-side count and Binance MIN_NOTIONAL cap from equity.
func packParams(equityUSD, targetGross float64) (kSide int, maxMinUSD, maxSingle float64) {
	tier := moe.EvaluateMicro100Tier(equityUSD, targetGross)
	return tier.KPerSide, tier.MaxMinNotionalUSD, tier.MaxSingleWeight
}

func eligibleSymbols(view MarketView, minADV, maxMinNotional float64, needTaker bool) []moe.AssetFlowSnapshot {
	var out []moe.AssetFlowSnapshot
	for _, a := range view.Assets {
		if a.Symbol == "" || moe.NonCryptoExcluded[a.Symbol] || len(a.Bars) < 725 {
			continue
		}
		if view.ADV30[a.Symbol] < minADV {
			continue
		}
		if maxMinNotional > 0 && len(view.FuturesFilters) > 0 {
			if flt, ok := view.FuturesFilters[a.Symbol]; ok && flt.MinNotionalUSD > maxMinNotional {
				continue
			}
		}
		if needTaker {
			last := a.Bars[len(a.Bars)-1]
			if !last.HasTakerBuy || last.QuoteVol <= 0 {
				continue
			}
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Symbol < out[j].Symbol })
	return out
}

func kyleScore(bars []moe.HourlyFlowBar, horizons []int, weights []float64, includeSpot bool) (float64, bool) {
	n := len(bars)
	if n < 725 {
		return 0, false
	}
	var sumQV float64
	for i := n - 720; i < n; i++ {
		qv := bars[i].QuoteVol
		if includeSpot && bars[i].HasSpot {
			qv += bars[i].SpotQV
		}
		sumQV += qv
	}
	avgHrQV := sumQV / 720.0
	if avgHrQV <= 1000 {
		return 0, false
	}
	var score float64
	for hi, h := range horizons {
		var signed float64
		for i := n - h; i < n; i++ {
			b := bars[i]
			if !b.HasTakerBuy {
				return 0, false
			}
			signed += 2.0*b.TakerBuyQV - b.QuoteVol
			if includeSpot && b.HasSpot {
				signed += 2.0*b.SpotTakerQV - b.SpotQV
			}
		}
		score += weights[hi] * (signed / (avgHrQV * float64(h)))
	}
	return score, true
}

func buildBetaNeutralBasket(scores map[string]float64, betas map[string]float64, kSide int, targetGross, maxSingle float64) (map[string]float64, float64, float64) {
	type kv struct {
		sym string
		sc  float64
	}
	arr := make([]kv, 0, len(scores))
	for s, v := range scores {
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			arr = append(arr, kv{s, v})
		}
	}
	if len(arr) < 4 {
		return map[string]float64{}, 0, 0
	}
	sort.Slice(arr, func(i, j int) bool {
		if arr[i].sc != arr[j].sc {
			return arr[i].sc > arr[j].sc
		}
		return arr[i].sym < arr[j].sym
	})
	if kSide < 2 {
		kSide = 2
	}
	if 2*kSide > len(arr) {
		kSide = len(arr) / 2
	}
	disp := 0.0
	if len(arr) >= 6 {
		disp = arr[len(arr)/10].sc - arr[len(arr)-1-len(arr)/10].sc
	}
	picked := make([]string, 0, 2*kSide)
	rawW := make([]float64, 0, 2*kSide)
	bVec := make([]float64, 0, 2*kSide)
	sideW := 1.0 / float64(kSide)
	for i := 0; i < kSide; i++ {
		s := arr[i].sym
		b := betas[s]
		if b <= 0 {
			b = 1.0
		}
		picked = append(picked, s)
		rawW = append(rawW, sideW)
		bVec = append(bVec, b)
	}
	for i := len(arr) - kSide; i < len(arr); i++ {
		s := arr[i].sym
		b := betas[s]
		if b <= 0 {
			b = 1.0
		}
		picked = append(picked, s)
		rawW = append(rawW, -sideW)
		bVec = append(bVec, b)
	}
	// 3-pass Gram-Schmidt projection orthogonal to [1, beta] for dollar- & BTC-beta neutrality.
	m := float64(len(picked))
	for pass := 0; pass < 3; pass++ {
		var sumW, sumB, sumBW, sumB2 float64
		for i := range picked {
			sumW += rawW[i]
			sumB += bVec[i]
		}
		mw, mb := sumW/m, sumB/m
		for i := range picked {
			db := bVec[i] - mb
			sumBW += db * (rawW[i] - mw)
			sumB2 += db * db
		}
		slope := 0.0
		if sumB2 > 1e-6 {
			slope = sumBW / sumB2
		}
		for i := range picked {
			rawW[i] -= mw + slope*(bVec[i]-mb)
		}
	}
	var gross float64
	for _, w := range rawW {
		gross += math.Abs(w)
	}
	if gross <= 1e-9 {
		return map[string]float64{}, disp, 0
	}
	out := make(map[string]float64, len(picked))
	var netBeta float64
	for i, s := range picked {
		w := (rawW[i] / gross) * targetGross
		if w > maxSingle {
			w = maxSingle
		} else if w < -maxSingle {
			w = -maxSingle
		}
		if math.Abs(w) > 1e-5 {
			out[s] = w
			netBeta += w * bVec[i]
		}
	}
	return out, disp, netBeta
}

// 1. kyle_slow_mn — Holdout-verified core alpha!
type kyleSlowMNExpert struct{}

func (e *kyleSlowMNExpert) Meta() Meta {
	return Meta{
		ID:               IDKyleSlowMN,
		Name:             "Kyle's Lambda Slow Multi-Horizon (MN)",
		Family:           "order_flow",
		Status:           StatusActive,
		MinCapitalUSD:    50,
		PreferredRegimes: []string{"bull_trend", "bear_trend", "range_chop"},
		AntiRegimes:      []string{},
		Timeframe:        "7d/14d/30d (24h rebal)",
		TargetGross:      1.8,
		Description:      "Volume-normalized signed taker order flow (Spot+Perp) across 7d, 14d, and 30d horizons, dollar- and BTC-beta-neutralized via 3-pass Gram-Schmidt.",
		EvidenceSummary:  "Phase 1-3 verified: 53m $100->$712-$1,108 (with Trend MoE), standalone +1,057% large-cap Sh 2.14, 5/5 positive years, survives 60bp RT stress & 2026 Holdout.",
	}
}

func (e *kyleSlowMNExpert) Generate(view MarketView) Signal {
	kSide, maxMin, maxSingle := packParams(view.EquityUSD, 1.8)
	assets := eligibleSymbols(view, 2_000_000, maxMin, true)
	scores := make(map[string]float64, len(assets))
	for _, a := range assets {
		if sc, ok := kyleScore(a.Bars, []int{168, 336, 720}, []float64{0.25, 0.35, 0.40}, true); ok {
			scores[a.Symbol] = sc
		}
	}
	w, disp, beta := buildBetaNeutralBasket(scores, view.Betas, kSide, 1.8, maxSingle)
	return Signal{
		Valid:         len(w) >= 4,
		TargetWeights: w,
		Confidence:    math.Min(1.0, math.Max(0.35, disp/0.12)),
		Dispersion:    round4(disp),
		ExpectedGross: sumAbs(w),
		NetBTCBeta:    round4(beta),
		Rationale:     "Long strongest 7d/14d/30d aggressive Spot+Perp taker accumulation vs short heaviest distribution, BTC-beta neutralized.",
	}
}

// 2. kyle_fast_72h — Fast 72h Kyle Flow (Tier 3+ >= $400 recommended!)
type kyleFast72hExpert struct{}

func (e *kyleFast72hExpert) Meta() Meta {
	return Meta{
		ID:               IDKyleFast72h,
		Name:             "Kyle's Lambda Fast 72h Flow (MN)",
		Family:           "order_flow_fast",
		Status:           StatusWatch,
		MinCapitalUSD:    400,
		PreferredRegimes: []string{"bull_trend", "bear_trend"},
		AntiRegimes:      []string{"high_vol_shock"},
		Timeframe:        "72h (12h rebal)",
		TargetGross:      1.8,
		Description:      "Faster 72-hour beta-neutral taker order-flow sleeve. High Sharpe in maker mode at >=$400 diversification, but noisy with only 5 positions at $100.",
		EvidenceSummary:  "Phase 2-3: 53m compounded $100->$1,320 (BinMk) / $2,442 (HLMk) once diversified >$400, but cold $100 2026 Holdout fell to $67 (5 pos).",
	}
}

func (e *kyleFast72hExpert) Generate(view MarketView) Signal {
	kSide, maxMin, maxSingle := packParams(view.EquityUSD, 1.8)
	assets := eligibleSymbols(view, 3_000_000, maxMin, true)
	scores := make(map[string]float64, len(assets))
	for _, a := range assets {
		if sc, ok := kyleScore(a.Bars, []int{72}, []float64{1.0}, true); ok {
			scores[a.Symbol] = sc
		}
	}
	w, disp, beta := buildBetaNeutralBasket(scores, view.Betas, kSide, 1.8, maxSingle)
	var warns []string
	if view.EquityUSD < 400 {
		warns = append(warns, "small_account_warning: 72h fast flow broke down cold at $100 in 2026 Holdout (<$400 Tier 3 threshold)")
	}
	return Signal{
		Valid:         len(w) >= 4,
		TargetWeights: w,
		Confidence:    math.Min(1.0, math.Max(0.25, disp/0.18)),
		Dispersion:    round4(disp),
		ExpectedGross: sumAbs(w),
		NetBTCBeta:    round4(beta),
		Rationale:     "Short-horizon 72h taker order-flow momentum (maker-preferred, higher turnover).",
		Warnings:      warns,
	}
}

// 3. broad_trend_60 — Multi-horizon inverse-vol cross-sectional trend.
type broadTrend60Expert struct{}

func (e *broadTrend60Expert) Meta() Meta {
	return Meta{
		ID:               IDBroadTrend60,
		Name:             "Broad Multi-Horizon Trend (Top-60)",
		Family:           "trend",
		Status:           StatusActive,
		MinCapitalUSD:    50,
		PreferredRegimes: []string{"bull_trend", "bear_trend"},
		AntiRegimes:      []string{"range_chop"},
		Timeframe:        "3d/7d/14d/30d",
		TargetGross:      1.6,
		Description:      "Inverse-volatility multi-horizon time-series momentum across liquid crypto perpetuals.",
		EvidenceSummary:  "Phase 1-3: Strong diversifier paired with Kyle Flow; captured 2026 bear trend (-37% BTC) with low drawdown.",
	}
}

func (e *broadTrend60Expert) Generate(view MarketView) Signal {
	kSide, maxMin, maxSingle := packParams(view.EquityUSD, 1.6)
	assets := eligibleSymbols(view, 2_000_000, maxMin, false)
	raw := make(map[string]float64, len(assets))
	for _, a := range assets {
		n := len(a.Bars)
		cNow := a.Bars[n-1].Close
		vol := math.Max(a.TrailingVol7d, 0.35)
		sigH := func(h int) float64 {
			cPrev := a.Bars[n-1-h].Close
			if cPrev <= 0 {
				return 0
			}
			r := cNow/cPrev - 1.0
			scale := vol / math.Sqrt(8760.0/float64(h))
			return math.Tanh(r / math.Max(scale, 0.01))
		}
		sc := 0.15*sigH(72) + 0.25*sigH(168) + 0.30*sigH(336) + 0.30*sigH(720)
		if math.Abs(sc) >= 0.15 {
			raw[a.Symbol] = sc / vol
		}
	}
	w := topKAbsNormalize(raw, 2*kSide, 1.6, maxSingle)
	var beta float64
	for s, wt := range w {
		beta += wt * view.Betas[s]
	}
	return Signal{
		Valid:         len(w) >= 2,
		TargetWeights: w,
		Confidence:    regimeConf(view.BTCRegime, "bull_trend", "bear_trend", 0.85, 0.45),
		ExpectedGross: sumAbs(w),
		NetBTCBeta:    round4(beta),
		Rationale:     "Directional multi-horizon trend (72h/168h/336h/720h) scaled by inverse volatility.",
	}
}

// 4. funding_crowd_fade — Contrarian crowded funding & premium squeeze fade.
type fundingFadeExpert struct{}

func (e *fundingFadeExpert) Meta() Meta {
	return Meta{
		ID:               IDFundingFade,
		Name:             "Crowded Funding & Premium Fade",
		Family:           "carry_contrarian",
		Status:           StatusExperimental,
		MinCapitalUSD:    50,
		PreferredRegimes: []string{"range_chop", "high_vol_shock", "bear_trend"},
		AntiRegimes:      []string{"bull_trend"},
		Timeframe:        "72h funding accrual",
		TargetGross:      1.2,
		Description:      "Short overheated positive-funding longs and long deeply negative-funding shorts to collect funding yield and fade crowded leverage.",
		EvidenceSummary:  "Experimental independent sleeve: collects carry while fading extremes; best monitored via rolling shadow tracker.",
	}
}

func (e *fundingFadeExpert) Generate(view MarketView) Signal {
	kSide, maxMin, maxSingle := packParams(view.EquityUSD, 1.2)
	assets := eligibleSymbols(view, 2_000_000, maxMin, false)
	scores := make(map[string]float64, len(assets))
	for _, a := range assets {
		n := len(a.Bars)
		var fSum float64
		cnt := 0
		for i := n - 72; i < n; i++ {
			if a.Bars[i].FundingRate != 0 {
				fSum += a.Bars[i].FundingRate
				cnt++
			}
		}
		if cnt >= 2 {
			// Negative sign: short high positive funding, long negative funding!
			scores[a.Symbol] = -fSum
		}
	}
	w, disp, beta := buildBetaNeutralBasket(scores, view.Betas, kSide, 1.2, maxSingle)
	return Signal{
		Valid:         len(w) >= 4,
		TargetWeights: w,
		Confidence:    math.Min(0.85, math.Max(0.25, disp/0.005)),
		Dispersion:    round4(disp * 10000), // bps
		ExpectedGross: sumAbs(w),
		NetBTCBeta:    round4(beta),
		Rationale:     "Short highest 72h funding payers, long deepest negative funding receivers (collects carry).",
	}
}

// 5. rs_leaders_mom — Beta-adjusted relative strength leaders vs laggards.
type rsLeadersExpert struct{}

func (e *rsLeadersExpert) Meta() Meta {
	return Meta{
		ID:               IDRSLeaders,
		Name:             "Relative Strength Leaders vs Laggards",
		Family:           "momentum_xs",
		Status:           StatusExperimental,
		MinCapitalUSD:    50,
		PreferredRegimes: []string{"bull_trend", "bear_trend"},
		AntiRegimes:      []string{"range_chop"},
		Timeframe:        "7d/14d vol-adj",
		TargetGross:      1.6,
		Description:      "Cross-sectional long top volatility-adjusted BTC-residual winners vs short worst residual losers.",
		EvidenceSummary:  "Experimental momentum factor; complements order-flow signals in trending rotation regimes.",
	}
}

func (e *rsLeadersExpert) Generate(view MarketView) Signal {
	kSide, maxMin, maxSingle := packParams(view.EquityUSD, 1.6)
	assets := eligibleSymbols(view, 2_000_000, maxMin, false)
	scores := make(map[string]float64, len(assets))
	var btcRet14 float64
	for _, a := range view.Assets {
		if a.Symbol == "BTCUSDT" && len(a.Bars) >= 337 && a.Bars[len(a.Bars)-337].Close > 0 {
			btcRet14 = a.Bars[len(a.Bars)-1].Close/a.Bars[len(a.Bars)-337].Close - 1.0
		}
	}
	for _, a := range assets {
		n := len(a.Bars)
		c0, c14, c7 := a.Bars[n-1].Close, a.Bars[n-337].Close, a.Bars[n-169].Close
		if c14 <= 0 || c7 <= 0 {
			continue
		}
		beta := view.Betas[a.Symbol]
		res14 := (c0/c14 - 1.0) - beta*btcRet14
		res7 := (c0/c7 - 1.0) - 0.5*beta*btcRet14
		vol := math.Max(a.TrailingVol7d, 0.30)
		scores[a.Symbol] = (0.6*res14 + 0.4*res7) / vol
	}
	w, disp, beta := buildBetaNeutralBasket(scores, view.Betas, kSide, 1.6, maxSingle)
	return Signal{
		Valid:         len(w) >= 4,
		TargetWeights: w,
		Confidence:    regimeConf(view.BTCRegime, "bull_trend", "bear_trend", 0.75, 0.35),
		Dispersion:    round4(disp),
		ExpectedGross: sumAbs(w),
		NetBTCBeta:    round4(beta),
		Rationale:     "Long top BTC-residual relative-strength winners vs short weakest laggards.",
	}
}

// 6. range_mean_revert — Cross-sectional 72h residual reversion (marked Watch/Falsified caveat!).
type rangeMeanRevertExpert struct{}

func (e *rangeMeanRevertExpert) Meta() Meta {
	return Meta{
		ID:               IDRangeMeanRevert,
		Name:             "Short-Horizon Residual Reversion",
		Family:           "mean_reversion",
		Status:           StatusFalsified,
		MinCapitalUSD:    50,
		PreferredRegimes: []string{"range_chop"},
		AntiRegimes:      []string{"bull_trend", "bear_trend", "high_vol_shock"},
		Timeframe:        "24h residual fade",
		TargetGross:      1.0,
		Description:      "Fades 24h cross-sectional residual extremes. Retained ONLY as a falsified research control inside the registry so its failure stays observable.",
		EvidenceSummary:  "FALSIFIED in Phase 1 (gross 0bp Sharpe -0.47 to -1.52): short-horizon crypto flow is persistent, not mean-reverting.",
	}
}

func (e *rangeMeanRevertExpert) Generate(view MarketView) Signal {
	kSide, maxMin, maxSingle := packParams(view.EquityUSD, 1.0)
	assets := eligibleSymbols(view, 3_000_000, maxMin, false)
	scores := make(map[string]float64, len(assets))
	for _, a := range assets {
		n := len(a.Bars)
		c0, c24 := a.Bars[n-1].Close, a.Bars[n-25].Close
		if c24 <= 0 {
			continue
		}
		scores[a.Symbol] = -(c0/c24 - 1.0) / math.Max(a.TrailingVol7d, 0.35)
	}
	w, disp, beta := buildBetaNeutralBasket(scores, view.Betas, kSide, 1.0, maxSingle)
	return Signal{
		Valid:         len(w) >= 4,
		TargetWeights: w,
		Confidence:    0.15,
		Dispersion:    round4(disp),
		ExpectedGross: sumAbs(w),
		NetBTCBeta:    round4(beta),
		Rationale:     "Falsified baseline control: fades 24h residual price extremes.",
		Warnings:      []string{"falsified_control: empirically lost before fees in Phase 1 (crypto short-horizon flow persists)"},
	}
}

// 7. cash_carry_2t — Two-Tier Spot+Perp Cash-and-Carry (requires >= $500 clean).
type cashCarry2TExpert struct{}

func (e *cashCarry2TExpert) Meta() Meta {
	return Meta{
		ID:               IDCashCarry2T,
		Name:             "Two-Tier Spot+Perp Cash-and-Carry",
		Family:           "yield_arb",
		Status:           StatusWatch,
		MinCapitalUSD:    500,
		PreferredRegimes: []string{"bull_trend", "range_chop"},
		AntiRegimes:      []string{"bear_trend"},
		Timeframe:        "7d/3d funding yield",
		TargetGross:      1.0,
		Description:      "Delta-neutral Long Spot / Short Perp funding harvester. Requires paired Spot+Perp capital (>=$500 clean, >=$1,500 with BTC).",
		EvidenceSummary:  "Phase 1-2 verified at large scale (Sharpe 6.42 bull/chop, DD <= 2.1%), impaired below $500 by $5/$20/$50 MIN_NOTIONAL.",
	}
}

func (e *cashCarry2TExpert) Generate(view MarketView) Signal {
	if view.EquityUSD < 500 {
		return Signal{
			Valid:              true,
			TargetWeights:      map[string]float64{},
			RecommendedCashPct: 100,
			Confidence:         0.20,
			Rationale:          "Capital below $500 minimum for clean paired Spot+Perp cash-and-carry; holding cash.",
			Warnings:           []string{"capital_below_500_min_notional_pairing"},
		}
	}
	w := make(map[string]float64)
	for _, a := range view.Assets {
		if a.Symbol == "" || moe.NonCryptoExcluded[a.Symbol] || len(a.Bars) < 168 {
			continue
		}
		var f7 float64
		hasSpot := true
		for i := len(a.Bars) - 168; i < len(a.Bars); i++ {
			f7 += a.Bars[i].FundingRate
			if !a.Bars[i].HasSpot {
				hasSpot = false
			}
		}
		ann := f7 * (8760.0 / 168.0)
		if hasSpot && ann >= 0.15 {
			// Net delta-neutral representation (perp short leg only in pure-perp simulator).
			w[a.Symbol] = -0.10
		}
	}
	if len(w) > 5 {
		w = topKAbsNormalize(w, 5, 0.5, 0.12)
	}
	return Signal{
		Valid:         true,
		TargetWeights: w,
		Confidence:    0.65,
		ExpectedGross: sumAbs(w),
		Rationale:     "High positive-funding perp carry selection (paired spot required for true delta neutrality).",
	}
}

// 8. low_vol_defensive — Defensive low-volatility stabilizer tilt.
type lowVolDefensiveExpert struct{}

func (e *lowVolDefensiveExpert) Meta() Meta {
	return Meta{
		ID:               IDLowVolDefensive,
		Name:             "Low-Vol Defensive Quality Tilt",
		Family:           "defensive_vol",
		Status:           StatusWatch,
		MinCapitalUSD:    50,
		PreferredRegimes: []string{"high_vol_shock", "bear_trend"},
		AntiRegimes:      []string{"bull_trend"},
		Timeframe:        "7d realized vol",
		TargetGross:      1.0,
		Description:      "Long lowest-volatility liquid perpetuals vs short highest-volatility tail alts (use primarily in high-vol shock regimes; unconditional version was falsified in alt rallies).",
		EvidenceSummary:  "Phase 2: Deribit DVOL-gated VRP lifted Sharpe +1.1 to +2.8 vs unconditional placebo (HO 2026 +0.12 vs -1.49).",
	}
}

func (e *lowVolDefensiveExpert) Generate(view MarketView) Signal {
	if view.BTCRegime == "bull_trend" {
		return Signal{
			Valid:              true,
			TargetWeights:      map[string]float64{},
			RecommendedCashPct: 100,
			Confidence:         0.30,
			Rationale:          "Gated flat in bull_trend to avoid shorting high-beta alt rallies (VRP discipline).",
		}
	}
	kSide, maxMin, maxSingle := packParams(view.EquityUSD, 1.0)
	assets := eligibleSymbols(view, 3_000_000, maxMin, false)
	scores := make(map[string]float64, len(assets))
	for _, a := range assets {
		if a.TrailingVol7d > 0.05 {
			scores[a.Symbol] = -a.TrailingVol7d
		}
	}
	w, disp, beta := buildBetaNeutralBasket(scores, view.Betas, kSide, 1.0, maxSingle)
	return Signal{
		Valid:         len(w) >= 4,
		TargetWeights: w,
		Confidence:    regimeConf(view.BTCRegime, "high_vol_shock", "bear_trend", 0.70, 0.35),
		Dispersion:    round4(disp),
		ExpectedGross: sumAbs(w),
		NetBTCBeta:    round4(beta),
		Rationale:     "Defensive low-vol vs high-vol tilt (active only outside bull trends).",
	}
}

// 9. cash_reserve — Explicit 100% USDT Cash safe-haven expert.
type cashReserveExpert struct{}

func (e *cashReserveExpert) Meta() Meta {
	return Meta{
		ID:               IDCashReserve,
		Name:             "100% USDT Cash Reserve",
		Family:           "cash",
		Status:           StatusActive,
		MinCapitalUSD:    0,
		PreferredRegimes: []string{"high_vol_shock"},
		AntiRegimes:      []string{},
		Timeframe:        "instant",
		TargetGross:      0.0,
		Description:      "Explicit zero-risk USDT cash allocation enabling dynamic MoE and AI Traders to step aside completely during shocks or dead dispersion.",
		EvidenceSummary:  "Key $100 advantage: zero market impact to exit flat. CashOpt sat 27-31% in cash and remained positive across IS/OOS1/HO26.",
	}
}

func (e *cashReserveExpert) Generate(view MarketView) Signal {
	return Signal{
		Valid:              true,
		TargetWeights:      map[string]float64{},
		RecommendedCashPct: 100.0,
		Confidence:         1.0,
		ExpectedGross:      0.0,
		NetBTCBeta:         0.0,
		Rationale:          "Preserve 100% USDT capital with zero fees and zero directional/liquidation risk.",
	}
}

func topKAbsNormalize(raw map[string]float64, k int, targetGross, maxSingle float64) map[string]float64 {
	type kv struct {
		s string
		v float64
	}
	arr := make([]kv, 0, len(raw))
	for s, v := range raw {
		if math.Abs(v) > 1e-6 {
			arr = append(arr, kv{s, v})
		}
	}
	sort.Slice(arr, func(i, j int) bool {
		if math.Abs(arr[i].v) != math.Abs(arr[j].v) {
			return math.Abs(arr[i].v) > math.Abs(arr[j].v)
		}
		return arr[i].s < arr[j].s
	})
	if k > 0 && len(arr) > k {
		arr = arr[:k]
	}
	var sum float64
	for _, x := range arr {
		sum += math.Abs(x.v)
	}
	out := make(map[string]float64, len(arr))
	if sum <= 1e-9 {
		return out
	}
	for _, x := range arr {
		w := (x.v / sum) * targetGross
		if w > maxSingle {
			w = maxSingle
		} else if w < -maxSingle {
			w = -maxSingle
		}
		out[x.s] = w
	}
	return out
}

func sumAbs(m map[string]float64) float64 {
	var s float64
	for _, v := range m {
		s += math.Abs(v)
	}
	return round4(s)
}

func regimeConf(cur, p1, p2 string, hi, lo float64) float64 {
	if cur == p1 || cur == p2 {
		return hi
	}
	return lo
}
