package operator

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	radarReportLimit = 4 << 20
	radarMaxRows     = 40
	candleCacheTTL   = 20 * time.Second
	candleCacheSize  = 64
	candleCount      = "289" // 24 hours of 5m candles plus the open one
)

var marketSymbol = regexp.MustCompile(`^[A-Z0-9]{1,20}$`)

// marketPanels serves the radar report file and public candles. It holds no
// credential and only sends GET requests to the public market endpoint.
type marketPanels struct {
	radarPath string
	base      string // empty: no candles
	client    *http.Client
	clock     func() time.Time
	permits   chan struct{}

	mu    sync.Mutex
	cache map[string]candleEntry
}

type candleEntry struct {
	at   time.Time
	body []byte
}

func newMarketPanels(radarPath, base string, clock func() time.Time) *marketPanels {
	return &marketPanels{radarPath: radarPath, base: base, clock: clock, permits: make(chan struct{}, 4), cache: map[string]candleEntry{},
		client: &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type radarRow struct {
	Candidate struct {
		Symbol string `json:"symbol"`
		Side   string `json:"side"`
		Kind   string `json:"kind"`
		Phase  string `json:"phase"`
		Axes   struct {
			Probability   int64 `json:"probability"`
			Direction     int64 `json:"direction"`
			Entry         int64 `json:"entry"`
			Executability int64 `json:"executability"`
			Trap          int64 `json:"trap"`
		} `json:"axes"`
		Total    int64  `json:"total"`
		State    string `json:"state"`
		Reason   string `json:"reason"`
		Snapshot struct {
			Close          int64  `json:"close"`
			Ret1hPPM       int64  `json:"ret_1h_ppm"`
			Ret4hPPM       int64  `json:"ret_4h_ppm"`
			Ret24hPPM      int64  `json:"ret_24h_ppm"`
			QuoteVolume24h int64  `json:"quote_volume_24h"`
			FundingPPB     *int64 `json:"funding_ppb,omitempty"`
		} `json:"snapshot"`
	} `json:"candidate"`
	Plan *struct {
		Entry  int64 `json:"entry_e8"`
		Stop   int64 `json:"stop_e8"`
		Target int64 `json:"target_e8"`
	} `json:"plan,omitempty"`
}

func (m *marketPanels) radar(w http.ResponseWriter) {
	unavailable := func() {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"available": false})
	}
	f, err := os.OpenFile(m.radarPath, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		// Normal until the first scan ends.
		_ = json.NewEncoder(w).Encode(map[string]any{"available": false})
		return
	}
	if err != nil {
		unavailable()
		return
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > radarReportLimit {
		unavailable()
		return
	}
	var report struct {
		AtMS       int64      `json:"at_ms"`
		Scanned    int        `json:"scanned"`
		Candidates []radarRow `json:"candidates"`
	}
	now := m.clock().UnixMilli()
	if json.NewDecoder(io.LimitReader(f, radarReportLimit)).Decode(&report) != nil || report.AtMS <= 0 || report.AtMS > now {
		unavailable()
		return
	}
	rows := report.Candidates
	total := len(rows)
	if rows == nil {
		rows = []radarRow{}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"available": true, "at_ms": report.AtMS, "age_ms": now - report.AtMS, "scanned": report.Scanned, "total": total, "candidates": rows[:min(len(rows), radarMaxRows)]})
}

func (m *marketPanels) candles(w http.ResponseWriter, r *http.Request) {
	symbol := r.URL.Query().Get("symbol")
	if !marketSymbol.MatchString(symbol) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	now := m.clock()
	m.mu.Lock()
	entry, ok := m.cache[symbol]
	m.mu.Unlock()
	if !ok || now.Sub(entry.at) >= candleCacheTTL {
		body, err := m.fetch(r.Context(), symbol)
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		entry = candleEntry{now, body}
		m.mu.Lock()
		if len(m.cache) >= candleCacheSize {
			clear(m.cache)
		}
		m.cache[symbol] = entry
		m.mu.Unlock()
	}
	_, _ = w.Write(entry.body)
}

// fetch keeps open time, open, high, low, close and quote volume. Prices stay
// strings; the page uses them for drawing only.
func (m *marketPanels) fetch(ctx context.Context, symbol string) ([]byte, error) {
	select {
	case m.permits <- struct{}{}:
		defer func() { <-m.permits }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.base+"/fapi/v1/klines?interval=5m&limit="+candleCount+"&symbol="+symbol+"USDT", nil)
	if err != nil {
		return nil, err
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var rows [][]json.RawMessage
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rows) != nil || len(rows) == 0 {
		return nil, errors.New("public candles unavailable")
	}
	out := make([][]json.RawMessage, 0, len(rows))
	for _, row := range rows {
		if len(row) < 8 {
			return nil, errors.New("public candle is incomplete")
		}
		out = append(out, []json.RawMessage{row[0], row[1], row[2], row[3], row[4], row[7]})
	}
	return json.Marshal(map[string]any{"symbol": symbol, "interval": "5m", "candles": out})
}

func (m *marketPanels) serve(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if !(path == "/api/radar" && m.radarPath != "") && !(path == "/api/candles" && m.base != "") {
		return false
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return true
	}
	if strings.HasSuffix(path, "radar") {
		m.radar(w)
	} else {
		m.candles(w, r)
	}
	return true
}
