// This file evaluates the current lesson rule (R0) and the candidate effect
// rules (R1-R4) on one deterministic observation stream.
//
// R1-R4 use net returns after fees and direction-adjusted returns; for
// enter-type lessons they also require the in-condition mean net return to be
// positive (one-sided test at the same alpha). The rules never touch production
// packages; only the exported learning.Confidence function is consulted for R0.
package lab

import (
	"sort"
	"sync"

	"tetik/internal/learning"
)

// r0MinSupport[n] is the smallest support count s for which
// learning.Confidence(s, n-s) > 0.5; n+1 means no support count reaches it.
// It is derived from the unmodified exported Confidence function once.
var (
	r0TableOnce  sync.Once
	r0MinSupport [401]uint32
)

func buildR0Table() {
	for n := 10; n <= 400; n++ {
		lo, hi := 0, n
		for lo < hi {
			mid := (lo + hi) / 2
			if learning.Confidence(uint32(mid), uint32(n-mid)) > 0.5 {
				hi = mid
			} else {
				lo = mid + 1
			}
		}
		if learning.Confidence(uint32(lo), uint32(n-lo)) > 0.5 {
			r0MinSupport[n] = uint32(lo)
		} else {
			r0MinSupport[n] = uint32(n + 1)
		}
	}
}

// r0Promoted reports whether evidence=(support+contradict) satisfies the
// current production lesson rule: evidence >= 10 and Confidence > 0.5.
func r0Promoted(support, contradict uint32) bool {
	n := int(support + contradict)
	if n < 10 {
		return false
	}
	if n > 400 {
		return learning.Confidence(support, contradict) > 0.5
	}
	r0TableOnce.Do(buildR0Table)
	return support >= r0MinSupport[n]
}

var (
	r0FixedNs = [...]int{10, 30, 50, 100}
	r2LookNs  = [...]int{100, 150, 200, 250, 300, 350, 400}
)

// evalConfig captures the lesson orientation.
type evalConfig struct {
	Direction int  // +1 take-setup, -1 skip-setup
	EnterType bool // true when direction == +1
}

type windowResult struct {
	NIn    int     `json:"n_in"`
	NOut   int     `json:"n_out"`
	Diff   float64 `json:"diff"`
	PDiff  float64 `json:"p_diff"`
	PIn    float64 `json:"p_in"`
	DiffOK bool    `json:"diff_ok"`
	Pass   bool    `json:"pass"`
}

// candEval is the deterministic per-candidate rule outcome for one stream.
type candEval struct {
	R0Fixed [4]bool `json:"r0_fixed"`
	R0Ever  bool    `json:"r0_ever"`
	R0First int     `json:"r0_first"`

	R1DecisionN int     `json:"r1_decision_n"`
	R1NIn       int     `json:"r1_n_in"`
	R1NOut      int     `json:"r1_n_out"`
	R1MeanIn    float64 `json:"r1_mean_in"`
	R1MeanOut   float64 `json:"r1_mean_out"`
	R1Diff      float64 `json:"r1_diff"`
	R1PDiff     float64 `json:"r1_p_diff"`
	R1PIn       float64 `json:"r1_p_in"`
	R1DiffPass  bool    `json:"r1_diff_pass"`
	R1InPass    bool    `json:"r1_in_pass"`
	R1Promote   bool    `json:"r1_promote"`

	R2PromoteN   int     `json:"r2_promote_n"`
	R2DiffN      int     `json:"r2_diff_n"`
	R2InPosN     int     `json:"r2_in_pos_n"`
	R2FinalPDiff float64 `json:"r2_final_p_diff"`
	R2FinalPIn   float64 `json:"r2_final_p_in"`

	W1            windowResult `json:"w1"`
	W2            windowResult `json:"w2"`
	R4WindowsPass bool         `json:"r4_windows_pass"`
}

func windowEval(in, out runningStat, enterType bool) windowResult {
	wr := welchGreater(in, out)
	sr := oneSampleGreater(in)
	res := windowResult{
		NIn:    in.N,
		NOut:   out.N,
		Diff:   wr.Diff,
		PDiff:  wr.P,
		PIn:    sr.P,
		DiffOK: wr.Diff > 0,
	}
	res.Pass = in.N >= 20 && out.N >= 40 && res.DiffOK && wr.P <= 0.05 && (!enterType || sr.P <= 0.05)
	return res
}

// evaluateCandidate processes the observation stream in chronological order and
// returns R0, R1, R2 and R4-window evidence. R3/R4 BH decisions are applied
// after all candidates in the family have been evaluated.
func evaluateCandidate(items []Observation, cfg evalConfig) candEval {
	var e candEval
	if len(items) > 400 {
		items = items[:400]
	}
	var support, contradict uint32
	r0Ever := false
	var inAll, outAll runningStat
	var w1In, w1Out, w2In, w2Out runningStat
	r1Decided := false
	r2Promoted := false
	lookIdx := 0
	r2FinalFound := false

	decideR1 := func(n int) {
		wr := welchGreater(inAll, outAll)
		sr := oneSampleGreater(inAll)
		e.R1DecisionN = n
		e.R1NIn = inAll.N
		e.R1NOut = outAll.N
		e.R1MeanIn = inAll.Mean
		e.R1MeanOut = outAll.Mean
		e.R1Diff = wr.Diff
		e.R1PDiff = wr.P
		e.R1PIn = sr.P
		e.R1DiffPass = wr.P <= 0.05
		e.R1InPass = sr.P <= 0.05
		e.R1Promote = wr.P <= 0.05 && (!cfg.EnterType || sr.P <= 0.05)
	}

	var r1ThresholdN int
	if len(items) >= 250 {
		r1ThresholdN = 250
	} else {
		r1ThresholdN = len(items)
	}

	for i, item := range items {
		n := i + 1
		if item.Support {
			support++
		} else {
			contradict++
		}
		if !r0Ever && r0Promoted(support, contradict) {
			r0Ever = true
			e.R0First = n
		}
		switch n {
		case 10:
			e.R0Fixed[0] = r0Ever
		case 30:
			e.R0Fixed[1] = r0Ever
		case 50:
			e.R0Fixed[2] = r0Ever
		case 100:
			e.R0Fixed[3] = r0Ever
		}

		x := float64(cfg.Direction) * item.NetR
		if item.InCondition {
			inAll.Add(x)
		} else {
			outAll.Add(x)
		}
		if n <= 125 {
			if item.InCondition {
				w1In.Add(x)
			} else {
				w1Out.Add(x)
			}
		} else if n <= 250 {
			if item.InCondition {
				w2In.Add(x)
			} else {
				w2Out.Add(x)
			}
		}

		if !r1Decided {
			ready := (n >= r1ThresholdN && inAll.N >= 50 && outAll.N >= 200) || n == len(items)
			if n >= 250 && ready {
				decideR1(n)
				r1Decided = true
			}
		}

		if lookIdx < len(r2LookNs) && n == r2LookNs[lookIdx] {
			ln := n
			if inAll.N >= 20 && outAll.N >= 40 {
				prevT := 0.0
				if ln > 100 {
					prevT = float64(ln-50) / 400
				}
				alpha := alphaSpend(float64(ln)/400) - alphaSpend(prevT)
				wr := welchGreater(inAll, outAll)
				sr := oneSampleGreater(inAll)
				diffOK := wr.P <= alpha
				inOK := sr.P <= alpha
				if diffOK && e.R2DiffN == 0 {
					e.R2DiffN = ln
				}
				if inOK && e.R2InPosN == 0 {
					e.R2InPosN = ln
				}
				if !r2Promoted && diffOK && (!cfg.EnterType || inOK) {
					r2Promoted = true
					e.R2PromoteN = ln
				}
				if ln == 400 || (lookIdx+1 == len(r2LookNs)) {
					e.R2FinalPDiff = wr.P
					e.R2FinalPIn = sr.P
					r2FinalFound = true
				}
			}
			lookIdx++
		}
	}
	if !r1Decided {
		// The stream ended before the fixed sample could be reached; decide on
		// whatever items exist (the approved plan's N=400 fallback).
		decideR1(len(items))
	}
	if !r2FinalFound && !r2Promoted {
		e.R2FinalPDiff = 1
		e.R2FinalPIn = 1
	}
	e.R0Ever = r0Ever
	e.W1 = windowEval(w1In, w1Out, cfg.EnterType)
	e.W2 = windowEval(w2In, w2Out, cfg.EnterType)
	e.R4WindowsPass = len(items) >= 250 && e.W1.Pass && e.W2.Pass
	return e
}

// r2PromotedBy returns whether the candidate crossed the combined R2 boundary
// by the given look n; r2DiffBy returns whether it crossed the difference-only
// incremental boundary by that look.
func r2PromotedBy(e candEval, lookN int) bool {
	return e.R2PromoteN > 0 && e.R2PromoteN <= lookN
}

func r2DiffBy(e candEval, lookN int) bool {
	return e.R2DiffN > 0 && e.R2DiffN <= lookN
}

// r2Thresholds returns the approved incremental alpha at each look.
func r2Thresholds() [len(r2LookNs)]float64 {
	var out [len(r2LookNs)]float64
	for i, ln := range r2LookNs {
		prevT := 0.0
		if ln > 100 {
			prevT = float64(ln-50) / 400
		}
		out[i] = alphaSpend(float64(ln)/400) - alphaSpend(prevT)
	}
	return out
}

func median(xs []float64) float64 {
	if len(xs) == 0 {
		return -1
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	v, _ := medianSorted(s)
	return v
}
