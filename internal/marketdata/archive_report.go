package marketdata

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

type datasetCoverage struct {
	dataset        archiveDataset
	expected       int64
	present        int64
	missing        int64
	neverAttempted int64
	reasons        map[string]int64
}

func (d datasetCoverage) coveragePermille() int64 {
	if d.expected == 0 {
		return 0
	}
	return d.present * 1000 / d.expected
}

type symbolGaps struct {
	symbol          string
	present         int64
	expected        int64
	longestGapCells int64
	firstGapMS      *int64
}

type cycleCoverage struct {
	expected int64
	recorded int64
}

type archiveReport struct {
	fromMS       int64
	toMS         int64
	cellMS       int64
	symbols      int
	cycles       cycleCoverage
	datasets     []datasetCoverage
	worstSymbols []symbolGaps
}

func buildArchiveReport(store *archiveStore, fromMS, toMS, cellMS int64) (archiveReport, error) {
	cells := cellsBetween(fromMS, toMS)
	symbols, err := store.universeSymbols(fromMS, toMS)
	if err != nil {
		return archiveReport{}, err
	}
	if len(symbols) == 0 {
		seen := map[string]bool{}
		for _, dataset := range []archiveDataset{datasetMarks, datasetOpenInterest, datasetTakerFlow} {
			rows, err := store.present(dataset, fromMS, toMS)
			if err != nil {
				return archiveReport{}, err
			}
			for _, row := range rows {
				seen[row.symbol] = true
			}
		}
		for symbol := range seen {
			symbols = append(symbols, symbol)
		}
		sort.Strings(symbols)
	}
	cellCount := int64(len(cells))
	symbolCount := int64(len(symbols))

	missingRows, err := store.missing(fromMS, toMS)
	if err != nil {
		return archiveReport{}, err
	}
	missingByDataset := map[archiveDataset]int64{}
	reasonsByDataset := map[archiveDataset]map[string]int64{}
	for _, row := range missingRows {
		missingByDataset[row.dataset]++
		reasons := reasonsByDataset[row.dataset]
		if reasons == nil {
			reasons = map[string]int64{}
			reasonsByDataset[row.dataset] = reasons
		}
		reasons[row.reason]++
	}

	perDatasetCells := map[archiveDataset]map[string]map[int64]bool{}
	datasets := make([]datasetCoverage, 0, len(archiveDatasets))
	for _, dataset := range archiveDatasets {
		rows, err := store.present(dataset, fromMS, toMS)
		if err != nil {
			return archiveReport{}, err
		}
		perSymbol := map[string]map[int64]bool{}
		distinct := map[int64]bool{}
		for _, row := range rows {
			cellsForSymbol := perSymbol[row.symbol]
			if cellsForSymbol == nil {
				cellsForSymbol = map[int64]bool{}
				perSymbol[row.symbol] = cellsForSymbol
			}
			cellsForSymbol[row.cellMS] = true
			distinct[row.cellMS] = true
		}
		expected := cellCount
		if dataset != datasetUniverse {
			expected = cellCount * symbolCount
		}
		present := int64(0)
		if dataset == datasetUniverse {
			present = int64(len(distinct))
		} else {
			for _, set := range perSymbol {
				present += int64(len(set))
			}
		}
		missing := missingByDataset[dataset]
		never := expected - present - missing
		if never < 0 {
			never = 0
		}
		reasons := reasonsByDataset[dataset]
		if reasons == nil {
			reasons = map[string]int64{}
		}
		datasets = append(datasets, datasetCoverage{
			dataset: dataset, expected: expected, present: present,
			missing: missing, neverAttempted: never, reasons: reasons,
		})
		perDatasetCells[dataset] = perSymbol
	}

	marks := perDatasetCells[datasetMarks]
	worst := make([]symbolGaps, 0, len(symbols))
	for _, symbol := range symbols {
		present := marks[symbol]
		var longest, run int64
		var firstGap *int64
		for _, cell := range cells {
			if present[cell] {
				run = 0
				continue
			}
			run++
			if run > longest {
				longest = run
			}
			if firstGap == nil {
				value := cell
				firstGap = &value
			}
		}
		worst = append(worst, symbolGaps{
			symbol: symbol, present: int64(len(present)), expected: cellCount,
			longestGapCells: longest, firstGapMS: firstGap,
		})
	}
	sort.Slice(worst, func(left, right int) bool {
		if worst[left].present != worst[right].present {
			return worst[left].present < worst[right].present
		}
		if worst[left].longestGapCells != worst[right].longestGapCells {
			return worst[left].longestGapCells > worst[right].longestGapCells
		}
		return worst[left].symbol < worst[right].symbol
	})
	if len(worst) > 10 {
		worst = worst[:10]
	}
	cycles, err := store.cycles(fromMS, toMS)
	if err != nil {
		return archiveReport{}, err
	}
	return archiveReport{
		fromMS: fromMS, toMS: toMS, cellMS: cellMS, symbols: len(symbols),
		cycles:       cycleCoverage{expected: cellCount, recorded: int64(len(cycles))},
		datasets:     datasets,
		worstSymbols: worst,
	}, nil
}

func (r archiveReport) toText() string {
	var text strings.Builder
	fmt.Fprintf(&text, "market archive %d .. %d (%d cells of %d ms, %d symbols)\n",
		r.fromMS, r.toMS, r.cycles.expected, r.cellMS, r.symbols)
	fmt.Fprintf(&text, "cycles recorded %d/%d\n", r.cycles.recorded, r.cycles.expected)
	for _, dataset := range r.datasets {
		fmt.Fprintf(&text, "%-14s expected %10d  present %10d  missing %8d  never_attempted %8d  coverage %d%%\n",
			string(dataset.dataset), dataset.expected, dataset.present, dataset.missing,
			dataset.neverAttempted, dataset.coveragePermille()/10)
		if len(dataset.reasons) > 0 {
			keys := make([]string, 0, len(dataset.reasons))
			for key := range dataset.reasons {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			parts := make([]string, 0, len(keys))
			for _, key := range keys {
				parts = append(parts, fmt.Sprintf("%s=%d", key, dataset.reasons[key]))
			}
			fmt.Fprintf(&text, "  reasons: %s\n", strings.Join(parts, ", "))
		}
	}
	if len(r.worstSymbols) > 0 {
		text.WriteString("worst symbols (marks):\n")
		for _, symbol := range r.worstSymbols {
			fmt.Fprintf(&text, "  %-12s %6d/%-6d longest gap %d cells\n",
				symbol.symbol, symbol.present, symbol.expected, symbol.longestGapCells)
		}
	}
	return text.String()
}

type datasetCoverageJSON struct {
	Dataset          string           `json:"dataset"`
	Expected         int64            `json:"expected"`
	Present          int64            `json:"present"`
	Missing          int64            `json:"missing"`
	NeverAttempted   int64            `json:"never_attempted"`
	CoveragePermille int64            `json:"coverage_permille"`
	Reasons          map[string]int64 `json:"reasons"`
}

type symbolGapsJSON struct {
	Symbol          string `json:"symbol"`
	Present         int64  `json:"present"`
	Expected        int64  `json:"expected"`
	LongestGapCells int64  `json:"longest_gap_cells"`
	FirstGapMS      *int64 `json:"first_gap_ms"`
}

type archiveReportJSON struct {
	FromMS  int64 `json:"from_ms"`
	ToMS    int64 `json:"to_ms"`
	CellMS  int64 `json:"cell_ms"`
	Symbols int   `json:"symbols"`
	Cycles  struct {
		Expected int64 `json:"expected"`
		Recorded int64 `json:"recorded"`
	} `json:"cycles"`
	Datasets     []datasetCoverageJSON `json:"datasets"`
	WorstSymbols []symbolGapsJSON      `json:"worst_symbols"`
}

func (r archiveReport) toJSON() any {
	document := archiveReportJSON{
		FromMS: r.fromMS, ToMS: r.toMS, CellMS: r.cellMS, Symbols: r.symbols,
	}
	document.Cycles.Expected = r.cycles.expected
	document.Cycles.Recorded = r.cycles.recorded
	for _, dataset := range r.datasets {
		document.Datasets = append(document.Datasets, datasetCoverageJSON{
			Dataset: string(dataset.dataset), Expected: dataset.expected,
			Present: dataset.present, Missing: dataset.missing,
			NeverAttempted:   dataset.neverAttempted,
			CoveragePermille: dataset.coveragePermille(),
			Reasons:          dataset.reasons,
		})
	}
	for _, symbol := range r.worstSymbols {
		document.WorstSymbols = append(document.WorstSymbols, symbolGapsJSON{
			Symbol: symbol.symbol, Present: symbol.present, Expected: symbol.expected,
			LongestGapCells: symbol.longestGapCells, FirstGapMS: symbol.firstGapMS,
		})
	}
	return document
}

func writeJSON(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}
