package marketdata

type coverageMonth struct {
	Month    string   `json:"month"`
	Expected int64    `json:"expected"`
	Present  int64    `json:"present"`
	Rows     int64    `json:"rows"`
	Failures int64    `json:"failures"`
	Missing  []string `json:"missing"`
}

type datasetCoverageReport struct {
	Dataset  string          `json:"dataset"`
	Interval string          `json:"interval"`
	Months   []coverageMonth `json:"months"`
}

func (r datasetCoverageReport) totals() (int64, int64, int64, int64) {
	var expected, present, rows, failures int64
	for _, entry := range r.Months {
		expected += entry.Expected
		present += entry.Present
		rows += entry.Rows
		failures += entry.Failures
	}
	return expected, present, rows, failures
}

func buildDatasetCoverage(store *datasetStore, kind datasetKind, interval string, months []month) (datasetCoverageReport, error) {
	report := datasetCoverageReport{
		Dataset:  string(kind),
		Interval: interval,
		Months:   make([]coverageMonth, 0, len(months)),
	}
	for _, value := range months {
		coverage, err := store.monthCoverage(kind, interval, value)
		if err != nil {
			return datasetCoverageReport{}, err
		}
		missing := coverage.missing
		if missing == nil {
			missing = []string{}
		}
		report.Months = append(report.Months, coverageMonth{
			Month: value.String(), Expected: coverage.expected, Present: coverage.present,
			Rows: coverage.rows, Failures: coverage.failures, Missing: missing,
		})
	}
	return report, nil
}
