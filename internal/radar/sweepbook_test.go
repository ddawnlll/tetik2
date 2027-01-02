package radar

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var sweepRules = SymbolRules{StepE8: 100_000, MinQtyE8: 100_000, MinNotionalE6: 5_000_000}

func openSweep(t *testing.T, long bool) (*SweepState, []Bar) {
	t.Helper()
	bars := makeSweepFlowBars(long, true, true, true, true)
	s := NewSweepState(DefaultSweepBookCfg(), []string{"SOLUSDT"}, 1)
	last := bars[len(bars)-1]
	if err := s.Search("SOLUSDT", bars, last.Close, last.OpenMS+H1MS, sweepRules, 0); err != nil {
		t.Fatal(err)
	}
	if len(s.Positions) != 1 {
		t.Fatalf("no position: %+v", s)
	}
	return s, bars
}

func bar(p SweepPosition, open, high, low, last int64) Bar {
	return Bar{OpenMS: p.NextBarMS, Open: open, High: high, Low: low, Close: last}
}

func TestSweepBookSizesFromRiskAndClosesAtStopFirst(t *testing.T) {
	for _, long := range []bool{true, false} {
		s, bars := openSweep(t, long)
		p := s.Positions[0]
		if p.RiskMicro <= 0 || p.RiskMicro > 1_000_000 || p.QtyE8%sweepRules.StepE8 != 0 {
			t.Fatalf("risk above 1%%: %+v", p)
		}
		// The same bar is never searched twice.
		if err := s.Search("SOLUSDT", bars, p.Entry, p.EntryMS, sweepRules, 0); err != nil || s.Signals != 1 {
			t.Fatal(s.Signals, err)
		}
		// A bar that touches both levels is a loss.
		if err := s.Manage("SOLUSDT", []Bar{bar(p, p.Entry, max(p.Stop, p.Target), min(p.Stop, p.Target), p.Entry)}, nil); err != nil {
			t.Fatal(err)
		}
		if len(s.Trades) != 1 || s.Trades[0].Reason != ExitStop {
			t.Fatalf("want stop: %+v", s.Trades)
		}
		if pnl := s.Trades[0].PnLMicro; pnl >= 0 || pnl < -1_050_000 || s.WalletMicro != 100_000_000+pnl || s.MaxDrawdownMicro != -pnl {
			t.Fatalf("wrong loss %d, %+v", pnl, s)
		}
	}
}

func TestSweepBookTargetTimeFundingAndGap(t *testing.T) {
	s, _ := openSweep(t, true)
	p := s.Positions[0]
	if err := s.Manage("SOLUSDT", []Bar{{OpenMS: p.NextBarMS + H1MS, Open: 1, High: 1, Low: 1, Close: 1}}, nil); err == nil || len(s.Positions) != 1 {
		t.Fatal("a missing bar must be an error")
	}
	rates := []SweepFunding{{AtMS: p.EntryMS, RateE8: 1_000_000}, {AtMS: p.NextBarMS + H1MS, RateE8: 100_000}}
	flat := bar(p, p.Entry, p.Entry+1, p.Entry-1, p.Entry)
	second := flat
	second.OpenMS += H1MS
	if err := s.Manage("SOLUSDT", []Bar{flat, second}, rates); err != nil || s.Positions[0].FundingMicro >= 0 {
		t.Fatalf("long must pay once: %+v %v", s.Positions, err)
	}
	once := s.Positions[0].FundingMicro
	third := second
	third.OpenMS += H1MS
	third.High = p.Target
	if err := s.Manage("SOLUSDT", []Bar{third}, rates); err != nil || len(s.Trades) != 1 || s.Trades[0].Reason != ExitTarget || s.Trades[0].FundingMicro != once {
		t.Fatalf("want target: %+v %v", s.Trades, err)
	}
	if r := s.Trades[0].RPPM; r < 2_500_000 || r >= 3_000_000 {
		t.Fatalf("net R must be a little below 3: %d", r)
	}

	s, _ = openSweep(t, false)
	p = s.Positions[0]
	var hours []Bar
	for i := int64(0); i < 60; i++ {
		b := bar(p, p.Entry, p.Entry+1, p.Entry-1, p.Entry)
		b.OpenMS += i * H1MS
		hours = append(hours, b)
	}
	if err := s.Manage("SOLUSDT", hours, nil); err != nil || len(s.Trades) != 1 || s.Trades[0].Reason != ExitTime || s.Trades[0].ExitMS != p.NextBarMS+48*H1MS {
		t.Fatalf("want time exit: %+v %v", s.Trades, err)
	}
}

func TestSweepBookRefusals(t *testing.T) {
	bars := makeSweepFlowBars(true, true, true, true, true)
	price, at := bars[len(bars)-1].Close, bars[len(bars)-1].OpenMS+H1MS
	for name, c := range map[string]struct {
		price int64
		rules SymbolRules
		edit  func(*SweepState)
	}{
		"beyond_stop":        {1, sweepRules, nil},
		"no_size_rules":      {price, SymbolRules{}, nil},
		"below_minimum_size": {price, SymbolRules{100_000, 100_000, 1_000_000_000}, nil},
		"max_open":           {price, sweepRules, func(s *SweepState) { s.Cfg.MaxOpen = 0 }},
	} {
		s := NewSweepState(DefaultSweepBookCfg(), nil, 1)
		if c.edit != nil {
			c.edit(s)
		}
		if err := s.Search("SOLUSDT", bars, c.price, at, c.rules, 0); err != nil || len(s.Positions) != 0 || s.Skipped[name] != 1 {
			t.Errorf("%s: %+v %v", name, s, err)
		}
	}
	s := NewSweepState(DefaultSweepBookCfg(), nil, 1)
	if err := s.Search("SOLUSDT", append(bars[:5:5], bars[6:]...), price, at, sweepRules, 0); err == nil {
		t.Fatal("accepted a gap")
	}
}

func TestSweepStateRefusesAnotherPolicyAndBadSums(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, _ := openSweep(t, true)
	if err := writeJSONAtomic(path, s); err != nil {
		t.Fatal(err)
	}
	got, err := loadSweepState(path, s.Cfg, s.Symbols, 1)
	if err != nil || len(got.Positions) != 1 || got.Positions[0] != s.Positions[0] {
		t.Fatal(got, err)
	}
	other := s.Cfg
	other.TargetR = 2
	if _, err := loadSweepState(path, other, s.Symbols, 1); err == nil {
		t.Fatal("accepted another policy")
	}
	s.WalletMicro++
	if err := writeJSONAtomic(path, s); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSweepState(path, s.Cfg, s.Symbols, 1); err == nil {
		t.Fatal("accepted a wrong wallet")
	}
}

func TestSweepRunnerOpensNothingWithoutFreshData(t *testing.T) {
	status := http.StatusServiceUnavailable
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || strings.Contains(r.URL.RawQuery, "signature") {
			t.Error("unexpected request", r.Method, r.URL)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte("[]"))
	}))
	defer srv.Close()
	now := time.UnixMilli(1_800_000_000_000).Truncate(time.Hour).Add(time.Minute)
	r := &sweepRunner{feed: newSweepFeed(srv.URL), state: NewSweepState(DefaultSweepBookCfg(), []string{"SOLUSDT"}, 1),
		now: func() time.Time { return now }, save: func(*SweepState) error { return nil }}
	if err := r.pass(context.Background()); err == nil || r.state.Scanned["SOLUSDT"] != 0 {
		t.Fatal("an outage must be retried", err)
	}
	status = http.StatusOK
	if err := r.pass(context.Background()); err == nil {
		t.Fatal("accepted an empty reply")
	}
	now = now.Add(15 * time.Minute)
	if err := r.pass(context.Background()); err != nil || r.state.Skipped["hour_missed"] != 1 || len(r.state.Positions) != 0 {
		t.Fatalf("a late hour must be skipped: %+v %v", r.state, err)
	}
}

func trendBars(n int, up bool) []Bar {
	bars := make([]Bar, n)
	for i := range bars {
		p := int64(1_000_000 + i)
		if !up {
			p = int64(1_000_000 - i)
		}
		bars[i] = Bar{OpenMS: int64(i+1) * H1MS, Open: p, High: p, Low: p, Close: p}
	}
	return bars
}

func TestSweepTrendNeedsEveryBar(t *testing.T) {
	if SweepTrend(trendBars(720, true), 720, H1MS) != 1 || SweepTrend(trendBars(800, false), 720, H1MS) != -1 {
		t.Fatal("wrong direction")
	}
	gap := trendBars(721, true)
	gap[300].OpenMS++
	if SweepTrend(trendBars(719, true), 720, H1MS) != 0 || SweepTrend(gap, 720, H1MS) != 0 {
		t.Fatal("an incomplete month must be unknown")
	}
}

func TestTrendBookOpensOnlyWithTheTrend(t *testing.T) {
	for _, long := range []bool{true, false} {
		bars := makeSweepFlowBars(long, true, true, true, true)
		last := bars[len(bars)-1]
		with := 1
		if !long {
			with = -1
		}
		for trend, want := range map[int]string{with: "", -with: "against_trend", 0: "trend_unknown"} {
			s := NewSweepState(TrendSweepBookCfg(), nil, 1)
			if err := s.Search("SOLUSDT", bars, last.Close, last.OpenMS+H1MS, sweepRules, trend); err != nil {
				t.Fatal(err)
			}
			if want == "" && len(s.Positions) != 1 || want != "" && (len(s.Positions) != 0 || s.Skipped[want] != 1) {
				t.Errorf("long %v trend %d: %+v", long, trend, s)
			}
		}
	}
}

func TestTrendRunnerWaitsForTheTrend(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("[]")) }))
	defer srv.Close()
	now := time.UnixMilli(1_800_000_000_000).Truncate(time.Hour).Add(time.Minute)
	r := &sweepRunner{feed: newSweepFeed(srv.URL), state: NewSweepState(TrendSweepBookCfg(), []string{"SOLUSDT"}, 1),
		now: func() time.Time { return now }, save: func(*SweepState) error { return nil }}
	if err := r.pass(context.Background()); err == nil || !strings.Contains(err.Error(), "trend") || r.state.Scanned["SOLUSDT"] != 0 {
		t.Fatal("an unknown trend must be retried", err)
	}
}
