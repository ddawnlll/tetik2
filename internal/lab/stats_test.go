package lab

import (
	"math"
	"testing"

	"tetik/internal/learning"
)

func almostEqual(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestWilson95KnownValues(t *testing.T) {
	cases := []struct {
		k, n   int
		lo, hi float64
	}{
		{5, 100, 0.02154367915436796, 0.11175046923191913},
		{0, 20000, 0.0, 0.00019203605610462553},
		{1000, 20000, 0.047064962861556744, 0.05310786958893743},
		{50, 1000, 0.03813026239274882, 0.06531382024425081},
	}
	for _, c := range cases {
		lo, hi := Wilson95(c.k, c.n)
		if !almostEqual(lo, c.lo, 1e-12) || !almostEqual(hi, c.hi, 1e-12) {
			t.Fatalf("Wilson95(%d,%d) = [%.15f, %.15f], want [%.15f, %.15f]", c.k, c.n, lo, hi, c.lo, c.hi)
		}
	}
}

func TestCalibrationGateWording(t *testing.T) {
	// Approved gate: lower <= 0.05 AND upper <= 0.065.
	if !calibrationGatePass(1000, 20000) {
		t.Fatal("rate 0.05 with tight CI should pass")
	}
	if calibrationGatePass(2, 10) {
		t.Fatal("rate 0.2 with wide CI should fail")
	}
	if !calibrationGatePass(0, 20000) {
		t.Fatal("zero rate should pass (lower 0 <= 0.05, upper <= 0.065)")
	}
	if calibrationGatePass(1200, 20000) {
		t.Fatal("rate 0.06 with tight CI should fail lower<=0.05")
	}
}

func TestIncompleteBetaAndTTail(t *testing.T) {
	if got := regularizedIncompleteBeta(2, 3, 0.4); !almostEqual(got, 0.5248, 1e-12) {
		t.Fatalf("I_0.4(2,3) = %g, want 0.5248", got)
	}
	// Student-t, df=10: P(T >= 2.0) = 0.0366944...
	if got := studentTUpperTail(2.0, 10); !almostEqual(got, 0.03669401738537, 1e-8) {
		t.Fatalf("t upper tail(2,10) = %g", got)
	}
	// P(T >= 2.228138852, df=10) = 0.025
	if got := studentTUpperTail(2.228138852, 10); !almostEqual(got, 0.025, 1e-8) {
		t.Fatalf("t upper tail at 2.228138852 = %g, want 0.025", got)
	}
	if got := studentTUpperTail(0, 10); got != 0.5 {
		t.Fatalf("t upper tail at 0 = %g, want 0.5", got)
	}
}

func TestAlphaSpending(t *testing.T) {
	if got := alphaSpend(1); !almostEqual(got, 0.04999999819288482, 1e-12) {
		t.Fatalf("alphaSpend(1) = %g", got)
	}
	if got := alphaSpend(0.25); !almostEqual(got, 8.857542695745545e-5, 1e-12) {
		t.Fatalf("alphaSpend(0.25) = %g", got)
	}
	th := r2Thresholds()
	sum := 0.0
	for _, v := range th {
		sum += v
	}
	if !almostEqual(sum, alphaSpend(1), 1e-12) {
		t.Fatalf("incremental thresholds sum %g != alphaSpend(1) %g", sum, alphaSpend(1))
	}
	// Incremental thresholds must be smaller than the cumulative OBF boundary.
	for i, n := range r2LookNs {
		cum := alphaSpend(float64(n) / 400)
		if th[i] > cum {
			t.Fatalf("incremental threshold at n=%d (%g) exceeds cumulative (%g)", n, th[i], cum)
		}
	}
}

func TestR0TableMatchesExportedConfidence(t *testing.T) {
	r0TableOnce.Do(buildR0Table)
	for n := 10; n <= 400; n++ {
		min := int(r0MinSupport[n])
		for _, s := range []int{min - 1, min, min + 1} {
			if s < 0 || s > n {
				continue
			}
			want := learning.Confidence(uint32(s), uint32(n-s)) > 0.5
			got := r0Promoted(uint32(s), uint32(n-s))
			if got != want {
				t.Fatalf("n=%d s=%d: r0Promoted=%v, direct Confidence=%v", n, s, got, want)
			}
		}
	}
}

func TestWelchAndOneSampleKnownDirection(t *testing.T) {
	var in, out runningStat
	for _, v := range []float64{1, 2, 3, 4, 5} {
		in.Add(v)
	}
	for _, v := range []float64{-1, 0, 1, 2, 0} {
		out.Add(v)
	}
	r := welchGreater(in, out)
	if r.Diff <= 0 || r.P > 0.05 {
		t.Fatalf("expected significant positive difference, got %+v", r)
	}
	sr := oneSampleGreater(in)
	if sr.MeanIn != 3 || sr.P > 0.05 {
		t.Fatalf("one sample: %+v", sr)
	}
	// One-sample negative mean must not pass the >0 test.
	var neg runningStat
	for _, v := range []float64{-1, -2, -3} {
		neg.Add(v)
	}
	if got := oneSampleGreater(neg); got.P < 0.9 {
		t.Fatalf("negative mean p should be near 1, got %g", got.P)
	}
}
