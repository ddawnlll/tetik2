package edge

import (
	"fmt"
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
		for i := range 12 {
			daily[fmt.Sprintf("A%02dUSDT", i)] = flatDays(start, end, int64(1000-i))
		}
		daily["USDCUSDT"] = flatDays(start, end, 1_000_000)
		daily["YOUNGUSDT"] = flatDays(utc(2023, 1, 3), end, 1_000_000) // 179 days before 1 July
		if change != nil {
			change(daily)
		}
		return Universe(daily)
	}
	base := build(nil)
	july := quarter(base, utc(2023, 7, 1))
	if len(july) != 10 || july[btcSymbol] != 1 || july["A00USDT"] != 2 || july["A08USDT"] != 10 || july["USDCUSDT"] != 0 || july["YOUNGUSDT"] != 0 {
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
		days := daily["A11USDT"]
		for i := range days {
			if days[i].OpenMS < utc(2023, 7, 1) {
				days[i].QuoteVolume = 5000
			}
		}
	})
	if got := quarter(earlier, utc(2023, 7, 1)); got["A11USDT"] != 2 {
		t.Fatalf("earlier volume was ignored: %v", got)
	}
	// One missing day inside the window makes an altcoin ineligible.
	holed := build(func(daily map[string][]Daily) {
		days := daily["A00USDT"]
		daily["A00USDT"] = append(append([]Daily{}, days[:100]...), days[101:]...)
	})
	if got := quarter(holed, utc(2023, 7, 1)); got["A00USDT"] != 0 || got["A01USDT"] != 2 {
		t.Fatalf("a hole was ignored: %v", got)
	}
}

func TestUniverseKeepsDelistedSymbols(t *testing.T) {
	start := utc(2022, 1, 1)
	daily := map[string][]Daily{
		btcSymbol:  flatDays(start, utc(2023, 1, 1), 5),
		"LUNAUSDT": flatDays(start, utc(2022, 8, 13), 900),
		"LIVEUSDT": flatDays(start, utc(2023, 1, 1), 10),
	}
	members := Universe(daily)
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
