package core

import (
	"encoding/json"
	"math"
	"testing"
)

func TestPriceRustVectors(t *testing.T) {
	valid := []struct {
		s          string
		ticks      int64
		normalized string
	}{
		{"73450.1", 734501, "73450.1"}, {"73450", 734500, "73450.0"},
		{"73450.10", 734501, "73450.1"}, {"0.0", 0, "0.0"},
		{"-0.1", -1, "-0.1"}, {"007.5", 75, "7.5"},
		{"-922337203685477580.8", math.MinInt64, "-922337203685477580.8"},
		{"922337203685477580.7", math.MaxInt64, "922337203685477580.7"},
	}
	for _, v := range valid {
		p, err := ParsePrice(v.s)
		if err != nil || p.Ticks() != v.ticks || p.String() != v.normalized {
			t.Fatalf("price %q: got %v (%s), err=%v", v.s, p, p, err)
		}
		wire, err := json.Marshal(p)
		if err != nil || string(wire) != "\"" + v.normalized + "\"" {
			t.Fatalf("price JSON %q: %q %v", v.s, wire, err)
		}
		var round Price
		if err := json.Unmarshal(wire, &round); err != nil || round != p {
			t.Fatalf("price JSON roundtrip %q: %v %v", v.s, round, err)
		}
	}
	for _, bad := range []string{"", "-", ".", ".5", "5.", "1.55", "73450.15", "1e5", "1,5", " 1.5", "1.5 ", "NaN", "+1", "922337203685477580.8"} {
		if p, err := ParsePrice(bad); err == nil {
			t.Fatalf("accepted invalid price %q: %v", bad, p)
		}
	}
	var p Price
	for _, data := range []string{"73000.0", "null", "true", "123"} {
		if err := json.Unmarshal([]byte(data), &p); err == nil {
			t.Fatalf("accepted non-string JSON price %s", data)
		}
	}
}

func TestQtyRustVectors(t *testing.T) {
	for _, v := range []struct {
		s          string
		lots       int64
		normalized string
	}{
		{"0.005", 5, "0.005"}, {"1", 1000, "1.000"},
		{"0.0010", 1, "0.001"}, {"-0.005", -5, "-0.005"},
		{"-9223372036854775.808", math.MinInt64, "-9223372036854775.808"},
	} {
		q, err := ParseQty(v.s)
		if err != nil || q.Lots() != v.lots || q.String() != v.normalized {
			t.Fatalf("quantity %q: %v %v", v.s, q, err)
		}
		wire, err := json.Marshal(q)
		if err != nil || string(wire) != "\"" + v.normalized + "\"" {
			t.Fatalf("quantity JSON %q: %s %v", v.s, wire, err)
		}
		var round Qty
		if err := json.Unmarshal(wire, &round); err != nil || round != q {
			t.Fatalf("qty roundtrip: %v, %v", round, err)
		}
	}
	for _, bad := range []string{"0.0005", "0,005", "-", "0.1foo", "9999999999999999999"} {
		if q, err := ParseQty(bad); err == nil {
			t.Fatalf("accepted invalid quantity %q: %v", bad, q)
		}
	}
}

func TestCheckedArithmeticAndNotional(t *testing.T) {
	if _, ok := Price(math.MaxInt64).CheckedAdd(1); ok {
		t.Fatal("price overflow accepted")
	}
	if _, ok := Qty(math.MinInt64).CheckedSub(1); ok {
		t.Fatal("quantity underflow accepted")
	}
	if got := Price(10).DiffTicks(Price(3)); got != 7 {
		t.Fatalf("wrong difference: %d", got)
	}
	if got := Price(math.MaxInt64).DiffTicks(Price(-1)); got != math.MaxInt64 {
		t.Fatalf("wrong saturation: %d", got)
	}
	p, _ := ParsePrice("73000.0")
	q, _ := ParseQty("0.005")
	if got := NotionalMicroUSDT(p, q); got != 365_000_000 {
		t.Fatalf("wrong notional: %d", got)
	}
	if got := NotionalMicroUSDT(Price(math.MaxInt64), Qty(1)); got != math.MaxInt64 {
		t.Fatalf("wrong saturation: %d", got)
	}
}

func TestPriceAndQtyIntegerRoundtrip(t *testing.T) {
	for _, n := range []int64{math.MinInt64, -100000, -1, 0, 1, 100000, math.MaxInt64} {
		p := Price(n)
		pp, err := ParsePrice(p.String())
		if err != nil || pp != p {
			t.Fatalf("price roundtrip: %d %v %v", n, pp, err)
		}
		q := Qty(n)
		qq, err := ParseQty(q.String())
		if err != nil || qq != q {
			t.Fatalf("qty roundtrip: %d %v %v", n, qq, err)
		}
	}
}
