package marketdata

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// weightWindowMS is the exchange's per-minute request-weight window.
const weightWindowMS int64 = 60_000

// weightBudget is the archiver's own fixed-window counter, so it can stop
// before the exchange does.
type weightBudget struct {
	limit         int
	usedUnits     int
	windowStartMS int64
}

func newWeightBudget(limit int, nowMS int64) weightBudget {
	if limit < 1 {
		limit = 1
	}
	return weightBudget{
		limit:         limit,
		windowStartMS: floorDiv64(nowMS, weightWindowMS) * weightWindowMS,
	}
}

func (b *weightBudget) used() int { return b.usedUnits }

func (b *weightBudget) remaining() int {
	if b.usedUnits >= b.limit {
		return 0
	}
	return b.limit - b.usedUnits
}

// reserve spends units, or returns the milliseconds until the next window.
func (b *weightBudget) reserve(units int, nowMS int64) (int64, bool) {
	windowStart := floorDiv64(nowMS, weightWindowMS) * weightWindowMS
	if windowStart != b.windowStartMS {
		b.windowStartMS = windowStart
		b.usedUnits = 0
	}
	if b.usedUnits+units > b.limit {
		elapsed := nowMS - windowStart
		wait := weightWindowMS - elapsed
		if wait < 1 {
			wait = 1
		}
		return wait, false
	}
	b.usedUnits += units
	return 0, true
}

type cycleReport struct {
	cellMS   int64
	symbols  int
	requests int64
	written  int64
	missing  int64
	outcome  string
	reason   *string
}

type cycleOutcome struct {
	report   *cycleReport
	diskFull bool
	usedMiB  int64
	limitMiB int64
}

type collector struct {
	source marketSource
	store  *archiveStore
	now    func() time.Time
	cfg    *archiveConfig
	budget weightBudget
}

func newCollector(source marketSource, store *archiveStore, cfg *archiveConfig, now func() time.Time) *collector {
	if now == nil {
		now = time.Now
	}
	nowMS := now().UnixMilli()
	return &collector{
		source: source,
		store:  store,
		now:    now,
		cfg:    cfg,
		budget: newWeightBudget(cfg.weightBudget(2_400), nowMS),
	}
}

func (c *collector) setWeightLimit(exchangeLimit int) {
	nowMS := c.now().UnixMilli()
	limit := c.cfg.weightBudget(exchangeLimit)
	used := c.budget.used()
	c.budget = newWeightBudget(limit, nowMS)
	if used > limit {
		used = limit
	}
	c.budget.reserve(used, nowMS)
}

func (c *collector) cycle(ctx context.Context) (cycleOutcome, error) {
	used := c.store.diskBytes()
	limit := c.cfg.maxDiskBytes()
	if used >= limit {
		return cycleOutcome{
			diskFull: true,
			usedMiB:  used / (1024 * 1024),
			limitMiB: limit / (1024 * 1024),
		}, nil
	}
	nowMS := c.now().UnixMilli()
	// Every datum describes the last completed cell: marks are read just after
	// its boundary, and the data endpoints publish that same cell.
	cell := cellOf(nowMS) - archiveCellMS
	report := &cycleReport{cellMS: cell, outcome: "ok"}

	symbols, err := c.refreshUniverse(ctx, cell, nowMS, report)
	if err != nil {
		return cycleOutcome{}, err
	}
	report.symbols = len(symbols)
	if err := c.writeMarks(ctx, cell, nowMS, symbols, report); err != nil {
		return cycleOutcome{}, err
	}

	for _, entry := range symbols {
		if wait, ok := c.budget.reserve(weightData, nowMS); !ok {
			if err := c.store.markMissing(datasetOpenInterest, entry.symbol, cell, "budget_deferred", 1, nowMS); err != nil {
				return cycleOutcome{}, err
			}
			if err := c.store.markMissing(datasetTakerFlow, entry.symbol, cell, "budget_deferred", 1, nowMS); err != nil {
				return cycleOutcome{}, err
			}
			report.missing += 2
			report.outcome = "throttled"
			setReason(report, fmt.Sprintf("weight budget spent, next window in %d ms", wait))
			break
		}
		report.requests++
		if err := c.collectOpenInterest(ctx, entry.symbol, cell, nowMS, report); err != nil {
			return cycleOutcome{}, err
		}
		report.requests++
		if err := c.collectTakerFlow(ctx, entry.symbol, cell, nowMS, report); err != nil {
			return cycleOutcome{}, err
		}
	}

	if report.outcome == "ok" && report.missing > 0 {
		report.outcome = "partial"
	}
	finished := c.now().UnixMilli()
	if err := c.store.writeCycle(cycleRecord{
		cellMS:     cell,
		startedMS:  nowMS,
		finishedMS: &finished,
		outcome:    report.outcome,
		reason:     report.reason,
		requests:   report.requests,
		symbols:    int64(report.symbols),
	}); err != nil {
		return cycleOutcome{}, err
	}
	return cycleOutcome{report: report}, nil
}

func setReason(report *cycleReport, reason string) {
	if report.reason == nil {
		value := reason
		report.reason = &value
	}
}

func (c *collector) refreshUniverse(ctx context.Context, cell, nowMS int64, report *cycleReport) ([]universeEntry, error) {
	if wait, ok := c.budget.reserve(weightExchangeInfo, nowMS); !ok {
		report.outcome = "throttled"
		return c.fallbackUniverse(cell, nowMS, fmt.Sprintf("budget_deferred, next window in %d ms", wait), report)
	}
	report.requests++
	info, err := c.source.exchangeInfo(ctx)
	if err != nil {
		report.outcome = "universe_stale"
		return c.fallbackUniverse(cell, nowMS, "exchangeInfo: "+err.Error(), report)
	}
	if info.weightLimit != nil {
		c.setWeightLimit(*info.weightLimit)
	}
	if _, ok := c.budget.reserve(weightTickers, nowMS); !ok {
		report.outcome = "throttled"
		return c.fallbackUniverse(cell, nowMS, "budget_deferred before the ticker", report)
	}
	report.requests++
	tickers, err := c.source.tickers(ctx)
	if err != nil {
		report.outcome = "universe_stale"
		return c.fallbackUniverse(cell, nowMS, "ticker/24hr: "+err.Error(), report)
	}
	entries := selectUniverse(info, tickers, c.cfg.maxSymbols)
	if len(entries) == 0 {
		report.outcome = "universe_stale"
		return c.fallbackUniverse(cell, nowMS, "no_eligible_symbol", report)
	}
	if err := c.store.writeUniverse(cell, entries, nowMS); err != nil {
		return nil, err
	}
	report.written += int64(len(entries))
	return entries, nil
}

func (c *collector) fallbackUniverse(cell, nowMS int64, reason string, report *cycleReport) ([]universeEntry, error) {
	entries, err := c.store.lastUniverse()
	if err != nil {
		return nil, err
	}
	marker := reason
	if len(entries) == 0 {
		marker = "universe_unknown: " + reason
	}
	if err := c.store.markMissing(datasetUniverse, "", cell, marker, 1, nowMS); err != nil {
		return nil, err
	}
	report.missing++
	setReason(report, reason)
	return entries, nil
}

func (c *collector) writeMarks(ctx context.Context, cell, nowMS int64, symbols []universeEntry, report *cycleReport) error {
	if wait, ok := c.budget.reserve(weightPremium, nowMS); !ok {
		for _, entry := range symbols {
			if err := c.store.markMissing(datasetMarks, entry.symbol, cell, "budget_deferred", 1, nowMS); err != nil {
				return err
			}
			report.missing++
		}
		report.outcome = "throttled"
		setReason(report, fmt.Sprintf("weight budget spent, next window in %d ms", wait))
		return nil
	}
	report.requests++
	premiums, err := c.source.premium(ctx)
	if err != nil {
		for _, entry := range symbols {
			if err := c.store.markMissing(datasetMarks, entry.symbol, cell, err.Error(), 1, nowMS); err != nil {
				return err
			}
			report.missing++
		}
		return nil
	}
	bySymbol := make(map[string]premium, len(premiums))
	for _, value := range premiums {
		bySymbol[value.symbol] = value
	}
	for _, entry := range symbols {
		value, ok := bySymbol[entry.symbol]
		if !ok {
			if err := c.store.markMissing(datasetMarks, entry.symbol, cell, "no_premium_row", 1, nowMS); err != nil {
				return err
			}
			report.missing++
			continue
		}
		if err := c.store.writeMark(entry.symbol, cell, mark{
			markPriceE8:   value.markPriceE8,
			fundingPPB:    value.fundingPPB,
			nextFundingMS: value.nextFundingMS,
			sourceMS:      value.sourceMS,
		}, nowMS); err != nil {
			return err
		}
		report.written++
	}
	return nil
}

func (c *collector) collectOpenInterest(ctx context.Context, symbol string, cell, nowMS int64, report *cycleReport) error {
	points, err := c.source.openInterest(ctx, symbol)
	if err != nil {
		return c.noteFailure(datasetOpenInterest, symbol, cell, nowMS, err, report)
	}
	return c.storePoints(datasetOpenInterest, symbol, cell, nowMS, convertOIPoints(points), report)
}

func (c *collector) collectTakerFlow(ctx context.Context, symbol string, cell, nowMS int64, report *cycleReport) error {
	points, err := c.source.takerFlow(ctx, symbol)
	if err != nil {
		return c.noteFailure(datasetTakerFlow, symbol, cell, nowMS, err, report)
	}
	return c.storePoints(datasetTakerFlow, symbol, cell, nowMS, convertTakerPoints(points), report)
}

type dataPoint struct {
	cellMS int64
	first  int64
	second int64
}

func convertOIPoints(points []oiPoint) []dataPoint {
	result := make([]dataPoint, 0, len(points))
	for _, point := range points {
		result = append(result, dataPoint{cellMS: point.cellMS, first: point.oiE8, second: point.oiValueE8})
	}
	return result
}

func convertTakerPoints(points []takerPoint) []dataPoint {
	result := make([]dataPoint, 0, len(points))
	for _, point := range points {
		result = append(result, dataPoint{cellMS: point.cellMS, first: point.buyE8, second: point.sellE8})
	}
	return result
}

func (c *collector) storePoints(dataset archiveDataset, symbol string, cell, nowMS int64, points []dataPoint, report *cycleReport) error {
	if len(points) == 0 {
		if err := c.store.markMissing(dataset, symbol, cell, "empty_source", 1, nowMS); err != nil {
			return err
		}
		report.missing++
		return nil
	}
	newest := points[0].cellMS
	for _, point := range points {
		if point.cellMS > newest {
			newest = point.cellMS
		}
		var err error
		switch dataset {
		case datasetOpenInterest:
			err = c.store.writeOpenInterest(symbol, point.cellMS, point.first, point.second, nowMS)
		case datasetTakerFlow:
			err = c.store.writeTakerFlow(symbol, point.cellMS, point.first, point.second, nowMS)
		}
		if err != nil {
			return err
		}
		report.written++
	}
	if newest < cell-archiveCellMS {
		if err := c.store.markMissing(dataset, symbol, cell, "source_lag", 1, nowMS); err != nil {
			return err
		}
		report.missing++
	}
	return nil
}

func (c *collector) noteFailure(dataset archiveDataset, symbol string, cell, nowMS int64, cause error, report *cycleReport) error {
	if err := c.store.markMissing(dataset, symbol, cell, cause.Error(), 1, nowMS); err != nil {
		return err
	}
	report.missing++
	if isBanned(cause) {
		report.outcome = "partial"
		setReason(report, "exchange banned the ip; stopping")
	}
	return nil
}

// selectUniverse keeps the most liquid USDT perpetuals, deterministically.
// Ties are broken by symbol, and a missing ticker ranks with zero volume.
func selectUniverse(info exchangeInfo, tickers []ticker, maxSymbols int) []universeEntry {
	volumes := make(map[string]int64, len(tickers))
	for _, value := range tickers {
		volumes[value.symbol] = value.quoteVolumeE8
	}
	type eligible struct {
		info   symbolInfo
		volume int64
	}
	var candidates []eligible
	for _, symbol := range info.symbols {
		if symbol.contractType != "PERPETUAL" || symbol.status != "TRADING" || symbol.quote != "USDT" {
			continue
		}
		candidates = append(candidates, eligible{info: symbol, volume: volumes[symbol.symbol]})
	}
	sort.Slice(candidates, func(left, right int) bool {
		if candidates[left].volume != candidates[right].volume {
			return candidates[left].volume > candidates[right].volume
		}
		return candidates[left].info.symbol < candidates[right].info.symbol
	})
	if len(candidates) > maxSymbols {
		candidates = candidates[:maxSymbols]
	}
	entries := make([]universeEntry, 0, len(candidates))
	for index, candidate := range candidates {
		entries = append(entries, universeEntry{
			symbol:        candidate.info.symbol,
			rank:          int64(index + 1),
			quoteVolumeE8: candidate.volume,
			contractType:  candidate.info.contractType,
			status:        candidate.info.status,
			tickSizeE8:    candidate.info.tickSizeE8,
			stepSizeE8:    candidate.info.stepSizeE8,
		})
	}
	return entries
}
