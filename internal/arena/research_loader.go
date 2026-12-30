package arena

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sort"

	"tetik/internal/experts"
	"tetik/internal/moe"
)

// rawHourBar matches the 128-byte binary archive layout in var/research/bars/*.bin.
type rawHourBar struct {
	OpenMS      int64
	Open        float64
	High        float64
	Low         float64
	Close       float64
	Volume      float64
	QuoteVol    float64
	TakerBuyVol float64
	TakerBuyQV  float64
	Trades      float64
	PremClose   float64
	SpotClose   float64
	SpotTakerQV float64
	SpotQV      float64
	FundingRate float64
	FundIntHrs  float64
}

// ResearchDataset holds a slice of real hourly Binance bars loaded from var/research/
// for strictly causal event-driven historical replay.
type ResearchDataset struct {
	Symbols []string
	Filters map[string]moe.ExchangeSymbolFilter
	Bars    map[string][]rawHourBar
	ByTS    map[string]map[int64]int
	Times   []int64
}

// LoadResearchDataset loads real historical bars and live exchange filters from dataDir.
func LoadResearchDataset(dataDir string, maxSymbols int, startMS, endMS int64) (*ResearchDataset, error) {
	barsDir := filepath.Join(dataDir, "bars")
	entries, err := os.ReadDir(barsDir)
	if err != nil {
		return nil, err
	}
	filters := make(map[string]moe.ExchangeSymbolFilter)
	if rawEF, err := os.ReadFile(filepath.Join(dataDir, "exchange_info.json")); err == nil {
		var ef struct {
			Futures map[string]struct {
				MinNotional float64 `json:"min_notional"`
				MinQty      float64 `json:"min_qty"`
				StepSize    float64 `json:"step_size"`
			} `json:"futures"`
		}
		if json.Unmarshal(rawEF, &ef) == nil {
			for sym, f := range ef.Futures {
				filters[sym] = moe.ExchangeSymbolFilter{
					MinNotionalUSD: f.MinNotional,
					MinQty:         f.MinQty,
					StepSize:       f.StepSize,
				}
			}
		}
	}

	// Load BTCUSDT first to establish canonical closed hourly clock.
	readOne := func(sym string) ([]rawHourBar, error) {
		raw, err := os.ReadFile(filepath.Join(barsDir, sym+".bin"))
		if err != nil {
			return nil, err
		}
		const recSize = 128
		if len(raw)%recSize != 0 {
			return nil, errors.New("partial hourly archive record")
		}
		n := len(raw) / recSize
		var out []rawHourBar
		buf := make([]rawHourBar, n)
		// Parse binary records directly (little-endian).
		for i := 0; i < n; i++ {
			off := i * recSize
			b := rawHourBar{
				OpenMS:      int64(binary.LittleEndian.Uint64(raw[off:])),
				Open:        math.Float64frombits(binary.LittleEndian.Uint64(raw[off+8:])),
				High:        math.Float64frombits(binary.LittleEndian.Uint64(raw[off+16:])),
				Low:         math.Float64frombits(binary.LittleEndian.Uint64(raw[off+24:])),
				Close:       math.Float64frombits(binary.LittleEndian.Uint64(raw[off+32:])),
				Volume:      math.Float64frombits(binary.LittleEndian.Uint64(raw[off+40:])),
				QuoteVol:    math.Float64frombits(binary.LittleEndian.Uint64(raw[off+48:])),
				TakerBuyVol: math.Float64frombits(binary.LittleEndian.Uint64(raw[off+56:])),
				TakerBuyQV:  math.Float64frombits(binary.LittleEndian.Uint64(raw[off+64:])),
				Trades:      math.Float64frombits(binary.LittleEndian.Uint64(raw[off+72:])),
				PremClose:   math.Float64frombits(binary.LittleEndian.Uint64(raw[off+80:])),
				SpotClose:   math.Float64frombits(binary.LittleEndian.Uint64(raw[off+88:])),
				SpotTakerQV: math.Float64frombits(binary.LittleEndian.Uint64(raw[off+96:])),
				SpotQV:      math.Float64frombits(binary.LittleEndian.Uint64(raw[off+104:])),
				FundingRate: math.Float64frombits(binary.LittleEndian.Uint64(raw[off+112:])),
				FundIntHrs:  math.Float64frombits(binary.LittleEndian.Uint64(raw[off+120:])),
			}
			buf[i] = b
		}
		// Keep 750h warmup prior to startMS up through endMS!
		warmStart := startMS - 760*3600_000
		for _, b := range buf {
			if b.OpenMS >= warmStart && (endMS == 0 || b.OpenMS <= endMS) && b.Close > 0 {
				out = append(out, b)
			}
		}
		return out, nil
	}

	btcBars, err := readOne("BTCUSDT")
	if err != nil || len(btcBars) < 730 {
		return nil, errors.New("BTCUSDT archive missing or insufficient for replay window")
	}

	// Select top liquid symbols active inside window to keep replay snappy & realistic.
	type cand struct {
		sym string
		qv  float64
		brs []rawHourBar
	}
	var cands []cand
	for _, ent := range entries {
		name := ent.Name()
		if len(name) < 5 || name[len(name)-4:] != ".bin" {
			continue
		}
		sym := name[:len(name)-4]
		if moe.NonCryptoExcluded[sym] {
			continue
		}
		brs, err := readOne(sym)
		if err != nil || len(brs) < 730 {
			continue
		}
		var qv float64
		for _, b := range brs {
			if b.OpenMS < startMS {
				qv += b.QuoteVol
			}
		}
		if qv <= 0 {
			continue
		}
		cands = append(cands, cand{sym: sym, qv: qv, brs: brs})
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].sym == "BTCUSDT" {
			return true
		}
		if cands[j].sym == "BTCUSDT" {
			return false
		}
		if cands[i].sym == "ETHUSDT" {
			return true
		}
		if cands[j].sym == "ETHUSDT" {
			return false
		}
		if cands[i].qv == cands[j].qv {
			return cands[i].sym < cands[j].sym
		}
		return cands[i].qv > cands[j].qv
	})
	if maxSymbols > 0 && len(cands) > maxSymbols {
		cands = cands[:maxSymbols]
	}

	ds := &ResearchDataset{
		Symbols: make([]string, 0, len(cands)),
		Filters: filters,
		Bars:    make(map[string][]rawHourBar, len(cands)),
		ByTS:    make(map[string]map[int64]int, len(cands)),
	}
	for _, c := range cands {
		ds.Symbols = append(ds.Symbols, c.sym)
		ds.Bars[c.sym] = c.brs
		m := make(map[int64]int, len(c.brs))
		// The hour ending at a decision instant is the newest observable bar.
		for i, b := range c.brs {
			m[b.OpenMS+3600000] = i
		}
		ds.ByTS[c.sym] = m
	}
	for _, b := range btcBars {
		if b.OpenMS >= startMS && (endMS == 0 || b.OpenMS <= endMS) {
			ds.Times = append(ds.Times, b.OpenMS+3600000)
		}
	}
	return ds, nil
}

// BuildCausalView constructs a strictly causal MarketView ending at asOfMS
// (with exact intra-bar High/Low and settled funding over the prior stepHours).
func (ds *ResearchDataset) BuildCausalView(asOfMS int64, stepHours int) (experts.MarketView, map[string]float64, map[string]float64, map[string]float64, bool) {
	if stepHours < 1 || stepHours > 24 {
		return experts.MarketView{}, nil, nil, nil, false
	}
	btcIdx, ok := ds.ByTS["BTCUSDT"][asOfMS]
	if !ok || btcIdx < 725 {
		return experts.MarketView{}, nil, nil, nil, false
	}
	btcBars := ds.Bars["BTCUSDT"]
	btcRetMap := make(map[int64]float64, 340)
	for i := btcIdx - 336; i <= btcIdx; i++ {
		if i > 0 && btcBars[i-1].Close > 0 {
			btcRetMap[btcBars[i].OpenMS] = btcBars[i].Close/btcBars[i-1].Close - 1.0
		}
	}

	var assets []moe.AssetFlowSnapshot
	prices := make(map[string]float64)
	highs := make(map[string]float64)
	lows := make(map[string]float64)
	betas := make(map[string]float64)
	vols := make(map[string]float64)
	adv := make(map[string]float64)
	fundLast := make(map[string]float64)
	fundDelta := make(map[string]float64)
	var btcFlowTail []moe.HourlyFlowBar

symbols:
	for _, sym := range ds.Symbols {
		idx, ok := ds.ByTS[sym][asOfMS]
		if !ok || idx < 725 {
			continue
		}
		src := ds.Bars[sym]
		tail := make([]moe.HourlyFlowBar, 726)
		var sumQV float64
		var winHi, winLo float64
		for k := 0; k < 726; k++ {
			b := src[idx-725+k]
			if b.OpenMS != asOfMS-int64(726-k)*3600000 || !(b.Low > 0 && b.Low <= min(b.Open, b.Close) && b.High >= max(b.Open, b.Close)) {
				continue symbols
			}
			hasSpot := !math.IsNaN(b.SpotQV) && b.SpotQV > 0 && !math.IsNaN(b.SpotTakerQV)
			fr := b.FundingRate
			if math.IsNaN(fr) {
				fr = 0
			}
			pc := b.PremClose
			hasPrem := !math.IsNaN(pc)
			if !hasPrem {
				pc = 0
			}
			tail[k] = moe.HourlyFlowBar{
				OpenMS:      b.OpenMS,
				Open:        b.Open,
				High:        b.High,
				Low:         b.Low,
				Close:       b.Close,
				QuoteVol:    b.QuoteVol,
				TakerBuyQV:  b.TakerBuyQV,
				HasTakerBuy: b.QuoteVol >= 0 && b.TakerBuyQV >= 0 && b.TakerBuyQV <= b.QuoteVol*1.001,
				PremClose:   pc,
				HasPrem:     hasPrem,
				SpotQV:      b.SpotQV,
				SpotTakerQV: b.SpotTakerQV,
				HasSpot:     hasSpot,
				FundingRate: fr,
			}
			if k >= 6 {
				sumQV += b.QuoteVol
			}
		}
		// Compute realized intra-step High/Low & funding accrued over the last stepHours!
		startK := max(0, idx-stepHours+1)
		winHi = src[startK].High
		winLo = src[startK].Low
		var fd float64
		for i := startK; i <= idx; i++ {
			if src[i].High > winHi {
				winHi = src[i].High
			}
			if src[i].Low < winLo && src[i].Low > 0 {
				winLo = src[i].Low
			}
			if !math.IsNaN(src[i].FundingRate) {
				fd += src[i].FundingRate
			}
		}
		// 7d realized vol & 14d BTC beta.
		var sumSq float64
		for k := 726 - 168; k < 726; k++ {
			r := tail[k].Close/tail[k-1].Close - 1.0
			sumSq += r * r
		}
		vol7 := math.Max(0.10, math.Sqrt(sumSq/168.0)*math.Sqrt(8760.0))
		beta := 1.0
		if sym != "BTCUSDT" {
			var xs, ys []float64
			for k := 726 - 336; k < 726; k++ {
				if rb, ok := btcRetMap[tail[k].OpenMS]; ok && tail[k-1].Close > 0 {
					xs = append(xs, rb)
					ys = append(ys, tail[k].Close/tail[k-1].Close-1.0)
				}
			}
			if len(xs) >= 48 {
				var mx, my, cov, vx float64
				for i := range xs {
					mx += xs[i]
					my += ys[i]
				}
				mx /= float64(len(xs))
				my /= float64(len(xs))
				for i := range xs {
					dx := xs[i] - mx
					cov += dx * (ys[i] - my)
					vx += dx * dx
				}
				if vx > 1e-12 {
					beta = math.Max(-0.5, math.Min(3.5, cov/vx))
				}
			}
		} else {
			btcFlowTail = tail
		}

		last := tail[725]
		assets = append(assets, moe.AssetFlowSnapshot{
			Symbol: sym, Bars: tail, TrailingBeta: beta, TrailingVol7d: vol7,
		})
		prices[sym] = last.Close
		highs[sym] = winHi
		lows[sym] = winLo
		betas[sym] = beta
		vols[sym] = vol7
		adv[sym] = sumQV / 30.0
		for _, b := range tail[1:] {
			if b.FundingRate != 0 {
				fundLast[sym] = b.FundingRate
			}
		}
		fundDelta[sym] = fd
	}
	if len(btcFlowTail) < 725 || len(assets) < 10 {
		return experts.MarketView{}, nil, nil, nil, false
	}
	reg := ClassifyBTCRegime(btcFlowTail)
	return experts.MarketView{
		AsOfMS:         asOfMS,
		BTCRegime:      reg,
		EquityUSD:      100.0,
		Assets:         assets,
		Prices:         prices,
		Betas:          betas,
		Vols7d:         vols,
		ADV30:          adv,
		FundingLast:    fundLast,
		FuturesFilters: ds.Filters,
	}, highs, lows, fundDelta, true
}

// ClassifyBTCRegime applies the same closed-hour regime criteria to both feeds.
func ClassifyBTCRegime(bars []moe.HourlyFlowBar) string {
	n := len(bars)
	if n < 721 {
		return "range_chop"
	}
	cNow := bars[n-1].Close
	var smaNow, smaPrev float64
	for i := n - 200; i < n; i++ {
		smaNow += bars[i].Close
	}
	smaNow /= 200.0
	for i := n - 272; i < n-72; i++ {
		smaPrev += bars[i].Close
	}
	smaPrev /= 200.0
	netMove := math.Abs(cNow - bars[n-73].Close)
	var path float64
	for i := n - 72; i < n; i++ {
		path += math.Abs(bars[i].Close - bars[i-1].Close)
	}
	er := 0.0
	if path > 0 {
		er = netMove / path
	}
	var v24, v720 float64
	for i := n - 24; i < n; i++ {
		r := bars[i].Close/bars[i-1].Close - 1.0
		v24 += r * r
	}
	v24 = math.Sqrt(v24 / 24.0)
	for i := n - 720; i < n; i++ {
		r := bars[i].Close/bars[i-1].Close - 1.0
		v720 += r * r
	}
	v720 = math.Sqrt(v720 / 720.0)
	if v720 > 0 && v24 >= 2.2*v720 && v24 >= 0.015 {
		return "high_vol_shock"
	}
	if er >= 0.20 && cNow > smaNow && smaNow > smaPrev {
		return "bull_trend"
	}
	if er >= 0.20 && cNow < smaNow && smaNow < smaPrev {
		return "bear_trend"
	}
	return "range_chop"
}
