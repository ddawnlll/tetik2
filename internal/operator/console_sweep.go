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

// sweepPanel serves the report file of `radar sweep-paper`.
func sweepPanel(path string, clock func() time.Time) func(http.ResponseWriter, *http.Request) bool {
	return func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/strategy" {
			return false
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
		if errors.Is(err, os.ErrNotExist) {
			_ = json.NewEncoder(w).Encode(map[string]any{"available": false})
			return true
		}
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
		defer f.Close()
		info, err := f.Stat()
		var report map[string]json.RawMessage
		if err != nil || !info.Mode().IsRegular() || info.Size() > radarReportLimit || json.NewDecoder(io.LimitReader(f, radarReportLimit)).Decode(&report) != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
		var at int64
		if json.Unmarshal(report["updated_ms"], &at) != nil || at <= 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
		age, _ := json.Marshal(clock().UnixMilli() - at)
		report["age_ms"], report["available"] = age, json.RawMessage("true")
		_ = json.NewEncoder(w).Encode(report)
		return true
	}
}
