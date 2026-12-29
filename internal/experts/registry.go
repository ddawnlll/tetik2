// Package experts implements a persistent, modular Expert Registry, independent
// strategy experts, causal rolling shadow-performance tracking, and an online
// Dynamic Mathematical Mixture-of-Experts allocator.
//
// All experts produce normalized, read-only target portfolio opinions. No expert
// has exchange-write authority; hard capital and risk limits are enforced
// independently by the portfolio execution engine.
package experts

import (
	"errors"
	"maps"
	"math"
	"slices"
	"sort"

	"tetik/internal/moe"
)

// Status classifies an expert's empirical lifecycle inside the registry.
type Status string

const (
	StatusActive       Status = "active"       // verified net-positive across multiple regimes
	StatusExperimental Status = "experimental" // promising or niche; tracked live, use with care
	StatusWatch        Status = "watch"        // conditional edge or capital/venue restriction
	StatusDeprecated   Status = "deprecated"   // replaced by stronger variant
	StatusFalsified    Status = "falsified"    // empirically falsified; kept for research memory
)

// Known independent expert IDs registered by default.
const (
	IDKyleSlowMN      = "kyle_slow_mn"
	IDKyleFast72h     = "kyle_fast_72h"
	IDBroadTrend60    = "broad_trend_60"
	IDFundingFade     = "funding_crowd_fade"
	IDRSLeaders       = "rs_leaders_mom"
	IDRangeMeanRevert = "range_mean_revert"
	IDCashCarry2T     = "cash_carry_2t"
	IDLowVolDefensive = "low_vol_defensive"
	IDCashReserve     = "cash_reserve"
)

// Meta stores durable descriptive and empirical research metadata for an expert.
type Meta struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Family           string   `json:"family"`
	Status           Status   `json:"status"`
	MinCapitalUSD    float64  `json:"min_capital_usd"`
	PreferredRegimes []string `json:"preferred_regimes"`
	AntiRegimes      []string `json:"anti_regimes"`
	Timeframe        string   `json:"timeframe"`
	TargetGross      float64  `json:"target_gross"`
	Description      string   `json:"description"`
	EvidenceSummary  string   `json:"evidence_summary"`
}

// MarketView is a strictly causal, closed-bar multi-symbol snapshot passed to
// every expert on a step. No future bars are ever included.
type MarketView struct {
	AsOfMS         int64                               `json:"as_of_ms"`
	BTCRegime      string                              `json:"btc_regime"`
	EquityUSD      float64                             `json:"equity_usd"`
	Assets         []moe.AssetFlowSnapshot             `json:"assets"`
	Prices         map[string]float64                  `json:"prices"`
	Betas          map[string]float64                  `json:"betas"`
	Vols7d         map[string]float64                  `json:"vols_7d"`
	ADV30          map[string]float64                  `json:"adv_30"`
	FundingLast    map[string]float64                  `json:"funding_last"`
	FuturesFilters map[string]moe.ExchangeSymbolFilter `json:"futures_filters,omitempty"`
}

// Signal is an expert's independent portfolio opinion at AsOfMS.
type Signal struct {
	ExpertID           string             `json:"expert_id"`
	AsOfMS             int64              `json:"as_of_ms"`
	Valid              bool               `json:"valid"`
	TargetWeights      map[string]float64 `json:"target_weights"`
	RecommendedCashPct float64            `json:"recommended_cash_pct"`
	Confidence         float64            `json:"confidence"`
	Dispersion         float64            `json:"dispersion"`
	ExpectedGross      float64            `json:"expected_gross"`
	NetBTCBeta         float64            `json:"net_btc_beta"`
	Rationale          string             `json:"rationale"`
	Warnings           []string           `json:"warnings,omitempty"`
}

// Expert is the modular contract implemented by every strategy expert.
type Expert interface {
	Meta() Meta
	Generate(view MarketView) Signal
}

// RegimeStats tracks an expert's realized shadow performance inside one regime.
type RegimeStats struct {
	Steps      int     `json:"steps"`
	TotalRet   float64 `json:"total_ret"`
	MeanRet    float64 `json:"mean_ret"`
	SumSqRet   float64 `json:"sum_sq_ret"`
	WinSteps   int     `json:"win_steps"`
	SharpeEst  float64 `json:"sharpe_est"`
	WinRatePct float64 `json:"win_rate_pct"`
}

// ExpertStats tracks continuous causal shadow performance for one expert,
// independent of whether the AI Trader or MoE currently allocates to it.
type ExpertStats struct {
	ExpertID       string                  `json:"expert_id"`
	ShadowEquity   float64                 `json:"shadow_equity"` // starts at 100.00
	PeakEquity     float64                 `json:"peak_equity"`
	MaxDrawdownPct float64                 `json:"max_drawdown_pct"`
	CurrentDDPct   float64                 `json:"current_dd_pct"`
	TotalReturnPct float64                 `json:"total_return_pct"`
	RollingSharpe  float64                 `json:"rolling_sharpe"`
	Recent7dRetPct float64                 `json:"recent_7d_ret_pct"`
	Recent30dPct   float64                 `json:"recent_30d_ret_pct"`
	WinRatePct     float64                 `json:"win_rate_pct"`
	AvgTurnover    float64                 `json:"avg_turnover"`
	StepsTracked   int                     `json:"steps_tracked"`
	RecentRets     []float64               `json:"recent_rets,omitempty"`
	LastWeights    map[string]float64      `json:"last_weights,omitempty"`
	LastSignal     *Signal                 `json:"last_signal,omitempty"`
	ByRegime       map[string]*RegimeStats `json:"by_regime"`
}

// RegistrySnapshot is the durable JSON-serializable state of the registry tracker.
type RegistrySnapshot struct {
	Version    int                     `json:"version"`
	LastAsOfMS int64                   `json:"last_as_of_ms"`
	Catalog    []Meta                  `json:"catalog"`
	Stats      map[string]*ExpertStats `json:"stats"`
	HedgeW     map[string]float64      `json:"hedge_weights"`
}

// Registry holds all registered experts and continuously scores their causal
// shadow PnL after realistic fees and funding.
type Registry struct {
	order   []string
	experts map[string]Expert
	stats   map[string]*ExpertStats
	hedgeW  map[string]float64
	lastMS  int64
	lastPx  map[string]float64
}

// NewDefaultRegistry initializes the full modular Tetik2 expert ensemble
// preserving Phase 1, Phase 2, and Phase 3 research knowledge.
func NewDefaultRegistry() *Registry {
	r := &Registry{
		experts: make(map[string]Expert),
		stats:   make(map[string]*ExpertStats),
		hedgeW:  make(map[string]float64),
		lastPx:  make(map[string]float64),
	}
	defaults := []Expert{
		&kyleSlowMNExpert{},
		&kyleFast72hExpert{},
		&broadTrend60Expert{},
		&fundingFadeExpert{},
		&rsLeadersExpert{},
		&rangeMeanRevertExpert{},
		&cashCarry2TExpert{},
		&lowVolDefensiveExpert{},
		&cashReserveExpert{},
	}
	for _, ex := range defaults {
		_ = r.Register(ex)
	}
	return r
}

// Register adds a new modular expert to the registry without disturbing existing
// experts' accumulated statistics.
func (r *Registry) Register(ex Expert) error {
	if ex == nil {
		return errors.New("nil expert")
	}
	m := ex.Meta()
	if m.ID == "" {
		return errors.New("expert ID cannot be empty")
	}
	if _, exists := r.experts[m.ID]; !exists {
		r.order = append(r.order, m.ID)
	}
	r.experts[m.ID] = ex
	if _, ok := r.stats[m.ID]; !ok {
		r.stats[m.ID] = &ExpertStats{
			ExpertID:     m.ID,
			ShadowEquity: 100.0,
			PeakEquity:   100.0,
			LastWeights:  make(map[string]float64),
			ByRegime:     make(map[string]*RegimeStats),
		}
	}
	if _, ok := r.hedgeW[m.ID]; !ok {
		// Initialize Hedge weights uniformly over eligible active experts; others start smaller.
		r.hedgeW[m.ID] = 1.0
	}
	return nil
}

// Catalog returns deterministic metadata for all registered experts.
func (r *Registry) Catalog() []Meta {
	out := make([]Meta, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, r.experts[id].Meta())
	}
	return out
}

// Stats returns a copy of all rolling expert performance stats.
func (r *Registry) Stats() map[string]ExpertStats {
	out := make(map[string]ExpertStats, len(r.stats))
	for id, s := range r.stats {
		cp := *s
		cp.ByRegime = make(map[string]*RegimeStats, len(s.ByRegime))
		for k, v := range s.ByRegime {
			vc := *v
			cp.ByRegime[k] = &vc
		}
		out[id] = cp
	}
	return out
}

// SignalMap generates fresh independent signals for every registered expert.
func (r *Registry) SignalMap(view MarketView) map[string]Signal {
	out := make(map[string]Signal, len(r.order))
	for _, id := range r.order {
		sig := r.experts[id].Generate(view)
		sig.ExpertID = id
		sig.AsOfMS = view.AsOfMS
		out[id] = sig
	}
	return out
}

// Leaderboard returns experts ranked by a composite causal risk-adjusted score.
type LeaderboardRow struct {
	ExpertID       string  `json:"expert_id"`
	Status         Status  `json:"status"`
	MinCapitalUSD  float64 `json:"min_capital_usd"`
	ShadowEquity   float64 `json:"shadow_equity"`
	TotalReturnPct float64 `json:"total_return_pct"`
	Recent7dRetPct float64 `json:"recent_7d_ret_pct"`
	Recent30dPct   float64 `json:"recent_30d_ret_pct"`
	RollingSharpe  float64 `json:"rolling_sharpe"`
	MaxDrawdownPct float64 `json:"max_drawdown_pct"`
	CurrentDDPct   float64 `json:"current_dd_pct"`
	WinRatePct     float64 `json:"win_rate_pct"`
	RegimeSharpe   float64 `json:"regime_sharpe"`
	RegimeSteps    int     `json:"regime_steps"`
	DynamicWeight  float64 `json:"dynamic_weight"`
	StepsTracked   int     `json:"steps_tracked"`
}

// Leaderboard produces a sorted performance table for the AI Trader and reports.
func (r *Registry) Leaderboard(currentRegime string, mathWeights map[string]float64) []LeaderboardRow {
	rows := make([]LeaderboardRow, 0, len(r.order))
	for _, id := range r.order {
		m := r.experts[id].Meta()
		st := r.stats[id]
		var regSh float64
		var regSteps int
		if rs, ok := st.ByRegime[currentRegime]; ok {
			regSh = rs.SharpeEst
			regSteps = rs.Steps
		}
		rows = append(rows, LeaderboardRow{
			ExpertID:       id,
			Status:         m.Status,
			MinCapitalUSD:  m.MinCapitalUSD,
			ShadowEquity:   round4(st.ShadowEquity),
			TotalReturnPct: round4(st.TotalReturnPct),
			Recent7dRetPct: round4(st.Recent7dRetPct),
			Recent30dPct:   round4(st.Recent30dPct),
			RollingSharpe:  round4(st.RollingSharpe),
			MaxDrawdownPct: round4(st.MaxDrawdownPct),
			CurrentDDPct:   round4(st.CurrentDDPct),
			WinRatePct:     round4(st.WinRatePct),
			RegimeSharpe:   round4(regSh),
			RegimeSteps:    regSteps,
			DynamicWeight:  round4(mathWeights[id]),
			StepsTracked:   st.StepsTracked,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].RollingSharpe != rows[j].RollingSharpe {
			return rows[i].RollingSharpe > rows[j].RollingSharpe
		}
		return rows[i].TotalReturnPct > rows[j].TotalReturnPct
	})
	return rows
}

// UpdateShadowAndSignals evaluates realized shadow PnL on every expert's PRIOR
// weights (strictly zero lookahead!), updates per-regime statistics and Hedge
// weights, and then computes fresh signals for AsOfMS.
func (r *Registry) UpdateShadowAndSignals(view MarketView, fundingDelta map[string]float64, costRatePerSide float64, stepsPerYear float64) map[string]Signal {
	if stepsPerYear <= 0 {
		stepsPerYear = 365.0
	}
	if costRatePerSide < 0 {
		costRatePerSide = 0.0010
	}
	// 1. Score prior weights against realized price + funding change (lastPx -> view.Prices).
	if r.lastMS > 0 && len(r.lastPx) > 0 && view.AsOfMS > r.lastMS {
		for _, id := range r.order {
			st := r.stats[id]
			var stepRet float64
			for _, sym := range slices.Sorted(maps.Keys(st.LastWeights)) {
				w := st.LastWeights[sym]
				prev := r.lastPx[sym]
				cur := view.Prices[sym]
				if prev <= 0 || cur <= 0 {
					continue
				}
				rPx := cur/prev - 1.0
				fr := fundingDelta[sym]
				// Positive funding is paid by longs, collected by shorts.
				stepRet += w * (rPx - fr)
			}
			// Apply conservative turnover fee only when weights change (recorded below on rebalance).
			if stepRet < -0.50 {
				stepRet = -0.50
			}
			if stepRet > 0.50 {
				stepRet = 0.50
			}
			st.ShadowEquity *= (1.0 + stepRet)
			if st.ShadowEquity < 1.0 {
				st.ShadowEquity = 1.0
			}
			if st.ShadowEquity > st.PeakEquity {
				st.PeakEquity = st.ShadowEquity
			}
			st.TotalReturnPct = (st.ShadowEquity/100.0 - 1.0) * 100.0
			st.CurrentDDPct = 0
			if st.PeakEquity > 0 {
				st.CurrentDDPct = (st.PeakEquity - st.ShadowEquity) / st.PeakEquity * 100.0
				if st.CurrentDDPct > st.MaxDrawdownPct {
					st.MaxDrawdownPct = st.CurrentDDPct
				}
			}
			st.StepsTracked++
			st.RecentRets = append(st.RecentRets, stepRet)
			if len(st.RecentRets) > 365 {
				st.RecentRets = st.RecentRets[len(st.RecentRets)-365:]
			}
			st.RollingSharpe = calcSharpe(st.RecentRets, stepsPerYear)
			st.Recent7dRetPct = compoundTailPct(st.RecentRets, int(math.Max(1, math.Round(7.0*(stepsPerYear/365.0)))))
			st.Recent30dPct = compoundTailPct(st.RecentRets, int(math.Max(1, math.Round(30.0*(stepsPerYear/365.0)))))
			wins := 0
			for _, x := range st.RecentRets {
				if x > 0 {
					wins++
				}
			}
			if len(st.RecentRets) > 0 {
				st.WinRatePct = 100.0 * float64(wins) / float64(len(st.RecentRets))
			}
			rs := st.ByRegime[view.BTCRegime]
			if rs == nil {
				rs = &RegimeStats{}
				st.ByRegime[view.BTCRegime] = rs
			}
			rs.Steps++
			rs.TotalRet += stepRet
			rs.MeanRet = rs.TotalRet / float64(rs.Steps)
			rs.SumSqRet += stepRet * stepRet
			if stepRet > 0 {
				rs.WinSteps++
			}
			rs.WinRatePct = 100.0 * float64(rs.WinSteps) / float64(rs.Steps)
			if rs.Steps >= 5 {
				variance := rs.SumSqRet/float64(rs.Steps) - rs.MeanRet*rs.MeanRet
				if variance > 1e-12 {
					rs.SharpeEst = (rs.MeanRet / math.Sqrt(variance)) * math.Sqrt(stepsPerYear)
				}
			}

			// Online Multiplicative Weights (Hedge) update with drawdown-awareness.
			eta := 2.0
			reward := stepRet - 0.15*math.Max(0, st.CurrentDDPct/100.0-0.10)*0.01
			r.hedgeW[id] *= math.Exp(math.Max(-0.35, math.Min(0.35, eta*reward)))
			if r.hedgeW[id] < 0.05 {
				r.hedgeW[id] = 0.05
			}
			if r.hedgeW[id] > 10.0 {
				r.hedgeW[id] = 10.0
			}
		}
	}

	// 2. Generate new independent signals & charge shadow turnover fee into shadow equity.
	sigs := r.SignalMap(view)
	for _, id := range r.order {
		sig := sigs[id]
		st := r.stats[id]
		if sig.Valid {
			var turn float64
			seen := make(map[string]bool)
			for _, s := range slices.Sorted(maps.Keys(st.LastWeights)) {
				w := st.LastWeights[s]
				seen[s] = true
				turn += math.Abs(sig.TargetWeights[s] - w)
			}
			for _, s := range slices.Sorted(maps.Keys(sig.TargetWeights)) {
				w := sig.TargetWeights[s]
				if !seen[s] {
					turn += math.Abs(w)
				}
			}
			if r.lastMS > 0 && turn > 0 {
				fee := turn * costRatePerSide
				st.ShadowEquity *= math.Max(0.5, 1.0-fee)
				st.TotalReturnPct = (st.ShadowEquity/100.0 - 1.0) * 100.0
				st.AvgTurnover = 0.9*st.AvgTurnover + 0.1*turn
			}
			st.LastWeights = copyWeights(sig.TargetWeights)
		} else {
			st.LastWeights = nil
		}
		sigCopy := sig
		st.LastSignal = &sigCopy
	}

	r.lastMS = view.AsOfMS
	r.lastPx = make(map[string]float64, len(view.Prices))
	for k, v := range view.Prices {
		r.lastPx[k] = v
	}
	return sigs
}

// DynamicMathMoEWeights computes online, zero-LLM-cost Dynamic Mathematical MoE
// capital weights across registered experts using strictly causal rolling
// performance + regime affinity + capital eligibility + online pruning +
// cash reserve rotation.
func (r *Registry) DynamicMathMoEWeights(equityUSD float64, btcRegime string, sigs map[string]Signal) map[string]float64 {
	type scored struct {
		id string
		w  float64
	}
	var cands []scored
	cashW := 0.0
	for _, id := range r.order {
		m := r.experts[id].Meta()
		sig, ok := sigs[id]
		if !ok || !sig.Valid {
			continue
		}
		if id == IDCashReserve {
			// Mild cash cushion during extreme shock rather than panic-liquidating all alpha at the bottom.
			if btcRegime == "high_vol_shock" {
				cashW = 0.25
			}
			continue
		}
		// Never allocate to falsified or deprecated experts automatically,
		// and strictly honor minimum capital thresholds (e.g. $400 for fast 72h, $500 for spot carry).
		if m.Status == StatusFalsified || m.Status == StatusDeprecated {
			continue
		}
		if m.MinCapitalUSD > equityUSD {
			continue
		}
		st := r.stats[id]
		// Online pruning: drop an individual non-active expert only after sufficient
		// evidence (>= 60 steps) AND negative rolling Sharpe (< 0.0).
		if st.StepsTracked >= 60 && st.RollingSharpe < 0.0 && m.Status != StatusActive {
			continue
		}

		// Prior weight by empirical status + regime affinity.
		prior := 0.20
		switch m.Status {
		case StatusActive:
			prior = 1.00
		case StatusWatch:
			prior = 0.45
		case StatusExperimental:
			// Experimental sleeves start small until rolling shadow evidence earns capital!
			prior = 0.30
		}
		for _, pr := range m.PreferredRegimes {
			if pr == btcRegime {
				prior *= 1.15
				break
			}
		}
		for _, ar := range m.AntiRegimes {
			if ar == btcRegime {
				prior *= 0.80
				break
			}
		}

		// Smooth slow Bayesian performance shrinkage (no daily whipsaw switching!).
		perfMult := 1.0
		if st.StepsTracked >= 30 {
			// Blend prior with realized rolling Sharpe smoothly as sample grows.
			cred := math.Min(1.0, float64(st.StepsTracked-30)/90.0)
			shScore := math.Max(0.10, 1.0+0.60*math.Tanh(st.RollingSharpe/2.0))
			if st.RollingSharpe < -0.25 {
				shScore *= 0.25
			}
			perfMult = (1.0-cred)*1.0 + cred*shScore
		}

		w := prior * perfMult * math.Max(0.40, sig.Confidence)
		if w > 0 && !math.IsNaN(w) && !math.IsInf(w, 0) {
			cands = append(cands, scored{id: id, w: w})
		}
	}
	out := make(map[string]float64)
	if len(cands) == 0 {
		out[IDCashReserve] = 1.0
		return out
	}
	// Smooth diversification over Top-3 strongest experts (zero panic whipsaw!).
	sort.Slice(cands, func(i, j int) bool { return cands[i].w > cands[j].w })
	maxK := 3
	if len(cands) > maxK {
		cands = cands[:maxK]
	}
	var total float64
	for _, c := range cands {
		total += c.w
	}
	activeBudget := math.Max(0, 1.0-cashW)
	for _, c := range cands {
		out[c.id] = (c.w / total) * activeBudget
	}
	if cashW > 0 {
		out[IDCashReserve] = cashW
	}
	return out
}

// BlendSignals merges multiple expert signals according to non-negative weights
// summing to <= 1.0 (remaining weight sits in USDT cash).
func BlendSignals(sigs map[string]Signal, expertWeights map[string]float64, directTilts map[string]float64) (map[string]float64, float64) {
	combined := make(map[string]float64)
	var sumAlloc float64
	for _, id := range slices.Sorted(maps.Keys(expertWeights)) {
		w := expertWeights[id]
		if w <= 0 || id == IDCashReserve {
			continue
		}
		sig, ok := sigs[id]
		if !ok || !sig.Valid {
			continue
		}
		sumAlloc += w
		for sym, sw := range sig.TargetWeights {
			combined[sym] += w * sw
		}
	}
	for sym, tw := range directTilts {
		if math.Abs(tw) > 1e-6 {
			combined[sym] += tw
		}
	}
	// Clean near-zero residuals.
	for sym, w := range combined {
		if math.Abs(w) < 1e-5 {
			delete(combined, sym)
		}
	}
	cashPct := math.Max(0, math.Min(100, (1.0-math.Min(1.0, sumAlloc))*100.0))
	return combined, cashPct
}

// Snapshot exports the durable state of the registry for restart safety.
func (r *Registry) Snapshot() RegistrySnapshot {
	statsCopy := make(map[string]*ExpertStats, len(r.stats))
	for id, s := range r.stats {
		cp := *s
		cp.LastWeights = copyWeights(s.LastWeights)
		cp.ByRegime = make(map[string]*RegimeStats, len(s.ByRegime))
		for k, v := range s.ByRegime {
			vc := *v
			cp.ByRegime[k] = &vc
		}
		statsCopy[id] = &cp
	}
	hw := make(map[string]float64, len(r.hedgeW))
	for k, v := range r.hedgeW {
		hw[k] = v
	}
	return RegistrySnapshot{
		Version:    1,
		LastAsOfMS: r.lastMS,
		Catalog:    r.Catalog(),
		Stats:      statsCopy,
		HedgeW:     hw,
	}
}

// Restore loads durable rolling statistics and Hedge weights back into the registry.
func (r *Registry) Restore(snap RegistrySnapshot, prices map[string]float64) {
	if snap.LastAsOfMS > 0 {
		r.lastMS = snap.LastAsOfMS
	}
	for id, s := range snap.Stats {
		if _, ok := r.experts[id]; ok && s != nil {
			cp := *s
			cp.LastWeights = copyWeights(s.LastWeights)
			if cp.ByRegime == nil {
				cp.ByRegime = make(map[string]*RegimeStats)
			}
			r.stats[id] = &cp
		}
	}
	for id, w := range snap.HedgeW {
		if _, ok := r.experts[id]; ok && w > 0 {
			r.hedgeW[id] = w
		}
	}
	if len(prices) > 0 {
		r.lastPx = make(map[string]float64, len(prices))
		for k, v := range prices {
			r.lastPx[k] = v
		}
	}
}

func copyWeights(m map[string]float64) map[string]float64 {
	out := make(map[string]float64, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func calcSharpe(rets []float64, stepsPerYear float64) float64 {
	if len(rets) < 5 {
		return 0
	}
	var mean float64
	for _, x := range rets {
		mean += x
	}
	mean /= float64(len(rets))
	var v float64
	for _, x := range rets {
		d := x - mean
		v += d * d
	}
	sd := math.Sqrt(v / float64(len(rets)-1))
	if sd <= 1e-12 {
		return 0
	}
	return (mean / sd) * math.Sqrt(stepsPerYear)
}

func compoundTailPct(rets []float64, k int) float64 {
	if len(rets) == 0 || k <= 0 {
		return 0
	}
	start := len(rets) - k
	if start < 0 {
		start = 0
	}
	eq := 1.0
	for _, r := range rets[start:] {
		eq *= (1.0 + r)
	}
	return (eq - 1.0) * 100.0
}

func round4(v float64) float64 {
	return math.Round(v*10000.0) / 10000.0
}
