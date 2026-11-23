package fixed

import (
	"math"
	"testing"
)

func TestExactDecimalRoundTrip(t *testing.T) {
	for _, scale := range []int{0, 1, 3, 6, 18} {
		for _, n := range []int64{math.MinInt64, -734501, -1, 0, 1, 734501, math.MaxInt64} {
			got, err := Parse(Format(n, scale), scale)
			if err != nil || got != n {
				t.Fatalf("%d at scale %d: %d %v", n, scale, got, err)
			}
		}
	}
	for _, bad := range []string{"1.001", "1e2", "1.", ".1", "1..0", " 1", "922337203685477580.8", "-922337203685477580.9"} {
		if _, err := Parse(bad, 1); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if got, err := Parse("73450.10000000", 1); err != nil || got != 734501 {
		t.Fatalf("exchange decimal: %d %v", got, err)
	}
}
