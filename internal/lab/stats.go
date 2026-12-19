// This file holds the small statistical toolkit used by the lab rules.
//
// Everything is standard library only: Wilson score intervals, one-sided
// Welch and one-sample t-tests, the OBF-like spending function and medians.
package lab

import (
	"math"
	"sort"
)

const (
	wilsonZ95 = 1.959963984540054
	obfZ      = 1.959964
)

// Wilson95 returns the two-sided 95% Wilson score interval for successes/n.
func Wilson95(successes, trials int) (lower, upper float64) {
	if trials <= 0 {
		return 0, 1
	}
	if successes < 0 {
		successes = 0
	}
	if successes > trials {
		successes = trials
	}
	n := float64(trials)
	p := float64(successes) / n
	z2 := wilsonZ95 * wilsonZ95
	denom := 1 + z2/n
	center := (p + z2/(2*n)) / denom
	half := wilsonZ95 * math.Sqrt((p*(1-p)+z2/(4*n))/n) / denom
	lower = center - half
	if lower < 0 {
		lower = 0
	}
	upper = center + half
	if upper > 1 {
		upper = 1
	}
	return lower, upper
}

// calibrationGatePass is the approved calibration gate: the Wilson 95% lower
// bound must be <= 0.05 and the Wilson 95% upper bound must be <= 0.065.
func calibrationGatePass(successes, trials int) bool {
	lo, hi := Wilson95(successes, trials)
	return lo <= 0.05 && hi <= 0.065
}

// alphaSpend is the approved Lan-DeMets OBF-like one-sided spending function
// erfc(1.959964 / sqrt(2t)) with t in (0, 1].
func alphaSpend(t float64) float64 {
	if t <= 0 {
		return 0
	}
	return math.Erfc(obfZ / math.Sqrt(2*t))
}

// regularizedIncompleteBeta returns I_x(a, b).
func regularizedIncompleteBeta(a, b, x float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	lab, _ := math.Lgamma(a + b)
	la, _ := math.Lgamma(a)
	lb, _ := math.Lgamma(b)
	logBeta := lab - la - lb
	front := math.Exp(logBeta + a*math.Log(x) + b*math.Log1p(-x))
	if x < (a+1)/(a+b+2) {
		return front * betaContinuedFraction(a, b, x) / a
	}
	return 1 - front*betaContinuedFraction(b, a, 1-x)/b
}

func betaContinuedFraction(a, b, x float64) float64 {
	const (
		tiny = 1e-300
		eps  = 1e-15
	)
	clamp := func(v float64) float64 {
		if math.Abs(v) < tiny {
			if v < 0 {
				return -tiny
			}
			return tiny
		}
		return v
	}
	qab := a + b
	qap := a + 1
	qam := a - 1
	c := 1.0
	d := 1 - qab*x/qap
	d = 1 / clamp(d)
	h := d
	for m := 1; m <= 500; m++ {
		mf := float64(m)
		m2 := 2 * mf
		aa := mf * (b - mf) * x / ((qam + m2) * (a + m2))
		d = 1 / clamp(1+aa*d)
		c = clamp(1 + aa/c)
		h *= d * c
		aa = -(a + mf) * (qab + mf) * x / ((a + m2) * (qap + m2))
		d = 1 / clamp(1+aa*d)
		c = clamp(1 + aa/c)
		del := d * c
		h *= del
		if math.Abs(del-1) < eps {
			break
		}
	}
	return h
}

// studentTUpperTail returns P(T >= t) for a Student-t with df degrees of freedom.
func studentTUpperTail(t, df float64) float64 {
	if df <= 0 || math.IsNaN(t) || math.IsNaN(df) {
		return 1
	}
	if math.IsInf(t, 0) {
		if t > 0 {
			return 0
		}
		return 1
	}
	if t == 0 {
		return 0.5
	}
	twoSided := regularizedIncompleteBeta(df/2, 0.5, df/(df+t*t))
	if t > 0 {
		return 0.5 * twoSided
	}
	return 1 - 0.5*twoSided
}

// runningStat is an online mean/variance accumulator (Welford).
type runningStat struct {
	N    int
	Mean float64
	M2   float64
}

func (s *runningStat) Add(x float64) {
	s.N++
	delta := x - s.Mean
	s.Mean += delta / float64(s.N)
	s.M2 += delta * (x - s.Mean)
}

func (s *runningStat) variance() float64 {
	if s.N < 2 {
		return 0
	}
	return s.M2 / float64(s.N-1)
}

type testResult struct {
	NIn     int
	NOut    int
	MeanIn  float64
	MeanOut float64
	Diff    float64
	T       float64
	DF      float64
	P       float64
}

// welchGreater is the one-sided Welch t-test for H0: mu_in - mu_out <= 0.
func welchGreater(in, out runningStat) testResult {
	res := testResult{
		NIn:     in.N,
		NOut:    out.N,
		MeanIn:  in.Mean,
		MeanOut: out.Mean,
		Diff:    in.Mean - out.Mean,
		P:       1,
	}
	if in.N < 2 || out.N < 2 {
		return res
	}
	a := in.variance() / float64(in.N)
	b := out.variance() / float64(out.N)
	v := a + b
	if v == 0 {
		if res.Diff > 0 {
			res.T = math.Inf(1)
			res.P = 0
		} else {
			res.T = 0
			res.P = 1
		}
		return res
	}
	se := math.Sqrt(v)
	res.T = res.Diff / se
	var denom float64
	if in.N > 1 {
		denom += (a * a) / float64(in.N-1)
	}
	if out.N > 1 {
		denom += (b * b) / float64(out.N-1)
	}
	if denom == 0 {
		res.P = 1
		return res
	}
	res.DF = (v * v) / denom
	res.P = studentTUpperTail(res.T, res.DF)
	return res
}

// oneSampleGreater is the one-sided one-sample t-test for H0: mu <= 0.
func oneSampleGreater(s runningStat) testResult {
	res := testResult{NIn: s.N, MeanIn: s.Mean, P: 1}
	if s.N < 2 {
		return res
	}
	variance := s.variance()
	if variance == 0 {
		if s.Mean > 0 {
			res.T = math.Inf(1)
			res.P = 0
		}
		return res
	}
	res.T = s.Mean / math.Sqrt(variance/float64(s.N))
	res.DF = float64(s.N - 1)
	res.P = studentTUpperTail(res.T, res.DF)
	return res
}

// medianSorted returns the median of an already sorted slice and whether it exists.
func medianSorted(xs []float64) (float64, bool) {
	n := len(xs)
	if n == 0 {
		return 0, false
	}
	if n%2 == 1 {
		return xs[n/2], true
	}
	return (xs[n/2-1] + xs[n/2]) / 2, true
}

// quantileSorted returns the nearest-rank p-quantile of a sorted slice.
func quantileSorted(xs []float64, p float64) (float64, bool) {
	n := len(xs)
	if n == 0 {
		return 0, false
	}
	rank := int(math.Ceil(p * float64(n)))
	if rank < 1 {
		rank = 1
	}
	if rank > n {
		rank = n
	}
	return xs[rank-1], true
}

func sortedIntsToFloats(xs []int) []float64 {
	out := make([]float64, len(xs))
	for i, v := range xs {
		out[i] = float64(v)
	}
	sort.Float64s(out)
	return out
}
