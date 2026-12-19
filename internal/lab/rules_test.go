package lab

import (
	"math"
	"math/rand/v2"
	"reflect"
	"testing"
)

func makeTestObs(n int, inCond func(i int) bool, netR func(i int, in bool) float64, support func(i int, in bool) bool) []Observation {
	obs := make([]Observation, n)
	for i := 0; i < n; i++ {
		in := inCond(i + 1)
		obs[i] = Observation{
			LessonID:    "test",
			TimestampMS: labBaseTimestampMS + int64(i)*barStepMS,
			InCondition: in,
			Support:     support(i+1, in),
			NetR:        netR(i+1, in),
		}
	}
	return obs
}

func TestEnterTypeRequiresPositiveInConditionMean(t *testing.T) {
	// In-minus-out is clearly positive (+0.5 R), but the in-condition mean net
	// return is negative (−0.5 R) after fees. The approved change 2 requires the
	// in>0 test for enter-type lessons, so R1 must not promote.
	rng := rand.New(rand.NewPCG(1, 2))
	obs := makeTestObs(400,
		func(n int) bool { return n%5 == 0 },
		func(n int, in bool) float64 {
			noise := rng.NormFloat64() * 0.01
			if in {
				return -0.5 + noise
			}
			return -1.0 + noise
		},
		func(n int, in bool) bool { return in },
	)
	ev := evaluateCandidate(obs, evalConfig{Direction: 1, EnterType: true})
	if !ev.R1DiffPass {
		t.Fatalf("expected difference test to pass, p=%g diff=%g", ev.R1PDiff, ev.R1Diff)
	}
	if ev.R1InPass {
		t.Fatalf("expected in>0 test to fail, p=%g meanIn=%g", ev.R1PIn, ev.R1MeanIn)
	}
	if ev.R1Promote {
		t.Fatal("enter-type lesson promoted despite negative in-condition mean net R")
	}
	if ev.R4WindowsPass {
		t.Fatal("R4 windows passed despite negative in-condition mean net R")
	}
	if ev.R1DecisionN != 250 {
		t.Fatalf("decision n = %d, want 250", ev.R1DecisionN)
	}
}

func TestPositiveEffectPassesBothTests(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	obs := makeTestObs(400,
		func(n int) bool { return n%5 == 0 },
		func(n int, in bool) float64 {
			noise := rng.NormFloat64() * 0.05
			if in {
				return 0.9 + noise
			}
			return -0.1 + noise
		},
		func(n int, in bool) bool { return in },
	)
	ev := evaluateCandidate(obs, evalConfig{Direction: 1, EnterType: true})
	if !ev.R1DiffPass || !ev.R1InPass || !ev.R1Promote {
		t.Fatalf("expected R1 promotion, eval=%+v", ev)
	}
	if ev.R2PromoteN != 100 {
		t.Fatalf("expected R2 to cross at first look 100, got %d", ev.R2PromoteN)
	}
	if !ev.R4WindowsPass {
		t.Fatalf("expected R4 windows to pass: w1=%+v w2=%+v", ev.W1, ev.W2)
	}
}

func TestSkipLessonInPosNotGated(t *testing.T) {
	// Skip orientation (direction -1): a setup that loses money supports the
	// skip lesson. Direction-adjusted in-minus-out must be positive; the in>0
	// gate is not applied for skip lessons.
	rng := rand.New(rand.NewPCG(5, 6))
	obs := makeTestObs(400,
		func(n int) bool { return n%5 == 0 },
		func(n int, in bool) float64 {
			noise := rng.NormFloat64() * 0.05
			if in {
				return -0.9 + noise
			}
			return 0.1 + noise
		},
		func(n int, in bool) bool { return in },
	)
	ev := evaluateCandidate(obs, evalConfig{Direction: -1, EnterType: false})
	if !ev.R1Promote {
		t.Fatalf("skip lesson should promote on positive adjusted difference: %+v", ev)
	}
	if ev.R4WindowsPass != true {
		t.Fatalf("skip lesson windows should pass: %+v", ev)
	}
}

func TestBHApplyFamilyScope(t *testing.T) {
	recs := []*candRecord{
		{CandidateID: "a", Eval: candEval{R1PDiff: 0.0001}},
		{CandidateID: "b", Eval: candEval{R1PDiff: 0.01}},
		{CandidateID: "c", Eval: candEval{R1PDiff: 0.5}},
		{CandidateID: "d", Eval: candEval{R1PDiff: 0.9}},
	}
	info := bhApply(recs, "test", func(r *candRecord) float64 { return r.Eval.R1PDiff }, func(r *candRecord, b bool) { r.BHReject = b })
	if info.M != 4 || info.RStar != 2 {
		t.Fatalf("info = %+v, want M=4 rStar=2", info)
	}
	if !recs[0].BHReject || !recs[1].BHReject || recs[2].BHReject || recs[3].BHReject {
		t.Fatalf("unexpected rejections: %v %v %v %v", recs[0].BHReject, recs[1].BHReject, recs[2].BHReject, recs[3].BHReject)
	}
}

func TestWorld001Deterministic(t *testing.T) {
	a := generateLesson001("a", 1100, 0)
	b := generateLesson001("a", 1100, 0)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("001a lesson generation is not deterministic")
	}
	c := generateLesson001("a", 1100, 1)
	if reflect.DeepEqual(a.Observations, c.Observations) {
		t.Fatal("different lesson index produced identical stream")
	}
	inCount := 0
	for _, o := range a.Observations {
		if o.InCondition {
			inCount++
		}
	}
	if inCount != 80 {
		t.Fatalf("in-condition count = %d, want 80", inCount)
	}
	if a.Direction != 1 || !a.EnterType {
		t.Fatalf("001a orientation = %+v", a)
	}
	oneB := generateLesson001("b", 1100, 0)
	if oneB.Direction != -1 || oneB.EnterType {
		t.Fatalf("001b orientation = %+v", oneB)
	}
}

func TestWorld002DeterministicAndPlantedEdge(t *testing.T) {
	base1, ok1 := generateWorld002Base(2100, 0, 0)
	base2, ok2 := generateWorld002Base(2100, 0, 0)
	if !ok1 || !ok2 {
		t.Fatal("world 2100/0 unexpectedly rejected")
	}
	if !reflect.DeepEqual(base1, base2) {
		t.Fatal("002 world generation is not deterministic")
	}
	if len(base1.UsableReturns) != world002Usable || len(base1.InCondition) != world002Possible {
		t.Fatalf("unexpected lengths: %d %d", len(base1.UsableReturns), len(base1.InCondition))
	}
	obs0, prefix0 := buildEpisodes002(base1, 0.0, "0.00")
	obs1, _ := buildEpisodes002(base1, 1.0, "1.00")
	if len(obs0) != world002Cap || len(prefix0) != world002Cap+1 {
		t.Fatalf("episode cap lengths: %d %d", len(obs0), len(prefix0))
	}
	if prefix0[world002Cap] <= 1 {
		t.Fatalf("expected multiple UTC-day clusters, got %d", prefix0[world002Cap])
	}
	for i := range obs0 {
		delta := obs1[i].NetR - obs0[i].NetR
		if obs0[i].InCondition {
			if math.Abs(delta-1.0) > 1e-12 {
				t.Fatalf("in-condition episode %d delta = %g, want 1.0", i, delta)
			}
		} else if math.Abs(delta) > 1e-12 {
			t.Fatalf("out-of-condition episode %d delta = %g, want 0", i, delta)
		}
	}
	dayObs, _ := collapseByDay002(obs0)
	if len(dayObs) >= len(obs0) || len(dayObs) < 2 {
		t.Fatalf("unexpected day count %d", len(dayObs))
	}
}

func TestCompute001DeterministicSmall(t *testing.T) {
	a := compute001([]uint64{1, 2}, 25, true, 2)
	b := compute001([]uint64{1, 2}, 25, true, 2)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("compute001 is not deterministic across runs")
	}
	if len(a) != 4 {
		t.Fatalf("want 4 seed-variant results, got %d", len(a))
	}
}
