package operator

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// readSweepReport returns nil without an error when there is no report yet.
func readSweepReport(path string, clock func() time.Time) (map[string]json.RawMessage, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	var report map[string]json.RawMessage
	if !info.Mode().IsRegular() || info.Size() > radarReportLimit || json.NewDecoder(io.LimitReader(f, radarReportLimit)).Decode(&report) != nil {
		return nil, errors.New("invalid strategy report")
	}
	var at int64
	if json.Unmarshal(report["updated_ms"], &at) != nil || at <= 0 {
		return nil, errors.New("invalid strategy report")
	}
	age, _ := json.Marshal(clock().UnixMilli() - at)
	report["age_ms"], report["available"] = age, json.RawMessage("true")
	return report, nil
}

// sweepPanel serves the report file of `radar sweep-paper`, with the report of
// the trend book under "trend" when it is configured.
func sweepPanel(path, trendPath string, clock func() time.Time) func(http.ResponseWriter, *http.Request) bool {
	return func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/strategy" {
			return false
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		report, err := readSweepReport(path, clock)
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
		if report == nil {
			report = map[string]json.RawMessage{"available": json.RawMessage("false")}
		}
		if trendPath != "" {
			// A broken second book must not hide the first one.
			report["trend"] = json.RawMessage(`{"available":false}`)
			if trend, err := readSweepReport(trendPath, clock); err == nil && trend != nil {
				if blob, err := json.Marshal(trend); err == nil {
					report["trend"] = blob
				}
			}
		}
		_ = json.NewEncoder(w).Encode(report)
		return true
	}
}
