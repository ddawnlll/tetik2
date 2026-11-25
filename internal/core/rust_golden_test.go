package core

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

type coreMoneyGolden struct {
	PriceParse []struct {
		Input     string `json:"input"`
		OK        bool   `json:"ok"`
		Ticks     int64  `json:"ticks"`
		Formatted string `json:"formatted"`
		JSON      string `json:"json"`
	} `json:"price_parse"`
	PriceFormat []struct {
		Ticks     int64  `json:"ticks"`
		Formatted string `json:"formatted"`
		JSON      string `json:"json"`
	} `json:"price_format"`
	PriceArith []struct {
		A          int64  `json:"a"`
		B          int64  `json:"b"`
		CheckedAdd *int64 `json:"checked_add"`
		CheckedSub *int64 `json:"checked_sub"`
		DiffTicks  int64  `json:"diff_ticks"`
	} `json:"price_arith"`
	PriceRoundToTick []struct {
		Raw     string `json:"raw"`
		Down    int64  `json:"down"`
		Up      int64  `json:"up"`
		Nearest int64  `json:"nearest"`
	} `json:"price_round_to_tick"`
	QtyParse []struct {
		Input     string `json:"input"`
		OK        bool   `json:"ok"`
		Lots      int64  `json:"lots"`
		Formatted string `json:"formatted"`
		JSON      string `json:"json"`
	} `json:"qty_parse"`
	QtyFormat []struct {
		Lots      int64  `json:"lots"`
		Formatted string `json:"formatted"`
		JSON      string `json:"json"`
	} `json:"qty_format"`
	QtyArith []struct {
		A          int64  `json:"a"`
		B          int64  `json:"b"`
		CheckedAdd *int64 `json:"checked_add"`
		CheckedSub *int64 `json:"checked_sub"`
	} `json:"qty_arith"`
	QtyFloorFromBTC []struct {
		BTC  string `json:"btc"`
		Lots int64  `json:"lots"`
	} `json:"qty_floor_from_btc"`
	NotionalMicroUSDT []struct {
		PriceTicks        int64 `json:"price_ticks"`
		QtyLots           int64 `json:"qty_lots"`
		NotionalMicroUSDT int64 `json:"notional_micro_usdt"`
	} `json:"notional_micro_usdt"`
}

func parseSpecialFloat(s string) float64 {
	switch s {
	case "NaN":
		return math.NaN()
	case "Inf":
		return math.Inf(1)
	case "-Inf":
		return math.Inf(-1)
	default:
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			panic(err)
		}
		return v
	}
}

func TestRustGoldenCoreMoney(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "rust", "core_money.json"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var g coreMoneyGolden
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatalf("unmarshal golden: %v", err)
	}

	for _, tc := range g.PriceParse {
		got, err := ParsePrice(tc.Input)
		if tc.OK {
			if err != nil {
				t.Errorf("ParsePrice(%q) unexpected error: %v", tc.Input, err)
				continue
			}
			if got.Ticks() != tc.Ticks {
				t.Errorf("ParsePrice(%q) ticks = %d, want %d", tc.Input, got.Ticks(), tc.Ticks)
			}
			if got.String() != tc.Formatted {
				t.Errorf("ParsePrice(%q).String() = %q, want %q", tc.Input, got.String(), tc.Formatted)
			}
			jb, err := json.Marshal(got)
			if err != nil || string(jb) != tc.JSON {
				t.Errorf("ParsePrice(%q) JSON = %q (err=%v), want %q", tc.Input, string(jb), err, tc.JSON)
			}
		} else if err == nil {
			t.Errorf("ParsePrice(%q) succeeded with %d, want error", tc.Input, got.Ticks())
		}
	}

	for _, tc := range g.PriceFormat {
		p := PriceFromTicks(tc.Ticks)
		if p.String() != tc.Formatted {
			t.Errorf("Price(%d).String() = %q, want %q", tc.Ticks, p.String(), tc.Formatted)
		}
		jb, err := json.Marshal(p)
		if err != nil || string(jb) != tc.JSON {
			t.Errorf("Price(%d) JSON = %q (err=%v), want %q", tc.Ticks, string(jb), err, tc.JSON)
		}
	}

	for _, tc := range g.PriceArith {
		a, b := PriceFromTicks(tc.A), PriceFromTicks(tc.B)
		sum, ok := a.CheckedAdd(b)
		if (tc.CheckedAdd == nil) == ok || (ok && sum.Ticks() != *tc.CheckedAdd) {
			t.Errorf("Price(%d).CheckedAdd(%d) = (%d, %v), want %v", tc.A, tc.B, sum.Ticks(), ok, tc.CheckedAdd)
		}
		sub, ok := a.CheckedSub(b)
		if (tc.CheckedSub == nil) == ok || (ok && sub.Ticks() != *tc.CheckedSub) {
			t.Errorf("Price(%d).CheckedSub(%d) = (%d, %v), want %v", tc.A, tc.B, sub.Ticks(), ok, tc.CheckedSub)
		}
		if diff := a.DiffTicks(b); diff != tc.DiffTicks {
			t.Errorf("Price(%d).DiffTicks(%d) = %d, want %d", tc.A, tc.B, diff, tc.DiffTicks)
		}
	}

	for _, tc := range g.PriceRoundToTick {
		f := parseSpecialFloat(tc.Raw)
		if got := RoundToTick(f, RoundDown).Ticks(); got != tc.Down {
			t.Errorf("RoundToTick(%s, Down) = %d, want %d", tc.Raw, got, tc.Down)
		}
		if got := RoundToTick(f, RoundUp).Ticks(); got != tc.Up {
			t.Errorf("RoundToTick(%s, Up) = %d, want %d", tc.Raw, got, tc.Up)
		}
		if got := RoundToTick(f, RoundNearest).Ticks(); got != tc.Nearest {
			t.Errorf("RoundToTick(%s, Nearest) = %d, want %d", tc.Raw, got, tc.Nearest)
		}
	}

	for _, tc := range g.QtyParse {
		got, err := ParseQty(tc.Input)
		if tc.OK {
			if err != nil {
				t.Errorf("ParseQty(%q) unexpected error: %v", tc.Input, err)
				continue
			}
			if got.Lots() != tc.Lots {
				t.Errorf("ParseQty(%q) lots = %d, want %d", tc.Input, got.Lots(), tc.Lots)
			}
			if got.String() != tc.Formatted {
				t.Errorf("ParseQty(%q).String() = %q, want %q", tc.Input, got.String(), tc.Formatted)
			}
			jb, err := json.Marshal(got)
			if err != nil || string(jb) != tc.JSON {
				t.Errorf("ParseQty(%q) JSON = %q (err=%v), want %q", tc.Input, string(jb), err, tc.JSON)
			}
		} else if err == nil {
			t.Errorf("ParseQty(%q) succeeded with %d, want error", tc.Input, got.Lots())
		}
	}

	for _, tc := range g.QtyFormat {
		q := QtyFromLots(tc.Lots)
		if q.String() != tc.Formatted {
			t.Errorf("Qty(%d).String() = %q, want %q", tc.Lots, q.String(), tc.Formatted)
		}
		jb, err := json.Marshal(q)
		if err != nil || string(jb) != tc.JSON {
			t.Errorf("Qty(%d) JSON = %q (err=%v), want %q", tc.Lots, string(jb), err, tc.JSON)
		}
	}

	for _, tc := range g.QtyArith {
		a, b := QtyFromLots(tc.A), QtyFromLots(tc.B)
		sum, ok := a.CheckedAdd(b)
		if (tc.CheckedAdd == nil) == ok || (ok && sum.Lots() != *tc.CheckedAdd) {
			t.Errorf("Qty(%d).CheckedAdd(%d) = (%d, %v), want %v", tc.A, tc.B, sum.Lots(), ok, tc.CheckedAdd)
		}
		sub, ok := a.CheckedSub(b)
		if (tc.CheckedSub == nil) == ok || (ok && sub.Lots() != *tc.CheckedSub) {
			t.Errorf("Qty(%d).CheckedSub(%d) = (%d, %v), want %v", tc.A, tc.B, sub.Lots(), ok, tc.CheckedSub)
		}
	}

	for _, tc := range g.QtyFloorFromBTC {
		f := parseSpecialFloat(tc.BTC)
		if got := FloorFromBTC(f).Lots(); got != tc.Lots {
			t.Errorf("FloorFromBTC(%s) = %d, want %d", tc.BTC, got, tc.Lots)
		}
	}

	for _, tc := range g.NotionalMicroUSDT {
		got := NotionalMicroUSDT(PriceFromTicks(tc.PriceTicks), QtyFromLots(tc.QtyLots))
		if got != tc.NotionalMicroUSDT {
			t.Errorf("NotionalMicroUSDT(%d, %d) = %d, want %d", tc.PriceTicks, tc.QtyLots, got, tc.NotionalMicroUSDT)
		}
	}
}
