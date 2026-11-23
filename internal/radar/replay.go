package radar

import (
	"context"
	"fmt"
	"sort"
)

// ScanCfg holds scanner and replay limits.
type ScanCfg struct {
	WarmupMS          int64 `json:"warmup_ms"`
	MinQuoteVolume24h int64 `json:"min_quote_volume_24h"`
	MaxSymbols        int   `json:"max_symbols"`
	StepHours         int64 `json:"step_hours"`
	MaxAlerts         int   `json:"max_alerts"`
	AlertCooldownMS   int64 `json:"alert_cooldown_ms"`
	IncludeBTC        bool  `json:"include_btc"`
}

// DefaultScanCfg is the conservative research scanner policy.
func DefaultScanCfg() ScanCfg {
	return ScanCfg{
		WarmupMS:          3 * DayMS,
		MinQuoteVolume24h: 500_000_000_000_000,
		MaxSymbols:        200,
		StepHours:         1,
		MaxAlerts:         5_000,
		AlertCooldownMS:   4 * H1MS,
	}
}

// BaselineReport is the V05 baseline on a replay window.
type BaselineReport struct {
	FromMS             int64  `json:"from_ms"`
	ToMS               int64  `json:"to_ms"`
	Symbols            int    `json:"symbols"`
	Samples            uint64 `json:"samples"`
	Signals            uint64 `json:"signals"`
	BaseHitPPM         int64  `json:"base_hit_ppm"`
	SignalHitPPM       int64  `json:"signal_hit_ppm"`
	BaseMeanNetPPM     int64  `json:"base_mean_net_ppm"`
	SignalMeanNetPPM   int64  `json:"signal_mean_net_ppm"`
	SignalMedianNetPPM int64  `json:"signal_median_net_ppm"`
	EdgeMeanPPM        int64  `json:"edge_mean_ppm"`
	EdgeHitPPM         int64  `json:"edge_hit_ppm"`
	CostPPM            int64  `json:"cost_ppm"`
	Note               string `json:"note"`
}

// ReplayReport is the scanner and paper book over a window.
type ReplayReport struct {
	FromMS     int64       `json:"from_ms"`
	ToMS       int64       `json:"to_ms"`
	Symbols    int         `json:"symbols"`
	Scanned    uint64      `json:"scanned"`
	Candidates uint64      `json:"candidates"`
	Ready      uint64      `json:"ready"`
	Alerts     int         `json:"alerts"`
	Book       BookResult  `json:"book"`
	Top        []Candidate `json:"top"`
}

// ScanAt scans one decision time across a symbol list.
func ScanAt(ctx context.Context, dataset *Dataset, atMS int64, symbols []string, cfg ScanCfg) ([]Candidate, error) {
	from := satSub(atMS, cfg.WarmupMS)
	btcBars, err := dataset.Bars(ctx, "BTCUSDT", from, atMS)
	if err != nil {
		return nil, err
	}
	btc := Compute("BTCUSDT", btcBars, nil, MarketContext{})
	result := make([]Candidate, 0)
	limit := cfg.MaxSymbols
	if limit <= 0 || limit > len(symbols) {
		limit = len(symbols)
	}
	for _, symbol := range symbols[:limit] {
		if IsStableBase(symbol) || (symbol == "BTCUSDT" && !cfg.IncludeBTC) {
			continue
		}
		bars, err := dataset.Bars(ctx, symbol, from, atMS)
		if err != nil {
			return nil, err
		}
		snapshot := Compute(symbol, bars, btc, MarketContext{})
		if snapshot == nil {
			continue
		}
		if snapshot.QuoteVolume24h < cfg.MinQuoteVolume24h {
			continue
		}
		if candidate := Evaluate(snapshot); candidate != nil {
			result = append(result, *candidate)
		}
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].Total > result[j].Total })
	return result, nil
}

// RunReplay runs the scanner and the paper opportunity book over [fromMS, toMS).
func RunReplay(ctx context.Context, dataset *Dataset, fromMS, toMS int64, cfg ScanCfg, bookCfg BookCfg, planCfg PlanCfg) (*ReplayReport, error) {
	if fromMS >= toMS {
		return nil, fmt.Errorf("replay window is empty")
	}
	newest, ok, err := dataset.NewestBarMS(ctx)
	if err != nil {
		return nil, err
	}
	if !ok {
		newest = toMS
	}
	dataEnd := satAdd(toMS, 2*DayMS)
	if maxEnd := satAdd(newest, 1); dataEnd > maxEnd {
		dataEnd = maxEnd
	}
	loadFrom := satSub(fromMS, cfg.WarmupMS)

	symbols, err := dataset.SymbolsWithData(ctx, loadFrom, toMS)
	if err != nil {
		return nil, err
	}
	filtered := symbols[:0]
	for _, symbol := range symbols {
		if !IsStableBase(symbol) {
			filtered = append(filtered, symbol)
		}
	}
	symbols = filtered
	if cfg.MaxSymbols > 0 && len(symbols) > cfg.MaxSymbols {
		symbols = symbols[:cfg.MaxSymbols]
	}
	if len(symbols) == 0 {
		return nil, fmt.Errorf("no symbols with data in the replay window")
	}

	btcBars, err := dataset.Bars(ctx, "BTCUSDT", loadFrom, dataEnd)
	if err != nil {
		return nil, err
	}
	btcByStep := btcByStep(btcBars, fromMS, toMS, cfg.StepHours)
	stepMS := satMul(cfg.StepHours, H1MS)
	if stepMS <= 0 {
		return nil, fmt.Errorf("replay step must be positive")
	}

	alerts := make([]Alert, 0)
	data := make(map[string][]Bar)
	var scanned, candidates, ready uint64
	top := make([]Candidate, 0, 50)
	lastAlert := map[string]int64{}

	for _, symbol := range symbols {
		bars, err := dataset.Bars(ctx, symbol, loadFrom, dataEnd)
		if err != nil {
			return nil, err
		}
		if len(bars) < 400 {
			continue
		}
		symbolAlerts := 0
		time := fromMS - positiveMod(fromMS, stepMS)
		for time < toMS {
			end := sort.Search(len(bars), func(i int) bool { return bars[i].OpenMS >= time })
			if end >= 400 {
				scanned++
				snapshot := Compute(symbol, bars[:end], btcByStep[time], MarketContext{})
				if snapshot != nil && snapshot.QuoteVolume24h >= cfg.MinQuoteVolume24h {
					if candidate := Evaluate(snapshot); candidate != nil {
						candidates++
						if len(top) < 50 {
							top = append(top, *candidate)
							sort.SliceStable(top, func(i, j int) bool { return top[i].Total > top[j].Total })
							if len(top) > 50 {
								top = top[:50]
							}
						}
						if candidate.State == StateReady {
							ready++
							last, seen := lastAlert[symbol]
							cooling := !seen || satSub(time, last) >= cfg.AlertCooldownMS
							if cooling && len(alerts) < cfg.MaxAlerts {
								if plan := BuildPlan(bars[:end], candidate, planCfg); plan != nil {
									lastAlert[symbol] = time
									symbolAlerts++
									alerts = append(alerts, Alert{Candidate: *candidate, Plan: *plan})
								}
							}
						}
					}
				}
			}
			time = satAdd(time, stepMS)
		}
		if symbolAlerts > 0 {
			data[symbol] = bars
		}
	}

	book := Simulate(alerts, data, bookCfg)
	return &ReplayReport{
		FromMS:     fromMS,
		ToMS:       toMS,
		Symbols:    len(symbols),
		Scanned:    scanned,
		Candidates: candidates,
		Ready:      ready,
		Alerts:     len(alerts),
		Book:       book,
		Top:        top,
	}, nil
}

func btcByStep(bars []Bar, fromMS, toMS, stepHours int64) map[int64]*Snapshot {
	stepMS := satMul(stepHours, H1MS)
	values := make(map[int64]*Snapshot)
	if stepMS <= 0 {
		return values
	}
	time := fromMS - positiveMod(fromMS, stepMS)
	for time < toMS {
		end := sort.Search(len(bars), func(i int) bool { return bars[i].OpenMS >= time })
		if end > 60 {
			if snapshot := Compute("BTCUSDT", bars[:end], nil, MarketContext{}); snapshot != nil {
				values[time] = snapshot
			}
		}
		time = satAdd(time, stepMS)
	}
	return values
}

func positiveMod(value, divisor int64) int64 {
	mod := value % divisor
	if mod < 0 {
		mod += divisor
	}
	return mod
}

// RunBaseline measures the V05 breakout rule against the unconditional base rate.
func RunBaseline(ctx context.Context, dataset *Dataset, fromMS, toMS int64, cfg ScanCfg, costPPM int64) (*BaselineReport, error) {
	newest, ok, err := dataset.NewestBarMS(ctx)
	if err != nil {
		return nil, err
	}
	if !ok {
		newest = toMS
	}
	dataEnd := satAdd(toMS, DayMS)
	if maxEnd := satAdd(newest, 1); dataEnd > maxEnd {
		dataEnd = maxEnd
	}
	loadFrom := satSub(fromMS, cfg.WarmupMS)
	symbols, err := dataset.SymbolsWithData(ctx, loadFrom, toMS)
	if err != nil {
		return nil, err
	}
	filtered := symbols[:0]
	for _, symbol := range symbols {
		if !IsStableBase(symbol) {
			filtered = append(filtered, symbol)
		}
	}
	symbols = filtered
	if cfg.MaxSymbols > 0 && len(symbols) > cfg.MaxSymbols {
		symbols = symbols[:cfg.MaxSymbols]
	}
	btcBars, err := dataset.Bars(ctx, "BTCUSDT", loadFrom, dataEnd)
	if err != nil {
		return nil, err
	}
	baseNet := make([]int64, 0)
	signalNet := make([]int64, 0)
	btcReturns := btcReturns4h(btcBars)

	for _, symbol := range symbols {
		bars, err := dataset.Bars(ctx, symbol, loadFrom, dataEnd)
		if err != nil {
			return nil, err
		}
		if len(bars) < BarsPerDay+BarsPer4H+15 {
			continue
		}
		index := BarsPerDay + BarsPer4H + 15
		for index+BarsPerDay < len(bars) {
			bar := bars[index]
			if bar.OpenMS < fromMS || bar.OpenMS >= toMS {
				index++
				continue
			}
			if bar.OpenMS%(4*H1MS) != 0 {
				index++
				continue
			}
			closePrice := bar.Close
			forward := bars[index+BarsPerDay].Close
			net := satSub(retPPM(closePrice, forward), costPPM)
			baseNet = append(baseNet, net)

			priorHigh := closePrice
			for _, value := range bars[index-BarsPer4H : index] {
				if value.High > priorHigh {
					priorHigh = value.High
				}
			}
			volumeNow := sumValues(bars[index-BarsPerHour:index], func(b Bar) int64 { return b.Volume })
			volumes := make([]int64, 0, 24)
			for k := 1; k <= 24; k++ {
				end := index - BarsPerHour*k
				start := end - BarsPerHour
				volumes = append(volumes, sumValues(bars[start:end], func(b Bar) int64 { return b.Volume }))
			}
			reference := median(volumes)
			rel := satSub(retPPM(bars[index-BarsPer4H].Close, closePrice), btcReturns[bar.OpenMS])
			passed := closePrice > priorHigh &&
				reference > 0 &&
				satMul(volumeNow, 1_000_000) > satMul(reference, 1_500_000) &&
				rel > 0
			if passed {
				signalNet = append(signalNet, net)
			}
			index++
		}
	}

	baseHit := hitPPM(baseNet)
	signalHit := hitPPM(signalNet)
	return &BaselineReport{
		FromMS:             fromMS,
		ToMS:               toMS,
		Symbols:            len(symbols),
		Samples:            uint64(len(baseNet)),
		Signals:            uint64(len(signalNet)),
		BaseHitPPM:         baseHit,
		SignalHitPPM:       signalHit,
		BaseMeanNetPPM:     mean(baseNet),
		SignalMeanNetPPM:   mean(signalNet),
		SignalMedianNetPPM: median(signalNet),
		EdgeMeanPPM:        satSub(mean(signalNet), mean(baseNet)),
		EdgeHitPPM:         satSub(signalHit, baseHit),
		CostPPM:            costPPM,
		Note:               "Four-hour signals, one 24h forward return each, overlapping by horizon; the base rate is every four-hour bar in the same window.",
	}, nil
}

func btcReturns4h(bars []Bar) map[int64]int64 {
	values := make(map[int64]int64)
	for index := BarsPer4H; index < len(bars); index++ {
		values[bars[index].OpenMS] = retPPM(bars[index-BarsPer4H].Close, bars[index].Close)
	}
	return values
}

func hitPPM(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	var wins int64
	for _, value := range values {
		if value > 0 {
			wins++
		}
	}
	return mulDiv(wins, 1_000_000, int64(len(values)))
}
