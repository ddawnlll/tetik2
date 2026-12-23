package edge

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func utc(y int, m time.Month, d int) int64 {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC).UnixMilli()
}

// flatDays gives one symbol the same daily volume on every day of [from, to).
func flatDays(from, to, volume int64) []Daily {
	var out []Daily
	for at := from; at < to; at += dayMS {
		out = append(out, Daily{OpenMS: at, QuoteVolume: volume})
	}
	return out
}

func quarter(members []Member, from int64) map[string]int {
	out := map[string]int{}
	for _, m := range members {
		if m.FromMS == from {
			out[m.Symbol] = m.Rank
		}
	}
	return out
}

func TestUniverseUsesOnlyEarlierData(t *testing.T) {
	start, end := utc(2023, 1, 1), utc(2024, 1, 1)
	build := func(change func(map[string][]Daily)) []Member {
		daily := map[string][]Daily{btcSymbol: flatDays(start, end, 1)}
		for i := range 22 {
			daily[fmt.Sprintf("A%02dUSDT", i)] = flatDays(start, end, int64(1000-i))
		}
		daily["USDCUSDT"] = flatDays(start, end, 1_000_000)
		daily["YOUNGUSDT"] = flatDays(utc(2023, 1, 3), end, 1_000_000) // 179 days before 1 July
		if change != nil {
			change(daily)
		}
		members, _ := Universe(daily)
		return members
	}
	base := build(nil)
	july := quarter(base, utc(2023, 7, 1))
	if len(july) != 20 || july[btcSymbol] != 1 || july["A00USDT"] != 2 || july["A18USDT"] != 20 || july["USDCUSDT"] != 0 || july["YOUNGUSDT"] != 0 {
		t.Fatalf("july %v", july)
	}
	if early := quarter(base, utc(2023, 4, 1)); len(early) != 1 || early[btcSymbol] != 1 {
		t.Fatalf("no altcoin has 180 days in april: %v", early)
	}
	if october := quarter(base, utc(2023, 10, 1)); october["YOUNGUSDT"] != 2 {
		t.Fatalf("october %v", october)
	}

	// Everything from the quarter start on may change without any effect on it.
	later := build(func(daily map[string][]Daily) {
		for _, days := range daily {
			for i := range days {
				if days[i].OpenMS >= utc(2023, 7, 1) {
					days[i].QuoteVolume = 1 + days[i].OpenMS%7919
				}
			}
		}
	})
	if got := quarter(later, utc(2023, 7, 1)); fmt.Sprint(got) != fmt.Sprint(july) {
		t.Fatalf("later volume changed july: %v, want %v", got, july)
	}
	// The day before the quarter start does count.
	earlier := build(func(daily map[string][]Daily) {
		days := daily["A21USDT"]
		for i := range days {
			if days[i].OpenMS < utc(2023, 7, 1) {
				days[i].QuoteVolume = 5000
			}
		}
	})
	if got := quarter(earlier, utc(2023, 7, 1)); got["A21USDT"] != 2 {
		t.Fatalf("earlier volume was ignored: %v", got)
	}
	// Five missing days inside the window are allowed, six are not.
	for missing, rank := range map[int]int{1: 2, 5: 2, 6: 0} {
		holed := build(func(daily map[string][]Daily) {
			days := daily["A00USDT"]
			daily["A00USDT"] = append(append([]Daily{}, days[:100]...), days[100+missing:]...)
		})
		if got := quarter(holed, utc(2023, 7, 1)); got["A00USDT"] != rank || len(got) != 20 {
			t.Fatalf("%d missing days: %v", missing, got)
		}
	}
	// The allowance is for holes, not for a symbol that is younger than the
	// window (YOUNGUSDT above) or that no longer trades at its end.
	gone := build(func(daily map[string][]Daily) { daily["A00USDT"] = flatDays(start, utc(2023, 6, 30), 1000) })
	if got := quarter(gone, utc(2023, 7, 1)); got["A00USDT"] != 0 {
		t.Fatalf("a delisted symbol stayed: %v", got)
	}
	// Whether it trades again later must not matter.
	resumed := build(func(daily map[string][]Daily) {
		daily["A00USDT"] = append(flatDays(start, utc(2023, 6, 28), 1000), flatDays(utc(2023, 7, 20), end, 1000)...)
	})
	if got := quarter(resumed, utc(2023, 7, 1)); got["A00USDT"] != 0 || len(got) != 20 {
		t.Fatalf("later candles let a symbol in: %v", got)
	}
}

func TestUniverseKeepsDelistedSymbols(t *testing.T) {
	start := utc(2022, 1, 1)
	daily := map[string][]Daily{
		btcSymbol:  flatDays(start, utc(2023, 1, 1), 5),
		"LUNAUSDT": flatDays(start, utc(2022, 8, 13), 900),
		"LIVEUSDT": flatDays(start, utc(2023, 1, 1), 10),
	}
	members, _ := Universe(daily)
	if q := quarter(members, utc(2022, 7, 1)); q["LUNAUSDT"] != 2 || q["LIVEUSDT"] != 3 {
		t.Fatalf("the delisted symbol was dropped from its own time: %v", q)
	}
	if q := quarter(members, utc(2022, 10, 1)); q["LUNAUSDT"] != 0 || q["LIVEUSDT"] != 2 {
		t.Fatalf("after the delisting: %v", q)
	}
	for _, m := range members {
		if m.Symbol == "LUNAUSDT" && (m.FromMS != utc(2022, 7, 1) || m.ToMS != utc(2022, 10, 1) || m.QuoteVolume != 900) {
			t.Fatalf("interval %+v", m)
		}
	}
}

func TestUniverseRanksByMedianThenName(t *testing.T) {
	start, end := utc(2023, 1, 1), utc(2023, 8, 1)
	mixed := func(low, high int64, lowDays int) []Daily {
		days := flatDays(start, end, high)
		for i := range days {
			if i%universeDays < lowDays {
				days[i].QuoteVolume = low
			}
		}
		return days
	}
	members, _ := Universe(map[string][]Daily{
		btcSymbol:   flatDays(start, end, 1),
		"BUSYUSDT":  mixed(1, 1_000, 80),      // median 1000, minimum 1
		"SPIKEUSDT": mixed(5, 1_000_000, 100), // median 5, largest mean
		"HALFUSDT":  mixed(10, 20, 90),        // median 15
		"ZZZUSDT":   flatDays(start, end, 100),
		"AAAUSDT":   flatDays(start, end, 100),
	})
	want := map[string]int{btcSymbol: 1, "BUSYUSDT": 2, "AAAUSDT": 3, "ZZZUSDT": 4, "HALFUSDT": 5, "SPIKEUSDT": 6}
	if got := quarter(members, utc(2023, 7, 1)); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for _, m := range members {
		if m.Symbol == "HALFUSDT" && m.QuoteVolume != 15 {
			t.Fatalf("median %d", m.QuoteVolume)
		}
	}
}

func TestUniverseListsSymbolsLostToHoles(t *testing.T) {
	start, end := utc(2023, 1, 1), utc(2023, 8, 1)
	hole := func(volume int64) []Daily {
		days := flatDays(start, end, volume)
		return append(append([]Daily{}, days[:100]...), days[106:]...)
	}
	daily := map[string][]Daily{btcSymbol: flatDays(start, end, 1), "BIGUSDT": hole(900), "TINYUSDT": hole(1),
		"GONEUSDT": flatDays(start, utc(2023, 5, 1), 900), "NEWUSDT": flatDays(utc(2023, 3, 1), end, 900)}
	for i := range 20 {
		daily[fmt.Sprintf("A%02dUSDT", i)] = flatDays(start, end, int64(100-i))
	}
	members, excluded := Universe(daily)
	if q := quarter(members, utc(2023, 7, 1)); len(q) != 20 || q["BIGUSDT"] != 0 || q["A18USDT"] != 20 {
		t.Fatalf("members %v", q)
	}
	want := []Excluded{{"BIGUSDT", utc(2023, 7, 1), 2, 6}}
	if fmt.Sprint(excluded) != fmt.Sprint(want) {
		t.Fatalf("excluded %v, want %v", excluded, want)
	}
}

// TestUniverseIsCryptoOnly: the owner excluded commodity, stock and index
// contracts in every quarter, and the ADR names each of them.
func TestUniverseIsCryptoOnly(t *testing.T) {
	start, end := utc(2023, 1, 1), utc(2023, 8, 1)
	daily := map[string][]Daily{btcSymbol: flatDays(start, end, 1), "ETHUSDT": flatDays(start, end, 1)}
	for _, symbol := range notCrypto {
		daily[symbol] = flatDays(start, end, 1_000)
	}
	members, excluded := Universe(daily)
	if q := quarter(members, utc(2023, 7, 1)); len(q) != 2 || q["ETHUSDT"] != 2 || len(excluded) != 0 {
		t.Fatalf("%v %v", q, excluded)
	}
	adr, err := os.ReadFile(filepath.Join("..", "..", "docs", "adr", "0016-holes-in-the-daily-archive.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, symbol := range notCrypto {
		if !strings.Contains(string(adr), "| `"+symbol+"` |") {
			t.Errorf("the ADR does not list %s", symbol)
		}
	}
	if n := strings.Count(string(adr), "USDT` |"); n != len(notCrypto) {
		t.Errorf("the ADR lists %d contracts, the code %d", n, len(notCrypto))
	}
}
