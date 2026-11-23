package radar

import (
	"math"
	"testing"
)

func TestMulDivSaturatesAndKeepsSign(t *testing.T) {
	if got := mulDiv(math.MaxInt64, 1_000_000, math.MaxInt64); got != 1_000_000 {
		t.Fatalf("huge ratio = %d, want 1000000", got)
	}
	if got := mulDiv(math.MaxInt64, 2, 1); got != math.MaxInt64 {
		t.Fatalf("overflow = %d, want max", got)
	}
	if got := mulDiv(-100, 1_000_000, 100); got != -1_000_000 {
		t.Fatalf("signed ratio = %d", got)
	}
}

func TestRetPPM(t *testing.T) {
	if got := retPPM(100, 110); got != 100_000 {
		t.Fatalf("up = %d", got)
	}
	if got := retPPM(100, 90); got != -100_000 {
		t.Fatalf("down = %d", got)
	}
	if got := retPPM(0, 90); got != 0 {
		t.Fatalf("zero base = %d", got)
	}
}

func TestMedianHandlesOddAndEven(t *testing.T) {
	if got := median([]int64{3, 1, 2}); got != 2 {
		t.Fatalf("odd = %d", got)
	}
	if got := median([]int64{4, 1, 3, 2}); got != 2 {
		t.Fatalf("even = %d", got)
	}
	if got := median(nil); got != 0 {
		t.Fatalf("empty = %d", got)
	}
}
